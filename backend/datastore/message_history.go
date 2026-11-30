package datastore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/lklehnert/zentrale/domain"
)

func (i *Instance) MessageHistory(ctx context.Context, agentID string) ([]domain.Message, error) {
	return i.readMessageHistory(ctx, agentID, "", "")
}

type ProjectHistory struct {
	EarlierInstructions []domain.Message
	Recent              []domain.Message
	Total               int
}

// Read the recent suffix and the older records needed for instruction retention
// in one SQLite snapshot. The audit transcript stays available for explicit reads.
func (i *Instance) ProjectHistory(ctx context.Context, agentID string, floor, limit int, includeEvents bool) (ProjectHistory, error) {
	var history ProjectHistory
	if i == nil || i.Closed() {
		return history, errClosed
	}
	rows, err := i.readDB().QueryContext(ctx, `
		WITH recent AS MATERIALIZED (
			SELECT data, created_at, id FROM resources
			WHERE kind='message' AND parent_id=:agent
			ORDER BY created_at DESC, id DESC LIMIT :limit
		), first_recent AS (
			SELECT created_at, id FROM recent ORDER BY created_at, id LIMIT 1
		), floor AS (
			SELECT created_at, id FROM resources
			WHERE kind='message' AND parent_id=:agent
			ORDER BY created_at, id LIMIT 1 OFFSET :floor
		), selected AS (
			SELECT data, created_at, id, 1 AS recent FROM recent
			UNION ALL
			SELECT data, created_at, id, 0 FROM resources
			WHERE kind='message' AND parent_id=:agent
			AND (created_at, id)>=(SELECT created_at, id FROM floor)
			AND (created_at, id)<(SELECT created_at, id FROM first_recent)
			AND (data->>'role'='user' OR (:events AND data->>'role'='event'))
		)
		SELECT data, recent, (
			SELECT count(*) FROM resources WHERE kind='message' AND parent_id=:agent
		) FROM selected ORDER BY created_at, id`,
		sql.Named("agent", agentID), sql.Named("limit", limit), sql.Named("floor", floor), sql.Named("events", includeEvents))
	if err != nil {
		return history, err
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		var recent bool
		if err := rows.Scan(&data, &recent, &history.Total); err != nil {
			return history, err
		}
		var message domain.Message
		if err := json.Unmarshal(data, &message); err != nil {
			return history, err
		}
		if recent {
			history.Recent = append(history.Recent, message)
		} else {
			history.EarlierInstructions = append(history.EarlierInstructions, message)
		}
	}
	return history, rows.Err()
}

// ReviewHistory returns a suffix starting at an event boundary. The latest
// review and all its inspections remain intact. The offset keeps context
// boundaries in the same coordinates as the full audit history.
func (i *Instance) ReviewHistory(ctx context.Context, agentID string, groups int) ([]domain.Message, int, error) {
	if i == nil || i.Closed() {
		return nil, 0, errClosed
	}
	db := i.readDB()
	var timestamp, id string
	err := db.QueryRowContext(ctx, `
		SELECT CAST(created_at AS TEXT), id FROM resources
		WHERE kind='message' AND parent_id=? AND data->>'role'='event'
		ORDER BY created_at DESC, id DESC LIMIT 1 OFFSET ?`, agentID, groups-1).Scan(&timestamp, &id)
	if errors.Is(err, sql.ErrNoRows) {
		messages, err := i.MessageHistory(ctx, agentID)
		return messages, 0, err
	}
	if err != nil {
		return nil, 0, err
	}

	var offset int
	err = db.QueryRowContext(ctx, `
		SELECT count(*) FROM resources
		WHERE kind='message' AND parent_id=? AND (created_at, id)<(?, ?)`,
		agentID, timestamp, id).Scan(&offset)
	if err != nil {
		return nil, 0, err
	}
	messages, err := i.readMessageHistory(ctx, agentID, timestamp, id)
	return messages, offset, err
}

func (i *Instance) readMessageHistory(ctx context.Context, agentID, timestamp, id string) ([]domain.Message, error) {
	if i == nil || i.Closed() {
		return nil, errClosed
	}
	query := `SELECT data FROM resources WHERE kind='message' AND parent_id=?`
	args := []any{agentID}
	if id != "" {
		query += ` AND (created_at, id)>=(?, ?)`
		args = append(args, timestamp, id)
	}
	rows, err := i.readDB().QueryContext(ctx, query+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []domain.Message
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var message domain.Message
		if err := json.Unmarshal(data, &message); err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, rows.Err()
}
