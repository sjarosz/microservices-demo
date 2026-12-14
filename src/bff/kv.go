package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// kvStore keeps the short-lived records of agent sign-in: in Redis when the BFF has it, in memory otherwise.
type kvStore interface {
	get(ctx context.Context, key string, out any) (bool, error)
	set(ctx context.Context, key string, v any, ttl time.Duration) error
	take(ctx context.Context, key string, out any) (bool, error) // get and delete, atomically
}

func newKVStore(addr string) kvStore {
	if addr == "" {
		return &memKV{m: map[string]memEntry{}}
	}
	return &redisKV{redis.NewClient(&redis.Options{Addr: addr})}
}

type redisKV struct{ c *redis.Client }

func (s *redisKV) get(ctx context.Context, key string, out any) (bool, error) {
	raw, err := s.c.Get(ctx, key).Bytes()
	return decodeKV(raw, err, out)
}

func (s *redisKV) set(ctx context.Context, key string, v any, ttl time.Duration) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.c.Set(ctx, key, raw, ttl).Err()
}

func (s *redisKV) take(ctx context.Context, key string, out any) (bool, error) {
	raw, err := s.c.GetDel(ctx, key).Bytes()
	return decodeKV(raw, err, out)
}

func decodeKV(raw []byte, err error, out any) (bool, error) {
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, out)
}

type memKV struct {
	mu sync.Mutex
	m  map[string]memEntry
}

func (s *memKV) get(_ context.Context, key string, out any) (bool, error) {
	return s.read(key, out, false)
}

func (s *memKV) take(_ context.Context, key string, out any) (bool, error) {
	return s.read(key, out, true)
}

func (s *memKV) read(key string, out any, remove bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[key]
	expired := time.Now().After(e.expires)
	if remove || expired {
		delete(s.m, key)
	}
	if !ok || expired {
		return false, nil
	}
	return true, json.Unmarshal(e.raw, out)
}

func (s *memKV) set(_ context.Context, key string, v any, ttl time.Duration) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = memEntry{raw, time.Now().Add(ttl)}
	return nil
}
