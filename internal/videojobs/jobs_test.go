package videojobs

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestQuotaReleaseAndExpiry(t *testing.T) {
	var s Store
	for i := 0; i < 4; i++ {
		_, ticket := s.Reserve(t.Context(), 1)
		if ticket == nil {
			t.Fatal(i)
		}
	}
	if _, ticket := s.Reserve(t.Context(), 1); ticket != nil {
		t.Fatal("missing limit")
	}
	_, ticket := s.Reserve(t.Context(), 2)
	ticket.Release()
	if _, ok := s.Lookup(2, ticket.id); ok {
		t.Fatal("released ticket retained")
	}
	s.jobs["expired"] = result{owner: 2, raw: []byte("{}"), expires: time.Now().Add(-time.Second)}
	if _, ok := s.Lookup(2, "expired"); ok {
		t.Fatal("expired result")
	}
}

func TestFinishedJobsDoNotExhaustRunningSlots(t *testing.T) {
	var s Store
	for i := 0; i < maxCompleted+1; i++ {
		_, ticket := s.Reserve(t.Context(), 1)
		if ticket == nil {
			t.Fatalf("blocked by %d completed jobs", i)
		}
		s.complete(ticket.id, []byte(`{"status":"done"}`))
	}
	if len(s.jobs) != maxCompleted {
		t.Fatalf("retained %d", len(s.jobs))
	}
	for i := 0; i < maxRunning; i++ {
		_, ticket := s.Reserve(t.Context(), uint(i+1))
		if ticket == nil {
			t.Fatalf("blocked at %d", i)
		}
	}
	if _, ticket := s.Reserve(t.Context(), maxRunning+1); ticket != nil {
		t.Fatal("exceeded global running limit")
	}
}

func TestBackgroundLargeResultAndRevocation(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		var s Store
		ctx, ticket := s.Reserve(t.Context(), 1)
		done := make(chan struct{})
		active := true
		ctx = WithHooks(ctx, Hooks{Bind: func() (context.Context, func()) { return context.Background(), func() { close(done) } }, Active: func() bool { return active }})
		raw := fmt.Appendf(nil, `{"status":"done","video":{"url":"https://example.org/result"},"extra":"%s"}`, strings.Repeat("x", 70<<10))
		id := ticket.Start(ctx, func(context.Context) ([]byte, error) { active = !revoke; return raw, nil })
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("no completion")
		}
		got, ok := s.Lookup(1, id)
		if !ok || (!revoke && string(got) != string(raw)) || (revoke && string(got) != `{"status":"failed"}`) {
			t.Fatalf("revoke=%v result length %d", revoke, len(got))
		}
	}
}
