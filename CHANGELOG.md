# Changelog

All notable changes to the `terraform-provider-ssp` project will be documented in this file.

## 1.0.0

NOTES:
* `resource/ssp_site`: The NSX Manager credentials in `site_connection_info` (`username`, `password`) are stored in the Terraform state file in **plaintext**. They are marked `Sensitive`, which only hides them from CLI and plan output. They are neither encrypted nor write-only. They are kept because offboarding (`DELETE /ssp/sites`) and reconnect need the credentials again, and Terraform passes only the saved state to a delete.
