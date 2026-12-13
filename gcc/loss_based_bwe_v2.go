// SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"math"
	"time"
)

// LossBasedBWEV2 implements the packet-loss model and default tuning of
// libwebrtc's LossBasedBweV2. All rates are in bits per second. Like
// SendSideController, this type requires serialized calls.
type LossBasedBWEV2 struct {
	minRate, maxRate int
	start, end       time.Time
	pending          lossObservation
	bytes            float64
	history          [20]lossObservation // newest first
	count            int
	model            lossModel
	estimate         LossEstimate
	recoveryEnd      time.Time
	recoveryLimit    float64
}

// LossEstimate describes the most recent estimate. InherentLoss is the
// fitted probability of loss unrelated to exceeding link capacity.
type LossEstimate struct {
	Rate                      int
	State                     LossState
	Ready                     bool
	AverageLoss, InherentLoss float64
}

// LossState identifies the active limiter and direction of recovery.
type LossState string

const (
	// DelayLimited means the delay controller determines the sending rate.
	DelayLimited LossState = "delay"
	// LossDecreasing means loss is limiting the rate.
	LossDecreasing LossState = "decreasing"
	// LossIncreasing means the loss limit is recovering.
	LossIncreasing LossState = "increasing"
)

type lossObservation struct {
	sendingRate, received, lost float64
}

type lossModel struct {
	capacity, inherent float64
}

// NewLossBasedBWEV2 creates a loss estimator for use alongside a delay
// controller. The first complete observation initializes the model.
func NewLossBasedBWEV2(minRate, maxRate int) (*LossBasedBWEV2, error) {
	if minRate < 0 || maxRate <= 0 || minRate > maxRate {
		return nil, ErrInvalidRateRange
	}

	return &LossBasedBWEV2{minRate: minRate, maxRate: maxRate, estimate: LossEstimate{State: DelayLimited}}, nil
}

// Observe records one packet from a feedback report. Supply the departure
// time and size in bytes even for losses. Report each packet exactly once.
// Packet order within a report does not matter.
func (e *LossBasedBWEV2) Observe(departure time.Time, size int, lost bool) {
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

// Update completes a feedback report. Pass zero for an unknown acknowledged
// rate. In an application-limited region the acknowledged rate is excluded
// as a candidate because it measures demand rather than capacity.
func (e *LossBasedBWEV2) Update(delayRate, ackRate int, applicationLimited bool) LossEstimate {
	delayRate = min(e.maxRate, max(e.minRate, delayRate))
	if e.end.Sub(e.start) >= 250*time.Millisecond {
		e.finishObservation()
		e.fit(float64(delayRate), float64(ackRate), applicationLimited)
	}
	result := e.estimate
	if !result.Ready || delayRate < result.Rate {
		result.Rate, result.State = delayRate, DelayLimited
	}

	return result
}

func (e *LossBasedBWEV2) finishObservation() {
	e.pending.sendingRate = math.Round(8 * e.bytes / e.end.Sub(e.start).Seconds())
	copy(e.history[1:], e.history[:len(e.history)-1])
	e.history[0] = e.pending
	e.count = min(e.count+1, len(e.history))
	e.pending = lossObservation{}
	e.bytes = 0
	e.start = e.end

	var lost, total float64
	weight := 1.0
	for _, o := range e.history[:e.count] {
		lost += weight * o.lost
		total += weight * (o.received + o.lost)
		weight *= 0.9
	}
	e.estimate.AverageLoss = lost / total
	e.estimate.Ready = e.count >= 3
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
func (e *LossBasedBWEV2) candidate(rate float64) lossModel {
	upper := min(1, 0.05+75000/max(1, rate))
	model := lossModel{capacity: rate, inherent: min(upper, max(0.001, e.model.inherent))}
	var slope, curvature float64
	weight := 1.0
	for _, o := range e.history[:e.count] {
		p := model.probability(o.sendingRate)
		slope += weight * (o.lost/p - o.received/(1-p))
		curvature += weight * (o.lost/(p*p) + o.received/((1-p)*(1-p)))
		weight *= 0.9
	}
	if curvature > 0 {
		model.inherent = min(upper, max(0.001, model.inherent+0.75*slope/curvature))
	}

	return model
}

func (e *LossBasedBWEV2) score(model lossModel) float64 {
	// Prefer higher rates when loss is low. The preference reverses at 15%.
	d := 0.15 - e.estimate.AverageLoss
	kbps := math.Round(model.capacity / 1000)
	bias := d / (0.002 + math.Abs(d)) * (0.0002*kbps + 0.02*math.Log1p(kbps))
	score, weight := 0.0, 1.0
	for _, o := range e.history[:e.count] {
		p := model.probability(o.sendingRate)
		score += weight * (o.lost*math.Log(p) + o.received*math.Log1p(-p) + (o.lost+o.received)*bias)
		weight *= 0.9
	}

	return score
}

func (e *LossBasedBWEV2) fit(delay, ack float64, alr bool) {
	if e.count == 1 {
		e.model = lossModel{capacity: delay, inherent: 0.01}
	}
	old := e.model.capacity
	limit := float64(e.maxRate)
	if e.estimate.State != DelayLimited {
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
	if e.estimate.AverageLoss > best.inherent {
		best.capacity = min(best.capacity, old)
	}
	e.model = best
	e.estimate.InherentLoss = best.inherent
	e.bound(delay, ack, old)
}

func (e *LossBasedBWEV2) bound(delay, ack, old float64) {
	prev := e.estimate
	limited := prev.State != DelayLimited
	if limited && e.end.Before(e.recoveryEnd) {
		e.model.capacity = min(e.model.capacity, e.recoveryLimit)
	}
	// The default libwebrtc ramp-up factor is effectively unbounded.
	if limited && ack > 0 && e.model.capacity > old {
		e.model.capacity = max(old, min(e.model.capacity, ack*1e6))
	}
	rate := min(delay, e.model.capacity, lossCeiling(prev.AverageLoss))
	e.estimate.Rate = int(max(float64(e.minRate), rate))
	e.updateState(prev, delay)
	if e.estimate.State != DelayLimited && e.end.After(e.recoveryEnd) {
		e.recoveryEnd = e.end.Add(300 * time.Millisecond)
		e.recoveryLimit = max(5000, math.Round(1.3*e.model.capacity))
	}
}

func (e *LossBasedBWEV2) updateState(prev LossEstimate, delay float64) {
	switch {
	case float64(e.estimate.Rate) >= delay:
		e.estimate.State = DelayLimited
	case prev.State != DelayLimited && (e.estimate.Rate > prev.Rate || (e.estimate.Rate == prev.Rate && prev.State == LossIncreasing)):
		e.estimate.State = LossIncreasing
	default:
		e.estimate.State = LossDecreasing
	}
}
