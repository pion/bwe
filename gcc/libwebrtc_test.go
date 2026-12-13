// SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

//go:build libwebrtc

package gcc_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/pion/bwe/gcc"
	"github.com/stretchr/testify/require"
)

type report struct {
	duration, count, lossPercent, delay int
	alr                                 bool
}

func TestLibWebRTC(t *testing.T) {
	t.Run("loss and recovery", func(t *testing.T) {
		var reports []report
		for _, loss := range []int{0, 6, 16, 25, 100, 0, 0, 1} {
			for i := range 25 {
				reports = append(reports, report{250, 100, loss, 3_500_000, i < 5})
			}
		}
		compareReports(t, reports)
	})
	t.Run("partial feedback", func(t *testing.T) {
		var reports []report
		for i := range 200 {
			reports = append(reports, report{50, 20, i % 20, 2_000_000, false})
		}
		compareReports(t, reports)
	})
	t.Run("changing rates", func(t *testing.T) {
		random := rand.New(rand.NewPCG(71, 85)) //nolint:gosec // Reproducible test inputs.
		var reports []report
		for range 10000 {
			reports = append(reports, report{
				250 + random.IntN(150), 10 + random.IntN(100),
				random.IntN(40), 100_000 + random.IntN(19_900_000), random.IntN(4) == 0,
			})
		}
		compareReports(t, reports)
	})
}

// Each trace gets a fresh native estimator. Serialize the exact same packets
// for the child process so the C++ side needs no trace generation logic.
func compareReports(t *testing.T, reports []report) {
	t.Helper()
	estimator, err := gcc.NewLossBasedBWEV2(100_000, 20_000_000)
	require.NoError(t, err)
	var input bytes.Buffer
	var results []gcc.LossEstimate
	start, ack := 0, 0
	for i, step := range reports {
		var packets bytes.Buffer
		delivered := 0
		for j := range step.count {
			ms := start + j*step.duration/(step.count-1)
			size := 200 + (i*71+j*37)%1200
			lost := (j*37+i)%100 < step.lossPercent
			if !lost {
				delivered += size
			}
			estimator.Observe(time.UnixMilli(int64(ms)), size, lost)
			fmt.Fprintln(&packets, ms, size, bit(lost))
		}
		// Keep the last acknowledged rate during a complete outage.
		if delivered > 0 {
			ack = delivered * 8000 / step.duration
		}
		fmt.Fprintln(&input, step.count, step.delay, ack, bit(step.alr))
		input.Write(packets.Bytes())
		results = append(results, estimator.Update(step.delay, ack, step.alr))
		start += step.duration
	}
	cmd := exec.CommandContext(t.Context(), "bwe-reference")
	cmd.Stdin = &input
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	require.NoError(t, err)
	output := bytes.NewReader(out)
	states := map[gcc.LossState]int{gcc.DelayLimited: 3, gcc.LossDecreasing: 2, gcc.LossIncreasing: 0}
	for i, got := range results {
		var rate, state, ready int
		_, err = fmt.Fscanln(output, &rate, &state, &ready)
		require.NoError(t, err, "report %d", i)
		require.Contains(t, states, got.State)
		require.Equal(t, [3]int{rate, state, ready}, [3]int{got.Rate, states[got.State], bit(got.Ready)},
			"report %d %+v (rate, state, ready)", i, reports[i])
	}
	require.Zero(t, output.Len())
}

func bit(b bool) int {
	if b {
		return 1
	}

	return 0
}
