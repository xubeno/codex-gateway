// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter backend/internal/protocol/openai/tool_continuation.go
// Commit: b962b1d58ec1e2488113f82d41abb6f4675fb958
// 2026-12-25: Selected tool continuation detection for decoded maps only.

package openai

import "strings"

// NeedsToolContinuation reports a nonblank string previous ID, nonempty
// decoded tools/choice, or paired Responses call, output, or item_reference
// entries in an input array. Unsupported input shapes contribute no item
// signal; this classification does not validate a continuation chain.
func NeedsToolContinuation(reqBody map[string]any) bool {
	if reqBody == nil {
		return false
	}
	if HasNonEmptyString(reqBody["previous_response_id"]) {
		return true
	}
	if HasToolsSignal(reqBody) {
		return true
	}
	if HasToolChoiceSignal(reqBody) {
		return true
	}
	input, ok := reqBody["input"].([]any)
	if !ok {
		return false
	}
	for _, item := range input {
		itemMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		itemType, _ := itemMap["type"].(string)
		if traits, known := lookupResponsesItem(itemType); (known && (traits.call || traits.output)) || itemType == "item_reference" {
			return true
		}
	}
	return false
}

// HasNonEmptyString reports whether the value is a string containing
// non-whitespace text.
func HasNonEmptyString(value any) bool {
	stringValue, ok := value.(string)
	return ok && strings.TrimSpace(stringValue) != ""
}

// HasToolsSignal reports a nonempty []any value under tools in the decoded
// request map. Missing, nil, empty, and differently typed collections return
// false; the signal does not validate individual tool declarations.
func HasToolsSignal(reqBody map[string]any) bool {
	raw, exists := reqBody["tools"]
	if !exists || raw == nil {
		return false
	}
	if tools, ok := raw.([]any); ok {
		return len(tools) > 0
	}
	return false
}

// HasToolChoiceSignal reports a nonblank string or nonempty decoded map under
// tool_choice. Any such string, including none, supplies this signal; absent,
// nil, empty, and other typed values return false.
func HasToolChoiceSignal(reqBody map[string]any) bool {
	raw, exists := reqBody["tool_choice"]
	if !exists || raw == nil {
		return false
	}
	switch value := raw.(type) {
	case string:
		return strings.TrimSpace(value) != ""
	case map[string]any:
		return len(value) > 0
	default:
		return false
	}
}
