// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/profile/importer"
	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
	"github.com/spf13/cobra"
)

func newProfileCmd() *cobra.Command {
	var dbPath string
	cmd := &cobra.Command{Use: "profile", Short: "Manage the encrypted cognitive profile"}
	cmd.PersistentFlags().StringVar(&dbPath, "db", "", "encrypted profile database path")
	cmd.AddCommand(newProfileCreateCmd(&dbPath), newProfileImportCmd(&dbPath), newProfileShowCmd(&dbPath), newProfileTemplatesCmd())
	return cmd
}

func newProfileCreateCmd(dbPath *string) *cobra.Command {
	var name string
	cmd := &cobra.Command{Use: "create <id>", Short: "Create or rename a profile", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if name == "" {
			return errors.New("--name is required")
		}
		s, err := openProfileStore(cmd, *dbPath)
		if err != nil {
			return err
		}
		defer s.Close()
		return s.PutProfile(cmd.Context(), store.Profile{ID: args[0], Name: name})
	}}
	cmd.Flags().StringVar(&name, "name", "", "display name (required)")
	return cmd
}

func newProfileImportCmd(dbPath *string) *cobra.Command {
	var profileID, assessmentID string
	cmd := &cobra.Command{Use: "import <report.json>", Short: "Import a guided assessment report", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if profileID == "" || assessmentID == "" {
			return errors.New("--profile and --assessment are required")
		}
		raw, err := os.ReadFile(args[0])
		if err != nil {
			return fmt.Errorf("read report: %w", err)
		}
		var doc importer.Document
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("parse report: %w", err)
		}
		a, readings, err := importer.Map(profileID, assessmentID, doc)
		if err != nil {
			return err
		}
		s, err := openProfileStore(cmd, *dbPath)
		if err != nil {
			return err
		}
		defer s.Close()
		if _, err := s.Profile(cmd.Context(), profileID); err != nil {
			return fmt.Errorf("profile %q: %w", profileID, err)
		}
		if err := s.AddAssessment(cmd.Context(), a, readings); err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "imported %d readings from %s\n", len(readings), a.Instrument)
		return err
	}}
	cmd.Flags().StringVar(&profileID, "profile", "", "target profile id (required)")
	cmd.Flags().StringVar(&assessmentID, "assessment", "", "unique assessment id (required)")
	return cmd
}

type effectiveView struct {
	Dimension  string             `json:"dimension"`
	Axis       scoring.Axis       `json:"axis"`
	Value      float64            `json:"value"`
	Provenance scoring.Provenance `json:"provenance"`
	RecordedAt time.Time          `json:"recorded_at"`
}
type profileView struct {
	Profile   store.Profile   `json:"profile"`
	Effective []effectiveView `json:"effective"`
}

func newProfileShowCmd(dbPath *string) *cobra.Command {
	return &cobra.Command{Use: "show <id>", Short: "Show effective profile readings as JSON", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		s, err := openProfileStore(cmd, *dbPath)
		if err != nil {
			return err
		}
		defer s.Close()
		p, err := s.Profile(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		readings, err := s.Readings(cmd.Context(), args[0], "")
		if err != nil {
			return err
		}
		groups := map[string][]scoring.Reading{}
		for _, r := range readings {
			key := r.Dimension + "/" + string(r.Axis)
			groups[key] = append(groups[key], r.Reading)
		}
		keys := make([]string, 0, len(groups))
		for key := range groups {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		view := profileView{Profile: p}
		for _, key := range keys {
			rs := groups[key]
			kind := scoring.Executive
			if rs[0].Axis == scoring.Capacity {
				kind = scoring.RawCapacity
			}
			effective, _ := scoring.Effective(rs, rs[0].Axis, kind)
			view.Effective = append(view.Effective, effectiveView{effective.Dimension, effective.Axis, effective.Value, effective.Provenance, effective.RecordedAt})
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(view)
	}}
}

func newProfileTemplatesCmd() *cobra.Command {
	return &cobra.Command{Use: "templates", Short: "List supported import templates", RunE: func(cmd *cobra.Command, _ []string) error {
		for _, name := range importer.Available() {
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), name); err != nil {
				return err
			}
		}
		return nil
	}}
}

func openProfileStore(cmd *cobra.Command, path string) (*store.Store, error) {
	if path == "" {
		var err error
		path, err = defaultProfileDB()
		if err != nil {
			return nil, err
		}
	}
	return store.Open(cmd.Context(), path, profileKeyStore)
}

// profileKeyStore is nil in production (which selects the OS keyring). It is a
// package seam so CLI integration tests never mutate a developer's credentials.
var profileKeyStore store.KeyStore

func defaultProfileDB() (string, error) {
	// SPOON_DB_PATH must mean the same database everywhere: the desktop and the
	// connector hook already honor it, so profile commands must too, or one env
	// var silently splits the store in two.
	if path := strings.TrimSpace(os.Getenv("SPOON_DB_PATH")); path != "" {
		return filepath.Abs(path)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("profile config directory: %w", err)
	}
	return filepath.Join(dir, "Spoon", "profile.db"), nil
}
