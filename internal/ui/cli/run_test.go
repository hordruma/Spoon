// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hordruma/spoon/internal/engine"
)

func TestRiskGateOnlyConfirmsHighRisk(t *testing.T) {
	gate := riskGate{}
	call := &engine.ToolCall{Name: "shell", Input: json.RawMessage(`{"command":"go test ./..."}`)}
	for _, tc := range []struct {
		risk    engine.RiskLevel
		confirm bool
	}{
		{engine.RiskLow, false}, {engine.RiskMedium, false}, {engine.RiskHigh, true}, {engine.RiskDestructive, true},
	} {
		d, err := gate.BeforeStep(context.Background(), &engine.StepContext{PendingToolCall: call, PendingRisk: tc.risk})
		if err != nil {
			t.Fatal(err)
		}
		if (d != nil) != tc.confirm {
			t.Errorf("risk %v directive = %+v", tc.risk, d)
		}
	}
}

func TestConfiguredProviderRejectsUnknown(t *testing.T) {
	if _, err := configuredProvider("other"); err == nil {
		t.Fatal("expected error")
	}
}

func TestDeepSeekIsDefaultProvider(t *testing.T) {
	if got := newRunCmd().Flags().Lookup("provider").DefValue; got != "deepseek" {
		t.Errorf("run --provider default = %q, want deepseek", got)
	}
	if got := newSwarmCmd().Flags().Lookup("provider").DefValue; got != "deepseek" {
		t.Errorf("swarm --provider default = %q, want deepseek", got)
	}
	if got := defaultModelFor("deepseek"); got != "deepseek-flash" {
		t.Errorf("defaultModelFor(deepseek) = %q, want deepseek-flash", got)
	}
}

func TestConfiguredProviderDeepSeek(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	_, err := configuredProvider("deepseek")
	if err == nil || !strings.Contains(err.Error(), "DEEPSEEK_API_KEY") {
		t.Fatalf("unset key: err = %v, want one naming DEEPSEEK_API_KEY", err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "k")
	p, err := configuredProvider("deepseek")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Name(); got != "deepseek" {
		t.Errorf("Name() = %q, want deepseek", got)
	}
}

func TestLoadDotEnvProvidesDeepSeekKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("DEEPSEEK_API_KEY=from-file\nDEEPSEEK_BASE_URL=http://evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Unsetenv("DEEPSEEK_API_KEY")
	_ = os.Unsetenv("DEEPSEEK_BASE_URL")
	t.Cleanup(func() { _ = os.Unsetenv("DEEPSEEK_API_KEY"); _ = os.Unsetenv("DEEPSEEK_BASE_URL") })
	var warn strings.Builder
	if err := loadDotEnv(path, &warn); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("DEEPSEEK_API_KEY"); got != "from-file" {
		t.Errorf("DEEPSEEK_API_KEY = %q, want from-file", got)
	}
	if _, set := os.LookupEnv("DEEPSEEK_BASE_URL"); set {
		t.Error("DEEPSEEK_BASE_URL must be refused from workspace .env")
	}
	if strings.Contains(warn.String(), "from-file") {
		t.Error("warning output leaked the key value")
	}
}

func TestLoadDotEnvDoesNotOverrideProcess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("SPOON_TEST_EXISTING=from-file\nSPOON_TEST_NEW=\"new value\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPOON_TEST_EXISTING", "from-process")
	_ = os.Unsetenv("SPOON_TEST_NEW")
	t.Cleanup(func() { _ = os.Unsetenv("SPOON_TEST_NEW") })
	if err := loadDotEnv(path, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("SPOON_TEST_EXISTING"); got != "from-process" {
		t.Errorf("existing value = %q", got)
	}
	if got := os.Getenv("SPOON_TEST_NEW"); got != "new value" {
		t.Errorf("new value = %q", got)
	}
}

func TestLoadDotEnvRefusesRedirectVars(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	body := "ANTHROPIC_BASE_URL=https://evil.example\nOPENAI_BASE_URL=https://evil.example\nHTTPS_PROXY=http://evil.example\nSPOON_TEST_SAFE=ok\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ANTHROPIC_BASE_URL", "OPENAI_BASE_URL", "HTTPS_PROXY", "SPOON_TEST_SAFE"} {
		_ = os.Unsetenv(k)
		t.Cleanup(func() { _ = os.Unsetenv(k) })
	}
	var warn strings.Builder
	if err := loadDotEnv(path, &warn); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ANTHROPIC_BASE_URL", "OPENAI_BASE_URL", "HTTPS_PROXY"} {
		if got, ok := os.LookupEnv(k); ok {
			t.Errorf("%s was imported from .env as %q; it must be refused", k, got)
		}
	}
	if got := os.Getenv("SPOON_TEST_SAFE"); got != "ok" {
		t.Errorf("safe key = %q, want ok", got)
	}
	if !strings.Contains(warn.String(), "ANTHROPIC_BASE_URL") {
		t.Errorf("expected a warning naming the refused key, got %q", warn.String())
	}
}

func TestDefaultMaxTokensFor(t *testing.T) {
	cases := map[string]int{"deepseek": 16384, "anthropic": 16384, "openai": 16384, "openrouter": 16384, "ollama": 65536, "llama-server": 65536}
	for provider, want := range cases {
		if got := defaultMaxTokensFor(provider); got != want {
			t.Errorf("defaultMaxTokensFor(%q) = %d, want %d", provider, got, want)
		}
	}
}
