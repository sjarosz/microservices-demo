package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// store keeps two short-lived things: which cart an agent's MCP session works on, and which cart a hand-off link
// leads to. Redis when REDIS_ADDR is set, memory otherwise.
type store interface {
	put(key, value string, ttl time.Duration) error
	get(key string, refresh time.Duration) (string, error) // "" when absent; refresh > 0 extends its life
	take(key string) (string, error)                       // get and delete: for one-time codes
	del(key string) error
}

func token() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func newStore(addr string) store {
	if addr == "" {
		return &memStore{m: map[string]memItem{}}
	}
	return &redisStore{redis.NewClient(&redis.Options{Addr: addr})}
}

type redisStore struct{ c *redis.Client }

func rctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 3*time.Second)
}

func (s *redisStore) put(k, v string, ttl time.Duration) error {
	ctx, cancel := rctx()
	defer cancel()
	return s.c.Set(ctx, "agent:"+k, v, ttl).Err()
}

func (s *redisStore) get(k string, refresh time.Duration) (string, error) {
	ctx, cancel := rctx()
	defer cancel()
	v, err := s.c.Get(ctx, "agent:"+k).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	if err == nil && refresh > 0 {
		s.c.Expire(ctx, "agent:"+k, refresh)
	}
	return v, err
}

func (s *redisStore) take(k string) (string, error) {
	ctx, cancel := rctx()
	defer cancel()
	v, err := s.c.GetDel(ctx, "agent:"+k).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return v, err
}

func (s *redisStore) del(k string) error {
	ctx, cancel := rctx()
	defer cancel()
	return s.c.Del(ctx, "agent:"+k).Err()
}

type memItem struct {
	v       string
	expires time.Time
}

type memStore struct {
	mu sync.Mutex
	m  map[string]memItem
}

func (s *memStore) put(k, v string, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[k] = memItem{v, time.Now().Add(ttl)}
	return nil
}

func (s *memStore) get(k string, refresh time.Duration) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.m[k]
	if !ok || time.Now().After(it.expires) {
		delete(s.m, k)
		return "", nil
	}
	if refresh > 0 {
		it.expires = time.Now().Add(refresh)
		s.m[k] = it
	}
	return it.v, nil
}

func (s *memStore) take(k string) (string, error) {
	v, err := s.get(k, 0)
	s.mu.Lock()
	delete(s.m, k)
	s.mu.Unlock()
	return v, err
}

func (s *memStore) del(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, k)
	return nil
}
