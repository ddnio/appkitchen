package llm

import (
	"context"
	"strings"
	"sync"
)

// UsageSnapshot summarizes accumulated LLM and image usage and its priced cost.
type UsageSnapshot struct {
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	ImageCount       int    `json:"image_count"`
	CostUSDMicros    int64  `json:"cost_usd_micros"`
	Credits          int    `json:"credits"`
	PrimaryModel     string `json:"primary_model"`
}

type usageEntry struct {
	model            string
	isFast           bool
	promptTokens     int
	completionTokens int
	images           int
}

// UsageTracker accumulates token and image usage across concurrent LLM/image calls in a run.
type UsageTracker struct {
	mu      sync.Mutex
	entries []usageEntry
}

// NewUsageTracker creates an empty UsageTracker.
func NewUsageTracker() *UsageTracker {
	return &UsageTracker{}
}

type usageTrackerKey struct{}

// WithUsageTracker attaches tracker to ctx so llm.Client and llm.ImageClient can record usage.
func WithUsageTracker(ctx context.Context, tracker *UsageTracker) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, usageTrackerKey{}, tracker)
}

// TrackerFromContext extracts the UsageTracker attached to ctx, or returns nil if none is present.
func TrackerFromContext(ctx context.Context) *UsageTracker {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(usageTrackerKey{}).(*UsageTracker)
	return t
}

// RecordLLM records token usage from a single LLM chat completion call.
func (t *UsageTracker) RecordLLM(model string, isFast bool, promptTokens, completionTokens int) {
	if t == nil {
		return
	}
	if promptTokens < 0 {
		promptTokens = 0
	}
	if completionTokens < 0 {
		completionTokens = 0
	}
	if promptTokens == 0 && completionTokens == 0 {
		return
	}
	t.mu.Lock()
	t.entries = append(t.entries, usageEntry{
		model:            strings.TrimSpace(model),
		isFast:           isFast,
		promptTokens:     promptTokens,
		completionTokens: completionTokens,
	})
	t.mu.Unlock()
}

// RecordImage records successful image generation calls.
func (t *UsageTracker) RecordImage(model string, count int) {
	if t == nil || count <= 0 {
		return
	}
	t.mu.Lock()
	t.entries = append(t.entries, usageEntry{
		model:  strings.TrimSpace(model),
		images: count,
	})
	t.mu.Unlock()
}

// Snapshot prices all recorded usage with pricing (defaulting to DefaultPricingTable when nil).
func (t *UsageTracker) Snapshot(pricing *PricingTable) UsageSnapshot {
	if t == nil {
		return UsageSnapshot{}
	}
	if pricing == nil {
		pricing = DefaultPricingTable()
	}
	t.mu.Lock()
	entries := append([]usageEntry(nil), t.entries...)
	t.mu.Unlock()

	var snap UsageSnapshot
	type modelTotals struct {
		micros int64
		order  int
		isLLM  bool
	}
	byModel := make(map[string]*modelTotals)
	order := 0
	for _, e := range entries {
		snap.PromptTokens += e.promptTokens
		snap.CompletionTokens += e.completionTokens
		snap.ImageCount += e.images
		micros := pricing.CalcUSDMicros(e.model, e.isFast, e.promptTokens, e.completionTokens, e.images)
		snap.CostUSDMicros += micros
		if e.model != "" {
			mt, ok := byModel[e.model]
			if !ok {
				order++
				mt = &modelTotals{order: order}
				byModel[e.model] = mt
			}
			mt.micros += micros
			if e.promptTokens > 0 || e.completionTokens > 0 {
				mt.isLLM = true
			}
		}
	}
	snap.Credits = CreditsForUSDMicros(snap.CostUSDMicros)

	// Pick the primary model: highest priced cost (preferring LLM over image on exact tie, then first seen).
	var bestModel string
	var best *modelTotals
	for m, mt := range byModel {
		if best == nil ||
			mt.micros > best.micros ||
			(mt.micros == best.micros && mt.isLLM && !best.isLLM) ||
			(mt.micros == best.micros && mt.isLLM == best.isLLM && mt.order < best.order) {
			bestModel = m
			best = mt
		}
	}
	snap.PrimaryModel = bestModel
	return snap
}
