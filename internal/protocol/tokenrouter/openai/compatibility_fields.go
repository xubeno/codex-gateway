// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter backend/internal/protocol/openai/compatibility_fields.go
// Commit: b962b1d58ec1e2488113f82d41abb6f4675fb958
// 2026-12-25: Selected decoded-map compatibility and call ID helpers.

package openai

import "strings"

// NormalizeOpenAIOAuthResponsesCompatibilityFields moves a nonnil prompt value
// into missing or nil input before removing prompt and commands in place.
// Existing empty strings and slices still own input. Only a missing key or nil
// interface permits assignment, so a typed nil input can retain precedence.
//
// Nil maps return false; true reports removal of either supplied compatibility
// field, including a null prompt. Assigned maps or slices remain shared with
// references to the supplied prompt value. Callers copy the request and its
// mutable values when preparation needs an independently editable attempt.
func NormalizeOpenAIOAuthResponsesCompatibilityFields(reqBody map[string]any) bool {
	if reqBody == nil {
		return false
	}
	changed := false
	if prompt, exists := reqBody["prompt"]; exists {
		// Existing nonnil input owns the request even when it is empty.
		// Move prompt only into a missing or nil slot before dropping its
		// compatibility spelling.
		if input, hasInput := reqBody["input"]; !hasInput || input == nil {
			if prompt != nil {
				reqBody["input"] = prompt
			}
		}
		delete(reqBody, "prompt")
		changed = true
	}
	// Drop commands even when no prompt was supplied; this compatibility
	// cleanup runs independently of which field supplied the forwarded input.
	if _, exists := reqBody["commands"]; exists {
		delete(reqBody, "commands")
		changed = true
	}
	return changed
}

// OpenAIResponsesToolCallIDPrefix returns ctc for custom-call items and tsc
// for tool-search items after trimming the type label. Other types return the
// generic fc prefix, including function calls and unknown labels.
func OpenAIResponsesToolCallIDPrefix(itemType string) string {
	switch strings.TrimSpace(itemType) {
	case "custom_tool_call", "custom_tool_call_output":
		return "ctc"
	case "tool_search_call", "tool_search_output":
		return "tsc"
	default:
		// Types outside the custom and tool-search families use the generic
		// function-call prefix, giving ID-formatting callers a discriminator
		// even for an unrecognized item label.
		return "fc"
	}
}
