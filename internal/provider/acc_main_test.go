// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider_test

import (
	"log"
	"os"
	"testing"
)

// TestMain makes sure the platform has an onboarded NSX Manager before any
// acceptance test runs (see testAccEnsureNSXSite). It does nothing unless TF_ACC
// is set, so the unit tests never reach for a platform. A failure is logged, not
// fatal: the tests that need the site then fail with their own message, and the
// ones that do not still run.
func TestMain(m *testing.M) {
	if os.Getenv("TF_ACC") != "" {
		if err := testAccEnsureNSXSite(); err != nil {
			log.Printf("WARNING: acceptance prerequisite failed, tests that need an onboarded NSX Manager will fail: %s", err)
		}
	}
	os.Exit(m.Run())
}
