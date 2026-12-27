// Package videojobs keeps short-lived video results scoped to one authenticated key.
package videojobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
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

func (s *Store) Reserve(ctx context.Context, owner uint) (context.Context, *Ticket) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs == nil {
		s.jobs = make(map[string]result)
	}
	n := 0
	now := time.Now()
	for id, v := range s.jobs {
		if !now.Before(v.expires) {
			delete(s.jobs, id)
		} else if v.owner == owner && v.raw == nil {
			n++
		}
	}
	if owner == 0 || n >= 4 || len(s.jobs) >= 512 {
		return ctx, nil
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	t := &Ticket{s: s, id: hex.EncodeToString(nonce[:])}
	s.jobs[t.id] = result{owner: owner, expires: now.Add(15 * time.Minute)}
	return context.WithValue(ctx, key{}, t), t
}
func From(ctx context.Context) *Ticket { t, _ := ctx.Value(key{}).(*Ticket); return t }
func (t *Ticket) Release() {
	t.once.Do(func() { t.s.mu.Lock(); defer t.s.mu.Unlock(); delete(t.s.jobs, t.id) })
}
func (t *Ticket) Start(poll func(context.Context) ([]byte, error)) string {
	t.once.Do(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			raw, err := poll(ctx)
			if err != nil || len(raw) == 0 || len(raw) > 64<<10 {
				raw = []byte(`{"status":"failed"}`)
			}
			t.s.mu.Lock()
			defer t.s.mu.Unlock()
			if v, ok := t.s.jobs[t.id]; ok {
				v.raw = raw
				t.s.jobs[t.id] = v
			}
		}()
	})
	return t.id
}
func (s *Store) Lookup(owner uint, id string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.jobs[id]
	if !ok || owner != v.owner || !time.Now().Before(v.expires) {
		return nil, false
	}
	if v.raw == nil {
		return []byte(`{"status":"pending"}`), true
	}
	return v.raw, true
}
