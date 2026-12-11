// SPDX-License-Identifier: Apache-2.0

package shell

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/engine"
)

func TestExecuteAndNonZeroExit(t *testing.T) {
	tool, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"command":"echo hello"}`))
	if err != nil || res.IsError || !strings.Contains(res.Content, "hello") {
		t.Fatalf("echo = %+v, %v", res, err)
	}
	command := "exit 7"
	if runtime.GOOS == "windows" {
		command = "exit 7"
	}
	input, _ := json.Marshal(args{Command: command})
	res, err = tool.Execute(context.Background(), input)
	if err != nil || !res.IsError || !strings.Contains(res.Content, "exit code 7") {
		t.Fatalf("failure = %+v, %v", res, err)
	}
}

func TestRejectsCWDTraversal(t *testing.T) {
	tool, _ := New(t.TempDir())
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"command":"echo no","cwd":".."}`))
	if err != nil || !res.IsError {
		t.Fatalf("traversal = %+v, %v", res, err)
	}
}

func TestCancellationFailsLoud(t *testing.T) {
	tool, _ := New(t.TempDir())
	command := "sleep 5"
	if runtime.GOOS == "windows" {
		command = "Start-Sleep -Seconds 5"
	}
	input, _ := json.Marshal(args{Command: command})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := tool.Execute(ctx, input)
	if err == nil {
		t.Fatal("expected context error")
	}
}

func TestTimeoutReturnsPartialOutput(t *testing.T) {
	tool, _ := New(t.TempDir())
	command := "echo started; sleep 5"
	if runtime.GOOS == "windows" {
		command = "Write-Output started; Start-Sleep -Seconds 5"
	}
	input, _ := json.Marshal(args{Command: command, TimeoutSeconds: 1})
	res, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("timeout must not be an infra error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("timeout should be model-visible: %+v", res)
	}
	if !strings.Contains(res.Content, "started") {
		t.Errorf("partial output missing: %q", res.Content)
	}
	if !strings.Contains(res.Content, "timed out after 1s") || !strings.Contains(res.Content, "timeout_seconds") {
		t.Errorf("timeout notice missing: %q", res.Content)
	}
}

func TestLimitedBufferHeadTail(t *testing.T) {
	tests := []struct {
		name      string
		limit     int
		writes    []string
		want      string
		truncated bool
	}{
		{"under limit passes through", 10, []string{"abc", "def"}, "abcdef", false},
		{"exactly at limit passes through", 6, []string{"abc", "def"}, "abcdef", false},
		{"middle dropped keeps head and tail", 6, []string{"HEADmiddlemiddleTAIL"}, "HEA\n[... output truncated in the middle ...]\nAIL", true},
		{"many small writes keep newest tail", 4, []string{"aa", "bb", "cc", "dd"}, "aa\n[... output truncated in the middle ...]\ndd", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := &limitedBuffer{limit: tc.limit}
			total := 0
			for _, w := range tc.writes {
				n, err := b.Write([]byte(w))
				if err != nil || n != len(w) {
					t.Fatalf("Write = %d, %v", n, err)
				}
				total += n
			}
			if got := b.String(); got != tc.want {
				t.Fatalf("String() = %q, want %q", got, tc.want)
			}
			if b.Len() != total {
				t.Fatalf("Len() = %d, want %d", b.Len(), total)
			}
		})
	}
}

func TestRiskClassification(t *testing.T) {
	tool, _ := New(t.TempDir())
	if got := tool.Classify(json.RawMessage(`{"command":"go test ./..."}`)); got != engine.RiskHigh {
		t.Errorf("normal shell risk = %v", got)
	}
	if got := tool.Classify(json.RawMessage(`{"command":"git reset --hard HEAD"}`)); got != engine.RiskDestructive {
		t.Errorf("destructive risk = %v", got)
	}
}
