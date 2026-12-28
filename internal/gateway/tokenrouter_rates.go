// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// TokenRouter b962b1d58ec1e2488113f82d41abb6f4675fb958
// backend/internal/usage/postgres/group_model_metrics_repo.go
// 2026-12-25: Extracted the latency and cache-rate calculations for SQLite.
package gateway

import "math"

// weightedAverageFloatPtr computes sum / count rounded to one decimal place,
// returning nil when count is nonpositive or the quotient is not finite.
func weightedAverageFloatPtr(sum float64, count int64) *float64 {
	if count <= 0 {
		return nil
	}
	value := sum / float64(count)
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	// Round to one decimal place to keep API payloads and chart labels consistent.
	rounded := math.Round(value*10) / 10
	return &rounded
}

// cacheHitRateFloatPtr computes token-weighted cache hit percentage rounded to
// one decimal place, returning nil when input-side tokens sum to zero.
func cacheHitRateFloatPtr(denom, cacheRead int64) *float64 {
	if denom <= 0 {
		return nil
	}
	// Express cache hits as a 0-100 percentage rounded to one decimal place.
	rounded := math.Round((float64(cacheRead)*100.0/float64(denom))*10) / 10
	return &rounded
}
