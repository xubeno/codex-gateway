// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter backend/internal/protocol/openai/responses_features.go
// Commit: b962b1d58ec1e2488113f82d41abb6f4675fb958
// 2026-12-25: Selected item traits and replay predicate only.

package openai

import "strings"

// responsesItemTraits classifies one Responses input or output item label across
// continuation pairing, local Codex normalization, and native feature gates.
type responsesItemTraits struct {
	call        bool // item establishes call_id context for a paired output
	output      bool // item supplies output requiring a matching call_id
	codexLocal  bool // item participates in local Codex call_id and name repair
	timing      bool // item carries hosted clock or persistent deadline history
	video       bool // item carries client video metadata or frame reads
	partsOutput bool // item output field may contain structured content parts
}

// lookupResponsesItem returns the classification traits for an exact Responses
// item type label. Callers trim surrounding whitespace when their wire boundary
// permits padded type strings.
func lookupResponsesItem(kind string) (responsesItemTraits, bool) {
	switch kind {
	case "function_call", "tool_call", "local_shell_call", "tool_search_call", "custom_tool_call", "mcp_tool_call":
		return responsesItemTraits{call: true, codexLocal: true}, true
	case "function_call_output", "custom_tool_call_output":
		return responsesItemTraits{output: true, codexLocal: true, partsOutput: true}, true
	case "tool_search_output", "mcp_tool_call_output":
		return responsesItemTraits{output: true, codexLocal: true}, true
	case "clock_call":
		return responsesItemTraits{call: true, timing: true}, true
	case "clock_call_output":
		return responsesItemTraits{output: true, timing: true}, true
	case "reasoning_deadline", "current_time_reminder":
		return responsesItemTraits{timing: true}, true
	case "video_metadata_call", "video_read_call":
		return responsesItemTraits{call: true, video: true}, true
	case "video_metadata_call_output", "video_read_call_output":
		return responsesItemTraits{output: true, video: true}, true
	default:
		return responsesItemTraits{}, false
	}
}

// IsResponsesTimingOrVideoItem identifies opaque replay items with
// upstream-owned identities. They never participate in local function-name or
// ID normalization.
func IsResponsesTimingOrVideoItem(kind string) bool {
	traits, ok := lookupResponsesItem(strings.TrimSpace(kind))
	return ok && (traits.timing || traits.video)
}
