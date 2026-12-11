// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestEventRecordRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "events.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.AppendEvent(ctx, EventRecord{ProfileID: "reference", TaskID: "task-1", Type: "tool.completed", Source: "codex", Data: map[string]any{"projectId": "p", "exitCode": float64(0)}})
	if err != nil || id == 0 {
		t.Fatalf("id=%d err=%v", id, err)
	}
	events, err := s.Events(ctx, 10)
	if err != nil || len(events) != 1 || events[0].Source != "codex" || events[0].Data["projectId"] != "p" {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}
