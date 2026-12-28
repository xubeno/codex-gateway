// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter backend/internal/protocol/openai/input_helpers.go
// Commit: b962b1d58ec1e2488113f82d41abb6f4675fb958
// 2026-12-25: Selected tool call item predicate only.

package openai

// IsCodexToolCallItemType recognizes the call and output labels subject to
// local Codex ID and tool-name normalization. Matching is exact and includes
// the registered function, shell, search, custom, and MCP forms; callers trim
// labels when needed, while hosted timing and video items remain excluded.
func IsCodexToolCallItemType(typ string) bool {
	traits, ok := lookupResponsesItem(typ)
	return ok && traits.codexLocal
}
