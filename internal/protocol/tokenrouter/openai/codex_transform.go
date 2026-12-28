// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter backend/internal/upstream/openai/codex_transform.go
// Commit: b962b1d58ec1e2488113f82d41abb6f4675fb958
// 2026-12-25: Selected input, tool, schema and reasoning transformations. Shared helpers now live in this package.

package openai

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

const CodexCallIDMaxLength = 64

// CodexInputFilterOptions selects reference retention and call-ID handling for
// replayed input items.
type CodexInputFilterOptions struct {
	// PreserveReferences retains reference items and permits valid ordinary item
	// IDs; reasoning IDs are still removed for inline store=false replay.
	PreserveReferences bool
	// PreserveCallIDs retains supplied IDs within the byte limit; longer IDs still
	// use the normalization rule needed for accepted upstream call identities.
	PreserveCallIDs bool
}

// NormalizeCodexCallID applies function-call identity normalization to a
// supplied call identifier. Empty input stays empty, and overlong normalized
// IDs receive the stable compact representation. Item types with their own
// prefix use NormalizeCodexCallIDForItemType.
func NormalizeCodexCallID(id string) string {
	return NormalizeCodexCallIDForItemType("function_call", id)
}

// NormalizeCodexCallIDForItemType normalizes a call ID using the protocol
// prefix for its item type. Empty IDs stay empty. The existing-prefix check
// accepts the bare prefix spelling, while call_ and known alternate prefixes
// receive the selected prefix.
//
// A normalized candidate exceeding the sixty-four-byte limit is compacted with
// a stable digest. Callers apply the same item-type identity rule to calls,
// outputs, and mapped legacy references so replay pairs continue to agree.
// Input is not trimmed here, and caller policy decides whether short existing
// IDs should bypass normalization.
func NormalizeCodexCallIDForItemType(itemType, id string) string {
	prefix := OpenAIResponsesToolCallIDPrefix(itemType) + "_"
	candidate := id
	// Normalize the selected namespace before length compaction, keeping call/result
	// candidates consistent when legacy call_ or another known type prefix is supplied.
	switch {
	case id == "":
		return ""
	case strings.HasPrefix(id, strings.TrimSuffix(prefix, "_")):
	case strings.HasPrefix(id, "call_"):
		candidate = prefix + strings.TrimPrefix(id, "call_")
	default:
		candidate = prefix + TrimOpenAIResponsesKnownCallIDPrefix(id)
	}
	if len(candidate) <= CodexCallIDMaxLength {
		return candidate
	}
	return CompactCodexCallIDForItemType(itemType, candidate)
}

// CompactCodexCallIDForItemType returns a type-prefixed digest representation
// limited to CodexCallIDMaxLength bytes. The hash includes a stable domain and
// the supplied ID. Callers normalize candidate spelling before invoking it when
// matching replay identities matters.
//
// The prefix occupies part of the fixed length and the digest supplies the
// remaining suffix. Keeping the domain and candidate input consistent lets
// independently transformed call/result copies produce matching IDs. This is a
// deterministic identifier rewrite, not a lookup of a remote item object;
// item-reference retention is handled separately.
func CompactCodexCallIDForItemType(itemType, id string) string {
	prefix := OpenAIResponsesToolCallIDPrefix(itemType) + "_"
	// The stable digest domain and candidate spelling couple separately
	// transformed call/result IDs; changing either can break pairing with retained
	// replay history.
	digest := sha256.Sum256([]byte("sub2api:codex-call-id:v1:" + id))
	encoded := hex.EncodeToString(digest[:])
	return prefix + encoded[:CodexCallIDMaxLength-len(prefix)]
}

// TrimOpenAIResponsesKnownCallIDPrefix removes one recognized fc_, ctc_, or
// tsc_ prefix from an ID. Unmatched values pass through unchanged. It does not
// trim whitespace or remove the legacy call_ prefix.
func TrimOpenAIResponsesKnownCallIDPrefix(id string) string {
	for _, prefix := range []string{"fc_", "ctc_", "tsc_"} {
		if after, ok := strings.CutPrefix(id, prefix); ok {
			return after
		}
	}
	return id
}

// NormalizeCodexToolChoice mutates object choices to match available
// declarations, returning whether it changed the request. Function names can
// move from nested function data to the top-level choice; absent or undeclared
// names select auto.
//
// Other nonblank choice types remain when top-level tools or Lite
// additional_tools contain that type. Unknown choices select auto rather than a
// nonexistent hosted capability. Existing non-object or typeless choices remain
// for upstream validation. The operation can mutate the shared choice map
// before replacing the top-level value.
func NormalizeCodexToolChoice(reqBody map[string]any) bool {
	choice, ok := reqBody["tool_choice"]
	if !ok || choice == nil {
		return false
	}
	choiceMap, ok := choice.(map[string]any)
	if !ok {
		return false
	}
	choiceType := strings.TrimSpace(FirstNonEmptyString(choiceMap["type"]))
	if choiceType == "" {
		return false
	}
	modified := false
	// Resolve a function choice against declarations after flattening its name;
	// missing or unavailable selections become auto so no absent function is forced.
	if choiceType == "function" {
		name := strings.TrimSpace(FirstNonEmptyString(choiceMap["name"]))
		if name == "" {
			if function, ok := choiceMap["function"].(map[string]any); ok {
				name = strings.TrimSpace(FirstNonEmptyString(function["name"]))
			}
		}
		if name == "" {
			reqBody["tool_choice"] = "auto"
			return true
		}
		if strings.TrimSpace(FirstNonEmptyString(choiceMap["name"])) != name {
			choiceMap["name"] = name
			modified = true
		}
		if _, ok := choiceMap["function"]; ok {
			delete(choiceMap, "function")
			modified = true
		}
		if !CodexToolsContainFunctionName(reqBody["tools"], name) {
			reqBody["tool_choice"] = "auto"
			return true
		}
		return modified
	}
	if CodexToolsContainType(reqBody["tools"], choiceType) || CodexInputAdditionalToolsContainType(reqBody["input"], choiceType) {
		return modified
	}
	reqBody["tool_choice"] = "auto"
	return true
}

// CodexInputAdditionalToolsContainType finds a selected tool type in []any Lite
// additional_tools input items. Unsupported input shapes and blank requested
// types return false. Actual tool type values are trimmed before exact
// comparison.
func CodexInputAdditionalToolsContainType(rawInput any, toolType string) bool {
	input, ok := rawInput.([]any)
	if !ok || strings.TrimSpace(toolType) == "" {
		return false
	}
	for _, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if !ok || strings.TrimSpace(FirstNonEmptyString(item["type"])) != "additional_tools" {
			continue
		}
		if CodexToolsContainType(item["tools"], toolType) {
			return true
		}
	}
	return false
}

// CodexToolsContainType reports whether a []any tool list contains the supplied
// type. A blank requested type or other list shape fails. Tool type values are
// trimmed, while the nonblank requested value is compared as supplied.
func CodexToolsContainType(rawTools any, toolType string) bool {
	tools, ok := rawTools.([]any)
	if !ok || strings.TrimSpace(toolType) == "" {
		return false
	}
	for _, rawTool := range tools {
		tool, ok := rawTool.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(FirstNonEmptyString(tool["type"])) == toolType {
			return true
		}
	}
	return false
}

// CodexToolsContainFunctionName finds a function name in flat or nested []any
// declarations after trimming. Other tool types and unsupported list shapes are
// skipped. A nonblank flat name wins over a nested function name.
func CodexToolsContainFunctionName(rawTools any, name string) bool {
	tools, ok := rawTools.([]any)
	if !ok || strings.TrimSpace(name) == "" {
		return false
	}
	normalizedName := strings.TrimSpace(name)
	for _, rawTool := range tools {
		tool, ok := rawTool.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(FirstNonEmptyString(tool["type"])) != "function" {
			continue
		}
		toolName := strings.TrimSpace(FirstNonEmptyString(tool["name"]))
		if toolName == "" {
			if function, ok := tool["function"].(map[string]any); ok {
				toolName = strings.TrimSpace(FirstNonEmptyString(function["name"]))
			}
		}
		if toolName == normalizedName {
			return true
		}
	}
	return false
}

// NormalizeCodexToolRoleMessages converts tool-role messages into Responses
// function outputs and reports whether any message changed. Unmatched items
// remain shared; a wholly unchanged sequence returns its supplied slice.
// Callers keep nested values stable during conversion.
//
// A usable call_id, tool_call_id, or id anchors the new minimal output item.
// Text content is preferred, then a string output field, then best-effort JSON
// content serialization. Without an anchor, a shallow copy becomes a user
// message and loses tool_call_id, retaining the other fields so that unpaired
// content can still reach the model.
func NormalizeCodexToolRoleMessages(input []any) ([]any, bool) {
	if len(input) == 0 {
		return input, false
	}

	modified := false
	normalized := make([]any, 0, len(input))
	for _, item := range input {
		m, ok := item.(map[string]any)
		if !ok {
			normalized = append(normalized, item)
			continue
		}
		role, _ := m["role"].(string)
		if strings.TrimSpace(role) != "tool" {
			normalized = append(normalized, item)
			continue
		}

		callID := FirstNonEmptyString(m["call_id"], m["tool_call_id"], m["id"])
		callID = strings.TrimSpace(callID)
		if callID == "" {
			// A tool reply lacking call identity cannot form a Responses result; retain
			// its fields in a user-role copy and remove the legacy tool_call_id.
			fallback := make(map[string]any, len(m))
			maps.Copy(fallback, m)
			fallback["role"] = "user"
			delete(fallback, "tool_call_id")
			normalized = append(normalized, fallback)
			modified = true
			continue
		}

		output := ExtractTextFromContent(m["content"])
		if output == "" {
			if value, ok := m["output"].(string); ok {
				output = value
			}
		}
		// Content may contain structured values after text/output extraction fails;
		// JSON serialization supplies a compatibility string when that representation
		// is supported.
		if output == "" && m["content"] != nil {
			if b, err := json.Marshal(m["content"]); err == nil {
				output = string(b)
			}
		}

		normalized = append(normalized, map[string]any{
			"type":    "function_call_output",
			"call_id": callID,
			"output":  output,
		})
		modified = true
	}
	if !modified {
		return input, false
	}
	return normalized, true
}

// NormalizeCodexMessageContentText replaces present non-string text values in
// message content arrays with StringifyCodexContentText results. Unmatched
// items and strings remain unchanged; if nothing changes, the supplied slice is
// returned.
//
// The function copies a message map and content slice only after finding a
// non-string text field, then copies each changed part map. Other nested values
// and untouched parts remain shared. This keeps caller-owned text fields
// unchanged while adapting malformed message text, and callers still treat
// shared nested data as immutable during use.
func NormalizeCodexMessageContentText(input []any) ([]any, bool) {
	if len(input) == 0 {
		return input, false
	}

	modified := false
	normalized := make([]any, 0, len(input))
	for _, item := range input {
		m, ok := item.(map[string]any)
		if !ok || strings.TrimSpace(FirstNonEmptyString(m["type"])) != "message" {
			normalized = append(normalized, item)
			continue
		}
		parts, ok := m["content"].([]any)
		if !ok {
			normalized = append(normalized, item)
			continue
		}

		var newItem map[string]any
		var newParts []any
		// Copy the item and content slice only for a changed text part, retaining
		// shared unrelated values while keeping the caller's text fields intact.
		ensureItemCopy := func() {
			if newItem != nil {
				return
			}
			newItem = make(map[string]any, len(m))
			maps.Copy(newItem, m)
			newParts = make([]any, len(parts))
			copy(newParts, parts)
		}

		for i, rawPart := range parts {
			part, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			text, hasText := part["text"]
			if !hasText {
				continue
			}
			if _, ok := text.(string); ok {
				continue
			}

			ensureItemCopy()
			newPart := make(map[string]any, len(part))
			maps.Copy(newPart, part)
			newPart["text"] = StringifyCodexContentText(text)
			newParts[i] = newPart
			modified = true
		}

		if newItem != nil {
			newItem["content"] = newParts
			normalized = append(normalized, newItem)
			continue
		}
		normalized = append(normalized, item)
	}
	if !modified {
		return input, false
	}
	return normalized, true
}

// StringifyCodexContentText keeps strings, turns nil into empty text, and
// marshals other values to JSON when possible. Unsupported JSON values use
// fmt.Sprint. That alternative produces display text rather than a lossless
// JSON representation of the value.
func StringifyCodexContentText(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
		// Unsupported JSON values still need message text; fmt.Sprint supplies a
		// display representation after JSON encoding rejects the value.
		return fmt.Sprint(v)
	}
}

// NormalizeOpenAIResponseFormatSchemas applies schema cleanup to text.format
// and response_format objects selecting json_schema. It accepts direct schema
// and nested json_schema.schema layouts. The supplied schema maps are mutated
// recursively, and callers retain exclusive access during normalization.
func NormalizeOpenAIResponseFormatSchemas(reqBody map[string]any) bool {
	if reqBody == nil {
		return false
	}
	modified := false
	normalizeFormat := func(format map[string]any) {
		if format == nil || strings.TrimSpace(FirstNonEmptyString(format["type"])) != "json_schema" {
			return
		}
		if schema, ok := format["schema"].(map[string]any); ok && NormalizeOpenAIResponseJSONSchema(schema) {
			modified = true
		}
		if jsonSchema, ok := format["json_schema"].(map[string]any); ok {
			if schema, ok := jsonSchema["schema"].(map[string]any); ok && NormalizeOpenAIResponseJSONSchema(schema) {
				modified = true
			}
		}
	}
	if text, ok := reqBody["text"].(map[string]any); ok {
		if format, ok := text["format"].(map[string]any); ok {
			normalizeFormat(format)
		}
	}
	if responseFormat, ok := reqBody["response_format"].(map[string]any); ok {
		normalizeFormat(responseFormat)
	}
	return modified
}

// NormalizeOpenAIResponseJSONSchema mutates an acyclic decoded schema by
// removing uniqueItems/minProperties, inferring missing or null type from
// properties/items, and visiting supported nested schema locations. Nil maps
// return false. Existing nonnull type values remain supplied.
//
// Recursion includes property maps, item schemas, combinators, definitions,
// conditional schemas, and schema-valued dependencies. Unknown values and
// non-map branches remain available for upstream validation. Changes occur
// directly in shared maps, so callers serialize access and do not pass cyclic
// Go structures produced outside normal JSON decoding.
func NormalizeOpenAIResponseJSONSchema(schema map[string]any) bool {
	if schema == nil {
		return false
	}
	modified := false
	// Normalize the schema compatibility keywords before traversing child schemas,
	// retaining unknown constraints for upstream validation instead of inventing
	// their values.
	for _, key := range []string{"uniqueItems", "minProperties"} {
		if _, exists := schema[key]; exists {
			delete(schema, key)
			modified = true
		}
	}
	if rawType, exists := schema["type"]; !exists || rawType == nil {
		switch {
		case schema["properties"] != nil:
			schema["type"] = "object"
			modified = true
		case schema["items"] != nil:
			schema["type"] = "array"
			modified = true
		}
	}
	if properties, ok := schema["properties"].(map[string]any); ok {
		for _, raw := range properties {
			if child, ok := raw.(map[string]any); ok && NormalizeOpenAIResponseJSONSchema(child) {
				modified = true
			}
		}
	}
	switch items := schema["items"].(type) {
	case map[string]any:
		if NormalizeOpenAIResponseJSONSchema(items) {
			modified = true
		}
	case []any:
		for _, raw := range items {
			if child, ok := raw.(map[string]any); ok && NormalizeOpenAIResponseJSONSchema(child) {
				modified = true
			}
		}
	}
	for _, key := range []string{
		"additionalProperties",
		"additionalItems",
		"contains",
		"not",
		"if",
		"then",
		"else",
		"propertyNames",
		"unevaluatedProperties",
		"unevaluatedItems",
	} {
		if child, ok := schema[key].(map[string]any); ok && NormalizeOpenAIResponseJSONSchema(child) {
			modified = true
		}
	}
	for _, key := range []string{"anyOf", "oneOf", "allOf", "prefixItems"} {
		children, _ := schema[key].([]any)
		for _, raw := range children {
			if child, ok := raw.(map[string]any); ok && NormalizeOpenAIResponseJSONSchema(child) {
				modified = true
			}
		}
	}
	for _, key := range []string{"$defs", "definitions", "patternProperties", "dependentSchemas"} {
		children, _ := schema[key].(map[string]any)
		for _, raw := range children {
			if child, ok := raw.(map[string]any); ok && NormalizeOpenAIResponseJSONSchema(child) {
				modified = true
			}
		}
	}
	if dependencies, ok := schema["dependencies"].(map[string]any); ok {
		for _, raw := range dependencies {
			if child, ok := raw.(map[string]any); ok && NormalizeOpenAIResponseJSONSchema(child) {
				modified = true
			}
		}
	}
	return modified
}

// ExtractTextFromContent returns a supplied string or concatenated string text
// from recognized text-part maps. Unsupported parts and other content shapes
// contribute empty text. Non-text content is omitted, so callers use the
// lossless helper when deciding whether an entire message can be removed.
func ExtractTextFromContent(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, part := range v {
			m, ok := part.(map[string]any)
			if !ok {
				continue
			}
			switch t, _ := m["type"].(string); t {
			case "text", "input_text", "output_text":
				if text, ok := m["text"].(string); ok {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, "")
	default:
		return ""
	}
}

// ExtractSystemMessagesFromInput promotes exact system-role text to
// instructions and changes retained system messages to developer. Unsupported
// input layouts are unchanged. Existing nonblank instructions follow the
// extracted text with a separator.
//
// With omitPromoted, string or recognized all-text content can be removed after
// its text is promoted, including empty pure-text messages. Extra part metadata
// is outside the text-only eligibility check. Mixed or malformed content
// remains in input as developer so media and unsupported parts are retained,
// while any extractable text is also promoted. Retained message maps are
// mutated directly; callers serialize access to shared decoded input during
// this phase.
func ExtractSystemMessagesFromInput(reqBody map[string]any, omitPromoted bool) bool {
	input, ok := reqBody["input"].([]any)
	if !ok || len(input) == 0 {
		return false
	}

	var systemTexts []string
	filteredInput := make([]any, 0, len(input))
	modified := false
	for _, item := range input {
		m, ok := item.(map[string]any)
		if !ok || m["role"] != "system" {
			filteredInput = append(filteredInput, item)
			continue
		}

		// Remove eligible text-only items after their text is promoted; part metadata
		// is not inspected, while mixed media or malformed parts stay in developer
		// input.
		if omitPromoted {
			if losslessText, lossless := ExtractLosslessTextFromContent(m["content"]); lossless {
				if losslessText != "" {
					systemTexts = append(systemTexts, losslessText)
				}
				modified = true
				continue
			}
		}

		if text := ExtractTextFromContent(m["content"]); text != "" {
			systemTexts = append(systemTexts, text)
		}
		// Retained system content becomes developer guidance in place, so request
		// aliases observe the role change alongside its promoted instruction text.
		m["role"] = "developer"
		filteredInput = append(filteredInput, item)
		modified = true
	}
	if omitPromoted && len(filteredInput) != len(input) {
		reqBody["input"] = filteredInput
	}

	if len(systemTexts) == 0 {
		return modified
	}

	extracted := strings.Join(systemTexts, "\n\n")
	if existing, ok := reqBody["instructions"].(string); ok && strings.TrimSpace(existing) != "" {
		reqBody["instructions"] = extracted + "\n\n" + existing
	} else {
		reqBody["instructions"] = extracted
	}
	return true
}

// ExtractLosslessTextFromContent accepts a string or []any parts having
// recognized text types and string text. Mixed or malformed parts return false;
// empty arrays are accepted as empty text. It joins text values, while extra
// part metadata is outside this promotion predicate.
func ExtractLosslessTextFromContent(content any) (string, bool) {
	switch v := content.(type) {
	case string:
		return v, true
	case []any:
		var b strings.Builder
		for _, part := range v {
			m, ok := part.(map[string]any)
			if !ok {
				return "", false
			}
			typeName, ok := m["type"].(string)
			if !ok || (typeName != "text" && typeName != "input_text" && typeName != "output_text") {
				return "", false
			}
			text, ok := m["text"].(string)
			if !ok {
				return "", false
			}
			_, _ = b.WriteString(text)
		}
		return b.String(), true
	default:
		return "", false
	}
}

// EnsureCodexReasoningInclude requests encrypted reasoning when reasoning is a
// nonempty decoded map. Missing/null include becomes a list, and an existing
// []any list receives the entry only when absent. Other include shapes remain
// for upstream validation.
//
// The encrypted-content entry supplies inline reasoning for later store=false
// turns. Existing include values are retained in order; appending can share the
// supplied slice's backing storage. Callers serialize decoded request mutation
// and keep Compact requests under their separate schema policy instead of
// requiring this ordinary Responses include field.
func EnsureCodexReasoningInclude(reqBody map[string]any) bool {
	reasoning, ok := reqBody["reasoning"].(map[string]any)
	if !ok || len(reasoning) == 0 {
		return false
	}
	const encrypted = "reasoning.encrypted_content"
	switch existing := reqBody["include"].(type) {
	case nil:
		reqBody["include"] = []any{encrypted}
		return true
	case []any:
		for _, v := range existing {
			if s, ok := v.(string); ok && s == encrypted {
				return false
			}
		}
		reqBody["include"] = append(existing, encrypted)
		return true
	default:
		// Unsupported include representations remain for upstream validation,
		// avoiding a local replacement that would discard caller-supplied optional
		// field data.
		return false
	}
}

// NormalizeCodexFilterCallID retains an ID verbatim when preserve is true and
// its byte length fits the limit. Otherwise it applies item-type normalization
// and compaction. Callers decide whether supplied short call IDs belong to the
// upstream's accepted identity representation.
func NormalizeCodexFilterCallID(itemType, id string, preserve bool) string {
	if preserve && len(id) <= CodexCallIDMaxLength {
		return id
	}
	return NormalizeCodexCallIDForItemType(itemType, id)
}

// CodexItemReferenceIDMappings maps trimmed original call IDs to their filtered
// type-specific IDs for recognized calls/results. PreserveCallIDs selects
// short-ID retention. The input maps remain unchanged.
//
// If the same original ID maps to different normalized identities, that key is
// removed and remembered as ambiguous so later entries cannot restore a
// misleading mapping. Filtering uses these mappings only for legacy call_
// references lacking an existing item identity. This keeps reference rewriting
// from associating one ambiguous call spelling with an arbitrary tool type.
func CodexItemReferenceIDMappings(input []any, preserveCallIDs bool) map[string]string {
	mappings := make(map[string]string)
	ambiguous := make(map[string]struct{})
	for _, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		itemType := strings.TrimSpace(FirstNonEmptyString(item["type"]))
		if !IsCodexToolCallItemType(itemType) {
			continue
		}
		rawCallID := strings.TrimSpace(FirstNonEmptyString(item["call_id"]))
		if rawCallID == "" {
			continue
		}
		normalized := NormalizeCodexFilterCallID(itemType, rawCallID, preserveCallIDs)
		// A shared raw ID mapping to incompatible tool prefixes is ambiguous;
		// remember the conflict so a later entry cannot restore an arbitrary target.
		if existing, exists := mappings[rawCallID]; exists && existing != normalized {
			delete(mappings, rawCallID)
			ambiguous[rawCallID] = struct{}{}
			continue
		}
		if _, conflict := ambiguous[rawCallID]; !conflict {
			mappings[rawCallID] = normalized
		}
	}
	return mappings
}

// CodexInputItemIDs gathers trimmed nonblank IDs from non-reference items whose
// type-specific prefix permits retention. Unsupported item shapes are skipped.
// Filtering uses these original item identities before legacy call-reference
// rewriting, giving actual item references precedence.
func CodexInputItemIDs(input []any) map[string]struct{} {
	itemIDs := make(map[string]struct{})
	for _, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if !ok || strings.TrimSpace(FirstNonEmptyString(item["type"])) == "item_reference" {
			continue
		}
		itemType := strings.TrimSpace(FirstNonEmptyString(item["type"]))
		id := strings.TrimSpace(FirstNonEmptyString(item["id"]))
		if id != "" && !ShouldStripOpenAIResponsesInputItemID(itemType, id) {
			itemIDs[id] = struct{}{}
		}
	}
	return itemIDs
}

// CodexInputCallIDs gathers trimmed nonblank call IDs from protocol-recognized
// call and output items. Unsupported items and blank IDs are skipped. Filtering
// uses the set to distinguish same-turn ambiguous legacy references from
// unresolved earlier-turn references.
func CodexInputCallIDs(input []any) map[string]struct{} {
	callIDs := make(map[string]struct{})
	for _, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if !ok || !IsCodexToolCallItemType(strings.TrimSpace(FirstNonEmptyString(item["type"]))) {
			continue
		}
		if callID := strings.TrimSpace(FirstNonEmptyString(item["call_id"])); callID != "" {
			callIDs[callID] = struct{}{}
		}
	}
	return callIDs
}

// FilterCodexInputWithOptions rebuilds input while applying reasoning replay,
// tool pairing, and item-reference rules. Callers keep nested values stable:
// changed maps are shallow copies and untouched objects can remain shared.
// Non-map items pass through.
//
// Reasoning loses remote id/call_id and receives summary=[] when absent or
// null, retaining its ciphertext and other fields. Preserved legacy call_
// references prefer existing item identities, then unambiguous call mappings;
// an unresolved cross-turn call reference receives function normalization.
// Timing and video history retains original identities. Function calls and
// results use type-specific call IDs, and incompatible item IDs are
// removed rather than invented. Disabling references drops reference items and
// ordinary item IDs, while missing required tool names receive a compatibility
// name.
func FilterCodexInputWithOptions(input []any, opts CodexInputFilterOptions) []any {
	filtered := make([]any, 0, len(input))
	referenceIDMappings := CodexItemReferenceIDMappings(input, opts.PreserveCallIDs)
	inputItemIDs := CodexInputItemIDs(input)
	inputCallIDs := CodexInputCallIDs(input)
	for _, item := range input {
		m, ok := item.(map[string]any)
		if !ok {
			filtered = append(filtered, item)
			continue
		}
		typ, _ := m["type"].(string)

		// Hosted timing and video items carry server-issued identities. Keep them
		// verbatim even when ordinary function references are discarded for store=false.
		if IsResponsesTimingOrVideoItem(typ) {
			filtered = append(filtered, item)
			continue
		}

		// Reasoning is replayed inline under store=false: remove remote id/call_id
		// and repair absent/null summary while retaining its content and ciphertext.
		// Compaction uses generic reference policy below, keeping its encrypted
		// content alongside any permitted item identity.
		if typ == "reasoning" {
			newItem := make(map[string]any, len(m))
			for key, value := range m {
				if key == "id" || key == "call_id" {
					// Remote reasoning identity cannot supply inline replay content; its
					// ciphertext, summary, and other fields remain in this newly copied item.
					continue
				}
				newItem[key] = value
			}
			if summary, ok := newItem["summary"]; !ok || summary == nil {
				// Supply the inline reasoning summary shape when missing or null, retaining
				// supplied ciphertext and any other replay fields in the copied item.
				newItem["summary"] = []any{}
			}
			filtered = append(filtered, newItem)
			continue
		}

		// Call identities and remote item identities have separate rules; normalize
		// known pairs while retaining valid item objects needed by continuation
		// references.
		fixCallIDPrefix := func(id string) string {
			return NormalizeCodexFilterCallID(typ, id, opts.PreserveCallIDs)
		}

		if typ == "item_reference" {
			if !opts.PreserveReferences {
				continue
			}
			newItem := make(map[string]any, len(m))
			maps.Copy(newItem, m)
			if id, ok := newItem["id"].(string); ok && strings.HasPrefix(strings.TrimSpace(id), "call_") {
				trimmedID := strings.TrimSpace(id)
				_, referencesExistingItem := inputItemIDs[trimmedID]
				if !referencesExistingItem {
					if normalizedID, mapped := referenceIDMappings[trimmedID]; mapped {
						newItem["id"] = normalizedID
					} else if _, hasSameTurnCall := inputCallIDs[trimmedID]; !hasSameTurnCall {
						// A legacy reference with no same-turn call or item identity uses
						// function normalization, allowing a call from earlier retained history
						// to remain addressable.
						newItem["id"] = NormalizeCodexCallID(trimmedID)
					}
				}
			}
			filtered = append(filtered, newItem)
			continue
		}

		newItem := m
		copied := false
		// A shallow copy isolates changed top-level fields during filtering;
		// untouched nested values remain shared with the caller's decoded history.
		ensureCopy := func() {
			if copied {
				return
			}
			newItem = make(map[string]any, len(m))
			maps.Copy(newItem, m)
			copied = true
		}

		if IsCodexToolCallItemType(typ) {
			callID, ok := m["call_id"].(string)
			if !ok || strings.TrimSpace(callID) == "" {
				if id, ok := m["id"].(string); ok && strings.TrimSpace(id) != "" {
					callID = id
					ensureCopy()
					newItem["call_id"] = callID
				}
			}

			if callID != "" {
				fixedCallID := fixCallIDPrefix(callID)
				if fixedCallID != callID {
					ensureCopy()
					newItem["call_id"] = fixedCallID
				}
			}
		}

		if !IsCodexToolCallItemType(typ) {
			ensureCopy()
			delete(newItem, "call_id")
		}

		if CodexInputItemRequiresName(typ) {
			if strings.TrimSpace(FirstNonEmptyString(m["name"])) == "" {
				name := FirstNonEmptyString(m["tool_name"])
				if name == "" {
					if function, ok := m["function"].(map[string]any); ok {
						name = FirstNonEmptyString(function["name"])
					}
				}
				if name == "" {
					name = "tool"
				}
				ensureCopy()
				newItem["name"] = name
			}
		}

		if typ == "reasoning" {
			// Exact reasoning items already exit above; this defensive branch mirrors
			// inline ID/summary cleanup if control flow later reaches it.
			ensureCopy()
			delete(newItem, "id")
			if summary, ok := newItem["summary"]; !ok || summary == nil {
				// Missing or null inline reasoning summary receives an empty array here,
				// matching the earlier copied-reasoning path's required replay shape.
				newItem["summary"] = []any{}
			}
		}

		if !opts.PreserveReferences {
			ensureCopy()
			delete(newItem, "id")
		} else if id, ok := m["id"].(string); ok && ShouldStripOpenAIResponsesInputItemID(typ, id) {
			ensureCopy()
			delete(newItem, "id")
		}

		filtered = append(filtered, newItem)
	}
	return filtered
}

// IsCodexToolCallInputType recognizes exact tool call-input types with
// constrained item identity prefixes. Output types are handled separately by
// OpenAIResponsesInputItemIDPrefix. Callers normalize surrounding type
// whitespace before passing it when their input policy requires that spelling.
func IsCodexToolCallInputType(typ string) bool {
	switch typ {
	case "function_call",
		"tool_call",
		"local_shell_call",
		"tool_search_call",
		"custom_tool_call",
		"mcp_tool_call":
		return true
	default:
		return false
	}
}

// CodexInputItemRequiresName identifies function, custom, and MCP call inputs
// needing a compatibility name.
func CodexInputItemRequiresName(typ string) bool {
	switch strings.TrimSpace(typ) {
	case "function_call", "custom_tool_call", "mcp_tool_call":
		return true
	default:
		return false
	}
}

// NormalizeCodexTools adapts nested Chat function declarations to flat
// Responses fields and drops function declarations without usable nested
// structure when no usable flat name exists. Non-function and unknown objects
// remain for upstream validation.
//
// Existing top-level keys win, including blank or null values. Nested
// name/description are copied only when nonblank strings and their destination
// keys are absent; parameters/strict retain their supplied values. The tool
// maps are mutated directly and nested values remain shared. The list is
// replaced only after a supported migration or removal, so callers serialize
// access to decoded declarations.
func NormalizeCodexTools(reqBody map[string]any) bool {
	rawTools, ok := reqBody["tools"]
	if !ok || rawTools == nil {
		return false
	}
	tools, ok := rawTools.([]any)
	if !ok {
		return false
	}

	modified := false
	validTools := make([]any, 0, len(tools))

	for _, tool := range tools {
		toolMap, ok := tool.(map[string]any)
		if !ok {
			// Unknown declaration shapes remain for upstream validation, since dropping
			// them locally would remove caller-supplied capabilities outside recognized
			// function migration.
			validTools = append(validTools, tool)
			continue
		}

		toolType, _ := toolMap["type"].(string)
		toolType = strings.TrimSpace(toolType)
		if toolType != "function" {
			validTools = append(validTools, toolMap)
			continue
		}

		// A usable flat name already selects the Responses form; retain its remaining
		// keys and skip nested Chat-style field migration.
		if name, ok := toolMap["name"].(string); ok && strings.TrimSpace(name) != "" {
			validTools = append(validTools, toolMap)
			continue
		}

		// A function without a usable flat name needs its nested declaration for
		// migration; present top-level fields remain authoritative during copying.
		functionValue, hasFunction := toolMap["function"]
		function, ok := functionValue.(map[string]any)
		if !hasFunction || functionValue == nil || !ok || function == nil {
			// With no usable flat name or nested function map, this declaration cannot
			// participate in supported migration and is omitted from the replacement
			// list.
			modified = true
			continue
		}

		if _, ok := toolMap["name"]; !ok {
			if name, ok := function["name"].(string); ok && strings.TrimSpace(name) != "" {
				toolMap["name"] = name
				modified = true
			}
		}
		if _, ok := toolMap["description"]; !ok {
			if desc, ok := function["description"].(string); ok && strings.TrimSpace(desc) != "" {
				toolMap["description"] = desc
				modified = true
			}
		}
		if _, ok := toolMap["parameters"]; !ok {
			if params, ok := function["parameters"]; ok {
				toolMap["parameters"] = params
				modified = true
			}
		}
		if _, ok := toolMap["strict"]; !ok {
			if strict, ok := function["strict"]; ok {
				toolMap["strict"] = strict
				modified = true
			}
		}

		validTools = append(validTools, toolMap)
	}

	if modified {
		reqBody["tools"] = validTools
	}

	return modified
}

// OpenAIResponsesInputItemIDPrefix selects the expected bare item-ID prefix for
// constrained message, reasoning, search, and call types. It returns
// constrained=false for other types. This is item identity policy, separate
// from the call_id used to pair outputs.
//
// Custom-call output IDs use the generic fc namespace even though their call
// inputs use ctc. Call-input types use their protocol-selected prefixes;
// tool-search output item IDs remain unconstrained here. Callers remove
// incompatible item IDs so a synthesized ID cannot accidentally name another
// upstream object.
func OpenAIResponsesInputItemIDPrefix(itemType string) (string, bool) {
	switch strings.TrimSpace(itemType) {
	case "message":
		return "msg", true
	case "reasoning":
		return "rs", true
	case "web_search_call":
		return "ws", true
	case "custom_tool_call":
		return OpenAIResponsesToolCallIDPrefix(itemType), true
	case "tool_search_call":
		return OpenAIResponsesToolCallIDPrefix(itemType), true
	case "custom_tool_call_output":
		// Custom output item identity follows the generic fc namespace even when its
		// paired call_id uses ctc, so validate those two fields independently.
		return "fc", true
	default:
		if IsCodexToolCallInputType(itemType) {
			return OpenAIResponsesToolCallIDPrefix(itemType), true
		}
		return "", false
	}
}

// ShouldStripOpenAIResponsesInputItemID reports whether a constrained item's ID
// is empty or lacks its bare type prefix. Unconstrained types return false. It
// does not trim the supplied ID or require an underscore after the prefix;
// filtering removes rejected IDs instead of synthesizing remote identity.
func ShouldStripOpenAIResponsesInputItemID(itemType, id string) bool {
	prefix, constrained := OpenAIResponsesInputItemIDPrefix(itemType)
	if !constrained {
		return false
	}
	return id == "" || !strings.HasPrefix(id, prefix)
}
