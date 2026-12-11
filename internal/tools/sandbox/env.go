// SPDX-License-Identifier: Apache-2.0

// Package sandbox holds helpers shared by the workspace-confined tools.
package sandbox

import (
	"os"
	"strings"
)

// secretMarkers are substrings (matched case-insensitively against the variable
// name) that identify an environment variable as a credential. A subprocess
// launched by a tool has no business seeing Spoon's provider keys or the
// operator's other secrets: a command as simple as `env`, or a project test
// script that echoes its environment, would otherwise return them as tool
// output, which is appended to the transcript and sent to the model provider on
// the next turn. The list is deliberately broad; a build that genuinely needs a
// secret should receive it through its own configuration, not inherit Spoon's.
var secretMarkers = []string{
	"SECRET",
	"TOKEN",
	"PASSWORD",
	"PASSWD",
	"CREDENTIAL",
	"API_KEY",
	"APIKEY",
	"ACCESS_KEY",
	"PRIVATE_KEY",
	"SESSION_KEY",
	"ANTHROPIC_",
	"OPENAI_",
	"OPENROUTER_",
}

// IsSecretKey reports whether an environment variable name looks like a secret
// and must not be passed through to a tool subprocess.
func IsSecretKey(name string) bool {
	upper := strings.ToUpper(name)
	for _, marker := range secretMarkers {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

// Env returns a copy of the current process environment with every entry whose
// name matches IsSecretKey removed. Tools assign the result to exec.Cmd.Env so
// their child processes inherit a scrubbed environment. Malformed entries (no
// '=') are dropped defensively.
func Env() []string {
	return filter(os.Environ())
}

func filter(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if IsSecretKey(name) {
			continue
		}
		out = append(out, entry)
	}
	return out
}
