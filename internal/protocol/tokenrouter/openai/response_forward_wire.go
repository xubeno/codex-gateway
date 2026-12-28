// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter backend/internal/protocol/openai/{response_forward_wire,usage}.go
// Commit: b962b1d58ec1e2488113f82d41abb6f4675fb958
// 2026-12-25: Retained EffectiveOpenAISSEEventType and BoundedJSONNonNegativeInt.
// Kept cache read path precedence from usage.go. Adapted OpenAICacheReadTokensFromUsage
// to reject invalid counts and distinguish unknown (-1) from a measured zero.

package openai

import (
	"strings"

	"github.com/tidwall/gjson"
)

// EffectiveOpenAISSEEventType prefers a nonblank trimmed gjson string form
// from payload type over the trimmed event label. Both blank values return
// empty text; the choice does not validate the complete payload or require a
// string-typed field.
func EffectiveOpenAISSEEventType(payload []byte, eventType string) string {
	if value := strings.TrimSpace(gjson.GetBytes(payload, "type").String()); value != "" {
		return value
	}
	return strings.TrimSpace(eventType)
}

// BoundedJSONNonNegativeInt interprets a number token from valid JSON as an
// exact nonnegative int, supporting decimal and exponent spelling. It requires
// gjson.Number, nonempty raw spelling of at most sixty-four bytes, and no
// minus sign, including negative zero. Caller-provided malformed Number
// results are outside its syntax assumptions.
//
// Fractional scale reduction succeeds only when discarded digits are zero;
// 1.20e1 yields twelve while 1.21e1 is rejected. Accumulation checks machine
// int bounds before multiplication and never converts through float64. Nonzero
// mantissas require a bounded exponent, while a zero mantissa can accept a
// larger well-formed exponent within the raw-length cap. Failure returns zero
// with false.
func BoundedJSONNonNegativeInt(value gjson.Result) (int, bool) {
	if !value.Exists() || value.Type != gjson.Number {
		return 0, false
	}
	raw := value.Raw
	// Bound the spelling scanned here and reject minus-prefixed token counts.
	if raw == "" || len(raw) > 64 || raw[0] == '-' {
		return 0, false
	}

	mantissaEnd := len(raw)
	for i, c := range raw {
		if c != 'e' && c != 'E' {
			continue
		}
		mantissaEnd = i
		break
	}

	digits := raw[:mantissaEnd]
	fractionDigits := 0
	digitCount := 0
	dotSeen := false
	mantissaIsZero := true
	for _, c := range digits {
		switch {
		case c == '.' && !dotSeen:
			dotSeen = true
		case c >= '0' && c <= '9':
			digitCount++
			mantissaIsZero = mantissaIsZero && c == '0'
			if dotSeen {
				fractionDigits++
			}
		default:
			return 0, false
		}
	}

	exponent := 0
	if mantissaEnd < len(raw) {
		exponentRaw := raw[mantissaEnd+1:]
		negative := false
		if exponentRaw != "" && (exponentRaw[0] == '+' || exponentRaw[0] == '-') {
			negative = exponentRaw[0] == '-'
			exponentRaw = exponentRaw[1:]
		}
		if exponentRaw == "" {
			return 0, false
		}
		for len(exponentRaw) > 1 && exponentRaw[0] == '0' {
			exponentRaw = exponentRaw[1:]
		}
		for _, digit := range exponentRaw {
			if digit < '0' || digit > '9' {
				return 0, false
			}
		}
		// A syntactically checked zero mantissa remains zero at any exponent.
		// Resolve it before the nonzero exponent work bound so no scaling is needed.
		if mantissaIsZero {
			return 0, true
		}
		// Leading zeros were removed before bounding the nonzero exponent digits.
		// This keeps exponent parsing and later scaling within a fixed amount of work.
		if len(exponentRaw) > 3 {
			return 0, false
		}
		for _, digit := range exponentRaw {
			exponent = exponent*10 + int(digit-'0')
		}
		// Cap scaling work before multiplying or discarding mantissa digits.
		if exponent > 100 {
			return 0, false
		}
		if negative {
			exponent = -exponent
		}
	}

	trailingZeros := exponent - fractionDigits
	scaleReduction := 0
	// Scale reduction may discard only zero digits. Dropping any nonzero
	// remainder would round fractional work into a whole token count, so reject it.
	if trailingZeros < 0 {
		scaleReduction = -trailingZeros
		remaining := scaleReduction
		allZeros := true
		for i := len(digits) - 1; i >= 0; i-- {
			if digits[i] == '.' {
				continue
			}
			if digits[i] != '0' {
				allZeros = false
				if remaining > 0 {
					return 0, false
				}
			}
			if remaining > 0 {
				remaining--
			}
		}
		if remaining > 0 {
			if allZeros {
				return 0, true
			}
			return 0, false
		}
	}

	// Both accumulation loops check bounds before multiplication, preventing an
	// oversized exact count from wrapping into a plausible smaller machine int.
	maxInt := int(^uint(0) >> 1)
	parsed := 0
	digitsToAccumulate := digitCount - scaleReduction
	for _, c := range digits {
		if c == '.' {
			continue
		}
		if digitsToAccumulate <= 0 {
			break
		}
		if parsed > (maxInt-int(c-'0'))/10 {
			return 0, false
		}
		parsed = parsed*10 + int(c-'0')
		digitsToAccumulate--
	}
	if trailingZeros < 0 {
		return parsed, true
	}
	for ; trailingZeros > 0; trailingZeros-- {
		if parsed > maxInt/10 {
			return 0, false
		}
		parsed *= 10
	}
	return parsed, true
}

// From protocol/openai/usage.go in the same TokenRouter revision.
var (
	// Cache path lists define the shared precedence and presence checks used by
	// raw accounting, typed usage decoding, and sparse stream accumulation.
	cacheReadDetailPaths = []string{"input_tokens_details.cached_tokens", "prompt_tokens_details.cached_tokens"}
	cacheReadAliasPaths  = []string{"cache_read_input_tokens", "cache_read_tokens", "cached_tokens", "prompt_cache_hit_tokens"}
)

// OpenAICacheReadTokensFromUsage gives priority to explicitly supplied
// nested details, even when zero. Cache creation is never a cache hit.
func OpenAICacheReadTokensFromUsage(value gjson.Result) int64 {
	for _, paths := range [][]string{cacheReadDetailPaths, cacheReadAliasPaths} {
		for _, path := range paths {
			if n, ok := BoundedJSONNonNegativeInt(value.Get(path)); ok {
				return int64(n)
			}
		}
	}
	return -1
}
