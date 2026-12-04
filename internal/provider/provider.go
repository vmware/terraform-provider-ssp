// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/vmware/terraform-provider-ssp/internal/provider/client"
)

var _ provider.Provider = &SspProvider{}
var _ provider.ProviderWithFunctions = &SspProvider{}

// SspProvider defines the provider implementation.
type SspProvider struct {
	version string
}

// SspProviderModel describes the provider data model.
type SspProviderModel struct {
	Host              types.String `tfsdk:"host"`
	Username          types.String `tfsdk:"username"`
	Password          types.String `tfsdk:"password"`
	Insecure          types.Bool   `tfsdk:"insecure"`
	CACertificate     types.String `tfsdk:"ca_certificate"`
	CACertificateFile types.String `tfsdk:"ca_certificate_file"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &SspProvider{
			version: version,
		}
	}
}

func (p *SspProvider) Metadata(ctx context.Context, req provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "ssp"
	resp.Version = p.version
}

func (p *SspProvider) Schema(ctx context.Context, req provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: `The **SSP** (Security Services Platform) provider manages deployed SSP cluster instances:
site onboarding, vertical security feature activation, backup/restore, telemetry, and certificates.

For Day-0/Day-1 SSPI appliance workflows (vCenter provider registration, package management, cluster
provisioning, scaling), see the companion ` + "`terraform-provider-sspi`" + ` provider.`,
		Attributes: map[string]schema.Attribute{
			"host": schema.StringAttribute{
				MarkdownDescription: "Base HTTPS URL of the deployed SSP platform (e.g. `https://ssp.example.com`). " +
					"May also be set via the `SSP_HOST` environment variable.",
				Optional: true,
			},
			"username": schema.StringAttribute{
				MarkdownDescription: "SSP username. Must hold the `enterprise_admin` role — nearly every " +
					"write operation across `ssp_*` resources requires it (alone, or paired with `auditor`); " +
					"an `auditor`-only or `security_op`-only account can read via `data.ssp_*` data sources " +
					"but will fail with an HTTP 403 on the first resource write. " +
					"May also be set via the `SSP_USERNAME` environment variable.",
				Optional: true,
			},
			"password": schema.StringAttribute{
				MarkdownDescription: "SSP enterprise admin password. " +
					"May also be set via the `SSP_PASSWORD` environment variable.",
				Optional:  true,
				Sensitive: true,
			},
			"insecure": schema.BoolAttribute{
				MarkdownDescription: "When `true`, TLS certificate verification for the SSP cluster is skipped, " +
					"which exposes the credentials to man-in-the-middle attacks; a warning is emitted. " +
					"Prefer `ca_certificate` or `ca_certificate_file`. Cannot be combined with them. " +
					"May also be set via the `SSP_INSECURE` environment variable. Defaults to `false`.",
				Optional: true,
			},
			"ca_certificate": schema.StringAttribute{
				MarkdownDescription: "PEM-encoded CA certificate (or the appliance's own self-signed certificate, to " +
					"pin it) used instead of the system roots to verify the SSP cluster. " +
					"Conflicts with `ca_certificate_file`.",
				Optional: true,
			},
			"ca_certificate_file": schema.StringAttribute{
				MarkdownDescription: "Path to a PEM file holding the CA certificate used to verify the SSP cluster. " +
					"May also be set via the `SSP_CA_CERT_FILE` environment variable. " +
					"Conflicts with `ca_certificate`.",
				Optional: true,
			},
		},
	}
}

func (p *SspProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data SspProviderModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	clients := &ClientData{}

	runtimeHost := os.Getenv("SSP_HOST")
	if !data.Host.IsNull() && !data.Host.IsUnknown() {
		runtimeHost = data.Host.ValueString()
	}
	runtimeUsername := os.Getenv("SSP_USERNAME")
	if !data.Username.IsNull() && !data.Username.IsUnknown() {
		runtimeUsername = data.Username.ValueString()
	}
	runtimePassword := os.Getenv("SSP_PASSWORD")
	if !data.Password.IsNull() && !data.Password.IsUnknown() {
		runtimePassword = data.Password.ValueString()
	}
	runtimeInsecure := false
	if !data.Insecure.IsNull() && !data.Insecure.IsUnknown() {
		runtimeInsecure = data.Insecure.ValueBool()
	} else if os.Getenv("SSP_INSECURE") == "true" {
		runtimeInsecure = true
	}

	runtimeHost = client.NormalizeHost(runtimeHost)
	if err := client.ValidateHost(runtimeHost); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("host"), "Insecure SSP host", err.Error())
		return
	}

	caPEM, err := resolveCACertificate(data)
	if err != nil {
		resp.Diagnostics.AddError("Invalid SSP CA certificate", err.Error())
		return
	}
	if len(caPEM) > 0 && runtimeInsecure {
		resp.Diagnostics.AddError("Conflicting TLS settings",
			"\"insecure\" cannot be combined with \"ca_certificate\"/\"ca_certificate_file\"; remove one of them.")
		return
	}
	if runtimeInsecure {
		resp.Diagnostics.AddWarning("TLS certificate verification disabled",
			"\"insecure\" is true, so the SSP server certificate is not verified and the credentials can be "+
				"intercepted. Set \"ca_certificate\" or \"ca_certificate_file\" to trust your certificate instead.")
	}

	clients.RuntimeCACert = caPEM
	clients.RuntimeHost = runtimeHost
	clients.RuntimeUsername = runtimeUsername
	clients.RuntimePassword = runtimePassword
	clients.RuntimeInsecure = runtimeInsecure

	resp.DataSourceData = clients
	resp.ResourceData = clients
}

// resolveCACertificate returns the PEM from ca_certificate, ca_certificate_file
// or SSP_CA_CERT_FILE (in that order of precedence), or nil if none is set.
func resolveCACertificate(data SspProviderModel) ([]byte, error) {
	pem := !data.CACertificate.IsNull() && !data.CACertificate.IsUnknown() && data.CACertificate.ValueString() != ""
	file := os.Getenv("SSP_CA_CERT_FILE")
	if !data.CACertificateFile.IsNull() && !data.CACertificateFile.IsUnknown() {
		file = data.CACertificateFile.ValueString()
	}
	if pem && !data.CACertificateFile.IsNull() && !data.CACertificateFile.IsUnknown() {
		return nil, fmt.Errorf("\"ca_certificate\" and \"ca_certificate_file\" are mutually exclusive")
	}
	if pem {
		return []byte(data.CACertificate.ValueString()), nil
	}
	if file == "" {
		return nil, nil
	}
	b, err := os.ReadFile(file) //nolint:gosec // operator-supplied path
	if err != nil {
		return nil, fmt.Errorf("reading CA certificate file: %w", err)
	}
	return b, nil
}

// TODO(acceptance-test backlog): the following resources have unit test
// coverage only, no TestAcc* lifecycle coverage against a live SSP
// cluster: ssp_backup, ssp_backup_config, ssp_malware_prevention_config,
// ssp_readiness, ssp_recurring_backup_config, ssp_restore. Same for 9 of
// the 10 data sources (all except data.ssp_site): data.ssp_backup_status,
// data.ssp_feature, data.ssp_feature_health, data.ssp_licenses,
// data.ssp_platform_status, data.ssp_sensors, data.ssp_sites,
// data.ssp_upgrade_available_versions, data.ssp_upgrade_history.
// Deliberately deferred (framework-only scope), tracked here rather than
// silently forgotten. Add a sweeper (see nsxt's Sweep* pattern) before any
// of these gain real create/destroy lifecycle tests, so a failed run
// doesn't leak objects in the shared lab.
func (p *SspProvider) Resources(ctx context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewReadinessResource,
		NewTelemetryConfigResource,
		NewBackupConfigResource,
		NewRecurringBackupConfigResource,
		NewBackupResource,
		NewRestoreResource,
		NewUpgradeCoordinatorConfigResource,
		NewUpgradeResource,
		NewSiteResource,
		NewSensorRegistrationTokenResource,
		NewFeatureResource,
		NewMalwarePreventionConfigResource,
		NewCloudConnectorConfigResource,
		NewNdrConfigResource,
		NewIntelligenceConfigResource,
		// Certificate import, Ingress CSR generation, CA bundle import, and support
		// bundle generation/download are intentionally NOT implemented: none of
		// apis/ssp_public_apis.yaml exposes a certificate/CSR/CA-bundle import
		// capability (the only /ssp/trust/* path is trust-rollout-status, a
		// read-only status endpoint), and the only "/ssp/bundles*" paths belong to
		// the unrelated security-content Mega Bundle upload API
		// (UploadMegaBundle/ListMegaBundle/GetMegaBundle/DeleteMegaBundle), not a
		// diagnostic/support-bundle capability. There is currently no real backend
		// for these four resource types, so no resource_*.go files exist for them
		// today -- add them only once the corresponding public API is published.
	}
}

func (p *SspProvider) DataSources(ctx context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewPlatformStatusDataSource,
		NewFeatureHealthDataSource,
		NewSitesDataSource,
		NewSiteDataSource,
		NewLicensesDataSource,
		NewSensorsDataSource,
		NewBackupStatusDataSource,
		NewFeatureDataSource,
		NewUpgradeAvailableVersionsDataSource,
		NewUpgradeHistoryDataSource,
	}
}

func (p *SspProvider) Functions(ctx context.Context) []func() function.Function {
	return []func() function.Function{}
}
