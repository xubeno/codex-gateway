// Copyright (c) 2026 Wesley Liddick & TokenFlux. LGPL-3.0-or-later.
// TokenRouter b962b1d, 2026-12-25. Extracted from backend/internal/apikey/service.go.
package apikey

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// GenerateAPIKeyString returns prefix plus hexadecimal encoding of thirty-two
// random bytes with nil error. Empty or whitespace-only prefix selects sk-;
// other supplied text is retained unchanged. crypto/rand.Read terminates the
// process when its io.ReadFull operation reports an error.
func GenerateAPIKeyString(prefix string) (string, error) {
	// Thirty-two random bytes become sixty-four hexadecimal characters, giving
	// generated secrets a fixed-size payload after their configured prefix.
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate random bytes: %w", err)
	}
	if strings.TrimSpace(prefix) == "" {
		prefix = "sk-"
	}

	key := prefix + hex.EncodeToString(bytes)
	return key, nil
}
