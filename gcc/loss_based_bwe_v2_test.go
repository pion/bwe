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
	estimator, err := NewLossBasedBWEV2(100_000, 20_000_000)
	require.NoError(t, err)
	i := 0
	for _, step := range []struct {
		size, lost, ack, delay int
		alr                    bool
		state                  LossState
		rates                  []int
	}{
		{1000, 1, 3100000, 3500000, false, DelayLimited, []int{3500000, 3500000, 3500000, 3500000}},
		{1000, 25, 2400000, 3500000, false, DelayLimited, []int{3500000}},
		{1000, 25, 2400000, 3500000, false, LossDecreasing, []int{1308452, 885806, 714839, 622715}},
		{500, 0, 1600000, 3500000, false, LossIncreasing, []int{795571, 1023936, 1337585, 1792158, 2280000}},
		{500, 0, 1600000, 3500000, false, LossIncreasing, []int{2280000, 2280000, 2280000, 2280000, 2280000, 2280000, 2280000, 2280000, 2280000, 2280000}},
		{200, 1, 630000, 1400000, true, DelayLimited, []int{1400000, 1400000, 1400000, 1400000, 1400000}},
		{850, 0, 2720000, 4000000, false, LossDecreasing, []int{2280000}},
		{850, 0, 2720000, 4000000, false, LossIncreasing, []int{2964000, 2964000, 3853200, 3853200}},
		{850, 0, 2720000, 4000000, false, DelayLimited, []int{4000000, 4000000, 4000000}},
	} {
		for _, want := range step.rates {
			start := time.UnixMilli(int64(i) * 250)
			for k := 99; k >= 0; k-- {
				ts := start
				if k != 0 {
					ts = ts.Add(250 * time.Millisecond)
				}
				estimator.Observe(ts, step.size, k < step.lost)
			}
			got := estimator.Update(step.delay, step.ack, step.alr)
			assert.Equal(t, want, got.Rate, "report %d", i)
			assert.Equal(t, step.state, got.State)
			assert.Equal(t, i >= 2, got.Ready)
			i++
		}
	}
}

func TestLossV2Bounds(t *testing.T) {
	for _, bounds := range [][2]int{{-1, 1}, {0, 0}, {2, 1}} {
		_, err := NewLossBasedBWEV2(bounds[0], bounds[1])
		require.ErrorIs(t, err, ErrInvalidRateRange)
	}
	estimator, err := NewLossBasedBWEV2(100000, 2000000)
	require.NoError(t, err)
	assert.Equal(t, 2000000, estimator.Update(3000000, 0, false).Rate)
	start := time.Unix(0, 0)
	estimator.Observe(start, 1000, true)
	estimator.Observe(start.Add(249*time.Millisecond), 1000, true)
	assert.Zero(t, estimator.Update(2000000, 0, false).AverageLoss)
	for i := 1; i <= 3; i++ {
		estimator.Observe(start.Add(time.Duration(i)*250*time.Millisecond), 1000, true)
		estimator.Update(2000000, 0, false)
	}
	got := estimator.Update(2000000, 0, false)
	assert.True(t, got.Ready)
	assert.Equal(t, 1.0, got.AverageLoss)
	assert.Equal(t, 100000, got.Rate)
}

func TestControllerLossV2(t *testing.T) {
	controller, err := NewSendSideController(2000000, 100000, 2000000, WithLossBasedBWEV2())
	require.NoError(t, err)
	controller.SetApplicationLimited(true)
	start := time.Unix(0, 0)
	for i := range uint32(4) {
		ts := start.Add(time.Duration(i) * 250 * time.Millisecond)
		controller.OnLoss()
		controller.OnLossPacket(1000, ts)
		controller.OnAck(uint64(i), 1000, ts, ts.Add(time.Millisecond))
		controller.OnFeedback(ts.Add(time.Second), time.Millisecond)
	}
	loss := controller.LossEstimate()
	assert.True(t, loss.Ready)
	assert.InDelta(t, 2.0/3, loss.AverageLoss, 1e-6)
	assert.Equal(t, loss.Rate, controller.TargetRate())
	delay, _ := controller.DelayEstimate()
	assert.LessOrEqual(t, controller.TargetRate(), delay)
}

// A low acknowledged rate is only evidence of limited capacity outside ALR.
// Rates from the same WebRTC revision as TestLossV2Reference.
func TestLossV2ApplicationLimited(t *testing.T) {
	estimator, err := NewLossBasedBWEV2(100_000, 20_000_000)
	require.NoError(t, err)
	for i, want := range []int{3_500_000, 3_500_000, 681_818, 537_600} {
		start := time.UnixMilli(int64(i) * 250)
		for packet := range 100 {
			ts := start
			if packet > 0 {
				ts = start.Add(250 * time.Millisecond)
			}
			estimator.Observe(ts, 200, packet < 16)
		}
		got := estimator.Update(3_500_000, 537_600, i < 3)
		require.Equal(t, want, got.Rate)
	}
}

func TestLossV2PartialFeedback(t *testing.T) {
	estimator, err := NewLossBasedBWEV2(100_000, 2_000_000)
	require.NoError(t, err)
	start := time.Unix(0, 0)
	estimator.Observe(time.Time{}, 1000, true)
	estimator.Observe(start, -1, true)
	estimator.Observe(start, 1000, true)
	estimator.Observe(start.Add(249*time.Millisecond), 1000, false)
	require.Zero(t, estimator.Update(2_000_000, 0, false).AverageLoss)

	// A late packet belongs to the current report. Older observations
	// expire after 20 windows, including the first partial report.
	for i := 1; i <= 21; i++ {
		end := start.Add(time.Duration(i) * 250 * time.Millisecond)
		estimator.Observe(end, 1000, false)
		estimator.Observe(end.Add(-time.Millisecond), 1000, false)
		got := estimator.Update(2_000_000, 0, false)
		require.Equal(t, i >= 3, got.Ready)
		require.Equal(t, got, estimator.Update(2_000_000, 0, false))
		switch i {
		case 1:
			assert.Equal(t, 0.25, got.AverageLoss)
		case 2:
			assert.InDelta(t, 0.9/(4*0.9+2), got.AverageLoss, 1e-12)
		case 20:
			assert.Positive(t, got.AverageLoss)
		case 21:
			assert.Zero(t, got.AverageLoss)
		}
	}
	got := estimator.Update(0, 0, false)
	assert.Equal(t, 100_000, got.Rate)
	assert.Equal(t, DelayLimited, got.State)
}

func TestLossPacketLegacyController(t *testing.T) {
	legacy, err := NewSendSideController(1_000_000, 100_000, 2_000_000)
	require.NoError(t, err)
	start := time.Unix(0, 0)
	legacy.OnFeedback(start, time.Millisecond)
	for range 20 {
		legacy.OnLossPacket(1000, start)
	}
	assert.Equal(t, 500_000, legacy.OnFeedback(start.Add(time.Second), time.Millisecond))
	assert.Zero(t, legacy.LossEstimate())
	_, err = NewSendSideController(1, -1, 2, WithLossBasedBWEV2())
	require.ErrorIs(t, err, ErrInvalidRateRange)
}

func TestLossV2MaxInt(t *testing.T) {
	_, err := NewSendSideController(1_000_000, 100_000, math.MaxInt, WithLossBasedBWEV2())
	require.NoError(t, err)
	estimator, err := NewLossBasedBWEV2(100_000, math.MaxInt)
	require.NoError(t, err)
	for i := range 4 {
		estimator.Observe(time.Unix(int64(i), 0), 1000, false)
		assert.Equal(t, math.MaxInt, estimator.Update(math.MaxInt, 0, false).Rate)
	}
}

func TestControllerLossV2Outage(t *testing.T) {
	controller, err := NewSendSideController(2_000_000, 100_000, 2_000_000, WithLossBasedBWEV2())
	require.NoError(t, err)
	for i := range 4 {
		ts := time.UnixMilli(int64(i) * 250)
		controller.OnLossPacket(1000, ts)
		controller.OnFeedback(ts.Add(time.Second), time.Millisecond)
	}
	assert.True(t, controller.LossEstimate().Ready)
	assert.Equal(t, 100_000, controller.TargetRate())
}

// At exactly 5% loss the weighted average can round slightly above the
// threshold. The resulting ceiling can exceed int64 and must not wrap.
func TestLossV2CeilingBoundary(t *testing.T) {
	estimator, err := NewLossBasedBWEV2(100_000, 20_000_000)
	require.NoError(t, err)
	for i := range 50 {
		for j := range 100 {
			ts := time.UnixMilli(int64(i*250 + j*250/99))
			estimator.Observe(ts, 1000, i >= 25 && j < 5)
		}
		require.Equal(t, 3_500_000, estimator.Update(3_500_000, 2_500_000, false).Rate)
	}
}
