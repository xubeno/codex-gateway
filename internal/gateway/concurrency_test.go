package gateway

import (
	"codexgateway/internal/oauth"
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrentRejectionRotatesOnlyOnce(t *testing.T) {
	g, _ := testGateway(t)
	original := g.account
	var calls atomic.Int32
	g.refresh = func(ctx context.Context, old oauth.Account) (oauth.Account, error) {
		calls.Add(1)
		old.Access = "new-access"
		old.ExpiresAt = time.Now().Add(time.Hour)
		return old, nil
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := g.credentials(t.Context(), g.epoch, original.Access)
			if err != nil || a.Access != "new-access" {
				t.Error("stale access after rotation")
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("duplicate refresh")
	}
}

func TestDisconnectDuringRefresh(t *testing.T) {
	g, _ := testGateway(t)
	active := make(chan struct{})
	release := make(chan struct{})
	g.refresh = func(ctx context.Context, old oauth.Account) (oauth.Account, error) {
		close(active)
		<-release
		return old, nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := g.credentials(t.Context(), g.epoch, g.account.Access)
		done <- err
	}()
	<-active
	err := g.Disconnect()
	close(release)
	if <-done == nil || err != nil {
		t.Fatal("refresh accepted after disconnect")
	}
	if a, _, err := g.store.config(); err != nil || a.Access != "" {
		t.Fatal("account restored after unlink")
	}
}

func TestConcurrentRequestLimit(t *testing.T) {
	g, key := testGateway(t)
	for range cap(g.slots) {
		g.slots <- struct{}{}
	}
	w := gatewayRequest(t, g, "POST", "/v1/responses", key, requestBody, 429)
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("no retry hint")
	}
	<-g.slots
	g.client.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		return mockResponse(200, "text/event-stream", finalFrame), nil
	})
	gatewayRequest(t, g, "POST", "/v1/responses", key, requestBody, 200)
	if len(g.slots) != cap(g.slots)-1 {
		t.Fatal("slot leaked")
	}
}

func TestInvalidPorts(t *testing.T) {
	g, _ := testGateway(t)
	for _, port := range []int{-1, 80, 1455, 65536} {
		if g.Start(port) == nil {
			t.Fatalf("accepted invalid port %d", port)
		}
	}
}
