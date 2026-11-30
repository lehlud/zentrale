package agent

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/lklehnert/zentrale/domain"
	"github.com/lklehnert/zentrale/remote"
)

var errProjectOperationActive = errors.New("a project operation is in progress")

const projectMaintenanceKind = "project_maintenance"

type projectMaintenanceReceipt struct {
	domain.ProjectOperation
	ProjectID string `json:"projectId"`
}

func (engine *Engine) recoverProjectMaintenance() error {
	receipts, err := loadResources[projectMaintenanceReceipt](engine, projectMaintenanceKind)
	if err != nil {
		return err
	}
	for _, receipt := range receipts {
		if engine.ProjectOperation(receipt.ProjectID).Active {
			continue
		}
		if receipt.Active {
			receipt.Active = false
			receipt.Error = "the project operation was interrupted by a service restart; retry the operation"
		}
		engine.publishProjectOperation(receipt.ProjectID, receipt.ProjectOperation)
	}
	return nil
}

func (engine *Engine) ProjectOperation(id string) domain.ProjectOperation {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return engine.projectMaintenance[id]
}

func (engine *Engine) publishProjectOperation(id string, operation domain.ProjectOperation) {
	engine.mu.Lock()
	changed := engine.projectMaintenance[id] != operation
	if changed {
		if operation.Kind == "" {
			delete(engine.projectMaintenance, id)
		} else {
			if engine.projectMaintenance == nil {
				engine.projectMaintenance = make(map[string]domain.ProjectOperation)
			}
			engine.projectMaintenance[id] = operation
		}
	}
	engine.mu.Unlock()
	if changed {
		engine.Emit("resources", "", nil)
	}
}

func (engine *Engine) projectOperationPhase(id, operationID, phase string) {
	operation := engine.ProjectOperation(id)
	if operation.ID == operationID && operationID != "" {
		operation.Phase = phase
		engine.publishProjectOperation(id, operation)
	}
}

// StartProjectMaintenance admits an owner-authorized operation before stopping
// work. The operation belongs to the engine, so closing a browser cannot cancel it.
func (engine *Engine) StartProjectMaintenance(id, ownerID, kind, machineID, poolID string) error {
	engine.configMu.Lock()
	defer engine.configMu.Unlock()
	if err := engine.ctx.Err(); err != nil {
		return err
	}
	var project domain.Project
	if err := engine.Store.Load("project", id, &project); err != nil || ownerID == "" || project.Owner() != ownerID {
		return errors.New("project owner required")
	}
	if kind != "archive" && kind != "move" && kind != "delete" && kind != "reset" {
		return errors.New("unsupported project operation")
	}
	if kind == "archive" && !project.ManagedWorkspace {
		return errors.New("only managed workspaces can be archived safely")
	}
	if project.Archived && kind == "archive" && !project.ArchivePending {
		return nil
	}
	current := engine.ProjectOperation(id)
	retryMove := kind == "move" && current.Kind == kind && current.Error != "" && current.Active
	if current.Active && !retryMove {
		return errProjectOperationActive
	}
	if retryMove && (current.MachineID != machineID || current.PoolID != poolID) {
		return errors.New("retry the pending move to its original destination")
	}
	if !retryMove && !(kind == "archive" && project.Archived) {
		if err := engine.projectAvailable(id); err != nil {
			return err
		}
	}
	agents, err := engine.Store.ProjectAgentIDs(id)
	if err != nil {
		return err
	}
	family := map[string]bool{remote.EditorScopeID(id, ""): true}
	for _, agentID := range agents {
		if engine.agentRemoving(agentID) {
			return errAgentRemoving
		}
		family[agentID] = true
	}
	terminal, err := engine.Store.HasTerminalAttachment(id, "")
	if err != nil {
		return err
	}
	if terminal || engine.Editors.HasActive(family, "") {
		return errors.New("close project editors and terminals before starting this operation")
	}
	operation := domain.ProjectOperation{
		ID: NewID(), Kind: kind, Phase: "stopping", Active: true,
		MachineID: machineID, PoolID: poolID,
	}
	// Archive and reset do not have the move and deletion workers' durable
	// receipts. Retain their admission so a service restart can report it.
	saveReceipt := kind == "archive" || kind == "reset"
	if saveReceipt {
		if err := engine.Store.Save(projectMaintenanceKind, id, id, projectMaintenanceReceipt{operation, id}); err != nil {
			return err
		}
	}
	engine.publishProjectOperation(id, operation)
	engine.workers.Go(func() {
		err := engine.stopProjectWork(engine.ctx, id, agents, family)
		if err == nil {
			err = engine.executeProjectMaintenance(engine.ctx, project, operation)
		}
		if engine.ctx.Err() != nil || engine.ProjectOperation(id).ID != operation.ID {
			return // Move and deletion use their own durable state after admission.
		}
		if saveReceipt {
			var saveErr error
			if err == nil {
				saveErr = engine.Store.Remove(projectMaintenanceKind, id)
			} else {
				operation = engine.ProjectOperation(id)
				operation.Active, operation.Error = false, err.Error()
				saveErr = engine.Store.Save(projectMaintenanceKind, id, id, projectMaintenanceReceipt{operation, id})
			}
			if saveErr != nil {
				slog.Warn("save project operation result", "project", id, "error", saveErr)
			}
		}
		if err == nil {
			engine.publishProjectOperation(id, domain.ProjectOperation{})
		} else if retryMove {
			current.Error = err.Error()
			engine.publishProjectOperation(id, current)
		} else {
			operation = engine.ProjectOperation(id)
			operation.Active, operation.Error = false, err.Error()
			engine.publishProjectOperation(id, operation)
		}
	})
	return nil
}

func (engine *Engine) stopProjectWork(ctx context.Context, id string, agents []string, family map[string]bool) error {
	for _, agentID := range agents {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := engine.Stop(agentID); err != nil {
			return err
		}
	}
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for {
		engine.mu.Lock()
		starting := engine.editorPreparing[id] > 0
		engine.mu.Unlock()
		if !starting && !engine.agentsAreBusy(family) {
			return ctx.Err()
		}
		select {
		case <-wait.Done():
			return errors.New("project work is still stopping; retry the operation")
		case <-poll.C:
		}
	}
}

func (engine *Engine) executeProjectMaintenance(ctx context.Context, project domain.Project, operation domain.ProjectOperation) error {
	switch operation.Kind {
	case "archive":
		return engine.archiveProject(ctx, project.ID, project.Owner(), operation.ID)
	case "move":
		return engine.startProjectMove(project.ID, operation.MachineID, operation.PoolID, operation.ID)
	case "delete":
		engine.configMu.Lock()
		defer engine.configMu.Unlock()
		return engine.deleteProject(project.ID, operation.ID)
	case "reset":
		engine.projectOperationPhase(project.ID, operation.ID, "resetting")
		return engine.resetProjectVM(ctx, project.ID, operation.ID)
	}
	return errors.New("unsupported project operation")
}
