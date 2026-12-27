package videojobs

import (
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
	s.jobs["expired"] = result{owner: 2, expires: time.Now().Add(-time.Second)}
	if _, ok := s.Lookup(2, "expired"); ok {
		t.Fatal("expired result")
	}
}
