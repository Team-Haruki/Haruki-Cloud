package loglimit

import (
	"testing"
	"time"
)

func TestAllowOncePerInterval(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := New(time.Hour, 10, func() time.Time { return now })
	if !l.Allow("a") || l.Allow("a") || !l.Allow("b") {
		t.Fatal("a key must pass once, on its own")
	}
	now = now.Add(time.Hour)
	if !l.Allow("a") {
		t.Fatal("a key must pass again after the interval")
	}
}

func TestFullLimiterForgetsTheOldestKeyOnly(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := New(time.Hour, 3, func() time.Time { return now })
	for _, key := range []string{"a", "b", "c", "d"} {
		l.Allow(key)
		now = now.Add(time.Minute)
	}
	if len(l.last) != 3 || l.Allow("b") || l.Allow("c") || l.Allow("d") {
		t.Fatalf("live keys were forgotten: %v", l.last)
	}
	now = now.Add(time.Hour)
	if !l.Allow("e") || len(l.last) != 1 {
		t.Fatalf("expired keys were kept: %v", l.last)
	}
}
