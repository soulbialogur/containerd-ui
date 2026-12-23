package wsl

import (
	"testing"
	"time"
)

func TestContainerdRetryDelayUsesExponentialBackoff(t *testing.T) {
	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: 0, want: time.Second},
		{attempt: 1, want: 2 * time.Second},
		{attempt: 2, want: 4 * time.Second},
		{attempt: 3, want: 8 * time.Second},
		{attempt: 4, want: 16 * time.Second},
		{attempt: 5, want: maxRetryDelay},
		{attempt: 10, want: maxRetryDelay},
		{attempt: -1, want: time.Second},
	}
	for _, test := range tests {
		if got := containerdRetryDelay(test.attempt); got != test.want {
			t.Errorf("containerdRetryDelay(%d) = %s, want %s", test.attempt, got, test.want)
		}
	}
}

func TestBoundedTypedCacheMaintainsSizeAcrossReplacementAndExpiry(t *testing.T) {
	cache := newBoundedTypedCache[string](time.Hour, 4)
	cache.maxSize = 4
	cache.SetWithKey("first", "123")
	cache.SetWithKey("first", "a")
	cache.SetWithKey("second", "bb")

	if got := len(cache.data); got != 2 {
		t.Fatalf("entry count after replacing a cached value = %d, want 2", got)
	}
	if cache.totalSize != 3 {
		t.Fatalf("cached byte count after replacement = %d, want 3", cache.totalSize)
	}

	cache.maxSize = 3
	cache.timestamp = time.Now().Add(-2 * time.Hour)
	cache.SetWithKey("fresh", "x")

	if got := len(cache.data); got != 1 {
		t.Fatalf("entry count after TTL expiry = %d, want 1", got)
	}
	if _, ok := cache.GetWithKey("fresh"); !ok {
		t.Fatal("fresh entry was evicted using stale size accounting")
	}
	if cache.totalSize != 1 {
		t.Fatalf("cached byte count after TTL expiry = %d, want 1", cache.totalSize)
	}
}

func TestBoundedTypedCacheCanEvictEmptyKey(t *testing.T) {
	cache := newBoundedTypedCache[string](time.Hour, 2)
	cache.maxSize = 1
	cache.SetWithKey("", "too large")

	if len(cache.data) != 0 {
		t.Fatalf("oversized empty-key entry was not evicted: %#v", cache.data)
	}
	if cache.totalSize != 0 {
		t.Fatalf("cached byte count after eviction = %d, want 0", cache.totalSize)
	}
}
