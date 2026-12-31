// Package videojobs keeps short-lived video results scoped to one authenticated key.
package videojobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

const (
	maxRunning     = 512
	maxCompleted   = 512
	maxResultBytes = 64 << 20
)

type result struct {
	owner   uint
	raw     []byte
	expires time.Time
}
type Store struct {
	mu   sync.Mutex
	jobs map[string]result
}
type Ticket struct {
	s    *Store
	id   string
	once sync.Once
}
type key struct{}

// Hooks bind background work to the selected credential and the server lifetime.
type Hooks struct {
	Bind   func() (context.Context, func())
	Active func() bool
	Finish func(error)
}
type hooksKey struct{}

func WithHooks(ctx context.Context, h Hooks) context.Context {
	return context.WithValue(ctx, hooksKey{}, h)
}
func Active(ctx context.Context) bool {
	h, _ := ctx.Value(hooksKey{}).(Hooks)
	return ctx.Err() == nil && (h.Active == nil || h.Active())
}

func (s *Store) Reserve(ctx context.Context, owner uint) (context.Context, *Ticket) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs == nil {
		s.jobs = make(map[string]result)
	}
	running, byOwner := 0, 0
	now := time.Now()
	for id, v := range s.jobs {
		if v.raw != nil {
			if !now.Before(v.expires) {
				delete(s.jobs, id)
			}
			continue
		}
		running++
		if v.owner == owner {
			byOwner++
		}
	}
	if owner == 0 || byOwner >= 4 || running >= maxRunning {
		return ctx, nil
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	t := &Ticket{s: s, id: hex.EncodeToString(nonce[:])}
	s.jobs[t.id] = result{owner: owner}
	return context.WithValue(ctx, key{}, t), t
}
func From(ctx context.Context) *Ticket { t, _ := ctx.Value(key{}).(*Ticket); return t }
func (t *Ticket) Release() {
	t.once.Do(func() { t.s.mu.Lock(); defer t.s.mu.Unlock(); delete(t.s.jobs, t.id) })
}

func (t *Ticket) Start(ctx context.Context, poll func(context.Context) ([]byte, error)) string {
	h, _ := ctx.Value(hooksKey{}).(Hooks)
	t.once.Do(func() {
		parent, release := context.Background(), func() {}
		if h.Bind != nil {
			parent, release = h.Bind()
		}
		go func() {
			defer release()
			ctx, cancel := context.WithTimeout(WithHooks(parent, h), 5*time.Minute)
			defer cancel()
			var raw []byte
			var err error
			if Active(ctx) {
				raw, err = poll(ctx)
			}
			if !Active(ctx) {
				err = context.Canceled
			}
			if h.Finish != nil && err != context.Canceled {
				h.Finish(err)
			}
			if err != nil || len(raw) == 0 || len(raw) > maxResultBytes {
				raw = []byte(`{"status":"failed"}`)
			}
			t.s.complete(t.id, raw)
		}()
	})
	return t.id
}

// Retention has its own count and byte budgets. Only finished jobs can be evicted.
func (s *Store) complete(id string, raw []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.jobs[id]
	if !ok {
		return
	}
	for {
		count, size := 0, len(raw)
		oldest := ""
		var expiry time.Time
		for k, r := range s.jobs {
			if r.raw == nil {
				continue
			}
			size += len(r.raw)
			count++
			if oldest == "" || r.expires.Before(expiry) {
				oldest, expiry = k, r.expires
			}
		}
		if oldest == "" || (count < maxCompleted && size <= maxResultBytes) {
			break
		}
		delete(s.jobs, oldest)
	}
	v.raw = raw
	v.expires = time.Now().Add(15 * time.Minute)
	s.jobs[id] = v
}

func (s *Store) Lookup(owner uint, id string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.jobs[id]
	if !ok || owner != v.owner {
		return nil, false
	}
	if v.raw == nil {
		return []byte(`{"status":"pending"}`), true
	}
	if !time.Now().Before(v.expires) {
		delete(s.jobs, id)
		return nil, false
	}
	return v.raw, true
}
