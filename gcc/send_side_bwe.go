// SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"errors"
	"time"

	"github.com/pion/logging"
)

var (
	// ErrNilLoggerFactory is returned by WithLoggerFactory if the given logger
	// factory is nil.
	ErrNilLoggerFactory = errors.New("logger factory must not be nil")

	// ErrInvalidRateRange indicates invalid bandwidth limits.
	ErrInvalidRateRange = errors.New("invalid bitrate range")

	// ErrInvalidDeliveryRateWindow is returned by WithDeliveryRateWindow if the
	// given window is not positive.
	ErrInvalidDeliveryRateWindow = errors.New("delivery rate window must be positive")
)

const (
	defaultDeliveryRateWindow = 500 * time.Millisecond
	defaultRTTAlpha           = 0.1
)

// Option is a functional option for a SendSideController.
type Option func(*SendSideController) error

// WithLoggerFactory configures a custom logger factory for a
// SendSideController.
func WithLoggerFactory(lf logging.LoggerFactory) Option {
	return func(ssc *SendSideController) error {
		if lf == nil {
			return ErrNilLoggerFactory
		}
		ssc.logFactory = lf

		return nil
	}
}

// WithDeliveryRateWindow configures the window over which the delivered rate is
// measured.
func WithDeliveryRateWindow(window time.Duration) Option {
	return func(ssc *SendSideController) error {
		if window <= 0 {
			return ErrInvalidDeliveryRateWindow
		}
		ssc.deliveryRateWindow = window

		return nil
	}
}

// WithLossBasedBWEV2 replaces the threshold-based loss controller with
// LossBasedBWEV2. Use OnLossPacket to preserve lost packet timing and size.
func WithLossBasedBWEV2() Option {
	return func(c *SendSideController) error {
		c.useLossV2 = true

		return nil
	}
}

// SendSideController is a sender side congestion controller.
//
// A SendSideController must not be used concurrently from multiple goroutines.
//
// Warning: The SendSideController API should not be considered stable and might
// change in the future.
type SendSideController struct {
	logFactory         logging.LoggerFactory
	log                logging.LeveledLogger
	deliveryRateWindow time.Duration
	dre                *deliveryRateEstimator
	lrc                *lossRateController
	useLossV2          bool
	lossV2             *LossBasedBWEV2
	applicationLimited bool
	lastLoss           LossEstimate
	drc                *delayRateController
	rtt                *ewma
	lastTS             time.Time
	targetRate         int
}

// NewSendSideController creates a new SendSideController with initial, min and
// max rates. initialRate is clamped to [minRate, maxRate].
func NewSendSideController(initialRate, minRate, maxRate int, opts ...Option) (*SendSideController, error) {
	if minRate > maxRate {
		return nil, ErrInvalidRateRange
	}
	initialRate = min(max(initialRate, minRate), maxRate)
	ssc := &SendSideController{
		logFactory:         logging.NewDefaultLoggerFactory(),
		deliveryRateWindow: defaultDeliveryRateWindow,
		rtt:                newEWMA(defaultRTTAlpha),
		targetRate:         initialRate,
	}
	for _, opt := range opts {
		if err := opt(ssc); err != nil {
			return nil, err
		}
	}
	if ssc.useLossV2 {
		var err error
		ssc.lossV2, err = NewLossBasedBWEV2(minRate, maxRate)
		if err != nil {
			return nil, err
		}
	} else {
		ssc.lrc = newLossRateController(initialRate, minRate, maxRate)
	}
	ssc.log = ssc.logFactory.NewLogger("bwe_send_side_controller")
	ssc.dre = newDeliveryRateEstimator(ssc.deliveryRateWindow)
	ssc.drc = newDelayRateController(initialRate, minRate, maxRate, ssc.logFactory.NewLogger("bwe_delay_rate_controller"))

	return ssc, nil
}

// TargetRate returns the current target rate.
//
// Warning: The SendSideController API should not be considered stable and might
// change in the future.
func (c *SendSideController) TargetRate() int {
	return c.targetRate
}

// OnLoss must be called when a packet is reported as lost. Packets MUST not be
// reported more than once. WithLossBasedBWEV2 callers should use OnLossPacket:
// a count alone cannot provide sent bytes or advance the observation clock
// during a complete outage.
//
// Warning: The SendSideController API should not be considered stable and might
// change in the future.
func (c *SendSideController) OnLoss() {
	if c.lossV2 != nil {
		// The original API carries no departure or size. Count the loss,
		// but leave send-time boundaries to packets with known timing.
		c.lossV2.pending.lost++

		return
	}
	c.lrc.onPacketLost()
}

// OnLossPacket reports a lost packet with its original size and send time.
// Call this instead of OnLoss, once per lost packet.
func (c *SendSideController) OnLossPacket(size int, departure time.Time) {
	if c.lossV2 == nil {
		c.OnLoss()

		return
	}
	c.lossV2.Observe(departure, size, true)
}

// SetApplicationLimited tells the loss model when a low delivered rate
// reflects the sender's lack of data. The default is false.
func (c *SendSideController) SetApplicationLimited(limited bool) {
	c.applicationLimited = limited
}

// OnAck must be called when new acknowledgments arrive. Packets MUST not be
// acknowledged more than once. Packets from the same feedback report MUST be
// passed in ascending arrival-time order. Packets and groups that are reordered
// relative to their departure times are ignored by the arrival-time model.
//
// Warning: The SendSideController API should not be considered stable and might
// change in the future.
func (c *SendSideController) OnAck(sequenceNumber uint64, size int, departure, arrival time.Time) {
	if c.lossV2 != nil {
		c.lossV2.Observe(departure, size, false)
	} else {
		c.lrc.onPacketAcked()
	}
	if !arrival.IsZero() {
		c.dre.onPacketAcked(arrival, size)
		c.drc.onPacketAcked(
			sequenceNumber,
			size,
			departure,
			arrival,
		)
	}
}

// OnFeedback must be called when a new feedback report arrives. ts is the
// arrival timestamp of the feedback report and must not be earlier than that of
// the previous report. rtt is the latest RTT sample. It returns the new target
// rate.
//
// Warning: The SendSideController API should not be considered stable and might
// change in the future.
func (c *SendSideController) OnFeedback(ts time.Time, rtt time.Duration) int {
	if ts.Before(c.lastTS) {
		c.log.Warnf("ignoring feedback timestamp %v, earlier than previous timestamp %v", ts, c.lastTS)
		ts = c.lastTS
	}
	c.lastTS = ts
	c.rtt.update(float64(rtt))
	smoothedRTT := time.Duration(c.rtt.avg())
	delivered := c.dre.getRate()
	delayTarget := c.drc.update(ts, delivered, smoothedRTT)
	var lossTarget int
	if c.lossV2 != nil {
		c.lastLoss = c.lossV2.Update(delayTarget, delivered, c.applicationLimited)
		lossTarget = c.lastLoss.Rate
	} else {
		lossTarget, _ = c.lrc.update(ts, smoothedRTT, delivered)
	}
	c.targetRate = min(lossTarget, delayTarget)
	c.log.Tracef(
		"rtt=%v, delivered=%v, lossTarget=%v, delayTarget=%v, target=%v",
		smoothedRTT.Nanoseconds(),
		delivered,
		lossTarget,
		delayTarget,
		c.targetRate,
	)

	return c.targetRate
}

// LossEstimate returns the last V2 result. Ready remains false when V2 is disabled.
func (c *SendSideController) LossEstimate() LossEstimate {
	return c.lastLoss
}

// DelayEstimate returns the delay controller's target in bps and its usage signal.
func (c *SendSideController) DelayEstimate() (int, string) {
	return c.drc.targetRate, c.drc.usage.String()
}
