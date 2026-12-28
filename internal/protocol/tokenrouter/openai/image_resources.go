// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter backend/internal/upstream/openai/image_resources.go
// Commit: b962b1d58ec1e2488113f82d41abb6f4675fb958
// 2026-12-25: Kept FirstNonEmptyString for tool and history migration only.

package openai

import "strings"

// FirstNonEmptyString returns the first nonblank string after trimming
// surrounding whitespace. Nonstring values and blank strings are skipped, and
// an absent usable value returns empty text for caller-specific default
// selection.
func FirstNonEmptyString(values ...any) string {
	for _, value := range values {
		if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
