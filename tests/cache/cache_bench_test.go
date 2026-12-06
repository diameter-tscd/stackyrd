package cache_test

import (
	"testing"

	"stackyrd/pkg/cache"
)

func BenchmarkCacheGet(b *testing.B) {
	c := cache.NewShardedCache[string]()

	for i := 0; i < 1000; i++ {
		c.Set(string(rune(i)), "value"+string(rune(i)), 0)
	}

	b.ResetTimer()
	for b.Loop() {
		for j := 0; j < 1000; j++ {
			_, _ = c.Get(string(rune(j)))
		}
	}
}
