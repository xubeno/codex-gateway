// Copyright (c) 2026 Wesley Liddick & TokenFlux. LGPL-3.0-or-later.
// TokenRouter b962b1d, 2026-12-25. From upstream/openai/provider_identity.go. Require account namespace.
package openai

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

func IsolateOpenAIUpstreamSessionID(apiKeyID int64, namespace string, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}

	if namespace == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("u%d:a%s:%s", apiKeyID, namespace, raw)))
	return fmt.Sprintf("%x", sum[:8])
}
