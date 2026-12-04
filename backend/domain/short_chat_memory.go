package domain

import "time"

type ShortChatMemory struct {
	Enabled  bool                   `json:"enabled"`
	Revision int                    `json:"revision"`
	Entries  []ShortChatMemoryEntry `json:"entries"`
}

type ShortChatMemoryEntry struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	Pending   bool      `json:"pending"`
	UpdatedAt time.Time `json:"updatedAt"`
}
