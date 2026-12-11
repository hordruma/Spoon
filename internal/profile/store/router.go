// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// RouterState returns the persisted router snapshot JSON for a scope, or an empty
// string (with nil error) when none exists yet (cold start).
func (s *Store) RouterState(ctx context.Context, scope string) (string, error) {
	if scope == "" {
		return "", fmt.Errorf("router state scope is required")
	}
	var snapshot string
	err := s.db.QueryRowContext(ctx, `SELECT snapshot_json FROM router_state WHERE scope=?`, scope).Scan(&snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read router state: %w", err)
	}
	return snapshot, nil
}

// PutRouterState upserts the router snapshot JSON for a scope.
func (s *Store) PutRouterState(ctx context.Context, scope, snapshotJSON string) error {
	if scope == "" {
		return fmt.Errorf("router state scope is required")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO router_state(scope,snapshot_json,updated_at) VALUES(?,?,?)
		 ON CONFLICT(scope) DO UPDATE SET snapshot_json=excluded.snapshot_json, updated_at=excluded.updated_at`,
		scope, snapshotJSON, formatTime(time.Now().UTC()))
	if err != nil {
		return fmt.Errorf("write router state: %w", err)
	}
	return nil
}
