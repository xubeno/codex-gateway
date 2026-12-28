// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter v0.10.0 (b962b1d58ec1e2488113f82d41abb6f4675fb958)
// backend/internal/upstream/openai/oauth.go
// Modified 2026-12-25: use package-local PKCE helpers and claims. Omit unused session IDs and expiry checks.
// Expiry is checked separately during account mapping.

package oauth

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// OAuth constants select the Codex client, authorization/token endpoints, local
// callback default, and distinct scope sets for authorization and refresh exchanges.
const (
	// ClientID identifies the official Codex CLI OAuth client.
	ClientID = "app_EMoamEEZ73f0CkXaXp7hrann"

	// OAuth endpoints.
	AuthorizeURL = "https://auth.openai.com/oauth/authorize"
	TokenURL     = "https://auth.openai.com/oauth/token"

	// Default redirect URI (can be customized).
	DefaultRedirectURI = "http://localhost:1455/auth/callback"

	// Scopes.
	DefaultScopes = "openid profile email offline_access"
	// RefreshScopes contains the scopes sent on token refresh; offline_access is omitted.
	RefreshScopes = "openid profile email"
)

// GenerateState returns a random thirty-two-byte OAuth state encoded as
// hexadecimal.
func GenerateState() (string, error) {
	bytes, err := RandomBytes(32)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

// BuildAuthorizationURLForPlatform encodes a PKCE authorization URL with state
// and challenge. An empty redirect uses DefaultRedirectURI; platform currently
// selects the same client ID and simplified Codex flow for every supplied
// value.
func BuildAuthorizationURLForPlatform(state, codeChallenge, redirectURI, platform string) string {
	if redirectURI == "" {
		redirectURI = DefaultRedirectURI
	}

	clientID, codexFlow := OAuthClientConfigByPlatform(platform)

	params := url.Values{}
	params.Set("response_type", "code")
	params.Set("client_id", clientID)
	params.Set("redirect_uri", redirectURI)
	params.Set("scope", DefaultScopes)
	params.Set("state", state)
	params.Set("code_challenge", codeChallenge)
	params.Set("code_challenge_method", "S256")
	// Ask the authorization response to include organization claims for provider
	// metadata; Codex client selection also requests its simplified CLI login flow.
	params.Set("id_token_add_organizations", "true")
	if codexFlow {
		params.Set("codex_cli_simplified_flow", "true")
	}

	return fmt.Sprintf("%s?%s", AuthorizeURL, params.Encode())
}

// OAuthClientConfigByPlatform returns the Codex client ID and enabled
// simplified-flow flag.
func OAuthClientConfigByPlatform(platform string) (clientID string, codexFlow bool) {
	return ClientID, true
}

// DecodeIDToken extracts claims from a three-part JWT with repaired payload
// padding. It accepts URL-safe or standard Base64 and checks JSON decoding;
// callers use the result for metadata because signature and expiration
// validation are separate.
func DecodeIDToken(idToken string) (*OAuthIDTokenClaims, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid JWT format: expected 3 parts, got %d", len(parts))
	}

	// JWT metadata comes from the middle segment; this extraction does not
	// establish that the supplied header or signature authenticates those claims.
	payload := parts[1]
	// JWT payloads commonly omit Base64 padding; repair its length before using
	// padded decoders so the metadata reader accepts both supported encoding spellings.
	switch len(payload) % 4 {
	case 2:
		payload += "=="
	case 3:
		payload += "="
	}

	decoded, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		// Import metadata can use standard Base64 spelling. Retry that decoder after
		// URL-safe decoding fails while retaining JSON validation for the decoded payload.
		decoded, err = base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return nil, fmt.Errorf("failed to decode JWT payload: %w", err)
		}
	}

	var claims OAuthIDTokenClaims
	if err := json.Unmarshal(decoded, &claims); err != nil {
		return nil, fmt.Errorf("failed to parse JWT claims: %w", err)
	}

	return &claims, nil
}
