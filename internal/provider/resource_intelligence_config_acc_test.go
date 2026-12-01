// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

const testAccIntelligenceName = "ssp_intelligence_config.test"

func testAccIntelligenceConfig(advanced bool) string {
	return fmt.Sprintf(`
resource "ssp_intelligence_config" "test" {
  enable_advanced_features = %t
}
`, advanced)
}

const testAccIntelligenceOmittedConfig = `
resource "ssp_intelligence_config" "test" {}
`

// The config is a persistent platform setting with no DELETE API, so destroy is a no-op
// and the test ends on the default (false) rather than leaving advanced features on.
func TestAccIntelligenceConfigResource(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccSSPRuntimePreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and read, with the attribute omitted: the default false applies.
			{
				Config: testAccIntelligenceOmittedConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(testAccIntelligenceName, "id", "singleton"),
					resource.TestCheckResourceAttr(testAccIntelligenceName, "enable_advanced_features", "false"),
					resource.TestCheckResourceAttrSet(testAccIntelligenceName, "revision"),
					resource.TestCheckResourceAttrSet(testAccIntelligenceName, "config_status"),
				),
			},
			{Config: testAccIntelligenceOmittedConfig, PlanOnly: true},
			// false -> true -> false are in-place updates.
			{
				Config: testAccIntelligenceConfig(true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntelligenceName, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(testAccIntelligenceName, "enable_advanced_features", "true"),
			},
			{Config: testAccIntelligenceConfig(true), PlanOnly: true},
			// Import.
			{
				ResourceName:      testAccIntelligenceName,
				ImportState:       true,
				ImportStateId:     "singleton",
				ImportStateVerify: true,
			},
			// Back to the default.
			{
				Config: testAccIntelligenceConfig(false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(testAccIntelligenceName, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(testAccIntelligenceName, "enable_advanced_features", "false"),
			},
			{Config: testAccIntelligenceConfig(false), PlanOnly: true},
		},
	})
}
