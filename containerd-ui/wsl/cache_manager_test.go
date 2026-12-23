package wsl

import (
	"sync"
	"testing"
)

func TestGetMetricsConcurrentInitializationPreservesCounters(t *testing.T) {
	const goroutines = 512
	manager := &CacheManager{}
	start := make(chan struct{})
	results := make(chan *CacheMetrics, goroutines)

	var workers sync.WaitGroup
	workers.Add(goroutines)
	for range goroutines {
		go func() {
			defer workers.Done()
			<-start
			metrics := manager.GetMetrics("containers")
			metrics.Hits.Add(1)
			results <- metrics
		}()
	}
	close(start)
	workers.Wait()
	close(results)

	var shared *CacheMetrics
	for metrics := range results {
		if shared == nil {
			shared = metrics
			continue
		}
		if metrics != shared {
			t.Fatal("concurrent GetMetrics calls returned different metric instances")
		}
	}
	if got := shared.Hits.Load(); got != goroutines {
		t.Fatalf("recorded hits = %d, want %d", got, goroutines)
	}
}
