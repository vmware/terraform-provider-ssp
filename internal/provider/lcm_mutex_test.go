// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestLcmMuSerializesConcurrentLCMActions verifies the concurrency guarantee
// lcmMu exists for: two goroutines racing to run an "LCM action" (modeled
// here as a critical section that increments a counter, holds the lock for a
// short duration, then decrements it) must never both be inside the critical
// section at the same time. Without the lock, both goroutines would enter
// concurrently and observe a concurrent count > 1; with it, the count must
// never exceed 1, matching the guarantee ssp_feature/ssp_site/ssp_backup/
// ssp_restore/ssp_upgrade/ssp_ndr_config/ssp_cloud_connector_config/
// ssp_malware_prevention_config all rely on (FSDD §9's mutex-serialization
// design).
func TestLcmMuSerializesConcurrentLCMActions(t *testing.T) {
	var concurrent atomic.Int32
	var maxConcurrent atomic.Int32
	var wg sync.WaitGroup

	criticalSection := func() {
		lcmMu.Lock()
		defer lcmMu.Unlock()

		n := concurrent.Add(1)
		for {
			current := maxConcurrent.Load()
			if n <= current || maxConcurrent.CompareAndSwap(current, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		concurrent.Add(-1)
	}

	const goroutines = 5
	wg.Add(goroutines)
	for range goroutines {
		go func() {
			defer wg.Done()
			criticalSection()
		}()
	}
	wg.Wait()

	if got := maxConcurrent.Load(); got != 1 {
		t.Fatalf("expected lcmMu to serialize all critical sections (max concurrent = 1), observed max concurrent = %d", got)
	}
}
