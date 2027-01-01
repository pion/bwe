// SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"math"
	"time"
)

const (
	minLossWindow  = 200 * time.Millisecond
	minLossPackets = 20
)

type lossRateController struct {
	bitrate  int
	min, max float64

	windowStart            time.Time
	firstUpdate            time.Time
	lastDecreaseTime       time.Time
	packetsSinceLastUpdate int
	lostSinceLastUpdate    int
	avgLoss                float64
	hasAvgLoss             bool
	moderateWindows        int
}

func newLossRateController(initialRate, minRate, maxRate int) *lossRateController {
	return &lossRateController{
		bitrate:                initialRate,
		min:                    float64(minRate),
		max:                    float64(maxRate),
		windowStart:            time.Time{},
		packetsSinceLastUpdate: 0,
		lostSinceLastUpdate:    0,
	}
}

func (l *lossRateController) onPacketAcked() {
	l.packetsSinceLastUpdate++
}

func (l *lossRateController) onPacketLost() {
	l.packetsSinceLastUpdate++
	l.lostSinceLastUpdate++
}

func (l *lossRateController) lossRate() float64 {
	if l.packetsSinceLastUpdate == 0 {
		return 0
	}

	return float64(l.lostSinceLastUpdate) / float64(l.packetsSinceLastUpdate)
}

func (l *lossRateController) windowClosed(ts time.Time, rtt time.Duration) bool {
	return ts.Sub(l.windowStart) >= max(minLossWindow, rtt) &&
		l.packetsSinceLastUpdate >= minLossPackets
}

func (l *lossRateController) update(ts time.Time, rtt time.Duration, lastDeliveryRate int) (int, bool) {
	if l.windowStart.IsZero() {
		l.windowStart = ts
		l.firstUpdate = ts
	}
	if !l.windowClosed(ts, rtt) {
		return l.bitrate, false
	}
	lossRate := l.lossRate()
	if !l.hasAvgLoss {
		l.avgLoss = lossRate
		l.hasAvgLoss = true
	} else {
		l.avgLoss = 0.7*l.avgLoss + 0.3*lossRate
	}
	elapsed := max(ts.Sub(l.windowStart).Seconds(), 0)
	var target float64
	if l.avgLoss > 0.1 {
		l.moderateWindows = 0
		l.lastDecreaseTime = ts
		target = float64(l.bitrate) * (1 - 0.5*l.avgLoss)
		target = max(target, l.min)
	} else if lossRate < 0.02 {
		l.moderateWindows = 0
		factor := max(1.05, math.Pow(1.25, elapsed))
		target = float64(l.bitrate) * factor
		if elapsed >= 0.4 {
			target = max(target, float64(l.bitrate)+30_000*elapsed)
		}
		sinceDecrease := ts.Sub(l.firstUpdate)
		if !l.lastDecreaseTime.IsZero() {
			sinceDecrease = ts.Sub(l.lastDecreaseTime)
		}
		if sinceDecrease <= 2*time.Second {
			// Cap at 1.5 times the previously delivered rate right after startup
			// or a loss-based decrease so we don't jump ahead while app-limited.
			target = min(target, 1.5*float64(lastDeliveryRate))
		}
		// Cap at previous target rate. In case lastDeliveryRate was much lower
		// than our target, we don't want to decrease the target rate.
		target = max(target, float64(l.bitrate))
		// Cap at configured max bitrate.
		target = min(target, l.max)
	} else if l.avgLoss <= 0.08 {
		// Steady moderate loss (e.g. 5% random wireless loss) without rising
		// congestion: hold initially, then probe upward so capacity isn't pinned.
		l.moderateWindows++
		if l.moderateWindows >= 3 {
			factor := max(1.05, math.Pow(1.15, elapsed))
			target = min(l.max, float64(l.bitrate)*factor)
		}
	} else {
		l.moderateWindows = 0
	}
	if target != 0 {
		l.bitrate = int(target)
	}

	l.windowStart = ts
	l.packetsSinceLastUpdate = 0
	l.lostSinceLastUpdate = 0

	return l.bitrate, true
}
