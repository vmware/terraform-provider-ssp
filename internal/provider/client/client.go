// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

// Package client provides an HTTP client for the SSP REST API.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"
	"golang.org/x/net/proxy"
)

// defaultPollInterval and defaultPollTimeout are vars, not consts, so unit
// tests in this package can temporarily shrink them (save/restore) to
// exercise the multi-iteration polling loop and deadline logic below in
// milliseconds instead of the real 15s/90min production values.
var (
	defaultPollInterval = 15 * time.Second
	defaultPollTimeout  = 90 * time.Minute

	// sspAPIReadyPollInterval is WaitForSSPAPIReady's own retry interval
	// (30s in production), kept separate from defaultPollInterval since its
	// caller (ssp_readiness) supplies its own timeout rather than using
	// defaultPollTimeout. Also a var, not a const, so unit tests can shrink it.
	sspAPIReadyPollInterval = 30 * time.Second
)

// Client is an authenticated HTTP client for the SSP API.
type Client struct {
	host       string
	username   string
	password   string
	httpClient *http.Client
}

// NewClient creates a new SSP API client that verifies the server certificate
// against the system roots, or skips verification when insecure is true.
func NewClient(host, username, password string, insecure bool) *Client {
	c, _ := NewClientWithCA(host, username, password, insecure, nil)
	return c
}

// NewClientWithCA is like NewClient but, when caPEM is non-empty, trusts only
// the PEM-encoded certificate(s) in it instead of the system roots. Pass the
// appliance's own (self-signed) certificate to pin it. caPEM and insecure are
// mutually exclusive.
func NewClientWithCA(host, username, password string, insecure bool, caPEM []byte) (*Client, error) {
	tlsCfg := &tls.Config{InsecureSkipVerify: insecure, MinVersion: tls.VersionTLS12} //nolint:gosec
	if len(caPEM) > 0 {
		if insecure {
			return nil, fmt.Errorf("a CA certificate cannot be combined with insecure = true")
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("CA certificate contains no valid PEM-encoded certificate")
		}
		tlsCfg.RootCAs = pool
	}
	transport := newTransport(host, tlsCfg)
	return &Client{
		host:     host,
		username: username,
		password: password,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   60 * time.Second,
		},
	}, nil
}

// ValidateHost rejects a plaintext http:// host, which would send the
// credentials unencrypted. A host without a scheme is left to the caller.
func ValidateHost(host string) error {
	if strings.HasPrefix(strings.ToLower(host), "http://") {
		return fmt.Errorf("invalid SSP host %q: http:// is not allowed because credentials would be sent unencrypted; use https://", host)
	}
	return nil
}

// NormalizeHost prepends https:// to a host given without a scheme.
func NormalizeHost(host string) string {
	if host != "" && !strings.Contains(host, "://") {
		return "https://" + host
	}
	return host
}

// newTransport builds the HTTP transport. Proxy settings are read from the
// environment on every call (http.ProxyFromEnvironment caches them for the
// whole process):
//   - HTTPS_PROXY / HTTP_PROXY / NO_PROXY tunnel https:// hosts via CONNECT;
//     the proxy URL may be http://, https://, socks5:// or socks5h://.
//   - ALL_PROXY (e.g. socks5h://) is honoured only when HTTPS_PROXY is unset.
//     With both set, the proxy itself would be dialled through the ALL_PROXY
//     dialer, i.e. proxy-over-proxy, and the connect fails.
//   - Loopback hosts are never proxied.
func newTransport(host string, tlsCfg *tls.Config) *http.Transport {
	t := &http.Transport{TLSClientConfig: tlsCfg}
	if isLoopbackHost(host) {
		return t
	}
	cfg := httpproxy.FromEnvironment()
	proxyFor := cfg.ProxyFunc()
	t.Proxy = func(r *http.Request) (*url.URL, error) { return proxyFor(r.URL) }
	if cfg.HTTPSProxy == "" {
		if cd, ok := proxy.FromEnvironment().(proxy.ContextDialer); ok {
			t.DialContext = cd.DialContext
		}
	}
	return t
}

// isLoopbackHost reports whether host (a URL or bare host) points at the local
// machine, where the proxy must be bypassed.
func isLoopbackHost(host string) bool {
	u, err := url.Parse(NormalizeHost(host))
	if err != nil {
		return false
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// ── Shared API response types ──────────────────────────────────────────────────

// AsyncApiResponse is returned by async (202) API calls.
type AsyncApiResponse struct {
	ID        string `json:"id"`
	StatusURL string `json:"status_url"`
}

// ── Telemetry ──────────────────────────────────────────────────────────────────

// TelemetryConfig represents the SSP CEIP / telemetry settings.
type TelemetryConfig struct {
	ID                           string             `json:"id,omitempty"`
	Revision                     int                `json:"_revision"`
	CeipAcceptance               bool               `json:"ceip_acceptance"`
	TelemetryAgreementDisplayed  bool               `json:"telemetry_agreement_displayed"`
	TelemetryCollectorInstanceID string             `json:"telemetry_collector_instance_id,omitempty"`
	TelemetrySchedule            *TelemetrySchedule `json:"telemetry_schedule,omitempty"`
}

// TelemetrySchedule defines when telemetry data is uploaded.
type TelemetrySchedule struct {
	FrequencyType string `json:"frequency_type,omitempty"`
	// HourOfDay and Minutes must not be omitempty: 0 is a valid value (midnight /
	// top of the hour) and omitting it makes the API fall back to its default
	// hour of 2.
	HourOfDay int `json:"hour_of_day"`
	Minutes   int `json:"minutes"`
	// DayOfWeek and DayOfMonth are only meaningful for WEEKLY and MONTHLY schedules
	// respectively; the API omits them from responses otherwise.
	DayOfWeek  string `json:"day_of_week,omitempty"`
	DayOfMonth int    `json:"day_of_month,omitempty"`
}

// ── Backup ─────────────────────────────────────────────────────────────────────

// BackupConfig represents the SFTP remote backup target.
type BackupConfig struct {
	ID             string `json:"id,omitempty"`
	Revision       int    `json:"_revision"`
	ServerAddress  string `json:"server_address"`
	Protocol       string `json:"protocol"`
	Port           int    `json:"port"`
	Username       string `json:"username"`
	SSHPublicKey   string `json:"ssh_public_key"`
	BackupLocation string `json:"backup_location"`
	Password       string `json:"password,omitempty"`
	Passphrase     string `json:"passphrase,omitempty"`
}

// RecurringBackupConfig represents the automated backup schedule.
type RecurringBackupConfig struct {
	ID                     string                  `json:"id,omitempty"`
	Revision               int                     `json:"_revision"`
	Enabled                bool                    `json:"enabled"`
	BackupType             string                  `json:"backup_type"`
	BackupScheduleType     string                  `json:"backup_schedule_type"`
	BackupScheduleWeekly   *WeeklyBackupSchedule   `json:"backup_schedule_weekly,omitempty"`
	BackupScheduleInterval *IntervalBackupSchedule `json:"backup_schedule_interval,omitempty"`
}

// WeeklyBackupSchedule defines days/times for WEEKLY schedules.
type WeeklyBackupSchedule struct {
	DaysOfWeek  []string `json:"days_of_week"`
	HourOfDay   int      `json:"hour_of_day"`
	MinuteOfDay int      `json:"minute_of_day"`
}

// IntervalBackupSchedule defines hours between runs for INTERVAL schedules.
type IntervalBackupSchedule struct {
	HoursBetweenBackups int `json:"hours_between_backups"`
}

// BackupStatusList is the paginated response for GET /ssp/backup/status.
type BackupStatusList struct {
	// The API names this field "result" (singular), unlike most list responses.
	Result           []BackupStatus `json:"result"`
	TotalResultCount int            `json:"total_result_count"`
}

// BackupStatus summarises a single backup job.
type BackupStatus struct {
	ID                string   `json:"id"`
	Status            string   `json:"status"`
	BackupType        string   `json:"backup_type"`
	BackupTriggerType string   `json:"backup_trigger_type,omitempty"`
	BackupStartTime   int64    `json:"backup_start_time,omitempty"`
	BackupEndTime     int64    `json:"backup_end_time,omitempty"`
	Progress          int      `json:"progress,omitempty"`
	ProgressMessage   string   `json:"progress_message,omitempty"`
	Version           string   `json:"version,omitempty"`
	FileSize          int64    `json:"file_size,omitempty"`
	ErrorMessages     []string `json:"error_messages,omitempty"`
	NoOfEntities      int      `json:"no_of_entities,omitempty"`
}

// BackupRequest represents a request to trigger an on-demand backup.
type BackupRequest struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	BackupType  string `json:"backup_type"`
	Action      string `json:"action"`
}

// RestoreRequest represents a request to trigger a restore operation.
type RestoreRequest struct {
	ID           string `json:"id,omitempty"`
	Name         string `json:"name,omitempty"`
	Description  string `json:"description,omitempty"`
	BackupID     string `json:"backup_id"`
	ForceRestore bool   `json:"force_restore,omitempty"`
	Action       string `json:"action"`
}

// RestoreStatus represents the status of a restore operation.
type RestoreStatus struct {
	ID              string   `json:"id"`
	BackupID        string   `json:"backup_id,omitempty"`
	Status          string   `json:"status"`
	Progress        int      `json:"progress,omitempty"`
	ProgressMessage string   `json:"progress_message,omitempty"`
	ErrorMessages   []string `json:"error_messages,omitempty"`
	NoOfEntities    int      `json:"no_of_entities,omitempty"`
}

// ── Sites ──────────────────────────────────────────────────────────────────────

// Site is the top-level site object sent to POST/PUT and received from GET.
type Site struct {
	ID                 string          `json:"id,omitempty"`
	Revision           int             `json:"_revision"`
	SiteType           string          `json:"site_type"`
	SiteName           string          `json:"site_name,omitempty"`
	DesiredState       string          `json:"desired_state,omitempty"`
	CurrentState       string          `json:"current_state,omitempty"`
	SiteConnectionInfo *SiteConnection `json:"site_connection_info,omitempty"`
	// Status fields (NSX specific)
	Status *NsxSiteStatus `json:"status,omitempty"`
}

// SiteConnection holds the connection parameters for a site.
// Supports DYNAMIC (hostname) and STATIC (host_addresses) modes.
type SiteConnection struct {
	ConnectionType string   `json:"connection_type"`
	Hostname       string   `json:"hostname,omitempty"`
	HostAddresses  []string `json:"host_addresses,omitempty"`
	Username       string   `json:"username,omitempty"`
	Password       string   `json:"password,omitempty"`
	Certificate    string   `json:"certificate,omitempty"`
}

// UserCredentials is required by the DELETE /ssp/sites/{id} body.
type UserCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// NsxSiteStatus holds the read-only runtime status of an NSX Manager site.
type NsxSiteStatus struct {
	ConnectionStatus string `json:"connection_status,omitempty"`
	ClusterStatus    string `json:"cluster_status,omitempty"`
	NsxClusterID     string `json:"nsx_cluster_id,omitempty"`
	NsxVersion       string `json:"nsx_version,omitempty"`
	// ConfigurationStatus carries the site readiness (READY, NOT_READY, ...);
	// current_state at the top level of the site is not returned by every build.
	ConfigurationStatus *SiteConfigurationStatus `json:"configuration_status,omitempty"`
}

// SiteConfigurationStatus is the nested readiness block of a site.
type SiteConfigurationStatus struct {
	CurrentStatus      string              `json:"current_status,omitempty"`
	SitePrecheckStatus *SitePrecheckStatus `json:"site_precheck_status,omitempty"`
}

// SitePrecheckStatus holds the results of the last ONBOARD or OFFBOARD prechecks.
type SitePrecheckStatus struct {
	Phase string `json:"site_precheck_phase,omitempty"`
	// State is the overall result: PASSED, PASSED_WITH_WARNINGS, FAILED,
	// MIGRATION_REQUIRED, IN_PROGRESS or NOT_RUN.
	State   string            `json:"site_precheck_state,omitempty"`
	Results []SitePrecheckRun `json:"site_precheck_results,omitempty"`
}

// SitePrecheckRun is the result of one precheck.
type SitePrecheckRun struct {
	Name    string `json:"precheck_name,omitempty"`
	Message string `json:"precheck_message,omitempty"`
	Status  string `json:"precheck_result_status,omitempty"`
	RunTime int64  `json:"precheck_last_run_time,omitempty"`
}

// SiteReadiness returns the readiness state of a site (READY, NOT_READY,
// ONBOARD_IN_PROGRESS, ...). It is the top-level current_state when present,
// otherwise status.configuration_status.current_status, and empty if neither is set.
func SiteReadiness(site *Site) string {
	if site.CurrentState != "" {
		return site.CurrentState
	}
	if site.Status != nil && site.Status.ConfigurationStatus != nil {
		return site.Status.ConfigurationStatus.CurrentStatus
	}
	return ""
}

// LatestSitePrecheckTime returns the newest precheck run time on the site (0 if none).
func LatestSitePrecheckTime(site *Site) int64 {
	var latest int64
	if site.Status != nil && site.Status.ConfigurationStatus != nil && site.Status.ConfigurationStatus.SitePrecheckStatus != nil {
		for _, r := range site.Status.ConfigurationStatus.SitePrecheckStatus.Results {
			if r.RunTime > latest {
				latest = r.RunTime
			}
		}
	}
	return latest
}

// failedOffboardPrechecks lists OFFBOARD prechecks that failed in a run newer than since.
func failedOffboardPrechecks(site *Site, since int64) []string {
	if site.Status == nil || site.Status.ConfigurationStatus == nil {
		return nil
	}
	ps := site.Status.ConfigurationStatus.SitePrecheckStatus
	if ps == nil || ps.Phase != "OFFBOARD" {
		return nil
	}
	var failed []string
	for _, r := range ps.Results {
		if r.Status == "FAILED" && r.RunTime > since {
			failed = append(failed, fmt.Sprintf("%s: %s", r.Name, r.Message))
		}
	}
	return failed
}

// SiteList is the response from GET /ssp/sites.
type SiteList struct {
	Sites            []Site `json:"sites"`
	TotalResultCount int    `json:"total_result_count"`
}

// ── Sensors ────────────────────────────────────────────────────────────────────

// SensorRegistrationToken is the request/response for sensor registration tokens.
type SensorRegistrationToken struct {
	ID                   string `json:"id,omitempty"`
	DisplayName          string `json:"display_name"`
	Description          string `json:"description,omitempty"`
	Passphrase           string `json:"passphrase,omitempty"`
	AllowedInstanceCount int    `json:"allowed_instance_count"`
	Status               string `json:"status,omitempty"`
	Expiration           int64  `json:"expiration,omitempty"`
	UsageCount           int    `json:"usage_count,omitempty"`
	NumberAvailable      int    `json:"number_available,omitempty"`
	RegistrationManifest string `json:"registration_manifest,omitempty"`
}

// SensorRegistrationTokenList is the paginated list of tokens.
type SensorRegistrationTokenList struct {
	Results          []SensorRegistrationToken `json:"results"`
	TotalResultCount int                       `json:"total_result_count"`
}

// Sensor represents a registered sensor appliance.
type Sensor struct {
	ID          string `json:"id,omitempty"`
	DisplayName string `json:"display_name"`
	Description string `json:"description,omitempty"`
	TokenID     string `json:"token_id,omitempty"`
	Certificate string `json:"certificate,omitempty"`
	PemEncoded  string `json:"pem_encoded,omitempty"`
	Algorithm   string `json:"algorithm,omitempty"`
	KeySize     int    `json:"key_size,omitempty"`
}

// SensorList is the paginated response for GET /sensors/appliances.
type SensorList struct {
	Results          []Sensor `json:"results"`
	TotalResultCount int      `json:"total_result_count"`
}

// ── Upgrade ────────────────────────────────────────────────────────────────────

// UpgradeRequest represents the body for POST /ssp/upgrade.
type UpgradeRequest struct {
	TargetVersion string `json:"target_version"`
	PreChecks     bool   `json:"pre_checks,omitempty"`
}

// UpgradeStatus holds the status of an ongoing or completed upgrade.
//
// GET /ssp/upgrade/status (SspUpgradeStatus) reports the live status under
// "overall_status" (OverallStatus below); GET /ssp/upgrade/history reports
// each historical attempt under "status" (Status below) — the two endpoints
// use different field names for a conceptually similar value, so both are
// kept here rather than merging into one field.
type UpgradeStatus struct {
	ID             string            `json:"id,omitempty"`
	Status         string            `json:"status,omitempty"`
	OverallStatus  string            `json:"overall_status,omitempty"`
	Progress       int               `json:"progress,omitempty"`
	CurrentStep    string            `json:"current_step,omitempty"`
	CurrentVersion string            `json:"current_version,omitempty"`
	TargetVersion  string            `json:"target_version,omitempty"`
	UpgradeSteps   []UpgradeStepInfo `json:"upgrade_steps,omitempty"`
	ErrorMessages  []string          `json:"error_messages,omitempty"`
	// PreChecksStatus is only present once pre-checks have run. While a
	// PRECHECKS_ONLY run is executing, the top-level OverallStatus stays
	// NOT_STARTED and only this field reports progress.
	PreChecksStatus *UpgradePreChecksStatus `json:"pre_checks_status,omitempty"`
}

// UpgradePreChecksStatus is SspUpgradeStatus.pre_checks_status.
type UpgradePreChecksStatus struct {
	OverallStatus string            `json:"overall_status,omitempty"`
	PreChecks     []UpgradePreCheck `json:"pre_checks,omitempty"`
}

// UpgradePreCheck is one entry of pre_checks_status.pre_checks.
type UpgradePreCheck struct {
	DisplayName string `json:"display_name,omitempty"`
	Status      string `json:"status,omitempty"`
	LastRunTime int64  `json:"last_run_time,omitempty"`
}

// PreChecksLastRun returns the newest last_run_time across all pre-checks, or 0
// if pre-checks have never run.
func (s *UpgradeStatus) PreChecksLastRun() int64 {
	if s.PreChecksStatus == nil {
		return 0
	}
	var latest int64
	for _, pc := range s.PreChecksStatus.PreChecks {
		if pc.LastRunTime > latest {
			latest = pc.LastRunTime
		}
	}
	return latest
}

// UpgradeStepInfo is a single entry of SspUpgradeStatus.upgrade_steps.
type UpgradeStepInfo struct {
	ID          string `json:"id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Status      string `json:"status,omitempty"`
}

// CurrentStepName returns the display name of the first in-progress upgrade
// step, or the last step in the list if none is currently running.
func (s *UpgradeStatus) CurrentStepName() string {
	for _, step := range s.UpgradeSteps {
		if step.Status == "IN_PROGRESS" {
			return step.DisplayName
		}
	}
	if n := len(s.UpgradeSteps); n > 0 {
		return s.UpgradeSteps[n-1].DisplayName
	}
	return ""
}

// StepProgressPercent returns the percentage of upgrade_steps in a terminal
// success state (SUCCESS or SUCCESS_WITH_WARNINGS).
func (s *UpgradeStatus) StepProgressPercent() int {
	if len(s.UpgradeSteps) == 0 {
		return 0
	}
	done := 0
	for _, step := range s.UpgradeSteps {
		if step.Status == "SUCCESS" || step.Status == "SUCCESS_WITH_WARNINGS" || step.Status == "SKIPPED" {
			done++
		}
	}
	return done * 100 / len(s.UpgradeSteps)
}

// AvailableVersionList is the response from GET /ssp/upgrade/available-versions.
type AvailableVersionList struct {
	// The API names the list "versions_for_upgrade".
	Versions []string `json:"versions_for_upgrade"`
}

// UpgradeHistoryList is the response from GET /ssp/upgrade/history.
type UpgradeHistoryList struct {
	Results []UpgradeStatus `json:"results"`
}

// ClusterStatus is the response from GET /ssp/cluster/monitor/platform/status.
type ClusterStatus struct {
	ClusterID          string       `json:"cluster_id,omitempty"`
	ClusterName        string       `json:"cluster_name,omitempty"`
	ProductVersion     string       `json:"product_version,omitempty"`
	NodeCount          int          `json:"node_count,omitempty"`
	FormFactor         string       `json:"form_factor,omitempty"`
	Health             string       `json:"health,omitempty"`
	MessageBusEndpoint string       `json:"message_bus_endpoint,omitempty"`
	K8sVersion         string       `json:"k8s_version,omitempty"`
	IngressURL         string       `json:"ingress_url,omitempty"`
	NetworkDataFlow    *NetworkData `json:"network_data_flow,omitempty"`
}

// NetworkData holds network transmit/receive/total rate statistics.
type NetworkData struct {
	Transmit float64 `json:"transmit,omitempty"`
	Receive  float64 `json:"receive,omitempty"`
	Total    float64 `json:"total,omitempty"`
}

// FeatureHealthResponse is the response from GET /ssp/cluster/monitor/feature/health.
type FeatureHealthResponse struct {
	// The overall platform health is returned as "status".
	OverallStatus string          `json:"status,omitempty"`
	Features      []FeatureHealth `json:"features,omitempty"`
}

// FeatureHealth holds health for one platform feature.
type FeatureHealth struct {
	Name   string `json:"name,omitempty"`
	Status string `json:"status,omitempty"`
}

// ── Licenses ──────────────────────────────────────────────────────────────────

// LicenseList is the response from GET /ssp/licenses.
type LicenseList struct {
	Results          []License `json:"results"`
	TotalResultCount int       `json:"total_result_count"`
}

// License holds the details of one SSP license.
type License struct {
	LicenseID                 string `json:"license_id,omitempty"`
	LicenseType               string `json:"license_type,omitempty"`
	ProductDisplayName        string `json:"product_display_name,omitempty"`
	ProductFamily             string `json:"product_family,omitempty"`
	Quantity                  int    `json:"quantity,omitempty"`
	UnitOfMeasure             string `json:"unit_of_measure,omitempty"`
	Source                    string `json:"source,omitempty"`
	SourceID                  string `json:"source_id,omitempty"`
	SkuCode                   string `json:"sku_code,omitempty"`
	ExpirationDate            int64  `json:"expiration_date,omitempty"`
	ExpiryDateWithGracePeriod int64  `json:"expiry_date_with_grace_period,omitempty"`
}

// NdrConfiguration is used for GET and PUT /ssp/lcm/ndr/config.
type NdrConfiguration struct {
	Revision    int  `json:"_revision"`
	DataSharing bool `json:"data_sharing"`
}

// IntelligenceConfiguration is used for GET and PUT /ssp/lcm/intelligence/config.
type IntelligenceConfiguration struct {
	Revision               int  `json:"_revision"`
	EnableAdvancedFeatures bool `json:"enable_advanced_features"`
}

// UpgradeCoordinatorConfiguration is used for GET and PUT
// /ssp/lcm/upgrade-coordinator/config. target_version must be set before the
// UPGRADE_COORDINATOR feature can be deployed.
type UpgradeCoordinatorConfiguration struct {
	Revision      int    `json:"_revision"`
	TargetVersion string `json:"target_version"`
}

// CloudConnectorConfiguration is used for GET and PUT
// /ssp/lcm/cloud-connector/config.
type CloudConnectorConfiguration struct {
	Revision     int    `json:"_revision"`
	FQDN         string `json:"fqdn"`
	Region       string `json:"region"`
	RegionName   string `json:"region_name"`
	Configurable *bool  `json:"configurable,omitempty"` // read-only
}

// CloudConnectorRegion describes a single available cloud region.
type CloudConnectorRegion struct {
	FQDN       string `json:"fqdn"`
	Region     string `json:"region"`
	RegionName string `json:"region_name"`
}

// AvailableCloudConnectorRegions is the response from
// GET /ssp/lcm/cloud-connector/regions.
type AvailableCloudConnectorRegions struct {
	CloudRegions []CloudConnectorRegion `json:"cloud_regions"`
}

// CloudConnectorConfigurationStatus is returned by
// GET /ssp/lcm/cloud-connector/config/status.
type CloudConnectorConfigurationStatus struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

// ── Malware Prevention configuration ─────────────────────────────────────────

// MalwarePreventionConfiguration is used for GET and PUT
// /ssp/lcm/malware-prevention/config.
type MalwarePreventionConfiguration struct {
	Revision               int                                          `json:"_revision"`
	AnalysisMode           string                                       `json:"analysis_mode"`
	CloudFileSharingParams *MalwarePreventionCloudFileSharingParameters `json:"cloud_file_sharing_params,omitempty"`
	DataRetentionParams    *MalwarePreventionDataRetentionParameters    `json:"data_retention_params,omitempty"`
}

// MalwarePreventionCloudFileSharingParameters controls cloud data-sharing for
// the CLOUD analysis mode.
type MalwarePreventionCloudFileSharingParameters struct {
	FileMetadataSharingMode bool                                 `json:"file_metadata_sharing_mode"`
	FileSharingMode         bool                                 `json:"file_sharing_mode"`
	FileTypeCategories      *MalwarePreventionFileTypeCategories `json:"file_type_categories,omitempty"`
}

// MalwarePreventionFileTypeCategories controls which file types are analysed.
type MalwarePreventionFileTypeCategories struct {
	Archive    bool `json:"archive"`
	Document   bool `json:"document"`
	Executable bool `json:"executable"`
	Java       bool `json:"java"`
	Media      bool `json:"media"`
	Script     bool `json:"script"`
}

// MalwarePreventionDataRetentionParameters controls retention for the ON_PREM
// analysis mode.
type MalwarePreventionDataRetentionParameters struct {
	FileRetentionDuration   int `json:"file_retention_duration"`
	ReportRetentionDuration int `json:"report_retention_duration"`
}

// MalwarePreventionConfigurationStatus is returned by
// GET /ssp/lcm/malware-prevention/config/status.
type MalwarePreventionConfigurationStatus struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

// ── Feature LCM ───────────────────────────────────────────────────────────────

// FeatureDeployment is used for GET and PUT /ssp/lcm/features/{feature}.
type FeatureDeployment struct {
	Revision int    `json:"_revision"`
	Action   string `json:"action"`
}

// FeatureDeploymentStatus is returned by GET /ssp/lcm/features/{feature}/status.
type FeatureDeploymentStatus struct {
	Feature           string            `json:"feature"`
	Action            string            `json:"action"`
	OverallStatus     string            `json:"overall_status"`
	OverallProgress   int               `json:"overall_progress"`
	PrecheckResults   PrecheckResults   `json:"precheck_results"`
	DeploymentResults DeploymentResults `json:"deployment_results"`
}

// PrecheckResults holds the pre-check execution summary.
type PrecheckResults struct {
	Revision      int            `json:"_revision"`
	SystemStatus  string         `json:"system_status,omitempty"`
	OverallStatus string         `json:"overall_status"`
	Prechecks     []PrecheckItem `json:"prechecks"`
	Progress      int            `json:"progress"`
	TotalChecks   int            `json:"total_checks"`
	PassedChecks  int            `json:"passed_checks"`
	FailedChecks  int            `json:"failed_checks"`
}

// PrecheckItem holds the result of a single pre-check.
type PrecheckItem struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Feature     string `json:"feature"`
	Status      string `json:"status"`
	Reason      string `json:"reason"`
}

// DeploymentResults holds the deployment execution results.
type DeploymentResults struct {
	Revision           int                      `json:"_revision"`
	DeploymentStatus   string                   `json:"deployment_status"`
	Reason             string                   `json:"reason"`
	DeploymentProgress DeploymentProgress       `json:"deployment_progress"`
	DeploymentDetails  []DeploymentActionStatus `json:"deployment_details"`
}

// DeploymentProgress holds deployment progress details.
type DeploymentProgress struct {
	Percentage int    `json:"percentage"`
	Message    string `json:"message"`
}

// DeploymentActionStatus holds the status of a single deployment action step.
type DeploymentActionStatus struct {
	Action string `json:"action"`
	Status string `json:"status"`
}

// WaitForFeaturePrechecks polls GET /ssp/lcm/features/{feature}/status until
// the precheck overall_status reaches a terminal state.
func (c *Client) WaitForFeaturePrechecks(ctx context.Context, feature string) (*FeatureDeploymentStatus, error) {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	for {
		if time.Now().After(deadline) {
			if lastErr != nil {
				return nil, fmt.Errorf("timed out waiting for pre-checks of feature %s (last error: %w)", feature, lastErr)
			}
			return nil, fmt.Errorf("timed out waiting for pre-checks of feature %s", feature)
		}
		var status FeatureDeploymentStatus
		_, err := c.Get(ctx, "/ssp/lcm/features/"+feature+"/status", &status)
		if err != nil {
			// Transient errors (network blips, brief 5xx) shouldn't abort a
			// multi-minute precheck run; keep polling until the deadline.
			lastErr = fmt.Errorf("error polling pre-check status for %s: %w", feature, err)
		} else {
			switch status.PrecheckResults.OverallStatus {
			case "SUCCESS", "SUCCESS_WITH_WARNINGS", "FAILED":
				return &status, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// WaitForFeatureDeployment polls GET /ssp/lcm/features/{feature}/status until
// the overall_status reaches a terminal deploy or undeploy state.
func (c *Client) WaitForFeatureDeployment(ctx context.Context, feature string) (*FeatureDeploymentStatus, error) {
	return c.WaitForFeatureAction(ctx, feature, "")
}

// WaitForFeatureAction is WaitForFeatureDeployment for a known action
// ("DEPLOY" or "UNDEPLOY"). Right after the action is submitted the status
// endpoint can still report the state left by the previous operation (for
// example NOT_DEPLOYED right after a DEPLOY), so terminal states that the
// action cannot produce are ignored and polling continues.
func (c *Client) WaitForFeatureAction(ctx context.Context, feature, action string) (*FeatureDeploymentStatus, error) {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	for {
		if time.Now().After(deadline) {
			if lastErr != nil {
				return nil, fmt.Errorf("timed out waiting for deployment of feature %s (last error: %w)", feature, lastErr)
			}
			return nil, fmt.Errorf("timed out waiting for deployment of feature %s", feature)
		}
		var status FeatureDeploymentStatus
		_, err := c.Get(ctx, "/ssp/lcm/features/"+feature+"/status", &status)
		if err != nil {
			// Transient errors shouldn't abort a multi-minute deployment run;
			// keep polling until the deadline.
			lastErr = fmt.Errorf("error polling deployment status for %s: %w", feature, err)
		} else if featureStatusTerminalFor(action, status.OverallStatus) || featureUndeployCompleted(action, &status) {
			return &status, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// featureUndeployCompleted reports whether the platform finished an undeploy
// even though overall_status never left a pre-check state. The status endpoint
// can keep a stale pre-check run in overall_status (for example
// PRECHECKS_IN_PROGRESS with a failed or unstarted check) after the uninstall
// itself reported deployment_status NOT_DEPLOYED at 100%; overall_status then
// never becomes NOT_DEPLOYED and the wait would only end at the poll timeout.
//
// The reported action must be an undeploy, which keeps a NOT_DEPLOYED left over
// from an earlier operation from ending a DEPLOY wait early.
func featureUndeployCompleted(action string, st *FeatureDeploymentStatus) bool {
	if action == "DEPLOY" || !strings.Contains(st.Action, "UNDEPLOY") {
		return false
	}
	return st.DeploymentResults.DeploymentStatus == "NOT_DEPLOYED" &&
		st.DeploymentResults.DeploymentProgress.Percentage == 100
}

// featureStatusTerminalFor reports whether overall is a final state for action.
// An empty action accepts every terminal state.
func featureStatusTerminalFor(action, overall string) bool {
	switch overall {
	case "DEPLOYMENT_SUCCESSFUL", "DEPLOYMENT_PARTIAL_SUCCESS", "DEPLOYMENT_FAILED", "PRECHECKS_FAILED":
		return action != "UNDEPLOY"
	case "NOT_DEPLOYED", "UNDEPLOYMENT_FAILED":
		return action != "DEPLOY"
	case "UNKNOWN":
		return true
	}
	return false
}

// WaitForUpgradeAPI polls GET /ssp/upgrade/status until the upgrade
// coordinator answers. The feature can report deployed a little before its
// service is routable, in which case the gateway returns 404 or 503.
func (c *Client) WaitForUpgradeAPI(ctx context.Context) error {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	for {
		var st UpgradeStatus
		httpStatus, err := c.Get(ctx, "/ssp/upgrade/status", &st)
		if err == nil {
			return nil
		}
		if httpStatus != 404 && httpStatus != 502 && httpStatus != 503 && httpStatus != 504 {
			return err
		}
		lastErr = err
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for the upgrade coordinator API (last error: %w)", lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// ── Async polling helpers ─────────────────────────────────────────────────────

// WaitForSiteReady polls GET /ssp/sites/{id} until the site reaches
// READY state (connection_status == HEALTHY) or a terminal failure is detected.
func (c *Client) WaitForSiteReady(ctx context.Context, siteID string) error {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	var lastFailure string
	for {
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("timed out waiting for site %s to become READY (last error: %w)", siteID, lastErr)
			}
			return fmt.Errorf("timed out waiting for site %s to become READY", siteID)
		}

		var site Site
		httpStatus, err := c.Get(ctx, "/ssp/sites/"+siteID, &site)
		if err != nil {
			if httpStatus == 404 {
				// 404 during a readiness poll is a genuine terminal failure
				// (the site was removed), not a transient blip -- fail fast.
				return fmt.Errorf("site %s not found during readiness poll", siteID)
			}
			// Other errors (network blips, brief 5xx) shouldn't abort a
			// multi-minute readiness wait; keep polling until the deadline.
			lastErr = fmt.Errorf("error polling site status: %w", err)
		} else {
			// connection_status turns HEALTHY early in an onboard, while the site is
			// still ONBOARD_IN_PROGRESS, so it only counts as ready when the platform
			// reports no readiness state at all.
			readiness := SiteReadiness(&site)
			if readiness == "READY" {
				return nil
			}
			if readiness == "" && site.Status != nil && site.Status.ConnectionStatus == "HEALTHY" {
				return nil
			}
			// The real SiteReadiness enum (current_state) has two genuine
			// terminal-failure values, NOT_READY and INACTIVE; failing fast on
			// them (rather than spinning for the full 90-minute timeout) mirrors
			// how a 404 above is already treated as terminal. UNKNOWN,
			// ONBOARD_IN_PROGRESS, and OFFBOARD_IN_PROGRESS are legitimate
			// non-terminal states, so those keep polling.
			// A new onboard briefly reports NOT_READY (about 2s, in its PREPARE phase)
			// before moving to ONBOARD_IN_PROGRESS, so a failure state only counts when
			// it is seen on two consecutive polls.
			switch readiness {
			case "NOT_READY", "INACTIVE":
				if readiness == lastFailure {
					return fmt.Errorf("site %s reached a terminal failure state: current_state=%s", siteID, readiness)
				}
				lastFailure = readiness
			default:
				lastFailure = ""
			}
			// Similarly, connection_status == UNHEALTHY is not always a
			// permanent failure on its own (current_state is the authoritative
			// readiness signal), so it does not short-circuit the poll here.
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// WaitForSitePrechecks polls GET /ssp/sites/{id} until the prechecks of a site
// created with desired_state PREPARE have finished. PREPARE halts after the
// prechecks, so the site never reaches READY. It returns nil when they passed
// (also with warnings) and an error naming the failed prechecks otherwise.
func (c *Client) WaitForSitePrechecks(ctx context.Context, siteID string) error {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	for {
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("timed out waiting for the prechecks of site %s (last error: %w)", siteID, lastErr)
			}
			return fmt.Errorf("timed out waiting for the prechecks of site %s", siteID)
		}

		var site Site
		httpStatus, err := c.Get(ctx, "/ssp/sites/"+siteID, &site)
		if err != nil {
			if httpStatus == 404 {
				return fmt.Errorf("site %s not found during precheck poll", siteID)
			}
			lastErr = fmt.Errorf("error polling site status: %w", err)
		} else if site.Status != nil && site.Status.ConfigurationStatus != nil && site.Status.ConfigurationStatus.SitePrecheckStatus != nil {
			ps := site.Status.ConfigurationStatus.SitePrecheckStatus
			switch ps.State {
			case "PASSED", "PASSED_WITH_WARNINGS":
				return nil
			case "FAILED", "MIGRATION_REQUIRED":
				var failed []string
				for _, r := range ps.Results {
					if r.Status != "PASSED" {
						failed = append(failed, fmt.Sprintf("%s (%s): %s", r.Name, r.Status, r.Message))
					}
				}
				return fmt.Errorf("prechecks for site %s did not pass: state=%s; %s", siteID, ps.State, strings.Join(failed, "; "))
			}
			// IN_PROGRESS, NOT_RUN or empty: the prechecks have not finished yet.
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// WaitForSiteDeleted polls GET /ssp/sites/{id} until a 404 is returned.
// The platform accepts an offboard request even when an offboard precheck fails
// and then leaves the site in place, so a precheck that failed in a run newer
// than precheckSince (see LatestSitePrecheckTime) ends the wait with an error
// instead of polling until the timeout.
func (c *Client) WaitForSiteDeleted(ctx context.Context, siteID string, precheckSince int64) error {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	for {
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("timed out waiting for site %s to be deleted (last error: %w)", siteID, lastErr)
			}
			return fmt.Errorf("timed out waiting for site %s to be deleted", siteID)
		}

		var site Site
		httpStatus, err := c.Get(ctx, "/ssp/sites/"+siteID, &site)
		if httpStatus == 404 {
			return nil
		}
		if err != nil {
			// Transient errors shouldn't abort a multi-minute deletion wait;
			// keep polling until the deadline.
			lastErr = fmt.Errorf("error polling site deletion: %w", err)
		} else if failed := failedOffboardPrechecks(&site, precheckSince); len(failed) > 0 {
			return fmt.Errorf("site %s cannot be offboarded, offboard precheck failed: %s", siteID, strings.Join(failed, "; "))
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// backupNotFoundRe matches the cluster-api body returned by
// GET /ssp/backup/status/{id} when the backup record does not exist.
var backupNotFoundRe = regexp.MustCompile(`"error_code"\s*:\s*972011\b`)

// IsBackupNotFound reports whether a GET /ssp/backup/status/{id} call failed
// because the backup record no longer exists. The API signals this with
// HTTP 400 and error_code 972011 rather than 404.
func IsBackupNotFound(httpStatus int, err error) bool {
	if httpStatus == http.StatusNotFound {
		return true
	}
	return err != nil && httpStatus == http.StatusBadRequest && backupNotFoundRe.MatchString(err.Error())
}

// WaitForBackupComplete polls GET /ssp/backup/status/{id} until backup reaches terminal state.
func (c *Client) WaitForBackupComplete(ctx context.Context, backupID string) (*BackupStatus, error) {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	for {
		if time.Now().After(deadline) {
			if lastErr != nil {
				return nil, fmt.Errorf("timed out waiting for backup %s to complete (last error: %w)", backupID, lastErr)
			}
			return nil, fmt.Errorf("timed out waiting for backup %s to complete", backupID)
		}

		var status BackupStatus
		_, err := c.Get(ctx, "/ssp/backup/status/"+backupID, &status)
		if err != nil {
			// Transient errors shouldn't abort a long-running backup wait;
			// keep polling until the deadline.
			lastErr = fmt.Errorf("error polling backup status: %w", err)
		} else {
			switch status.Status {
			case "SUCCESS":
				return &status, nil
			case "FAILED", "COMPLETED_WITH_ERRORS":
				return &status, fmt.Errorf("backup failed with status: %s", status.Status)
			}
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// WaitForRestoreComplete polls GET /ssp/restore/status/{id} until restore reaches terminal state.
func (c *Client) WaitForRestoreComplete(ctx context.Context, restoreID string) (*RestoreStatus, error) {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	for {
		if time.Now().After(deadline) {
			if lastErr != nil {
				return nil, fmt.Errorf("timed out waiting for restore %s to complete (last error: %w)", restoreID, lastErr)
			}
			return nil, fmt.Errorf("timed out waiting for restore %s to complete", restoreID)
		}

		var status RestoreStatus
		_, err := c.Get(ctx, "/ssp/restore/status/"+restoreID, &status)
		if err != nil {
			// Transient errors shouldn't abort a long-running restore wait;
			// keep polling until the deadline.
			lastErr = fmt.Errorf("error polling restore status: %w", err)
		} else {
			switch status.Status {
			case "SUCCESS":
				return &status, nil
			case "FAILED", "COMPLETED_WITH_ERRORS":
				return &status, fmt.Errorf("restore failed with status: %s", status.Status)
			}
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// WaitForUpgradeStatus polls GET /ssp/upgrade/status until overall_status
// leaves IN_PROGRESS, returning as soon as any terminal-or-stable state
// (SUCCESS, SUCCESS_WITH_WARNINGS, FAILED, PAUSED, NOT_STARTED) is observed.
// Unlike WaitForUpgradeComplete, it does not treat FAILED as an error — the
// caller inspects OverallStatus to decide the next action (e.g. RETRY).
func (c *Client) WaitForUpgradeStatus(ctx context.Context) (*UpgradeStatus, error) {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	var lastStatus UpgradeStatus
	for {
		var status UpgradeStatus
		_, err := c.Get(ctx, "/ssp/upgrade/status", &status)
		if err != nil {
			// Transient errors shouldn't abort a long-running upgrade wait;
			// keep polling until the deadline.
			lastErr = fmt.Errorf("error polling upgrade status: %w", err)
		} else {
			lastErr = nil
			lastStatus = status
			switch status.OverallStatus {
			case "SUCCESS", "SUCCESS_WITH_WARNINGS", "FAILED", "PAUSED", "NOT_STARTED":
				return &status, nil
			}
		}

		if time.Now().After(deadline) {
			if lastErr != nil {
				return nil, fmt.Errorf("timed out waiting for upgrade status to settle (last error: %w)", lastErr)
			}
			return &lastStatus, fmt.Errorf("timed out waiting for upgrade status to settle, last overall_status: %s", lastStatus.OverallStatus)
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// WaitForUpgradePrechecks polls GET /ssp/upgrade/status until the pre-checks
// triggered by POST /ssp/upgrade?action=PRECHECKS_ONLY reach a terminal state
// (SUCCESS, SUCCESS_WITH_WARNINGS or FAILED) and returns that status. FAILED is
// not an error here; the caller inspects PreChecksStatus.
//
// WaitForUpgradeStatus cannot be used for this: during a pre-checks-only run the
// top-level overall_status stays NOT_STARTED, which it treats as settled, so it
// returns immediately and a following CONTINUE is rejected with HTTP 409 while
// pre-checks are still running.
//
// since is the newest pre-check last_run_time seen before the POST. A terminal
// result is only accepted once the run has been observed IN_PROGRESS or a
// pre-check has run after since, so the previous run's result is not mistaken
// for this one.
func (c *Client) WaitForUpgradePrechecks(ctx context.Context, since int64) (*UpgradeStatus, error) {
	deadline := time.Now().Add(defaultPollTimeout)
	var lastErr error
	var lastStatus UpgradeStatus
	sawInProgress := false
	for {
		var status UpgradeStatus
		_, err := c.Get(ctx, "/ssp/upgrade/status", &status)
		if err != nil {
			lastErr = fmt.Errorf("error polling upgrade status: %w", err)
		} else {
			lastErr = nil
			lastStatus = status
			if pc := status.PreChecksStatus; pc != nil {
				switch pc.OverallStatus {
				case "IN_PROGRESS":
					sawInProgress = true
				case "SUCCESS", "SUCCESS_WITH_WARNINGS", "FAILED":
					if sawInProgress || status.PreChecksLastRun() > since {
						return &status, nil
					}
				}
			}
		}

		if time.Now().After(deadline) {
			if lastErr != nil {
				return nil, fmt.Errorf("timed out waiting for upgrade pre-checks (last error: %w)", lastErr)
			}
			return &lastStatus, fmt.Errorf("timed out waiting for upgrade pre-checks to finish")
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(defaultPollInterval):
		}
	}
}

// WaitForUpgradeComplete polls GET /ssp/upgrade/status until the upgrade
// reaches a terminal state, returning an error if it fails.
func (c *Client) WaitForUpgradeComplete(ctx context.Context) (*UpgradeStatus, error) {
	status, err := c.WaitForUpgradeStatus(ctx)
	if err != nil {
		return status, err
	}
	switch status.OverallStatus {
	case "SUCCESS", "SUCCESS_WITH_WARNINGS":
		return status, nil
	default:
		return status, fmt.Errorf("upgrade did not complete successfully, overall_status: %s", status.OverallStatus)
	}
}

// ── HTTP primitives ───────────────────────────────────────────────────────────

// do executes an HTTP request with Basic Auth and returns the response body.
func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to marshal request body: %w", err)
		}
		bodyReader = bytes.NewBuffer(data)
	}

	url := c.host + path
	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create request: %w", err)
	}

	req.SetBasicAuth(c.username, c.password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("failed to read response body: %w", err)
	}

	if resp.StatusCode >= 400 {
		return nil, resp.StatusCode, fmt.Errorf("API error %d: %s", resp.StatusCode, string(respBody))
	}

	return respBody, resp.StatusCode, nil
}

// Get performs a GET request and decodes the JSON response into out.
func (c *Client) Get(ctx context.Context, path string, out any) (int, error) {
	body, status, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return status, err
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return status, fmt.Errorf("failed to decode response: %w", err)
		}
	}
	return status, nil
}

// Post performs a POST request with a JSON body and decodes the response.
func (c *Client) Post(ctx context.Context, path string, in, out any) (int, error) {
	body, status, err := c.do(ctx, http.MethodPost, path, in)
	if err != nil {
		return status, err
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return status, fmt.Errorf("failed to decode response: %w", err)
		}
	}
	return status, nil
}

// Put performs a PUT request with a JSON body and decodes the response.
func (c *Client) Put(ctx context.Context, path string, in, out any) (int, error) {
	body, status, err := c.do(ctx, http.MethodPut, path, in)
	if err != nil {
		return status, err
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return status, fmt.Errorf("failed to decode response: %w", err)
		}
	}
	return status, nil
}

// Delete performs a DELETE request (no body) and returns the status code.
func (c *Client) Delete(ctx context.Context, path string) (int, error) {
	_, status, err := c.do(ctx, http.MethodDelete, path, nil)
	return status, err
}

// DeleteWithBody performs a DELETE request with a JSON body (used by site offboarding).
func (c *Client) DeleteWithBody(ctx context.Context, path string, body any) (int, error) {
	_, status, err := c.do(ctx, http.MethodDelete, path, body)
	return status, err
}

// WaitForSSPAPIReady polls GET /ssp/cluster/monitor/platform/status with provider
// credentials until a successful (2xx) response is received, confirming the SSP
// REST API is fully initialised. Retries every 30 s up to the given timeout.
//
// HTTP 401/403 and a host without an http(s):// scheme cannot resolve by
// waiting, so they fail immediately. On timeout the last poll error is
// included so the cause (bad host, 503 while booting, ...) is visible.
func (c *Client) WaitForSSPAPIReady(ctx context.Context, timeout time.Duration) error {
	if !strings.HasPrefix(c.host, "https://") && !strings.HasPrefix(c.host, "http://") {
		return fmt.Errorf("invalid SSP host %q: must be a full URL starting with https://", c.host)
	}
	if err := ValidateHost(c.host); err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		var status ClusterStatus
		code, err := c.Get(ctx, "/ssp/cluster/monitor/platform/status", &status)
		if err == nil {
			return nil
		}
		if code == http.StatusUnauthorized || code == http.StatusForbidden {
			return fmt.Errorf("SSP API rejected the provider credentials: %w", err)
		}
		lastErr = err
		if !time.Now().Add(sspAPIReadyPollInterval).Before(deadline) {
			return fmt.Errorf("timed out after %s waiting for SSP API (/ssp/cluster/monitor/platform/status) to return a 2xx response; last error: %w", timeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sspAPIReadyPollInterval):
		}
	}
}
