// SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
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
