// Copyright (c) 2026 Wesley Liddick & TokenFlux. LGPL-3.0-or-later.
// Adapted 2026-12-25 from TokenRouter b962b1d backend/internal/upstream/openai/request_headers.go.
// Keep the authenticated POST builder and session isolation. Only serve Codex
// Responses here. No inbound headers, client impersonation, or transport profiles.
package openai

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
)

type ResponsesRequestOptions struct {
	URL             string
	Authenticate    func(context.Context) (http.Header, error)
	ProviderHeaders func(context.Context, http.Header) error
	Originator      func() string
	APIKeyID        func() int64
	IsolateSession  func(int64, string) string
	ApplyUserAgent  func(*http.Request)
}

func BuildResponsesRequest(ctx context.Context, body []byte, promptCacheKey string, options ResponsesRequestOptions) (*http.Request, error) {
	req, err := newAuthenticatedPostRequest(ctx, options.URL, body, options.Authenticate)
	if err != nil {
		return nil, err
	}
	req.Host = "chatgpt.com"
	if err := options.ProviderHeaders(ctx, req.Header); err != nil {
		return nil, fmt.Errorf("resolve chatgpt provider headers: %w", err)
	}
	req.Header.Set("originator", options.Originator())
	req.Header.Set("accept", "text/event-stream")
	if promptCacheKey != "" {
		isolated := options.IsolateSession(options.APIKeyID(), promptCacheKey)
		req.Header.Set("session_id", isolated)
		req.Header.Set("conversation_id", isolated)
	}
	options.ApplyUserAgent(req)
	req.Header.Set("content-type", "application/json")
	return req, nil
}

func newAuthenticatedPostRequest(ctx context.Context, address string, body []byte, authenticate func(context.Context) (http.Header, error)) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	authHeaders, err := authenticate(ctx)
	if err != nil {
		return nil, fmt.Errorf("build openai authentication headers: %w", err)
	}
	for key, values := range authHeaders {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	return req, nil
}

// String returns a fixed Responses label that omits forwarded client headers.
func (ResponsesRequestOptions) String() string { return "openai responses request options" }

// GoString returns the redacted Responses option label for Go-syntax
// formatting.
func (o ResponsesRequestOptions) GoString() string { return o.String() }
