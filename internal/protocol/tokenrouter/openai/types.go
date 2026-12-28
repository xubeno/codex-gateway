// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter backend/internal/protocol/openai/types.go
// Commit: b962b1d58ec1e2488113f82d41abb6f4675fb958
// 2026-12-25: Selected the wire fields required for delta reconstruction. Retained only ordinary JSON encoding.

package openai

// ResponsesContentPart represents supported text, image, and file parts in
// Responses messages.
type ResponsesContentPart struct {
	Type     string `json:"type"`                // typed content part discriminator
	Text     string `json:"text,omitempty"`      // input or output text
	ImageURL string `json:"image_url,omitempty"` // image URL or data URI

	Filename string `json:"filename,omitempty"`  // attached file display name
	FileData string `json:"file_data,omitempty"` // attached file data URI
	FileID   string `json:"file_id,omitempty"`   // upstream uploaded file identity
}

// ResponsesOutput represents the known message, reasoning, search, and
// tool-call output fields in buffered responses and decoded stream events.
type ResponsesOutput struct {
	Type string `json:"type"` // output item kind discriminator

	ID string `json:"id,omitempty"` // upstream output item identity
	// Role, Content, and Status describe assistant message output items, pairing
	// speaker identity and typed content parts with optional upstream completion status.
	Role    string                 `json:"role,omitempty"`    // message output speaker role
	Content []ResponsesContentPart `json:"content,omitempty"` // typed message output parts
	Status  string                 `json:"status,omitempty"`  // output item lifecycle status

	// EncryptedContent and Summary describe reasoning output items, pairing
	// opaque replay ciphertext for continuation turns with visible summary text
	// blocks for downstream readers.
	EncryptedContent string             `json:"encrypted_content,omitempty"` // opaque reasoning replay data
	Summary          []ResponsesSummary `json:"summary,omitempty"`           // reasoning summary text blocks

	// CallID, Name, Namespace, and Arguments describe tool invocations: CallID
	// correlates results, Name and Namespace identify the tool, and Arguments
	// stores string parameters.
	CallID    string `json:"call_id,omitempty"`   // tool result correlation identity
	Name      string `json:"name,omitempty"`      // called client tool name
	Arguments string `json:"arguments,omitempty"` // serialized tool argument text
	Namespace string `json:"namespace,omitempty"` // called tool namespace identity

	Input string `json:"input,omitempty"` // freeform custom tool input

	Action *WebSearchAction `json:"action,omitempty"` // optional hosted search action
}

// WebSearchAction carries the kind and query of a hosted web-search action.
type WebSearchAction struct {
	Type  string `json:"type,omitempty"`  // hosted search action kind
	Query string `json:"query,omitempty"` // primary hosted search query
}

// ResponsesSummary represents one typed plaintext block in a reasoning
// summary.
type ResponsesSummary struct {
	Type string `json:"type"` // reasoning summary block kind
	Text string `json:"text"` // reasoning summary text value
}

// ResponsesStreamEvent holds the subset needed by the delta accumulator.
type ResponsesStreamEvent struct {
	Type string `json:"type"` // Responses stream event discriminator

	Item *ResponsesOutput `json:"item,omitempty"` // optional output lifecycle item

	OutputIndex  int    `json:"output_index,omitempty"`  // output item position index
	ContentIndex int    `json:"content_index,omitempty"` // message content part index
	Delta        string `json:"delta,omitempty"`         // incremental text or argument fragment
}
