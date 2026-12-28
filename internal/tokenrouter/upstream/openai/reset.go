// Copyright (c) 2026 Wesley Liddick & TokenFlux. LGPL-3.0-or-later.
// TokenRouter b962b1d, 2026-12-25. Extracted from provider/openai_usage_limit.go.
package openai

import (
	"codexgateway/internal/tokenrouter/protocol/openai"
	"time"
)

// OpenAI429ResetTime chooses a relative cooldown from a stable optional quota
// snapshot. Nil observation returns nil; reached clock and info callbacks are
// required, and reset intervals must fit time.Duration arithmetic.
//
// Normalize keeps each used/reset pair associated while assigning short and
// weekly categories. Exhaustion means at least one hundred percent, and the
// exhausted weekly reset wins whenever present, including zero/negative
// seconds. Otherwise an exhausted short reset wins with the same presence
// rule. Only when neither exhausted window supplies timing does the longest
// positive reset win. No usable fallback returns nil; this selection does not
// validate an exhausted reset as a future deadline.
func OpenAI429ResetTime(snapshot *openai.OpenAICodexUsageSnapshot, clock func() time.Time, info func(string, ...any)) *time.Time {
	if snapshot == nil {
		return nil
	}

	normalized := snapshot.Normalize()
	if normalized == nil {
		return nil
	}

	now := clock()

	// One hundred percent marks exhaustion in the observed upstream window.
	is7dExhausted := normalized.Used7dPercent != nil && *normalized.Used7dPercent >= 100
	is5hExhausted := normalized.Used5hPercent != nil && *normalized.Used5hPercent >= 100

	// Let exhausted weekly timing precede exhausted short timing when a reset
	// pointer exists. Zero/negative observations still select their deadline here,
	// preserving presence rather than applying the positive-only fallback rule.
	if is7dExhausted && normalized.Reset7dSeconds != nil {
		resetAt := now.Add(time.Duration(*normalized.Reset7dSeconds) * time.Second)
		info("openai_429_7d_limit_exhausted", "reset_after_seconds", *normalized.Reset7dSeconds, "reset_at", resetAt)
		return &resetAt
	}
	if is5hExhausted && normalized.Reset5hSeconds != nil {
		resetAt := now.Add(time.Duration(*normalized.Reset5hSeconds) * time.Second)
		info("openai_429_5h_limit_exhausted", "reset_after_seconds", *normalized.Reset5hSeconds, "reset_at", resetAt)
		return &resetAt
	}

	// Without exhausted-window timing, use the longest positive observed interval
	// so the fallback waits for both available windows; nonpositive observations
	// cannot supply a fallback cooldown.
	var maxResetSecs int
	if normalized.Reset7dSeconds != nil && *normalized.Reset7dSeconds > maxResetSecs {
		maxResetSecs = *normalized.Reset7dSeconds
	}
	if normalized.Reset5hSeconds != nil && *normalized.Reset5hSeconds > maxResetSecs {
		maxResetSecs = *normalized.Reset5hSeconds
	}
	if maxResetSecs > 0 {
		resetAt := now.Add(time.Duration(maxResetSecs) * time.Second)
		info("openai_429_using_max_reset", "max_reset_seconds", maxResetSecs, "reset_at", resetAt)
		return &resetAt
	}

	return nil
}
