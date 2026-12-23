package wsl

import "testing"

func TestClearImageSizeCacheInvalidatesDerivedCaches(t *testing.T) {
	const imageRef = "test-cache-invalidation:tag"
	const sizeKey = "123456789"

	splitImageCache.SetWithKey(imageRef, [2]string{"test-cache-invalidation", "tag"})
	humanSizeCache.SetWithKey(sizeKey, "117.74 MiB")
	imageSizeCache.Lock()
	imageSizeCache.m["test-cache-invalidation-digest"] = 123456789
	imageSizeCache.totalSize = 123456789
	imageSizeCache.Unlock()

	ClearImageSizeCache()

	if _, ok := splitImageCache.GetWithKey(imageRef); ok {
		t.Fatal("split image cache still contains entry after clear")
	}
	if _, ok := humanSizeCache.GetWithKey(sizeKey); ok {
		t.Fatal("human size cache still contains entry after clear")
	}
	imageSizeCache.RLock()
	defer imageSizeCache.RUnlock()
	if len(imageSizeCache.m) != 0 || imageSizeCache.totalSize != 0 {
		t.Fatalf("image size cache was not cleared: entries=%d totalSize=%d",
			len(imageSizeCache.m), imageSizeCache.totalSize)
	}
}

func TestAddImageSizeWithCleanupMaintainsCacheBounds(t *testing.T) {
	imageSizeCache.Lock()
	imageSizeCache.m = make(map[string]int64)
	imageSizeCache.maxLen = 2
	imageSizeCache.totalSize = 0
	imageSizeCache.maxSize = 10
	imageSizeCache.Unlock()
	t.Cleanup(func() {
		imageSizeCache.Lock()
		imageSizeCache.m = make(map[string]int64)
		imageSizeCache.maxLen = 200
		imageSizeCache.totalSize = 0
		imageSizeCache.maxSize = maxImageSizeCacheBytes
		imageSizeCache.Unlock()
	})

	addImageSizeWithCleanup("first", 4)
	addImageSizeWithCleanup("second", 4)
	addImageSizeWithCleanup("third", 4)

	imageSizeCache.RLock()
	if len(imageSizeCache.m) != 2 || imageSizeCache.totalSize != 8 {
		t.Fatalf("after eviction entries=%d totalSize=%d, want 2 entries and 8 bytes",
			len(imageSizeCache.m), imageSizeCache.totalSize)
	}
	imageSizeCache.RUnlock()

	addImageSizeWithCleanup("third", 5)
	imageSizeCache.RLock()
	defer imageSizeCache.RUnlock()
	if imageSizeCache.m["third"] != 5 || len(imageSizeCache.m) != 2 || imageSizeCache.totalSize != 9 {
		t.Fatalf("after replacement entries=%v totalSize=%d, want 2 entries and 9 bytes",
			imageSizeCache.m, imageSizeCache.totalSize)
	}
}
