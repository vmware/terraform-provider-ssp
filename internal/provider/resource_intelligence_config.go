// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/vmware/terraform-provider-ssp/internal/provider/client"
)

var _ resource.Resource = &IntelligenceConfigResource{}
var _ resource.ResourceWithImportState = &IntelligenceConfigResource{}

func NewIntelligenceConfigResource() resource.Resource {
	return &IntelligenceConfigResource{}
}

// IntelligenceConfigResource manages the singleton Security Intelligence pre-deployment configuration.
type IntelligenceConfigResource struct {
	client *client.Client
}

type IntelligenceConfigResourceModel struct {
	ID                     types.String `tfsdk:"id"`
	EnableAdvancedFeatures types.Bool   `tfsdk:"enable_advanced_features"`
	Revision               types.Int64  `tfsdk:"revision"`
	ConfigStatus           types.String `tfsdk:"config_status"`
	ConfigMessage          types.String `tfsdk:"config_message"`
}

func (r *IntelligenceConfigResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_intelligence_config"
}

func (r *IntelligenceConfigResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the pre-deployment configuration for the **Security Intelligence** feature (`INTELLIGENCE`) on the SSP platform.\n\n" +
			"The platform applies the configuration when the `INTELLIGENCE` `ssp_feature` is deployed, so apply this resource before it.\n\n" +
			"This is a singleton resource — use `terraform import ssp_intelligence_config.this singleton` to adopt an existing configuration.\n\n" +
			"Corresponds to `GET/PUT /ssp/lcm/intelligence/config`.",

		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Always `singleton` for this resource.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"enable_advanced_features": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Enables the advanced features of Security Intelligence. This may require adding worker nodes to the SSP platform. Defaults to `false`.",
			},
			"revision": schema.Int64Attribute{
				Computed:            true,
				MarkdownDescription: "Revision number maintained by the SSP backend.",
			},
			"config_status": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Configuration status from the platform. One of `NOT_CONFIGURED`, `DEPLOYMENT_REQUIRED`, or `CONFIGURATION_APPLIED`.",
			},
			"config_message": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Informational message accompanying `config_status`.",
			},
		},
	}
}

// readIntelligenceConfigStatus fetches GET /ssp/lcm/intelligence/config/status and populates
// config_status/config_message. Reuses client.CloudConnectorConfigurationStatus
// since the sibling config resources' status responses have the identical
// {status, message} shape.
func (r *IntelligenceConfigResource) readIntelligenceConfigStatus(ctx context.Context, data *IntelligenceConfigResourceModel) error {
	var status client.CloudConnectorConfigurationStatus
	if _, err := r.client.Get(ctx, "/ssp/lcm/intelligence/config/status", &status); err != nil {
		return err
	}
	data.ConfigStatus = types.StringValue(status.Status)
	data.ConfigMessage = types.StringValue(status.Message)
	return nil
}

func (r *IntelligenceConfigResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, err := GetClientFromProviderData(req.ProviderData)
	if err != nil {
		resp.Diagnostics.AddError("Unexpected provider data type", err.Error())
		return
	}
	r.client = c
}

func (r *IntelligenceConfigResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data IntelligenceConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The revision-fetch-then-PUT sequence below races with any other SSP LCM
	// lifecycle action (feature/site/upgrade/backup/restore); serialize with them.
	lcmMu.Lock()
	defer lcmMu.Unlock()

	// Fetch the current revision first to satisfy the backend's optimistic-locking
	// check on PUT — without it the PUT is silently ignored and the value never changes.
	var current client.IntelligenceConfiguration
	if _, err := r.client.Get(ctx, "/ssp/lcm/intelligence/config", &current); err != nil {
		resp.Diagnostics.AddError("Error reading current Security Intelligence configuration", err.Error())
		return
	}

	payload := client.IntelligenceConfiguration{
		Revision:               current.Revision,
		EnableAdvancedFeatures: data.EnableAdvancedFeatures.ValueBool(),
	}

	if _, err := r.client.Put(ctx, "/ssp/lcm/intelligence/config", payload, nil); err != nil {
		resp.Diagnostics.AddError("Error setting Security Intelligence configuration", err.Error())
		return
	}

	// The PUT may be accepted (202) before the change is reflected on GET; re-read
	// the config rather than trusting the PUT response body, mirroring the proven
	// pattern in resource_cloud_connector_config.go.
	var out client.IntelligenceConfiguration
	if _, err := r.client.Get(ctx, "/ssp/lcm/intelligence/config", &out); err != nil {
		resp.Diagnostics.AddError("Error reading Security Intelligence configuration after update", err.Error())
		return
	}

	data.ID = types.StringValue("singleton")
	data.EnableAdvancedFeatures = types.BoolValue(out.EnableAdvancedFeatures)
	data.Revision = types.Int64Value(int64(out.Revision))
	if err := r.readIntelligenceConfigStatus(ctx, &data); err != nil {
		resp.Diagnostics.AddError("Error reading Security Intelligence configuration status", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *IntelligenceConfigResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data IntelligenceConfigResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var out client.IntelligenceConfiguration
	status, err := r.client.Get(ctx, "/ssp/lcm/intelligence/config", &out)
	if status == 404 {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading Security Intelligence configuration", err.Error())
		return
	}

	data.ID = types.StringValue("singleton")
	data.EnableAdvancedFeatures = types.BoolValue(out.EnableAdvancedFeatures)
	data.Revision = types.Int64Value(int64(out.Revision))
	if err := r.readIntelligenceConfigStatus(ctx, &data); err != nil {
		resp.Diagnostics.AddError("Error reading Security Intelligence configuration status", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *IntelligenceConfigResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan IntelligenceConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Serialize with other SSP LCM lifecycle actions (feature/site/upgrade/backup/restore).
	lcmMu.Lock()
	defer lcmMu.Unlock()

	// Fetch the current revision fresh (like Create does) rather than trusting the
	// last-known Terraform state revision, which can be stale if the config changed
	// out-of-band since the last Read -- a stale revision causes the backend's
	// optimistic-locking check to reject this PUT.
	var current client.IntelligenceConfiguration
	if _, err := r.client.Get(ctx, "/ssp/lcm/intelligence/config", &current); err != nil {
		resp.Diagnostics.AddError("Error reading current Security Intelligence configuration", err.Error())
		return
	}

	payload := client.IntelligenceConfiguration{
		Revision:               current.Revision,
		EnableAdvancedFeatures: plan.EnableAdvancedFeatures.ValueBool(),
	}

	if _, err := r.client.Put(ctx, "/ssp/lcm/intelligence/config", payload, nil); err != nil {
		resp.Diagnostics.AddError("Error updating Security Intelligence configuration", err.Error())
		return
	}

	var out client.IntelligenceConfiguration
	if _, err := r.client.Get(ctx, "/ssp/lcm/intelligence/config", &out); err != nil {
		resp.Diagnostics.AddError("Error reading Security Intelligence configuration after update", err.Error())
		return
	}

	plan.ID = types.StringValue("singleton")
	plan.EnableAdvancedFeatures = types.BoolValue(out.EnableAdvancedFeatures)
	plan.Revision = types.Int64Value(int64(out.Revision))
	if err := r.readIntelligenceConfigStatus(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("Error reading Security Intelligence configuration status", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *IntelligenceConfigResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	// Singleton configuration remains on backend with default settings.
}

func (r *IntelligenceConfigResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), "singleton")...)
}
