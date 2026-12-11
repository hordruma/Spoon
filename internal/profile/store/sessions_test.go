// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestChatSessionsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "chat.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutChatSession(ctx, ChatSession{ID: "c1", ProfileID: "reference", Workspace: "/w", Title: "fix parser", Provider: "deepseek", Model: "deepseek-flash"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendChatMessages(ctx, "c1", []ChatMessage{
		{Role: "user", Payload: json.RawMessage(`{"Role":"user","Text":"fix parser"}`)},
		{Role: "assistant", Payload: json.RawMessage(`{"Role":"assistant","Text":"on it"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendChatMessages(ctx, "c1", []ChatMessage{{Role: "user", Payload: json.RawMessage(`{"Role":"user","Text":"thanks"}`)}}); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ChatMessages(ctx, "c1")
	if err != nil || len(msgs) != 3 || msgs[0].Seq != 1 || msgs[2].Seq != 3 || msgs[2].Role != "user" {
		t.Fatalf("messages=%+v err=%v", msgs, err)
	}
	list, err := s.ChatSessions(ctx, "reference", 10)
	if err != nil || len(list) != 1 || list[0].Messages != 3 || list[0].Title != "fix parser" {
		t.Fatalf("sessions=%+v err=%v", list, err)
	}
	got, ok, err := s.ChatSession(ctx, "c1")
	if err != nil || !ok || got.Model != "deepseek-flash" {
		t.Fatalf("session=%+v ok=%v err=%v", got, ok, err)
	}
	if _, ok, err := s.ChatSession(ctx, "nope"); err != nil || ok {
		t.Fatalf("missing session: ok=%v err=%v", ok, err)
	}
}
