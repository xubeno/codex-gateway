package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type heldResponseBody struct {
	io.ReadCloser
	entered chan struct{}
	release chan struct{}
}

func (b *heldResponseBody) Close() error {
	close(b.entered)
	<-b.release
	return b.ReadCloser.Close()
}

func TestShutdownCommitsLastUsage(t *testing.T) {
	g, key := testGateway(t)
	// Stall after the successful response, just before the deferred store.record.
	body := &heldResponseBody{entered: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(body.release) })
	defer release()
	g.client.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
		res := mockResponse(200, "text/event-stream", finalFrame)
		body.ReadCloser, res.Body = res.Body, body
		return res, nil
	})
	r := httptest.NewRequestWithContext(g.life, "POST", "/v1/responses", strings.NewReader(requestBody))
	r.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		g.ServeHTTP(w, r)
	}()
	select {
	case <-body.entered:
	case <-done:
		t.Fatal("handler returned before producing a response")
	case <-time.After(3 * time.Second):
		t.Fatal("upstream body was never closed")
	}
	if w.Code != 200 || !strings.Contains(w.Body.String(), "OK") {
		t.Fatal("handler did not write the expected success before accounting")
	}
	g.mu.Lock()
	active := g.inFlight
	g.mu.Unlock()
	if active != 1 {
		t.Fatal("completed response was no longer tracked during deferred cleanup")
	}

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		g.Close()
	}()
	select {
	case <-g.life.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not cancel the gateway")
	}
	gatewayRequest(t, g, "POST", "/v1/responses", key, requestBody, 503)
	release()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown failed to wake after final request")
	}
	records, stats, err := g.store.recent()
	if err != nil || len(records) != 1 || records[0].Status != 200 || records[0].Tokens != 7 ||
		stats.Requests != 1 || stats.Tokens != 7 {
		t.Fatalf("last request was not committed exactly once before Close returned: %v", err)
	}
	<-done
}

func TestShutdownWaitIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		g := &Gateway{life: ctx, cancel: cancel, client: &http.Client{Transport: mockTransport(nil)}}
		if !g.beginRequest() {
			t.Fatal("initial admission failed")
		}
		g.Stop()
		if !g.beginRequest() {
			t.Fatal("pausing permanently disabled request admission")
		}
		g.endRequest()
		closed := make(chan struct{})
		go func() {
			g.Close()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("shutdown returned with a handler still active")
		default:
		}
		if g.beginRequest() {
			t.Fatal("new request admitted during shutdown")
		}
		// Virtual time advances without delaying the test or requiring sleeps.
		select {
		case <-closed:
		case <-time.After(6 * time.Second):
			t.Fatal("stalled handler blocked shutdown indefinitely")
		}
		g.endRequest()
		g.Close()
	})
}
