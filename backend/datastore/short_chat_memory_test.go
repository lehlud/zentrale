package datastore

import (
	"path/filepath"
	"testing"

	"github.com/lklehnert/zentrale/domain"
)

func TestShortChatMemorySurvivesReopening(t *testing.T) {
	path := filepath.Join(t.TempDir(), "zentrale.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const owner = "profile-owner"
	if err := store.InsertAccount(Account{
		User: domain.User{ID: owner, Username: owner, Role: "user"}, PasswordHash: "test-hash",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateShortChatMemory(t.Context(), owner, 0, func(memory *domain.ShortChatMemory) (bool, error) {
		if !memory.Enabled {
			t.Error("memory should be enabled for an account without saved settings")
		}
		memory.Enabled = false
		memory.Entries = append(memory.Entries, domain.ShortChatMemoryEntry{ID: "memory", Text: "Prefer short examples."})
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if memory, err := reopened.ShortChatMemory(t.Context(), owner); err != nil || memory.Enabled || memory.Revision != 1 ||
		len(memory.Entries) != 1 || memory.Entries[0].Text != "Prefer short examples." {
		t.Fatalf("lost remembered preference or opt-out after reopening: %+v, %v", memory, err)
	}
}
