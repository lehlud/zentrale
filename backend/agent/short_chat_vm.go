package agent

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/lklehnert/zentrale/domain"
	"github.com/lklehnert/zentrale/remote"
)

const shortChatVMKind = "short_chat_vm_placement"

type shortChatVMPlacement struct {
	TargetMachineID string    `json:"targetMachineId"`
	TargetPoolID    string    `json:"targetPoolId"`
	MemberID        string    `json:"memberId"`
	UsedAt          time.Time `json:"usedAt"`
	Stopped         bool      `json:"stopped"`
}

const shortChatVMIdleTime = 3 * time.Minute

func validateShortChatCommand(command string) error {
	if strings.TrimSpace(command) == "" || strings.ContainsRune(command, '\x00') {
		return errors.New("a short-chat command must be non-empty and contain no NUL bytes")
	}
	return nil
}

func (engine *Engine) prewarmLocalShortChatBase() {
	settings, err := engine.ShortChatSettings()
	if err != nil || !settings.Local {
		return
	}
	ctx, cancel := context.WithTimeout(engine.ctx, 6*time.Minute)
	defer cancel()
	if err := remote.PrewarmLocalShortChatBase(ctx, engine.installationID); err != nil && ctx.Err() == nil {
		slog.Warn("could not prepare the local short-chat base image", "error", err)
	}
}

// RunShortChatCommand provisions only when asked to execute a command. The
// target IDs must come from administrator settings, never from tool arguments.
func (engine *Engine) RunShortChatCommand(
	ctx context.Context,
	chat domain.Agent,
	machineID, poolID, command string,
	attachmentIDs ...string,
) (string, error) {
	return engine.runShortChatCommand(ctx, chat, machineID, poolID, command, attachmentIDs, nil)
}

func (engine *Engine) runShortChatCommand(
	ctx context.Context,
	chat domain.Agent,
	machineID, poolID, command string,
	attachmentIDs []string,
	shareFiles []shortChatShareFile,
) (string, error) {
	if err := validateShortChatCommand(command); err != nil {
		return "", err
	}
	if err := engine.verifyShortChatVMOwner(chat); err != nil {
		return "", err
	}
	attachments, err := engine.inputAttachments(chat, attachmentIDs)
	if err != nil {
		return "", err
	}
	if len(shareFiles) > 0 {
		remote.ReportStartupPhase(ctx, "reading_shares")
	}
	files, err := engine.readShortChatShareFiles(ctx, chat.ID, shareFiles)
	if err != nil {
		return "", err
	}
	return engine.withShortChatVM(ctx, chat, machineID, poolID, func(ctx context.Context, connection *remote.Connection, machine domain.Machine, userScope, chatDirectory string) (string, error) {
		var input io.Reader
		if len(attachments)+len(files) > 0 {
			reader, writer := io.Pipe()
			defer reader.Close()
			input = reader
			go func() {
				_ = writer.CloseWithError(engine.writeChatInputs(writer, chat.ID, attachments, files))
			}()
		}
		return remote.RunShortChatVM(ctx, connection, machine, userScope, chatDirectory, command, input)
	})
}

func (engine *Engine) withShortChatVM(
	ctx context.Context,
	chat domain.Agent,
	machineID, poolID string,
	run func(context.Context, *remote.Connection, domain.Machine, string, string) (string, error),
) (string, error) {
	if (machineID == "") == (poolID == "") {
		return "", errors.New("short-chat execution requires one configured machine or pool")
	}
	if err := engine.verifyShortChatVMOwner(chat); err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	userScope, chatDirectory := engine.shortChatWorkspace(chat)
	entry, _ := engine.vmOperations.LoadOrStore(userScope, &vmOperation{gate: make(chan struct{}, 1)})
	operation := entry.(*vmOperation)
	remote.ReportStartupPhase(ctx, "waiting_runtime")
	if err := operation.Lock(ctx); err != nil {
		return "", err
	}
	defer operation.Unlock()
	remote.ReportStartupPhase(ctx, "selecting_environment")

	if err := engine.verifyShortChatVMOwner(chat); err != nil {
		return "", err
	}
	settings, err := engine.ShortChatSettings()
	if err != nil {
		return "", err
	}
	if err := engine.expireShortChatVM(ctx, chat.ChatOwnerID, userScope, settings.VMLifetimeDays); err != nil {
		return "", errors.New("could not retire the expired short-chat VM")
	}
	placement, pinned, err := engine.loadShortChatPlacement(chat.ChatOwnerID, machineID, poolID)
	if err != nil {
		return "", err
	}

	// This value is routing-only: never resolve sources, Git credentials, or
	// storage from a real project.
	target := domain.Project{ManagedWorkspace: true}
	if machineID != "" {
		target.MachineIDs = []string{machineID}
	} else {
		target.PoolIDs = []string{poolID}
	}
	var connection *remote.Connection
	var machine domain.Machine
	if machineID == remote.LocalShortChatMachineID {
		connection, machine, err = remote.LocalShortChatConnection(engine.installationID)
	} else {
		remote.ReportStartupPhase(ctx, "connecting")
		connection, machine, err = engine.Remote.ConnectForJob(ctx, target, userScope, placement.MemberID, false, nil)
		defer engine.Remote.Release(userScope)
	}
	if err != nil {
		return "", shortChatVMFailure(ctx)
	}
	defer connection.Close()

	if _, err := remote.ShortChatMachine(machine); err != nil {
		return "", err
	}
	if !pinned {
		placement.MemberID = machine.ID
	}
	placement.UsedAt, placement.Stopped = time.Now().UTC(), false
	if err := engine.Store.Save(shortChatVMKind, chat.ChatOwnerID, "", placement); err != nil {
		return "", errors.New("could not save short-chat VM placement")
	}
	defer func() {
		placement.UsedAt = time.Now().UTC()
		_ = engine.Store.Save(shortChatVMKind, chat.ChatOwnerID, "", placement)
	}()
	if err := engine.verifyShortChatVMOwner(chat); err != nil {
		return "", err
	}

	output, err := run(ctx, connection, machine, userScope, chatDirectory)
	if err != nil {
		var commandError *remote.ShortChatCommandError
		if errors.As(err, &commandError) {
			return "", commandError
		}
		return "", shortChatVMFailure(ctx)
	}
	return output, nil
}

func (engine *Engine) writeChatInputs(output io.Writer, chatID string, attachments []domain.Attachment, files []shortChatInputFile) error {
	archive := tar.NewWriter(output)
	writeFile := func(name string, data []byte) error {
		header := tar.Header{Name: name, Mode: 0600, Size: int64(len(data))}
		if err := archive.WriteHeader(&header); err != nil {
			return err
		}
		_, err := archive.Write(data)
		return err
	}
	for _, attachment := range attachments {
		name, err := attachmentFilename(attachment.Name)
		if err != nil || !inputIDPattern.MatchString(attachment.ID) {
			return errors.New("invalid chat attachment name or ID")
		}
		_, data, err := engine.Store.Attachment(chatID, attachment.ID)
		if err != nil || int64(len(data)) != attachment.Size {
			return errors.New("chat attachment is unavailable")
		}

		if err := writeFile(attachment.ID+"/"+name, data); err != nil {
			return err
		}
	}
	for _, file := range files {
		if err := writeFile(file.name, file.data); err != nil {
			return err
		}
	}
	return archive.Close()
}

func (engine *Engine) reconcileShortChatVMs(ctx context.Context) {
	settings, err := engine.ShortChatSettings()
	if err != nil {
		return
	}
	owners, err := engine.Store.ShortChatVMOwners()
	if err != nil {
		return
	}

	for _, ownerID := range owners {
		scope, _ := engine.shortChatWorkspace(domain.Agent{ChatOwnerID: ownerID})
		entry, _ := engine.vmOperations.LoadOrStore(scope, &vmOperation{gate: make(chan struct{}, 1)})
		operation := entry.(*vmOperation)
		select {
		case operation.gate <- struct{}{}:
			if err := engine.expireShortChatVM(ctx, ownerID, scope, settings.VMLifetimeDays); err == nil {
				engine.stopIdleShortChatVM(ctx, ownerID, scope)
			} else {
				slog.Warn("could not retire an expired short-chat VM", "error", err)
			}
			operation.Unlock()
		case <-ctx.Done():
			return
		default:
			// A command owns this user's VM; never interrupt it.
		}
	}
}

// The per-owner VM operation lock is held by the caller. Idle stops and new
// commands never renew the lifetime of the disk or its shared scratch data.
func (engine *Engine) expireShortChatVM(ctx context.Context, ownerID, scope string, days int) error {
	cutoff := time.Now().Add(-time.Duration(days) * shortChatDay)
	expired, err := engine.Store.ShortChatVMExpired(ownerID, cutoff)
	if err != nil || !expired {
		return err
	}

	var placement shortChatVMPlacement
	if err := engine.Store.Load(shortChatVMKind, ownerID, &placement); err != nil {
		return err
	}

	cleanup, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	connection, machine, err := engine.dialShortChatVM(cleanup, placement.MemberID)
	if err != nil {
		return err
	}
	defer connection.Close()
	if err := remote.RemoveShortChatVM(cleanup, connection, machine, scope); err != nil {
		return err
	}

	return engine.Store.Remove(shortChatVMKind, ownerID)
}

func (engine *Engine) stopIdleShortChatVM(ctx context.Context, ownerID, scope string) {
	var placement shortChatVMPlacement
	if engine.Store.Load(shortChatVMKind, ownerID, &placement) != nil || placement.Stopped {
		return
	}
	if placement.UsedAt.IsZero() {
		placement.UsedAt = time.Now().UTC()
		_ = engine.Store.Save(shortChatVMKind, ownerID, "", placement)
		return
	}
	if time.Since(placement.UsedAt) < shortChatVMIdleTime {
		return
	}

	stop, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	connection, machine, err := engine.dialShortChatVM(stop, placement.MemberID)
	if err != nil {
		return
	}
	defer connection.Close()
	if err := remote.StopShortChatVM(stop, connection, machine, scope); err == nil {
		placement.Stopped = true
		_ = engine.Store.Save(shortChatVMKind, ownerID, "", placement)
	}
}

func (engine *Engine) dialShortChatVM(ctx context.Context, memberID string) (*remote.Connection, domain.Machine, error) {
	if memberID == remote.LocalShortChatMachineID {
		return remote.LocalShortChatConnection(engine.installationID)
	}

	machine, err := engine.Remote.Connector.Machine(memberID)
	if err != nil {
		return nil, machine, err
	}
	machine, err = remote.ShortChatMachine(machine)
	if err != nil {
		return nil, machine, err
	}

	connection, err := engine.Remote.Connector.Dial(ctx, memberID)
	return connection, machine, err
}

func (engine *Engine) verifyShortChatVMOwner(chat domain.Agent) error {
	var stored domain.Agent
	if chat.ChatOwnerID == "" || chat.ProjectID != "" ||
		engine.Store.Load("agent", chat.ID, &stored) != nil ||
		stored.ChatOwnerID != chat.ChatOwnerID || stored.ProjectID != "" ||
		stored.Role != "main" || stored.ParentID != "" {
		return errors.New("short chat is unavailable")
	}
	return engine.activeChatOwner(stored)
}

func (engine *Engine) shortChatWorkspace(chat domain.Agent) (string, string) {
	// The runner accepts at most 80 characters, including its project- prefix.
	scope := "shortchat-" + shortChatDigest(engine.installationID, chat.ChatOwnerID)[:56]
	return scope, "chat-" + shortChatDigest(scope, chat.ID)
}

func (engine *Engine) loadShortChatPlacement(ownerID, machineID, poolID string) (shortChatVMPlacement, bool, error) {
	var placement shortChatVMPlacement
	err := engine.Store.Load(shortChatVMKind, ownerID, &placement)
	if errors.Is(err, sql.ErrNoRows) {
		return shortChatVMPlacement{TargetMachineID: machineID, TargetPoolID: poolID}, false, nil
	}
	if err != nil {
		return placement, false, errors.New("could not load short-chat VM placement")
	}
	if placement.MemberID == "" || placement.TargetMachineID != machineID || placement.TargetPoolID != poolID {
		// Never silently create a second VM or abandon the existing disk.
		return placement, false, errors.New("short-chat VM is pinned to a different target; explicit migration is required")
	}
	return placement, true, nil
}

func shortChatDigest(scope, value string) string {
	digest := sha256.Sum256([]byte(scope + "\x00" + value))
	return hex.EncodeToString(digest[:])
}

func shortChatVMFailure(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("short-chat MicroVM execution failed")
}
