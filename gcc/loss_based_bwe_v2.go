// SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"math"
	"time"
)

// lossBasedBWEV2 implements the packet-loss model and default tuning of
// libwebrtc's LossBasedBweV2. All rates are in bits per second. Like
// SendSideController, this type requires serialized calls.
type lossBasedBWEV2 struct {
	minRate, maxRate int
	start, end       time.Time
	pending          lossObservation
	bytes            float64
	history          [20]lossObservation // newest first
	count            int
	model            lossModel
	estimate         lossEstimate
	recoveryEnd      time.Time
	recoveryLimit    float64
}

// lossEstimate describes the most recent estimate.
type lossEstimate struct {
	rate        int
	state       lossState
	ready       bool
	averageLoss float64
}

// lossState identifies the active limiter and direction of recovery.
type lossState uint8

const (
	// delayLimited means the delay controller determines the sending rate.
	delayLimited lossState = iota
	// lossDecreasing means loss is limiting the rate.
	lossDecreasing
	// lossIncreasing means the loss limit is recovering.
	lossIncreasing
)

type lossObservation struct {
	sendingRate, received, lost float64
}

type lossModel struct {
	capacity, inherent float64
}

// newLossBasedBWEV2 creates a loss estimator for use alongside a delay
// controller. The first complete observation initializes the model.
func newLossBasedBWEV2(minRate, maxRate int) (*lossBasedBWEV2, error) {
	if minRate < 0 || maxRate <= 0 || minRate > maxRate {
		return nil, ErrInvalidRateRange
	}

	return &lossBasedBWEV2{minRate: minRate, maxRate: maxRate}, nil
}

// observe records one packet from a feedback report. Supply the departure
// time and size in bytes even for losses. Report each packet exactly once.
// Packet order within a report does not matter.
func (e *lossBasedBWEV2) observe(departure time.Time, size int, lost bool) {
	if size < 0 || departure.IsZero() {
		return
	}
	if e.start.IsZero() || (e.count == 0 && departure.Before(e.start)) {
		e.start = departure
	}
	if departure.After(e.end) {
		e.end = departure
	}
	e.bytes += float64(size)
	if lost {
		e.pending.lost++
	} else {
		e.pending.received++
	}
}

// update completes a feedback report. Pass zero for an unknown acknowledged
// rate. In an application-limited region the acknowledged rate is excluded
// as a candidate because it measures demand rather than capacity.
func (e *lossBasedBWEV2) update(delayRate, ackRate int, applicationLimited bool) lossEstimate {
	delayRate = min(e.maxRate, max(e.minRate, delayRate))
	if e.end.Sub(e.start) >= 250*time.Millisecond {
		e.finishObservation()
		e.fit(delayRate, float64(ackRate), applicationLimited)
	}
	result := e.estimate
	if !result.ready || delayRate <= result.rate {
		result.rate, result.state = delayRate, delayLimited
	}

	return result
}

func (e *lossBasedBWEV2) finishObservation() {
	e.pending.sendingRate = math.Round(8 * e.bytes / e.end.Sub(e.start).Seconds())
	copy(e.history[1:], e.history[:len(e.history)-1])
	e.history[0] = e.pending
	e.count = min(e.count+1, len(e.history))
	e.pending = lossObservation{}
	e.bytes = 0
	e.start = e.end

	var lost, total float64
	// Age the packet counts once per observation. The loss ratio, Newton
	// step and candidate scores all use the same temporal weights.
	for i := range e.count {
		o := &e.history[i]
		if i > 0 {
			o.lost *= 0.9
			o.received *= 0.9
		}
		lost += o.lost
		total += o.received + o.lost
	}
	e.estimate.averageLoss = lost / total
	e.estimate.ready = e.count >= 3
}

// Above capacity, packets must survive both baseline loss and overload.
func (m lossModel) probability(rate float64) float64 {
	p := m.inherent
	if rate > m.capacity {
		p += (1 - p) * (rate - m.capacity) / rate
	}

	return min(1-1e-6, max(1e-6, p))
}

func lossCeiling(loss float64) float64 {
	if loss <= 0.05 {
		return math.Inf(1)
	}

	return math.Round(75000 / (loss - 0.05))
}

// Fit the nuisance parameter (inherent loss) for a fixed capacity with
// one damped Newton step on the weighted binomial log likelihood.
func (e *lossBasedBWEV2) candidate(rate float64) lossModel {
	upper := min(1, 0.05+75000/max(1, rate))
	initInherent := e.model.inherent
	if e.estimate.state == delayLimited && e.estimate.averageLoss >= 0.02 && e.estimate.averageLoss <= 0.08 {
		initInherent = max(initInherent, e.estimate.averageLoss)
	}
	model := lossModel{capacity: rate, inherent: min(upper, max(0.001, initInherent))}
	var slope, curvature float64
	for _, o := range e.history[:e.count] {
		p := model.probability(o.sendingRate)
		slope += o.lost/p - o.received/(1-p)
		curvature += o.lost/(p*p) + o.received/((1-p)*(1-p))
	}
	if curvature > 0 {
		model.inherent = min(upper, max(0.001, model.inherent+0.75*slope/curvature))
	}

	return model
}

func (e *lossBasedBWEV2) score(model lossModel) float64 {
	// Prefer higher rates when loss is low. The preference reverses at 15%.
	d := 0.15 - e.estimate.averageLoss
	kbps := math.Round(model.capacity / 1000)
	bias := d / (0.002 + math.Abs(d)) * (0.0002*kbps + 0.02*math.Log1p(kbps))
	score := 0.0
	for _, o := range e.history[:e.count] {
		p := model.probability(o.sendingRate)
		score += o.lost*math.Log(p) + o.received*math.Log1p(-p) + (o.lost+o.received)*bias
	}

	return score
}

func (e *lossBasedBWEV2) fit(delayRate int, ack float64, alr bool) {
	delay := float64(delayRate)
	if e.count == 1 {
		upper := min(1, 0.05+75000/max(1, delay))
		e.model = lossModel{capacity: delay, inherent: min(upper, max(0.01, e.estimate.averageLoss))}
	}
	old := e.model.capacity
	limit := float64(e.maxRate)
	if e.estimate.state != delayLimited {
		limit = max(old, e.recoveryLimit)
	}
	bestScore := math.Inf(-1)
	var best lossModel
	try := func(rate float64) {
		candidate := e.candidate(min(limit, math.Round(rate)))
		if score := e.score(candidate); score > bestScore {
			best, bestScore = candidate, score
		}
	}
	try(old * 1.02)
	try(old)
	try(old * 0.95)
	if !alr && ack > 0 {
		try(ack)
	}
	if delay > old {
		try(delay)
	}
	if e.estimate.averageLoss > best.inherent {
		best.capacity = min(best.capacity, old)
	}
	e.model = best
	e.bound(delayRate, ack, old)
}

func (e *lossBasedBWEV2) bound(delay int, ack, old float64) {
	prev := e.estimate
	limited := prev.state != delayLimited
	if limited && e.end.Before(e.recoveryEnd) {
		e.model.capacity = min(e.model.capacity, e.recoveryLimit)
	}
	// The default libwebrtc ramp-up factor is effectively unbounded.
	if limited && ack > 0 && e.model.capacity > old {
		e.model.capacity = max(old, min(e.model.capacity, ack*1e6))
	}
	// Keep the exact integer delay limit when MaxInt rounds up in float64.
	e.estimate.rate = delay
	if rate := min(e.model.capacity, lossCeiling(prev.averageLoss)); rate < float64(delay) {
		e.estimate.rate = max(e.minRate, int(rate))
	}
	e.updateState(prev, delay)
	if e.estimate.state != delayLimited && e.end.After(e.recoveryEnd) {
		e.recoveryEnd = e.end.Add(300 * time.Millisecond)
		e.recoveryLimit = max(5000, math.Round(1.3*e.model.capacity))
	}
}

func (e *lossBasedBWEV2) updateState(prev lossEstimate, delay int) {
	switch {
	case e.estimate.rate >= delay:
		e.estimate.state = delayLimited
	case prev.state != delayLimited && (e.estimate.rate > prev.rate || (e.estimate.rate == prev.rate && prev.state == lossIncreasing)):
		e.estimate.state = lossIncreasing
	default:
		e.estimate.state = lossDecreasing
	}
}
