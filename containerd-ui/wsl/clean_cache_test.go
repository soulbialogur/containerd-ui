package wsl

import (
	"errors"
	"testing"
	"time"
)

func TestNerdctlCleanCacheStoresOnlySuccessfulResults(t *testing.T) {
	cleanCache.Lock()
	previousResult := cleanCache.data
	previousTimestamp := cleanCache.timestamp
	cleanCache.data = ""
	cleanCache.timestamp = time.Time{}
	cleanCache.Unlock()
	t.Cleanup(func() {
		cleanCache.Lock()
		cleanCache.data = previousResult
		cleanCache.timestamp = previousTimestamp
		cleanCache.Unlock()
	})

	cacheNerdctlCleanResult("previous success", nil)
	if _, ok := cachedNerdctlCleanResult(); !ok {
		t.Fatal("successful result was not cached")
	}

	cacheNerdctlCleanResult("partial output", errors.New("cleanup failed"))
	if result, ok := cachedNerdctlCleanResult(); ok {
		t.Fatalf("failed cleanup was cached as %q", result)
	}

	cacheNerdctlCleanResult("retry success", nil)
	if result, ok := cachedNerdctlCleanResult(); !ok || result != "retry success" {
		t.Fatalf("successful retry cache = (%q, %t), want (%q, true)", result, ok, "retry success")
	}
}
