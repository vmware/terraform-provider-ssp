# Developing the Terraform Provider for VMware Security Services Platform

Build, test, and release the **Terraform Provider for VMware Security Services
Platform (SSP)** (`terraform-provider-ssp`).

For the companion installer provider, see
[`terraform-provider-sspi`'s development guide](https://github.com/vmware/terraform-provider-sspi/blob/main/DEVELOPMENT.md).

---

## Requirements

Before building the provider, ensure you have installed:

- [Go](https://go.dev/dl/) (see [Requirements](README.md#requirements))
- [Terraform](https://developer.hashicorp.com/terraform/downloads) ≥ 1.5 (for
  local testing with HCL configurations)
- [Git](https://git-scm.com/)

---

## Building the Provider Binary

1. Clone the repository:

   ```shell
   git clone https://github.com/vmware/terraform-provider-ssp.git
   cd terraform-provider-ssp
   ```

2. Build the provider using `make`:

   ```shell
   make build
   ```

   This outputs the compiled binary to the `dist/` directory:
   `dist/terraform-provider-ssp`.

   Alternatively, build directly using Go:

   ```shell
   go build -o terraform-provider-ssp .
   ```

---

## Development Overrides (`~/.terraformrc`)

To test local provider builds with Terraform CLI without publishing to a
registry, configure **Development Overrides** in your `~/.terraformrc` file (or
`%APPDATA%\terraform.rc` on Windows):

```hcl
provider_installation {
  dev_overrides {
    "registry.terraform.io/vmware/ssp" = "/Users/<your-username>/go/src/github.com/terraform-providers/terraform-provider-ssp/dist"
  }

  direct {}
}
```

Replace the directory path with the absolute path to your local output directory
containing the built `terraform-provider-ssp` binary.

---

## Installing the Plugin Locally

To install the plugin binary into your local user plugin directory
(`~/.terraform.d/plugins`):

```shell
make install
```

---

## Test Suites Overview

The provider test suite consists of two main types of tests:

1. **Unit Tests**: Test resource/datasource schema conversions, state mapping,
   and client request/response formatting against in-memory HTTP mock servers
   (`httptest.Server`). They execute quickly and do not require live
   infrastructure.
2. **Acceptance Tests**: Run real end-to-end Terraform CRUD lifecycle operations
   against a deployed SSP platform cluster (`vxlan-vm-*.nimbus.internal`).

---

## Running Unit Tests

Unit tests execute locally and perform in-memory HTTP mocking without hitting
external network endpoints.

Run all unit tests via `make`:

```shell
make test-unit
```

Or using standard `go test`:

```shell
go test -v ./internal/... -tags=unittest -count=1
```

_Note: The provider HTTP client transport automatically bypasses proxies for
`127.0.0.1` and `localhost` to ensure unit test HTTP mock servers run without
interference from `ALL_PROXY` settings._

---

## Running Acceptance Tests

Acceptance tests require network access to a live **SSP Platform Cluster**.

### 1. Environment Variable Credentials

```shell
export SSP_HOST="https://vxlan-vm-111-71.nimbus-tb.nimbus.internal"
export SSP_USERNAME="admin"
export SSP_PASSWORD="your-ssp-password"
# Trust the cluster's CA (or its self-signed certificate), PEM encoded:
export SSP_CA_CERT_FILE="/path/to/ssp-ca.pem"
```

To skip TLS verification on a throwaway lab instead, set `SSP_INSECURE="true"`
and leave `SSP_CA_CERT_FILE` unset (the two cannot be combined). This exposes
the credentials to man-in-the-middle attacks, so prefer the CA file.

#### Optional Variables

Every `*_ALLOW_*` switch below defaults to **on**, so a plain `TF_ACC=1` run
takes backups, restores the platform and onboards sites on the target cluster.
Unset or empty means on; set a switch to anything other than `true` (for
example `false`) to turn that test off on a cluster where it must not run.

No acceptance test is ever skipped. A test that needs more than the platform
**fails**, naming the missing variable, when it is not set, so set all of these
for a full run.

| Variable                                                                                                                             | Enables                                                                           |
| ------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------- |
| `SSP_ACC_BACKUP_SERVER`, `_USERNAME`, `_PASSWORD`, `_PASSPHRASE`, `_LOCATION`, `_SSH_PUBLIC_KEY` (optional `_PORT`, `_ALT_LOCATION`) | `ssp_backup_config` (an SFTP server)                                              |
| `SSP_ACC_ALLOW_BACKUP` (default true)                                                                                                | `ssp_backup` takes real backups (they cannot be deleted afterwards)               |
| `SSP_ACC_ALLOW_RESTORE` (default true)                                                                                               | `ssp_restore` restores the whole platform                                         |
| `SSP_ACC_ALLOW_BAD_CREDENTIALS` (default true)                                                                                       | sends a wrong password (can lock the admin account for some minutes)              |
| `SSP_ACC_TEST_FEATURE`                                                                                                               | `ssp_feature` deploy and undeploy (default `INTELLIGENCE`)                        |
| `SSP_ACC_MALWARE_CLOUD_UNSUPPORTED` (default true)                                                                                   | CLOUD analysis mode is rejected (only on a deployment without cloud connectivity) |
| `NSX_HOST`, `NSX_USERNAME`, `NSX_PASSWORD`, `NSX_CERTIFICATE`, `NSX_SITE_NAME`                                                       | `ssp_site` (an NSX Manager that is not onboarded yet)                             |
| `SSP_ACC_ALLOW_SITE_ONBOARD` (default true)                                                                                          | sends onboarding requests for that NSX Manager                                    |

Most resources here are singletons: the tests change platform settings, leave
them on the defaults noted in each test, and cannot delete them. Do not run the
suite against a cluster whose settings matter. They also use plain
`resource.Test`, not `ParallelTest`, so they run one at a time.

Test helpers call the platform through the provider's own client
(`internal/provider/client`), so they exercise the same transport, proxy and TLS
handling as the provider.

### 2. Executing Acceptance Tests

To enable acceptance testing, set `TF_ACC=1`:

```shell
make testacc
```

`make testacc` allows 120 minutes (`-timeout 120m`); the full suite takes about
20 minutes.

#### Running Specific Acceptance Tests

To run a specific test suite or test case, pass the `TESTARGS` variable:

```shell
make testacc TESTARGS="-run=TestAccSiteDataSource"
```

#### Workflow Tests

Tests that depend on each other's platform state run as one ordered workflow
test, with each former test as a subtest. Go runs top-level tests in file-name
order, which cannot express "configure the backup server before taking a
backup", so the order lives in the workflow instead:

| Workflow                       | Order of steps                                                   | Why                                                                                                                                                                                                                                                                                                                    |
| ------------------------------ | ---------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `TestAccBackupRestoreWorkflow` | `BackupConfig*`, `RecurringBackupConfig*`, `Backup*`, `Restore*` | Backups and restores need the SFTP backup server from the first step. While a backup or restore runs the platform refuses other config writes, so every step of a workflow first waits for a running backup to finish (up to 15 minutes, then it logs and goes on), and `Backup*` and `Restore*` also wait for a security content bundle upload; restore runs last because it degrades the platform.                                                                                |
| `TestAccSiteFeatureWorkflow`   | `Site*`, `SiteDataSource`, `SiteOnboarded`, `Feature*`           | The platform refuses to offboard a site while a feature is deployed, and a feature deploy needs the NSX Manager onboarded. The site tests offboard a manager they onboarded themselves, so `SiteOnboarded` onboards it again if needed. Onboarding starts an automatic backup, so the workflow ends by waiting for it. |

**Onboarded NSX Manager prerequisite.** Much of the suite needs an onboarded
site: the site data sources, the sensor registration tokens, feature pre-checks,
and backups that must contain at least one entity. When `TF_ACC` and `NSX_HOST`
are set, the test binary's `TestMain` onboards `NSX_HOST` (as `NSX_SITE_NAME`)
before any test runs if it is not onboarded yet, and waits for the automatic
backup that follows. That makes a freshly installed SSP work. If `NSX_HOST` is
unset it does nothing, and the tests that need a site fail with their own
message.

Run one step with `/` and the step name:

```shell
make testacc TESTARGS="-run=TestAccBackupRestoreWorkflow/Restore"
make testacc TESTARGS="-run=TestAccSiteFeatureWorkflow/Feature"
```

A step that needs an earlier one (for example `Backup` needs the backup server)
still needs that state on the platform when run alone. All other acceptance
tests are independent and keep their own top-level names.

To run a single test case directly with `go test`:

```shell
TF_ACC=1 go test -v ./internal/provider -run=TestAccSensorRegistrationTokenResource -timeout 5m
```

---

## Running Acceptance Tests Before Submitting a Pull Request

There's no automatic per-PR acceptance-test trigger yet. Until then, this is how
to self-check a change against a real SSP platform cluster before opening or
updating a pull request.

### Option 1: Run Locally

```shell
export SSP_HOST="https://<your-testbed>"
export SSP_USERNAME="admin"
export SSP_PASSWORD="..."
export SSP_CA_CERT_FILE="/path/to/ssp-ca.pem"   # or SSP_INSECURE="true" on a lab
make testacc
```

Fastest feedback loop: no CI latency, and you see failures in your own
terminal.

### Option 2: Run Using GitHub Actions Against Your Branch

The "Acceptance Tests" workflow (`.github/workflows/acceptance-tests.yml`)
supports `workflow_dispatch`, which can run from **any branch**, including a
feature branch before a PR exists:

1. Push your branch.
2. Actions tab → "Acceptance Tests" → **Run workflow** → pick your branch.
3. Fill in `ssp_host`/`ssp_username`/`ssp_password` in the form. If your change
   touches `ssp_site`, also fill in
   `nsx_host`/`nsx_username`/`nsx_password`/`nsx_certificate`. Those tests need a
   real NSX Manager and fail without them. The other optional variables above
   come from repository secrets and variables of the same names (for example
   `SSP_ACC_BACKUP_SERVER`, `SSP_ACC_ALLOW_BACKUP`).
4. Check the run's summary and log; once it's green, open or update the PR.

This gives you a logged, shareable CI run instead of just local terminal output,
but you still have to trigger it yourself each time. It isn't wired to fire
automatically on push or PR open.

### What Happens If Nothing Is Configured

With `TF_ACC=1` the suite **fails** when `SSP_HOST`, `SSP_USERNAME` or
`SSP_PASSWORD` is empty: `testAccSSPRuntimePreCheck`
(`internal/provider/provider_test.go`) calls `t.Fatalf` naming the missing
variable, so an unconfigured run can never look green. Tests that need the
variables in the table above fail the same way, naming what is missing. If
`TF_ACC` itself is not set, `terraform-plugin-testing` skips every acceptance
test before the PreCheck runs.

The `ssp_site` tests call `testAccNSXSitePreCheck`, which fails without the
`NSX_*` variables, and the site tests also fail if that NSX Manager is already
onboarded.

---

## SOCKS5 Proxy and Testbed Connectivity Setup

When running acceptance tests against isolated lab environments (e.g., Nimbus
testbeds accessible only via a jump host), route HTTP traffic through an SSH
SOCKS5 proxy tunnel.

### 1. Establishing the SSH SOCKS5 Tunnel

Open a SOCKS5 proxy on local port `9999` using the jump host:

```shell
ssh worker@<jump_host_ip> -D 9999 -N
```

### 2. Proxy Environment Variables (`socks5h://`)

Configure proxy environment variables before running acceptance tests.
**Crucially, use `socks5h://` (with `h`) to mandate remote DNS resolution on the
jump host:**

```shell
export ALL_PROXY="socks5h://127.0.0.1:9999"
export HTTPS_PROXY="socks5h://127.0.0.1:9999"
export HTTP_PROXY="socks5h://127.0.0.1:9999"
export NO_PROXY="127.0.0.1,localhost,::1"
```

---

## Troubleshooting and Testing Diagnosis Guide

| Symptoms / Error Message                                                             | Root Cause                                                                                                            | Resolution / Fix                                                                                                                                              |
| ------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `dial tcp: lookup <hostname>: no such host`                                          | Using standard `socks5://` scheme causing local DNS lookup for internal domain names (e.g. `.nimbus.internal`).       | Change proxy protocol scheme to `socks5h://` (e.g., `ALL_PROXY="socks5h://127.0.0.1:9999"`). The `h` suffix forces DNS resolution via the remote SOCKS proxy. |
| `socks connect tcp 127.0.0.1:9999->127.0.0.1:XXXXX: dial tcp ... connection refused` | `ALL_PROXY` environment variable routing local `httptest.Server` unit test calls into the SOCKS proxy.                | Ensure `export NO_PROXY="127.0.0.1,localhost"` is set. The provider client automatically disables proxying for `127.0.0.1` and `localhost` targets.           |
| `Passphrase does not meet the SSP password policy` / HTTP 400                        | Passphrase or password string supplied in test config fails SSP platform complexity rules.                            | Use a compliant password containing uppercase, lowercase, numbers, and special characters with minimum length of 15 (e.g. `SecretPassphrase123!`).            |
| `Attribute 'telemetry_collector_instance_id' expected to be set`                     | The platform `PUT /ssp/telemetry/config` endpoint does not echo back generated read-only fields in the response body. | The provider handles this by automatically performing a follow-up `GET` request after `PUT` to refresh state attributes.                                      |
| `ssh: connect to host ... port 22: Operation timed out`                              | Jump host IP or port 22 is blocked by local firewall or VPN routing.                                                  | Verify network route to jump host and ensure corporate VPN or host route is active.                                                                           |

---

## Releasing

Versions are built, signed, released on GitHub, and published to the
[Terraform Registry](https://registry.terraform.io/providers/vmware/ssp).

### Versioning

Releases follow [Semantic Versioning](https://semver.org/) and are identified by
a signed Git tag of the form:

- `vX.Y.Z` for stable releases (e.g. `v1.2.3`)
- `vX.Y.Z-<label>` for pre-releases (e.g. `v1.2.3-beta`, `v1.2.3-rc.1`)

Only tags on these two patterns trigger a release. See
`.github/workflows/release.yml`.

### What Happens When You Push a Tag

1. `.github/workflows/release.yml` fires on
   `push: tags: ['v*.*.*', 'v*.*.*-*']`.
2. It checks out the full history (`fetch-depth: 0`, required by GoReleaser for
   changelog generation), sets up Go, and runs the golangci-lint composite
   action as a release gate.
3. It imports the signing key from the `GPG_PRIVATE_KEY` / `GPG_PASSPHRASE`
   repository secrets via
   [`crazy-max/ghaction-import-gpg`](https://github.com/crazy-max/ghaction-import-gpg).
4. It runs [GoReleaser](https://goreleaser.com/) (`.goreleaser.yml`), which:
   - Builds binaries for `linux/windows/darwin/freebsd` × `amd64/386/arm/arm64`
     (see `builds:`).
   - Packages each as a `.zip` archive named
     `terraform-provider-ssp_<version>_<os>_<arch>.zip`.
   - Produces a `terraform-provider-ssp_<version>_SHA256SUMS` checksum file.
   - Attaches a copy of `terraform-registry-manifest.json` to the release,
     renamed to `terraform-provider-ssp_<version>_manifest.json`. This is what
     tells the registry which Terraform plugin protocol version(s) this provider
     supports.
   - **GPG-signs** the checksum file, producing `..._SHA256SUMS.sig`. This
     signature is what the Terraform Registry verifies against the public key on
     file for the `vmware` publisher account before it will serve a release to
     `terraform init`.

### The GitHub Release Is Created as a Draft

`.goreleaser.yml` sets `release: draft: true`. This is deliberate. It gives a
human a chance to review the generated changelog and assets before they go live.
**This means every release needs a manual step**: after the workflow finishes,
go to the repo's
[Releases page](https://github.com/vmware/terraform-provider-ssp/releases), open
the new draft, review it, and click **Publish release**.

The Terraform Registry only ingests a version once its GitHub release is
published (non-draft). Skipping this step is the most common reason a tag
"doesn't show up" on the registry.

### Maintainer Release Checklist

1. Ensure `main` is green (all required PR checks passing).
2. Update `CHANGELOG.md` with the notable changes for this version.
3. Sign the tag and push it. The tag message is `chore(release):` plus the
   version, for example `chore(release): v1.0.0`:

   ```shell
   git tag -s vX.Y.Z -m "chore(release): vX.Y.Z"
   git push origin vX.Y.Z
   ```

4. Watch the `Release` workflow run to completion.
5. Open the repo's Releases page and **publish the draft** GoReleaser created.
6. Verify the version appears at
   `https://registry.terraform.io/v1/providers/vmware/ssp/versions` (may take a
   few minutes).
7. Run `terraform init -upgrade` against a test configuration pinned to the new
   version to confirm it installs cleanly.
