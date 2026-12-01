// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const testUnitIntelligenceName = "ssp_intelligence_config.test"

func testUnitIntelligenceConfig(host string, advanced *bool) string {
	attr := ""
	if advanced != nil {
		attr = fmt.Sprintf("\n  enable_advanced_features = %t\n", *advanced)
	}
	return testUnitRuntimeProviderConfig(host) + `
resource "ssp_intelligence_config" "test" {` + attr + `}
`
}

func boolRef(b bool) *bool { return &b }

// Omitted enable_advanced_features applies the default false; true and false are in-place updates.
func TestUnitIntelligenceConfigResource_Lifecycle(t *testing.T) {
	srv := newLcmConfigMock(t, "intelligence", map[string]any{"enable_advanced_features": false})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testUnitIntelligenceConfig(srv.URL, nil),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(testUnitIntelligenceName, "id", "singleton"),
					resource.TestCheckResourceAttr(testUnitIntelligenceName, "enable_advanced_features", "false"),
					resource.TestCheckResourceAttr(testUnitIntelligenceName, "revision", "1"),
					resource.TestCheckResourceAttr(testUnitIntelligenceName, "config_status", "DEPLOYMENT_REQUIRED"),
					resource.TestCheckResourceAttrSet(testUnitIntelligenceName, "config_message"),
				),
			},
			{Config: testUnitIntelligenceConfig(srv.URL, nil), PlanOnly: true},
			{
				Config: testUnitIntelligenceConfig(srv.URL, boolRef(true)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testUnitIntelligenceName, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(testUnitIntelligenceName, "enable_advanced_features", "true"),
			},
			{Config: testUnitIntelligenceConfig(srv.URL, boolRef(true)), PlanOnly: true},
			{
				Config: testUnitIntelligenceConfig(srv.URL, boolRef(false)),
				Check:  resource.TestCheckResourceAttr(testUnitIntelligenceName, "enable_advanced_features", "false"),
			},
			{
				ResourceName:      testUnitIntelligenceName,
				ImportState:       true,
				ImportStateId:     "singleton",
				ImportStateVerify: true,
			},
		},
	})
}

// The mock rejects a PUT whose _revision is missing (428) or stale (412), so this also
// proves the provider sends the revision currently on the backend after an out-of-band change.
func TestUnitIntelligenceConfigResource_StaleRevision(t *testing.T) {
	srv := newLcmConfigMock(t, "intelligence", map[string]any{"enable_advanced_features": false})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: testUnitIntelligenceConfig(srv.URL, boolRef(false))},
			{
				PreConfig: srv.bumpRevision,
				Config:    testUnitIntelligenceConfig(srv.URL, boolRef(true)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(testUnitIntelligenceName, "enable_advanced_features", "true"),
					func(*terraform.State) error {
						if got := srv.lastPut()["enable_advanced_features"]; got != true {
							return fmt.Errorf("PUT sent enable_advanced_features=%v, want true", got)
						}
						return nil
					},
				),
			},
		},
	})
}
