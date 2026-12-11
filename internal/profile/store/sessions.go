// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// ChatSession is one interactive conversation with the agent, resumable from
// the encrypted store. Title is the first user message, bounded.
type ChatSession struct {
	ID        string    `json:"id"`
	ProfileID string    `json:"profileId"`
	Workspace string    `json:"workspace"`
	Title     string    `json:"title"`
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Messages  int       `json:"messages"`
}

// ChatMessage is one transcript entry. Payload is the caller's JSON encoding
// of the message (the engine's Message type); the store treats it as opaque
// so it never depends on the engine package.
type ChatMessage struct {
	Seq       int             `json:"seq"`
	Role      string          `json:"role"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"createdAt"`
}

// PutChatSession inserts or updates a session header.
func (s *Store) PutChatSession(ctx context.Context, c ChatSession) error {
	if c.ID == "" || c.ProfileID == "" {
		return fmt.Errorf("chat session id and profile id are required")
	}
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = now
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO chat_sessions(id,profile_id,workspace,title,provider,model,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET title=excluded.title,provider=excluded.provider,model=excluded.model,updated_at=excluded.updated_at`,
		c.ID, c.ProfileID, c.Workspace, c.Title, c.Provider, c.Model, formatTime(c.CreatedAt), formatTime(c.UpdatedAt))
	return err
}

// AppendChatMessages appends messages in order after the session's current
// last seq and bumps the session's updated_at. It is atomic per call.
func (s *Store) AppendChatMessages(ctx context.Context, sessionID string, msgs []ChatMessage) error {
	if len(msgs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var next int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0)+1 FROM chat_messages WHERE session_id=?`, sessionID).Scan(&next); err != nil {
		return err
	}
	now := time.Now().UTC()
	for i, m := range msgs {
		at := m.CreatedAt
		if at.IsZero() {
			at = now
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chat_messages(session_id,seq,role,payload,created_at) VALUES(?,?,?,?,?)`,
			sessionID, next+i, m.Role, string(m.Payload), formatTime(at)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_sessions SET updated_at=? WHERE id=?`, formatTime(now), sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// ChatMessages returns a session's transcript in order.
func (s *Store) ChatMessages(ctx context.Context, sessionID string) ([]ChatMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq,role,payload,created_at FROM chat_messages WHERE session_id=? ORDER BY seq`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatMessage
	for rows.Next() {
		var m ChatMessage
		var payload, at string
		if err := rows.Scan(&m.Seq, &m.Role, &payload, &at); err != nil {
			return nil, err
		}
		m.Payload = json.RawMessage(payload)
		m.CreatedAt, _ = parseTime(at)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ChatSessions lists a profile's sessions, most recently updated first.
func (s *Store) ChatSessions(ctx context.Context, profileID string, limit int) ([]ChatSession, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id,c.profile_id,c.workspace,c.title,c.provider,c.model,c.created_at,c.updated_at,
		(SELECT COUNT(*) FROM chat_messages m WHERE m.session_id=c.id)
		FROM chat_sessions c WHERE c.profile_id=? ORDER BY c.updated_at DESC LIMIT ?`, profileID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatSession
	for rows.Next() {
		var c ChatSession
		var created, updated string
		if err := rows.Scan(&c.ID, &c.ProfileID, &c.Workspace, &c.Title, &c.Provider, &c.Model, &created, &updated, &c.Messages); err != nil {
			return nil, err
		}
		c.CreatedAt, _ = parseTime(created)
		c.UpdatedAt, _ = parseTime(updated)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ChatSession fetches one session header; ok is false when absent.
func (s *Store) ChatSession(ctx context.Context, id string) (c ChatSession, ok bool, err error) {
	var created, updated string
	err = s.db.QueryRowContext(ctx, `SELECT id,profile_id,workspace,title,provider,model,created_at,updated_at FROM chat_sessions WHERE id=?`, id).
		Scan(&c.ID, &c.ProfileID, &c.Workspace, &c.Title, &c.Provider, &c.Model, &created, &updated)
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return ChatSession{}, false, nil
		}
		return ChatSession{}, false, err
	}
	c.CreatedAt, _ = parseTime(created)
	c.UpdatedAt, _ = parseTime(updated)
	return c, true, nil
}
