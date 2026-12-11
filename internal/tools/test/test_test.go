// SPDX-License-Identifier: Apache-2.0

package testtool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/engine"
)

func TestDetectPrecedenceAndUnknown(t *testing.T) {
	dir := t.TempDir()
	if _, err := detect(dir); err == nil {
		t.Fatal("expected detection error")
	}
	write(t, dir, "package.json", `{}`)
	if got, _ := detect(dir); got != "node" {
		t.Fatalf("detected %q, want node", got)
	}
	write(t, dir, "go.mod", "module example.test/repo\n\ngo 1.22\n")
	if got, _ := detect(dir); got != "go" {
		t.Fatalf("detected %q, want go precedence", got)
	}
}

func TestRunsPassingAndFailingGoTests(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.test/repo\n\ngo 1.22\n")
	write(t, dir, "repo_test.go", "package repo\nimport \"testing\"\nfunc TestExample(t *testing.T) {}\n")
	tool, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"ecosystem":"auto"}`))
	if err != nil || res.IsError || !strings.Contains(res.Content, "go test ./...") {
		t.Fatalf("passing run = %+v, %v", res, err)
	}
	write(t, dir, "repo_test.go", "package repo\nimport \"testing\"\nfunc TestExample(t *testing.T) { t.Fatal(\"boom\") }\n")
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"ecosystem":"go"}`))
	if err != nil || !res.IsError || !strings.Contains(res.Content, "boom") {
		t.Fatalf("failing run = %+v, %v", res, err)
	}
}

func TestCancellationFailsLoud(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.test/repo\n\ngo 1.22\n")
	tool, _ := New(dir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := tool.Execute(ctx, json.RawMessage(`{"ecosystem":"go"}`))
	if err == nil {
		t.Fatal("expected context error")
	}
}

func TestTimeoutReturnsPartialOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell-script runner")
	}
	dir := t.TempDir()
	// A fake "npm" runner prints then sleeps past the timeout.
	bin := t.TempDir()
	script := "#!/bin/sh\necho started\nsleep 5\n"
	if err := os.WriteFile(filepath.Join(bin, "npm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// Keep system dirs so the fake runner still finds sleep(1).
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	write(t, dir, "package.json", `{}`)
	tool, _ := New(dir)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"ecosystem":"node","timeout_seconds":1}`))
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

func TestPythonFallsBackToPython3(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PATH shim uses a shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "python3"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	tool, _ := New(t.TempDir())
	c, err := tool.selectCommand("python")
	if err != nil {
		t.Fatalf("selectCommand(python) = %v", err)
	}
	if c.name != "python3" {
		t.Fatalf("interpreter = %q, want python3", c.name)
	}
}

func TestPythonMissingInterpreterErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PATH shim uses a shell script")
	}
	t.Setenv("PATH", t.TempDir())
	tool, _ := New(t.TempDir())
	if _, err := tool.selectCommand("python"); err == nil {
		t.Fatal("expected an error with no python on PATH")
	}
}

func TestRiskIsHigh(t *testing.T) {
	tool, _ := New(t.TempDir())
	if got := tool.Classify(nil); got != engine.RiskHigh {
		t.Fatalf("risk = %v", got)
	}
}

func TestTimeoutValidation(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.test/repo\n\ngo 1.22\n")
	tool, _ := New(dir)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	res, err := tool.Execute(ctx, json.RawMessage(`{"ecosystem":"go","timeout_seconds":1801}`))
	if err != nil || !res.IsError {
		t.Fatalf("timeout validation = %+v, %v", res, err)
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
