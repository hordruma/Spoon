// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type memoryKeys struct{ values map[string]string }

func (m *memoryKeys) Get(service, account string) (string, error) {
	v, ok := m.values[service+":"+account]
	if !ok {
		return "", ErrKeyNotFound
	}
	return v, nil
}
func (m *memoryKeys) Set(service, account, secret string) error {
	m.values[service+":"+account] = secret
	return nil
}

func TestEncryptedStoreMigratesAndReopens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.db")
	keys := &memoryKeys{values: map[string]string{}}
	ctx := context.Background()
	s, err := Open(ctx, path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO profiles(id,name,created_at,updated_at) VALUES('p1','sentinel-profile-name','now','now')`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(string(raw), "SQLite format 3") || strings.Contains(string(raw), "sentinel-profile-name") {
		t.Fatal("database contents are visible in plaintext")
	}
	s, err = Open(ctx, path, keys)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var name string
	if err := s.db.QueryRowContext(ctx, `SELECT name FROM profiles WHERE id='p1'`).Scan(&name); err != nil || name != "sentinel-profile-name" {
		t.Fatalf("reopen name=%q err=%v", name, err)
	}
	var version int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != 15 {
		t.Fatalf("version=%d err=%v", version, err)
	}
}

func TestKeyStoreErrorsFailLoud(t *testing.T) {
	bad := failingKeys{}
	_, err := Open(context.Background(), filepath.Join(t.TempDir(), "x.db"), bad)
	if err == nil || !strings.Contains(err.Error(), "keyring") {
		t.Fatalf("err=%v", err)
	}
}

type failingKeys struct{}

func (failingKeys) Get(string, string) (string, error) { return "", errors.New("unavailable") }
func (failingKeys) Set(string, string, string) error   { return errors.New("unavailable") }

func TestMigrationV12RepairsConnectorRunGoals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.db")
	keys := &memoryKeys{values: map[string]string{}}
	ctx := context.Background()
	s, err := Open(ctx, path, keys)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutProject(ctx, Project{ID: "p1", Name: "P", Path: "/p"}); err != nil {
		t.Fatal(err)
	}
	seed := `INSERT INTO swarm_runs(id,project_id,goal,status,provider,started_at,updated_at) VALUES
		('run-old','p1','Bash','completed','Claude Code','now','now'),
		('swarm-user','p1','Harden the auth flow','running','','now','now'),
		('run-new','p1','Claude Code session','completed','Claude Code','now','now')`
	if _, err := s.db.ExecContext(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, migrationV12); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"run-old":    "Claude Code session",
		"swarm-user": "Harden the auth flow",
		"run-new":    "Claude Code session",
	}
	for id, goal := range want {
		var got string
		if err := s.db.QueryRowContext(ctx, `SELECT goal FROM swarm_runs WHERE id=?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != goal {
			t.Fatalf("%s: goal %q want %q", id, got, goal)
		}
	}
}
