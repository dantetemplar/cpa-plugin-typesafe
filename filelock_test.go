package main

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWithUsageLockSerializesAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	var active int32
	var maxActive int32
	var completed int32

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			withUsageLock(path, func() {
				cur := atomic.AddInt32(&active, 1)
				for {
					prev := atomic.LoadInt32(&maxActive)
					if cur <= prev || atomic.CompareAndSwapInt32(&maxActive, prev, cur) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				atomic.AddInt32(&completed, 1)
				atomic.AddInt32(&active, -1)
			})
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&completed); got != 4 {
		t.Fatalf("completed = %d, want 4", got)
	}
	if got := atomic.LoadInt32(&maxActive); got != 1 {
		t.Fatalf("max concurrent lock holders = %d, want 1", got)
	}
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatalf("lock file missing: %v", err)
	}
}
