// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestAccSiteFeatureWorkflow runs the site and feature tests as one ordered
// workflow, because each leaves the platform in the state the other needs:
//
//  1. Site*: offboards the NSX Manager for the test and onboards it again at the
//     end. The platform refuses to offboard a site while features are deployed,
//     so the feature must be NOT_DEPLOYED first.
//  2. SiteOnboarded: the site tests offboard a manager they onboarded
//     themselves, so this step onboards it again if needed (a no-op when it is
//     onboarded).
//  3. Feature*: deploying a feature runs the "NSX Manager Onboard Validation"
//     pre-check, so the site must be onboarded by then.
//
// Onboarding a site makes the platform start an automatic backup. Every step
// waits for a running backup before it starts, and the workflow ends by waiting
// for the last one: the standalone configuration tests that run afterwards do
// not wait themselves and would otherwise be refused while it runs.
// Run one step with, for example, -run 'TestAccSiteFeatureWorkflow/Feature'.
func TestAccSiteFeatureWorkflow(t *testing.T) {
	testAccRunWorkflow(t, []testAccWorkflowStep{
		{"FeatureUndeployed", testAccRequireFeatureUndeployed},

		{"Site", testAccSiteResource},
		{"Site_InvalidArguments", testAccSiteResource_InvalidArguments},
		{"Site_InvalidCertificate", testAccSiteResource_InvalidCertificate},
		{"Site_Prepare", testAccSiteResource_Prepare},
		{"SiteDataSource", testAccSiteDataSource},

		{"SiteOnboarded", func(t *testing.T) {
			if err := testAccEnsureNSXSite(); err != nil {
				t.Fatal(err)
			}
		}},

		{"Feature", testAccFeatureResource},
		{"Feature_InvalidFeature", testAccFeatureResource_InvalidFeature},

		{"BackupIdle", func(t *testing.T) { testAccWaitNoBackupInProgress(t) }},
	})
}

// testAccRequireFeatureUndeployed fails the workflow early, with the platform's
// own status, when the feature under test is deployed: the site tests would
// otherwise fail at the offboarding step, and the feature test at its first
// deploy.
func testAccRequireFeatureUndeployed(t *testing.T) {
	t.Helper()

	feature := testAccFeatureSetup(t)
	status, body, err := testAccDoAPI(http.MethodGet, "/ssp/lcm/features/"+feature+"/status", nil)
	if err != nil {
		t.Fatalf("read the status of feature %s: %s", feature, err)
	}
	if status == http.StatusNotFound {
		return // never deployed
	}

	var out struct {
		OverallStatus string `json:"overall_status"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode the status of feature %s (HTTP %d): %s: %s", feature, status, err, body)
	}
	if out.OverallStatus != "NOT_DEPLOYED" {
		t.Fatalf("feature %s is %s, not NOT_DEPLOYED; undeploy it first, the platform refuses to offboard a site while features are deployed",
			feature, out.OverallStatus)
	}
}
