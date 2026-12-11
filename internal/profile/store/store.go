// SPDX-License-Identifier: Apache-2.0

// Package store provides Spoon's encrypted, cgo-free SQLite persistence.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/vfs/adiantum"
	keyring "github.com/zalando/go-keyring"
)

const keyService = "spoon-profile-store"

var ErrKeyNotFound = errors.New("profile store key not found")

type KeyStore interface {
	Get(service, account string) (string, error)
	Set(service, account, secret string) error
}

type OSKeyStore struct{}

func (OSKeyStore) Get(service, account string) (string, error) {
	value, err := keyring.Get(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrKeyNotFound
	}
	return value, err
}
func (OSKeyStore) Set(service, account, secret string) error {
	return keyring.Set(service, account, secret)
}

type Store struct {
	db   *sql.DB
	path string
}

func Open(ctx context.Context, path string, keys KeyStore) (*Store, error) {
	if keys == nil {
		keys = OSKeyStore{}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("store: resolve path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, fmt.Errorf("store: create directory: %w", err)
	}
	key, err := loadOrCreateKey(keys, accountFor(abs))
	if err != nil {
		return nil, err
	}
	hexKey := hex.EncodeToString(key)
	dsn := "file:" + filepath.ToSlash(abs) + "?vfs=adiantum"
	db, err := driver.Open(dsn, func(conn *sqlite3.Conn) error {
		if err := conn.Exec("PRAGMA hexkey='" + hexKey + "'"); err != nil {
			return err
		}
		if err := conn.Exec("PRAGMA temp_store=memory"); err != nil {
			return err
		}
		// The desktop app and the `spoon connector hook` subcommand can hold this
		// database open from separate processes. Without a busy timeout, any write
		// overlap fails immediately with SQLITE_BUSY (dropping a hook event); a
		// short timeout lets the loser wait for the lock instead.
		if err := conn.Exec("PRAGMA busy_timeout=5000"); err != nil {
			return err
		}
		if err := conn.Exec("PRAGMA foreign_keys=ON"); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: abs}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: unlock: %w", err)
	}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) DB() *sql.DB  { return s.db }
func (s *Store) Path() string { return s.path }

func loadOrCreateKey(keys KeyStore, account string) ([]byte, error) {
	encoded, err := keys.Get(keyService, account)
	if err == nil {
		key, decodeErr := base64.RawStdEncoding.DecodeString(encoded)
		if decodeErr != nil || len(key) != 32 {
			return nil, errors.New("store: keyring contains an invalid database key")
		}
		return key, nil
	}
	if !errors.Is(err, ErrKeyNotFound) {
		return nil, fmt.Errorf("store: read keyring: %w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("store: generate key: %w", err)
	}
	if err := keys.Set(keyService, account, base64.RawStdEncoding.EncodeToString(key)); err != nil {
		return nil, fmt.Errorf("store: write keyring: %w", err)
	}
	return key, nil
}

func accountFor(path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return hex.EncodeToString(sum[:16])
}
