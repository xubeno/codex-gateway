// Copyright (c) 2026 Wesley Liddick & TokenFlux
// SPDX-License-Identifier: LGPL-3.0-or-later
// Source: TokenFlux/TokenRouter v0.10.0 (b962b1d58ec1e2488113f82d41abb6f4675fb958)
// backend/internal/upstream/openai/oauth_client.go
// Modified 2026-12-25: use the local provider and fixed issuer, redirect URI and client ID.
// Use net/http without identity customization or redirects. Bound the response
// to 1 MiB, omit private response details from errors and return local types.

package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ExchangeCode submits a one-use browser code and its PKCE verifier.
func (s provider) ExchangeCode(ctx context.Context, code, codeVerifier string) (*OAuthTokenResponse, error) {
	formData := url.Values{}
	formData.Set("grant_type", "authorization_code")
	formData.Set("client_id", ClientID)
	formData.Set("code", code)
	formData.Set("redirect_uri", DefaultRedirectURI)
	formData.Set("code_verifier", codeVerifier)

	return s.postTokenForm(ctx, formData)
}

// RefreshToken uses the same client as the initial authorization.
func (s provider) RefreshToken(ctx context.Context, refreshToken string) (*OAuthTokenResponse, error) {
	formData := url.Values{}
	formData.Set("grant_type", "refresh_token")
	formData.Set("refresh_token", refreshToken)
	formData.Set("client_id", ClientID)
	formData.Set("scope", RefreshScopes)

	return s.postTokenForm(ctx, formData)
}

func (s provider) postTokenForm(ctx context.Context, formData url.Values) (*OAuthTokenResponse, error) {
	req, err := s.newTokenFormRequest(ctx, formData)
	if err != nil {
		return nil, errors.New("无法创建授权请求")
	}
	client := http.Client{
		Timeout:       30 * time.Second,
		Transport:     s.transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("连接 OpenAI 授权服务失败，请检查网络后重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			return nil, errors.New("OpenAI 授权服务繁忙，请稍后重试")
		}
		return nil, errors.New("OpenAI 拒绝了授权请求，请重新登录")
	}
	const limit = 1 << 20
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(bodyBytes) > limit {
		return nil, errors.New("OpenAI 授权响应不完整，请重新登录")
	}
	var tokenResp OAuthTokenResponse
	if err := json.Unmarshal(bodyBytes, &tokenResp); err != nil {
		return nil, errors.New("OpenAI 授权响应不完整，请重新登录")
	}
	return &tokenResp, nil
}

func (s provider) newTokenFormRequest(ctx context.Context, formData url.Values) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, TokenURL, strings.NewReader(formData.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return req, nil
}
