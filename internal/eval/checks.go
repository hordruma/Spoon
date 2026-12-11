// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/tools/sandbox"
)

// checkCommandTimeout bounds a CommandSucceeds check so a hung fixture command
// (e.g. a test that deadlocks) fails the eval instead of hanging CI forever.
const checkCommandTimeout = 2 * time.Minute

// FileExists passes when the workspace-relative path exists (file or directory).
func FileExists(path string) Check {
	return func(_ context.Context, ws string) CheckResult {
		full := filepath.Join(ws, filepath.Clean(path))
		if _, err := os.Stat(full); err != nil {
			return CheckResult{Passed: false, Detail: fmt.Sprintf("expected %s to exist: %v", path, err)}
		}
		return CheckResult{Passed: true, Detail: fmt.Sprintf("%s exists", path)}
	}
}

// FileContains passes when the workspace-relative path exists and contains substr.
func FileContains(path, substr string) Check {
	return func(_ context.Context, ws string) CheckResult {
		full := filepath.Join(ws, filepath.Clean(path))
		data, err := os.ReadFile(full)
		if err != nil {
			return CheckResult{Passed: false, Detail: fmt.Sprintf("read %s: %v", path, err)}
		}
		if !strings.Contains(string(data), substr) {
			return CheckResult{Passed: false, Detail: fmt.Sprintf("%s does not contain %q", path, substr)}
		}
		return CheckResult{Passed: true, Detail: fmt.Sprintf("%s contains %q", path, substr)}
	}
}

// CommandSucceeds passes when the shell command exits 0 in the workspace. It is
// the SWE-bench-style FAIL_TO_PASS gate: the command should fail on the
// unmodified fixture and pass once the agent's fix is in place. The child
// inherits a secret-scrubbed environment (see internal/tools/sandbox) so a test
// script can't leak credentials into the report.
func CommandSucceeds(command string) Check {
	return func(ctx context.Context, ws string) CheckResult {
		runCtx, cancel := context.WithTimeout(ctx, checkCommandTimeout)
		defer cancel()
		cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", command)
		cmd.Dir = ws
		cmd.Env = sandbox.Env()
		out, err := cmd.CombinedOutput()
		trimmed := strings.TrimSpace(string(out))
		if err == nil {
			return CheckResult{Passed: true, Detail: fmt.Sprintf("`%s` exited 0", command)}
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return CheckResult{Passed: false, Detail: fmt.Sprintf("`%s` exited %d: %s", command, exitErr.ExitCode(), tail(trimmed))}
		}
		return CheckResult{Passed: false, Detail: fmt.Sprintf("`%s` failed to run: %v", command, err)}
	}
}

// tail returns the last few lines of command output for a compact failure detail.
func tail(s string) string {
	const max = 400
	if len(s) <= max {
		return s
	}
	return "..." + s[len(s)-max:]
}
