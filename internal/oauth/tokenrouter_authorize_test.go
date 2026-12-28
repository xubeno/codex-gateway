// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter v0.10.0 (b962b1d58ec1e2488113f82d41abb6f4675fb958)
// backend/internal/upstream/openai/oauth_test.go
// Modified 2026-12-25: renamed the package to oauth. No logic changes.

package oauth

import (
	"net/url"
	"testing"
)

// TestBuildAuthorizationURLForPlatform_OpenAI builds and parses an
// authorization URL for the OpenAI platform. It checks the Codex client ID,
// simplified-flow flag, and organization-claim request parameters.
func TestBuildAuthorizationURLForPlatform_OpenAI(t *testing.T) {
	authURL := BuildAuthorizationURLForPlatform("state-1", "challenge-1", DefaultRedirectURI, "openai")
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("Parse URL failed: %v", err)
	}
	q := parsed.Query()
	if got := q.Get("client_id"); got != ClientID {
		t.Fatalf("client_id mismatch: got=%q want=%q", got, ClientID)
	}
	if got := q.Get("codex_cli_simplified_flow"); got != "true" {
		t.Fatalf("codex flow mismatch: got=%q want=true", got)
	}
	if got := q.Get("id_token_add_organizations"); got != "true" {
		t.Fatalf("id_token_add_organizations mismatch: got=%q want=true", got)
	}
}
