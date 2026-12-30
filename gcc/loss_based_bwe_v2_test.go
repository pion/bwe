// SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Expected rates and states from WebRTC cf3ef74a LossBasedBweV2 with
// default parameters, 100 packets per 250 ms report and the bounds below.
func TestLossV2Reference(t *testing.T) {
	estimator, err := newLossBasedBWEV2(100_000, 20_000_000)
	require.NoError(t, err)
	i := 0
	for _, step := range []struct {
		size, lost, ack, delay int
		alr                    bool
		state                  lossState
		rates                  []int
	}{
		{1000, 1, 3100000, 3500000, false, delayLimited, []int{3500000, 3500000, 3500000, 3500000}},
		{1000, 25, 2400000, 3500000, false, delayLimited, []int{3500000}},
		{1000, 25, 2400000, 3500000, false, lossDecreasing, []int{1308452, 885806, 714839, 622715}},
		{500, 0, 1600000, 3500000, false, lossIncreasing, []int{795571, 1023936, 1337585, 1792158, 2280000}},
		{500, 0, 1600000, 3500000, false, lossIncreasing, []int{2280000, 2280000, 2280000, 2280000, 2280000, 2280000, 2280000, 2280000, 2280000, 2280000}},
		{200, 1, 630000, 1400000, true, delayLimited, []int{1400000, 1400000, 1400000, 1400000, 1400000}},
		{850, 0, 2720000, 4000000, false, lossDecreasing, []int{2280000}},
		{850, 0, 2720000, 4000000, false, lossIncreasing, []int{2964000, 2964000, 3853200, 3853200}},
		{850, 0, 2720000, 4000000, false, delayLimited, []int{4000000, 4000000, 4000000}},
	} {
		for _, want := range step.rates {
			start := time.UnixMilli(int64(i) * 250)
			for k := 99; k >= 0; k-- {
				ts := start
				if k != 0 {
					ts = ts.Add(250 * time.Millisecond)
				}
				estimator.observe(ts, step.size, k < step.lost)
			}
			got := estimator.update(step.delay, step.ack, step.alr)
			assert.Equal(t, want, got.rate, "report %d", i)
			assert.Equal(t, step.state, got.state)
			assert.Equal(t, i >= 2, got.ready)
			i++
		}
	}
}

func TestLossV2Bounds(t *testing.T) {
	for _, bounds := range [][2]int{{-1, 1}, {0, 0}, {2, 1}} {
		_, err := newLossBasedBWEV2(bounds[0], bounds[1])
		require.ErrorIs(t, err, ErrInvalidRateRange)
	}
	estimator, err := newLossBasedBWEV2(100000, 2000000)
	require.NoError(t, err)
	assert.Equal(t, 2000000, estimator.update(3000000, 0, false).rate)
	start := time.Unix(0, 0)
	estimator.observe(start, 1000, true)
	estimator.observe(start.Add(249*time.Millisecond), 1000, true)
	assert.Zero(t, estimator.update(2000000, 0, false).averageLoss)
	for i := 1; i <= 3; i++ {
		estimator.observe(start.Add(time.Duration(i)*250*time.Millisecond), 1000, true)
		estimator.update(2000000, 0, false)
	}
	got := estimator.update(2000000, 0, false)
	assert.True(t, got.ready)
	assert.Equal(t, 1.0, got.averageLoss)
	assert.Equal(t, 100000, got.rate)
}

func TestLossV2SteadyFivePercentLoss(t *testing.T) {
	estimator, err := newLossBasedBWEV2(30_000, 8_000_000)
	require.NoError(t, err)
	delayRate := 300_000
	rate := 300_000
	for i := range 40 {
		start := time.UnixMilli(int64(i) * 250)
		// Adaptive encoder sends at current target rate with 5% packet loss.
		pkts := max(10, rate/10000)
		pktSize := max(100, (rate/8)/4/pkts)
		for k := range pkts {
			ts := start
			if k > 0 {
				ts = start.Add(250 * time.Millisecond)
			}
			estimator.observe(ts, pktSize, k%20 == 0)
		}
		delayRate = min(4_000_000, int(float64(delayRate)*1.04))
		got := estimator.update(delayRate, int(float64(rate)*0.95), rate < delayRate)
		rate = got.rate
	}
	assert.Greater(t, rate, 500_000, "should ramp up under 5%% random loss instead of collapsing")
}

func TestControllerLossV2(t *testing.T) {
	controller, err := NewSendSideController(2000000, 100000, 2000000, WithLossBasedBWEV2())
	require.NoError(t, err)
	start := time.Unix(0, 0)
	for i := range uint32(4) {
		ts := start.Add(time.Duration(i) * 250 * time.Millisecond)
		controller.OnLoss(1000, ts)
		controller.OnLoss(1000, ts)
		controller.OnAck(uint64(i), 1000, ts, ts.Add(time.Millisecond))
		controller.OnFeedback(ts.Add(time.Second), time.Millisecond, true)
	}
	loss := controller.lossV2.estimate
	assert.True(t, loss.ready)
	assert.InDelta(t, 2.0/3, loss.averageLoss, 1e-6)
	assert.Equal(t, loss.rate, controller.TargetRate())

	assert.LessOrEqual(t, controller.TargetRate(), controller.drc.targetRate)
}

// A low acknowledged rate is only evidence of limited capacity outside ALR.
// Rates from the same WebRTC revision as TestLossV2Reference.
func TestLossV2ApplicationLimited(t *testing.T) {
	estimator, err := newLossBasedBWEV2(100_000, 20_000_000)
	require.NoError(t, err)
	for i, want := range []int{3_500_000, 3_500_000, 681_818, 537_600} {
		start := time.UnixMilli(int64(i) * 250)
		for packet := range 100 {
			ts := start
			if packet > 0 {
				ts = start.Add(250 * time.Millisecond)
			}
			estimator.observe(ts, 200, packet < 16)
		}
		got := estimator.update(3_500_000, 537_600, i < 3)
		require.Equal(t, want, got.rate)
	}
}

func TestLossV2PartialFeedback(t *testing.T) {
	estimator, err := newLossBasedBWEV2(100_000, 2_000_000)
	require.NoError(t, err)
	start := time.Unix(0, 0)
	estimator.observe(time.Time{}, 1000, true)
	estimator.observe(start, -1, true)
	estimator.observe(start, 1000, true)
	estimator.observe(start.Add(249*time.Millisecond), 1000, false)
	require.Zero(t, estimator.update(2_000_000, 0, false).averageLoss)

	// A late packet belongs to the current report. Older observations
	// expire after 20 windows, including the first partial report.
	for i := 1; i <= 21; i++ {
		end := start.Add(time.Duration(i) * 250 * time.Millisecond)
		estimator.observe(end, 1000, false)
		estimator.observe(end.Add(-time.Millisecond), 1000, false)
		got := estimator.update(2_000_000, 0, false)
		require.Equal(t, i >= 3, got.ready)
		require.Equal(t, got, estimator.update(2_000_000, 0, false))
		switch i {
		case 1:
			assert.Equal(t, 0.25, got.averageLoss)
		case 2:
			assert.InDelta(t, 0.9/(4*0.9+2), got.averageLoss, 1e-12)
		case 20:
			assert.Positive(t, got.averageLoss)
		case 21:
			assert.Zero(t, got.averageLoss)
		}
	}
	got := estimator.update(0, 0, false)
	assert.Equal(t, 100_000, got.rate)
	assert.Equal(t, delayLimited, got.state)
}

func TestLossPacketLegacyController(t *testing.T) {
	legacy, err := NewSendSideController(1_000_000, 100_000, 2_000_000)
	require.NoError(t, err)
	start := time.Unix(0, 0)
	legacy.OnFeedback(start, time.Millisecond, false)
	for range 20 {
		legacy.OnLoss(1000, start)
	}
	assert.Equal(t, 500_000, legacy.OnFeedback(start.Add(time.Second), time.Millisecond, false))
	assert.Nil(t, legacy.lossV2)
	_, err = NewSendSideController(1, -1, 2, WithLossBasedBWEV2())
	require.ErrorIs(t, err, ErrInvalidRateRange)
}

func TestLossV2MaxInt(t *testing.T) {
	_, err := NewSendSideController(1_000_000, 100_000, math.MaxInt, WithLossBasedBWEV2())
	require.NoError(t, err)
	estimator, err := newLossBasedBWEV2(100_000, math.MaxInt)
	require.NoError(t, err)
	for i := range 4 {
		estimator.observe(time.Unix(int64(i), 0), 1000, false)
		assert.Equal(t, math.MaxInt, estimator.update(math.MaxInt, 0, false).rate)
	}
}

func TestControllerLossV2Outage(t *testing.T) {
	controller, err := NewSendSideController(2_000_000, 100_000, 2_000_000, WithLossBasedBWEV2())
	require.NoError(t, err)
	for i := range 4 {
		ts := time.UnixMilli(int64(i) * 250)
		controller.OnLoss(1000, ts)
		controller.OnFeedback(ts.Add(time.Second), time.Millisecond, false)
	}
	assert.True(t, controller.lossV2.estimate.ready)
	assert.Equal(t, 100_000, controller.TargetRate())
}

// At exactly 5% loss the weighted average can round slightly above the
// threshold. The resulting ceiling can exceed int64 and must not wrap.
func TestLossV2CeilingBoundary(t *testing.T) {
	estimator, err := newLossBasedBWEV2(100_000, 20_000_000)
	require.NoError(t, err)
	for i := range 50 {
		for j := range 100 {
			ts := time.UnixMilli(int64(i*250 + j*250/99))
			estimator.observe(ts, 1000, i >= 25 && j < 5)
		}
		require.Equal(t, 3_500_000, estimator.update(3_500_000, 2_500_000, false).rate)
	}
}

// A quiet screen can send well below the target without a congested link.
// The first busy feedback report must be able to use the full rate again.
func TestControllerLossV2IdleAndResume(t *testing.T) {
	const peak = 8_000_000
	controller, err := NewSendSideController(peak, 100_000, peak, WithLossBasedBWEV2())
	require.NoError(t, err)
	start := time.Unix(100, 0)
	var seq uint64
	for i := range 80 {
		idle := i >= 20 && i < 60
		count := 100
		if idle {
			count = 2
		}
		for j := range count {
			sent := start.Add(time.Duration(j) * 100 * time.Millisecond / time.Duration(count))
			controller.OnAck(seq, 1000, sent, sent.Add(20*time.Millisecond))
			seq++
		}
		start = start.Add(100 * time.Millisecond)
		require.Equal(t, peak, controller.OnFeedback(start, 40*time.Millisecond, idle))
	}
}
