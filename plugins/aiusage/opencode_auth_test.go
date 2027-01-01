package aiusage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenCodePlanKeyFallback(t *testing.T) {
	file := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(file, []byte(`{
		"minimax": {"type":"api","key":"inference-key"},
		"minimax-coding-plan": {"type":"api","key":"plan-key"},
		"synthetic": {"type":"api","key":"synthetic-key"}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	env := directEnv(t.TempDir(), func(name string) string {
		if name == "OPENCODE_AUTH" {
			return file
		}
		return ""
	}, nil)

	if key, _ := (&minimaxCollector{env: env}).key(); key != "plan-key" {
		t.Error("MiniMax did not use the OpenCode coding-plan key")
	}
	if key, _ := (&syntheticCollector{env: env}).key(); key != "synthetic-key" {
		t.Error("Synthetic did not use its OpenCode key")
	}
	env.Keys = map[string]string{"synthetic": "settings-key"}
	if key, _ := (&syntheticCollector{env: env}).key(); key != "settings-key" {
		t.Error("the explicit Synthetic key should take precedence")
	}
}
