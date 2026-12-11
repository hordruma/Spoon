// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"slices"
	"testing"
)

func TestIsSecretKey(t *testing.T) {
	secret := []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY", "DB_PASSWORD", "some_credential"}
	for _, k := range secret {
		if !IsSecretKey(k) {
			t.Errorf("IsSecretKey(%q) = false, want true", k)
		}
	}
	safe := []string{"PATH", "HOME", "LANG", "GOPATH", "TERM"}
	for _, k := range safe {
		if IsSecretKey(k) {
			t.Errorf("IsSecretKey(%q) = true, want false", k)
		}
	}
}

func TestFilterDropsSecrets(t *testing.T) {
	in := []string{"PATH=/usr/bin", "ANTHROPIC_API_KEY=sk-secret", "HOME=/home/u", "GITHUB_TOKEN=ghp_x", "malformed"}
	got := filter(in)
	want := []string{"PATH=/usr/bin", "HOME=/home/u"}
	if !slices.Equal(got, want) {
		t.Errorf("filter = %v, want %v", got, want)
	}
}
