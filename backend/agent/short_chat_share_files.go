package agent

import (
	"context"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/lklehnert/zentrale/fileshare"
)

type shortChatShareFile struct {
	ShareID string `json:"shareId"`
	Path    string `json:"path"`
}

func shortChatShareFiles(value any) ([]shortChatShareFile, error) {
	if value == nil {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok || len(items) > maxAttachmentsPerMessage {
		return nil, errors.New("invalid shareFiles list")
	}

	files := make([]shortChatShareFile, 0, len(items))
	for _, item := range items {
		args, _ := item.(map[string]any)
		file := shortChatShareFile{ShareID: stringArg(args, "shareId"), Path: stringArg(args, "path")}
		if !inputIDPattern.MatchString(file.ShareID) || file.Path == "" || len(file.Path) > 4096 {
			return nil, errors.New("each shareFiles entry needs a share ID and an original file path")
		}
		files = append(files, file)
	}
	return files, nil
}

type shortChatInputFile struct {
	name string
	data []byte
}

func (engine *Engine) readShortChatShareFiles(ctx context.Context, chatID string, refs []shortChatShareFile) ([]shortChatInputFile, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	files := make([]shortChatInputFile, 0, len(refs))
	remaining := int64(fileshare.MaxReadBytes)
	for i, ref := range refs {
		share, username, err := engine.chatFileShare(chatID, ref.ShareID)
		if err != nil {
			return nil, fmt.Errorf("shareFiles entry %d: %w", i+1, chatShareActionError(err, "could not open this file share"))
		}
		data, err := share.ReadOriginal(ctx, username, ref.Path, max(1, remaining))
		if errors.Is(err, fileshare.ErrTooLarge) || int64(len(data)) > remaining {
			return nil, errors.New("selected share files exceed 16 MiB per command")
		}
		if err != nil {
			return nil, fmt.Errorf("shareFiles entry %d: %w", i+1, chatShareActionError(err, "could not read this original share file"))
		}
		remaining -= int64(len(data))
		// Uploaded attachment IDs cannot contain a dot. Separate directories
		// also allow multiple originals with the same basename.
		name := fmt.Sprintf("share.%d/%s", i+1, path.Base(ref.Path))
		files = append(files, shortChatInputFile{name: name, data: data})
	}
	return files, nil
}
