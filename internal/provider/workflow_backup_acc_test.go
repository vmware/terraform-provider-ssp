// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider_test

import (
	"testing"
	"time"
)

// TestAccBackupRestoreWorkflow runs every backup, backup-configuration and
// restore test as one ordered workflow, because they share platform state:
//
//  1. BackupConfig*: configure the SFTP backup server (a singleton the later
//     steps need).
//  2. RecurringBackupConfig*: the recurring schedule, which the platform refuses
//     to change while a backup runs.
//  3. Backup*: takes real backups, which need the backup server from step 1.
//  4. Restore*: restores the whole platform, so it runs last and waits for the
//     platform to be UP again.
//
// While a backup or restore runs the platform refuses writes to the other
// configuration resources, so each step first waits for any backup in progress (testAccRunWorkflow does
// that), and the Backup and Restore steps also wait for a bundle upload.
// Run one step with, for example, -run 'TestAccBackupRestoreWorkflow/Backup'.
func TestAccBackupRestoreWorkflow(t *testing.T) {
	// testAccRunWorkflow already waits for a running backup before every step.
	// Starting a backup or a restore is also refused while a security content
	// bundle is being uploaded, which the platform does by itself after a deploy,
	// so those steps wait for that as well.
	waitReady := testAccWaitBackupReady

	testAccRunWorkflow(t, []testAccWorkflowStep{
		{"BackupConfig", testAccBackupConfigResource},
		{"BackupConfig_PlanTimeValidation", testAccBackupConfigResource_PlanTimeValidation},
		{"BackupConfig_Rejected", testAccBackupConfigResource_Rejected},
		{"BackupConfig_Drift", testAccBackupConfigResource_Drift},

		{"RecurringBackupConfig", testAccRecurringBackupConfigResource},
		{"RecurringBackupConfig_MissingBlock", testAccRecurringBackupConfigResource_MissingBlock},
		{"RecurringBackupConfig_Rejected", testAccRecurringBackupConfigResource_Rejected},
		{"RecurringBackupConfig_Drift", testAccRecurringBackupConfigResource_Drift},

		// The backup server must exist from here on; fail once, with the reason,
		// instead of in every step below.
		{"BackupServerConfigured", testAccRequireBackupConfigured},

		{"Backup", func(t *testing.T) { waitReady(t); testAccBackupResource(t) }},
		{"Backup_NameBoundaries", func(t *testing.T) { waitReady(t); testAccBackupResource_NameBoundaries(t) }},
		{"Backup_Invalid", testAccBackupResource_Invalid},

		{"Restore_InvalidAction", testAccRestoreResource_InvalidAction},
		{"Restore_UnknownBackup", testAccRestoreResource_UnknownBackup},
		{"Restore", func(t *testing.T) { waitReady(t); testAccRestoreResource(t) }},
		{"PlatformUp", func(t *testing.T) { testAccWaitForPlatformUp(t, 30*time.Minute) }},
	})
}
