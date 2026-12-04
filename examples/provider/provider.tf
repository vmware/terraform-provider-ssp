# Onboards an NSX Manager site, activates vDefend features, and configures backup
# settings against an already-deployed SSP cluster. If the cluster itself still
# needs to be provisioned, see the companion terraform-provider-sspi provider and
# add a depends_on from ssp_site to the sspi_platform resource.

terraform {
  required_providers {
    ssp = {
      source  = "registry.terraform.io/vmware/ssp"
      version = "1.0.0"
    }
  }
}

provider "ssp" {
  host                = "https://ssp-cluster.corp.local"
  username            = "admin"
  password            = var.ssp_password
  ca_certificate_file = "/path/to/ssp-ca.pem"
}

resource "ssp_site" "nsx_site" {
  site_name     = "NSX-Manager-Prod"
  site_type     = "NSX_MANAGER"
  desired_state = "ONBOARD" # real enum: ONBOARD | OFFBOARD | PREPARE (not "ONBOARDED")
  force         = false     # honored on both onboard and offboard

  site_connection_info = {
    connection_type = "DYNAMIC"
    hostname        = "nsx01.corp.local"
    username        = "admin"
    password        = var.nsx_password
    certificate     = var.nsx_ca_cert
  }
}

resource "ssp_feature" "ndr" {
  depends_on = [ssp_site.nsx_site]
  feature    = "NDR"
}

# ssp_ndr_config exposes a single data-sharing toggle — the real
# /ssp/lcm/ndr/config API has no syslog/SIEM forwarding fields.
resource "ssp_ndr_config" "ndr_data_sharing" {
  data_sharing = true
}

# ssp_cloud_connector_config selects a Cloud Connector analytics region — the
# real /ssp/lcm/cloud-connector/config API has no HTTP/web-proxy fields.
resource "ssp_cloud_connector_config" "cloud_connector" {
  region = "west.us"
}

resource "ssp_backup_config" "sftp_target" {
  server_address  = "backup.corp.local"
  protocol        = "SFTP"
  port            = 22
  username        = "sftpuser"
  password        = var.sftp_password
  backup_location = "/backups/ssp-cluster"
  ssh_public_key  = var.sftp_host_key
}
