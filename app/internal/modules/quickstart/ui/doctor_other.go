//go:build !windows

package ui

import (
	"context"
	"os/exec"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
)

func hideDoctorCmdWindow(_ *exec.Cmd) {}

func inspectDoctorPSExecutionPolicy(_ context.Context) doctorPSPolicyState {
	return doctorPSPolicyState{}
}

func fixDoctorPSExecutionPolicyWithBackup(_ context.Context, _ string) (appcfg.RollbackFileEntry, error) {
	return appcfg.RollbackFileEntry{}, nil
}

func loadDoctorWinEnvSnapshot() doctorWinEnvSnapshot {
	return doctorWinEnvSnapshot{loaded: true}
}

func scanDoctorWinEnvConflicts(_ string) []envConflictItem {
	return nil
}

func scanDoctorWinEnvConflictsFromSnapshot(_ string, _ doctorWinEnvSnapshot) []envConflictItem {
	return nil
}

func readDoctorWinEnvVar(_ string) string {
	return ""
}

func readDoctorWinEnvVarFromSnapshot(_ string, _ doctorWinEnvSnapshot) string {
	return ""
}

func locateDoctorGitBash(_ envscan.Environment) string {
	return ""
}

func detectDoctorMissingUserPathDirs(_ envscan.Environment) []doctorMissingPathDir {
	return nil
}

func detectDoctorMissingUserPathDirsFromSnapshot(_ envscan.Environment, _ doctorWinEnvSnapshot) []doctorMissingPathDir {
	return nil
}

func cleanDoctorAgentEnvConflicts(_ []envConflictItem, _ string) (doctorEnvMutationResult, error) {
	return doctorEnvMutationResult{}, nil
}

func setDoctorUserEnvVarWithBackup(_, _, _ string) (doctorEnvMutationResult, error) {
	return doctorEnvMutationResult{}, nil
}

func appendDoctorUserPathWithBackup(dir, _ string) (doctorPathUpdateResult, error) {
	return doctorPathUpdateResult{Dir: dir}, nil
}
