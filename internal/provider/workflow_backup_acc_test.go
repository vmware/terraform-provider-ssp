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
// configuration resources, so each step first waits for any backup in progress.
// Run one step with, for example, -run 'TestAccBackupRestoreWorkflow/Backup'.
func TestAccBackupRestoreWorkflow(t *testing.T) {
	waitIdle := func(t *testing.T) { testAccWaitNoBackupInProgress(t) }

	testAccRunWorkflow(t, []testAccWorkflowStep{
		{"WaitIdle", waitIdle},

		{"BackupConfig", testAccBackupConfigResource},
		{"BackupConfig_PlanTimeValidation", testAccBackupConfigResource_PlanTimeValidation},
		{"BackupConfig_Rejected", testAccBackupConfigResource_Rejected},
		{"BackupConfig_Drift", testAccBackupConfigResource_Drift},

		{"RecurringBackupConfig", func(t *testing.T) { waitIdle(t); testAccRecurringBackupConfigResource(t) }},
		{"RecurringBackupConfig_MissingBlock", testAccRecurringBackupConfigResource_MissingBlock},
		{"RecurringBackupConfig_Rejected", func(t *testing.T) { waitIdle(t); testAccRecurringBackupConfigResource_Rejected(t) }},
		{"RecurringBackupConfig_Drift", func(t *testing.T) { waitIdle(t); testAccRecurringBackupConfigResource_Drift(t) }},

		// The backup server must exist from here on; fail once, with the reason,
		// instead of in every step below.
		{"BackupServerConfigured", testAccRequireBackupConfigured},

		{"Backup", func(t *testing.T) { waitIdle(t); testAccBackupResource(t) }},
		{"Backup_NameBoundaries", func(t *testing.T) { waitIdle(t); testAccBackupResource_NameBoundaries(t) }},
		{"Backup_Invalid", testAccBackupResource_Invalid},

		{"Restore_InvalidAction", testAccRestoreResource_InvalidAction},
		{"Restore_UnknownBackup", testAccRestoreResource_UnknownBackup},
		{"Restore", func(t *testing.T) { waitIdle(t); testAccRestoreResource(t) }},
		{"PlatformUp", func(t *testing.T) { testAccWaitForPlatformUp(t, 30*time.Minute) }},
	})
}
