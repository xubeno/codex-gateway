package protocol

import (
	"math"

	"codexgateway/internal/protocol/tokenrouter/openai"
	"github.com/tidwall/gjson"
)

// Usage reports one generation, including any explicit counts supplied by a
// failed or interrupted generation. Every unknown counter is -1. Input already
// includes Cached and Output normally includes Reasoning.
type Usage struct {
	Total, Input, Output, Cached, Reasoning int64
}

func unknownUsage() Usage {
	return Usage{Total: -1, Input: -1, Output: -1, Cached: -1, Reasoning: -1}
}

func usageCount(value gjson.Result, paths ...string) int64 {
	for _, path := range paths {
		if n, ok := openai.BoundedJSONNonNegativeInt(value.Get(path)); ok {
			return int64(n)
		}
	}
	return -1
}

func sumCounts(a, b int64) int64 {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		return -1
	}
	return a + b
}

// observe consumes an already validated upstream document. Events carry
// cumulative snapshots, not increments. Merge categories separately so that
// output-only tails retain input/cache readings. A nested Responses usage
// overrides a simultaneous top-level observation of the same field.
func (u *Usage) observe(data []byte) {
	total := int64(-1)
	before := *u
	for _, path := range []string{"usage", "response.usage"} {
		value := gjson.GetBytes(data, path)
		if !value.IsObject() {
			continue
		}
		if n := usageCount(value, "total_tokens"); n >= 0 {
			total = n
		}
		cached := openai.OpenAICacheReadTokensFromUsage(value)
		if cached >= 0 {
			u.Cached = cached
		}
		input := usageCount(value, "input_tokens", "prompt_tokens")
		if input < 0 {
			input = sumCounts(cached, usageCount(value, "prompt_cache_miss_tokens"))
		}
		if input >= 0 {
			u.Input = input
		}
		if n := usageCount(value, "output_tokens", "completion_tokens"); n >= 0 {
			u.Output = n
		}
		if n := usageCount(value, "output_tokens_details.reasoning_tokens", "completion_tokens_details.reasoning_tokens", "reasoning_tokens"); n >= 0 {
			u.Reasoning = n
		}
	}
	if total >= 0 {
		u.Total = total
	} else if u.Input >= 0 && u.Output >= 0 && (before.Input != u.Input || before.Output != u.Output) {
		u.Total = sumCounts(u.Input, u.Output)
	}
}

func (u Usage) snapshot() Usage {
	if u.Input >= 0 && u.Cached > u.Input {
		// A contradictory hit count cannot define a valid hit ratio.
		u.Cached = -1
	}
	return u
}
