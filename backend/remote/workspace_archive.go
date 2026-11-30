package remote

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/lklehnert/zentrale/domain"
)

// VerifyArchiveGit checks one already verified ownership receipt at a time.
// A storage volume may have a different root from the live project's VM.
func VerifyArchiveGit(ctx context.Context, conn *Connection, machine domain.Machine, projectID, workspace string) (err error) {
	machine, execution, err := archiveInspection(conn, machine, projectID, workspace)
	if err != nil {
		return err
	}

	setup, cancel := context.WithTimeout(ctx, ManagedVMSetupTimeout)
	command, level, err := Sandbox(setup, conn, machine, execution)
	cancel()
	if level == SandboxMicroVM || level == SandboxBubblewrap {
		defer func() {
			// A canceled or failed verification can already have started a VM.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			if errCleanup := removeArchiveInspection(cleanup, conn, machine, execution, level); errCleanup != nil {
				err = errors.Join(err, fmt.Errorf("clean up archive inspection: %w", errCleanup))
			}
		}()
	}
	if err != nil {
		return err
	}

	check, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if level == SandboxBubblewrap {
		if _, err := Run(check, conn, PrepareProjectScratchCommand(execution.TemporaryDirectory)); err != nil {
			return err
		}
	}
	_, err = Run(check, conn, command)
	return err
}

func archiveInspection(conn *Connection, machine domain.Machine, projectID, workspace string) (domain.Machine, Execution, error) {
	machine = WithMachineDefaults(machine)
	if machine.MicroVMCommand != "" || machine.Sandbox == SandboxDisabled {
		return machine, Execution{}, errors.New("archive checks require an isolated workspace with the built-in sandbox")
	}
	if !ValidID(projectID) {
		return machine, Execution{}, errors.New("invalid archive project identity")
	}

	// The inspection mounts the owned directory as its workspace. Additional
	// volumes and GPU devices are unrelated to the Git check.
	machine.Storage, machine.StorageMounts, machine.QuotaCommand = nil, nil, nil
	machine.GPUDevices, machine.Properties = nil, nil
	digest := sha256.Sum256([]byte(projectID + "\x00" + workspace))
	inspectionID := fmt.Sprintf("archive-verify-%x", digest[:28])
	return machine, Execution{
		AgentID:            EditorScopeID(inspectionID, ""),
		ProjectID:          inspectionID,
		Workspace:          workspace,
		TemporaryDirectory: conn.ProjectTemporaryDirectory(inspectionID),
		Command:            ArchiveGitCommand(),
	}, nil
}

func removeArchiveInspection(ctx context.Context, conn *Connection, machine domain.Machine, execution Execution, level string) error {
	if level == SandboxMicroVM {
		if _, err := ManageMicroVM(ctx, conn, machine, "remove", execution); err != nil {
			return err
		}
		if err := RetireMovedVM(ctx, conn, execution); err != nil {
			return err
		}
	}
	return RemoveProjectMoveScratch(ctx, conn, execution.ProjectID)
}
