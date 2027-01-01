package aiusage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// funcCollector runs a closure as a collector.
type funcCollector struct {
	id    string
	fetch func(context.Context) (ProviderReport, error)
}

func (c funcCollector) ID() string { return c.id }
func (c funcCollector) Fetch(ctx context.Context) (ProviderReport, error) {
	return c.fetch(ctx)
}

func oneProvider() Config {
	cfg := testConfig()
	cfg.Track = map[string]bool{"alpha": true}
	return cfg
}

func TestFaultKeepsTheCollectorsExplanation(t *testing.T) {
	env, now := loopEnv()
	c := &fakeCollector{id: "alpha", rep: freshRep("alpha")}
	cache, history := loopPaths(t)
	l := NewLoop(testRegistry(c), oneProvider(), env, cache, history)
	l.Round(t.Context(), false)

	const why = "key rejected — replace it in settings (HTTP 401)"
	c.rep, c.err = ProviderReport{State: StateFault, Err: why}, errors.New("HTTP 401")
	*now = base.Add(2 * time.Minute)
	p := l.Round(t.Context(), false).Providers[0]
	if p.Err != why || !p.Stale || len(p.Windows) == 0 {
		t.Fatalf("carried report = %+v, want the last numbers with the reason", p)
	}

	c.rep, c.err = freshRep("alpha"), nil
	*now = base.Add(10 * time.Minute)
	if p := l.Round(t.Context(), false).Providers[0]; p.Err != "" || p.Stale {
		t.Fatalf("recovered report still carries the fault: %+v", p)
	}
}

func TestHistoryIgnoresReadingsThatDidNotChange(t *testing.T) {
	env, now := loopEnv()
	snap := freshRep("alpha")
	snap.Snapshot, snap.UpdatedAt = true, base
	c := &fakeCollector{id: "alpha", rep: snap}
	cache, history := loopPaths(t)
	l := NewLoop(testRegistry(c), oneProvider(), env, cache, history)
	for i := range 3 { // fetched, skipped as not due, re-read unchanged
		*now = base.Add(time.Duration(i) * 45 * time.Second)
		l.Round(t.Context(), false)
	}
	if c.calls != 2 {
		t.Fatalf("fetches = %d, want 2", c.calls)
	}
	if got := l.History("alpha", 30); len(got) != 1 {
		t.Fatalf("history = %v, want the one reading", got)
	}
}

func TestCancelledRoundLeavesNoTrace(t *testing.T) {
	env, now := loopEnv()
	c := &fakeCollector{id: "alpha", rep: freshRep("alpha")}
	cache, history := loopPaths(t)
	l := NewLoop(testRegistry(c), oneProvider(), env, cache, history)
	l.Round(t.Context(), false)
	before, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.rep, c.err = ProviderReport{}, context.Canceled
	*now = base.Add(2 * time.Minute)
	if p := l.Round(ctx, false).Providers[0]; p.Stale || p.Err != "" {
		t.Errorf("shutdown marked the provider: %+v", p)
	}
	if after, _ := os.ReadFile(cache); string(after) != string(before) {
		t.Error("shutdown rewrote the cache")
	}
}

func TestSlowProviderDoesNotHoldUpTheOthers(t *testing.T) {
	betaDone := make(chan struct{})
	reg := Registry{
		// alpha sorts first and waits for beta: a serial round never finishes.
		"alpha": func(Env) Collector {
			return funcCollector{"alpha", func(ctx context.Context) (ProviderReport, error) {
				select {
				case <-betaDone:
					return freshRep("alpha"), nil
				case <-time.After(5 * time.Second):
					return ProviderReport{}, errors.New("beta never ran")
				}
			}}
		},
		"beta": func(Env) Collector {
			return funcCollector{"beta", func(context.Context) (ProviderReport, error) {
				close(betaDone)
				return freshRep("beta"), nil
			}}
		},
	}
	env, _ := loopEnv()
	cache, history := loopPaths(t)
	rep := NewLoop(reg, testConfig(), env, cache, history).Round(t.Context(), false)
	if rep.Providers[0].ID != "alpha" || rep.Providers[0].State != StateFresh {
		t.Fatalf("alpha = %+v", rep.Providers[0])
	}
}

func TestReconfigureFetchesOnlyWhatChanged(t *testing.T) {
	env, _ := loopEnv()
	alpha := &fakeCollector{id: "alpha", rep: freshRep("alpha")}
	beta := &fakeCollector{id: "beta", rep: freshRep("beta")}
	reg := testRegistry(alpha, beta)
	cfg := testConfig()
	cfg.Keys = map[string]string{"alpha": "old", "beta": "same"}
	cache, history := loopPaths(t)
	l := NewLoop(reg, cfg, env, cache, history)
	l.Round(t.Context(), false)

	cfg.Warn = 70
	l.Reconfigure(reg, cfg)
	l.Round(t.Context(), false)
	if alpha.calls != 1 || beta.calls != 1 {
		t.Fatalf("a threshold change refetched: %d/%d", alpha.calls, beta.calls)
	}

	cfg.Keys = map[string]string{"alpha": "new", "beta": "same"}
	l.Reconfigure(reg, cfg)
	l.Round(t.Context(), false)
	if alpha.calls != 2 || beta.calls != 1 {
		t.Fatalf("a new alpha key fetched %d/%d, want alpha only", alpha.calls, beta.calls)
	}
}

func TestWarmStartDropsUntrackedProviders(t *testing.T) {
	env, _ := loopEnv()
	cache, history := loopPaths(t)
	l := NewLoop(Registry{}, oneProvider(), env, cache, history)
	l.writeCache(Report{CapturedAt: base, Providers: []ProviderReport{freshRep("alpha"), freshRep("beta")}})
	if rep := l.WarmStart(); len(rep.Providers) != 1 || rep.Providers[0].ID != "alpha" {
		t.Fatalf("warm report = %+v, want alpha only", rep.Providers)
	}
}

// A reading taken before suspend must look as old as it is: Go's monotonic
// reading stops while the machine sleeps.
func TestClockIsWallTime(t *testing.T) {
	if now := (Env{}).now(); strings.Contains(now.String(), "m=") {
		t.Fatalf("now = %s carries a monotonic reading", now)
	}
}

func TestPastedKeysAreTrimmed(t *testing.T) {
	env := directEnv(t.TempDir(), func(string) string { return " env-key\n" }, map[string]string{"zai": "pasted\n", "alibaba": "Cookie: a=1; b=2\n"})
	if got := env.key("zai"); got != "pasted" {
		t.Errorf("settings key = %q", got)
	}
	if got := env.getenv("ANY"); got != "env-key" {
		t.Errorf("environment key = %q", got)
	}
	if got, err := (&alibabaCollector{env: env}).key(); err != nil || got != "a=1; b=2" {
		t.Errorf("cookie = %q, %v", got, err)
	}
}

func TestOAuthScopedLimitsAndExtraUsage(t *testing.T) {
	home := t.TempDir()
	writeCredentials(t, home, "t", time.Now().Add(time.Hour).UnixMilli())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"limits":[
			{"kind":"weekly_all","percent":40},
			{"kind":"weekly_scoped","percent":80,"scope":{"model":{"display_name":"Opus"}}},
			{"kind":"weekly_scoped","percent":10,"scope":"unexpected"}],
			"extra_usage":{"is_enabled":true,"monthly_limit":20000,"used_credits":6195}}`))
	}))
	defer srv.Close()
	env := directEnv(home, nil, nil)
	rep, err := (&oauthUsageCollector{env: env, base: srv.URL, version: "1"}).Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	keys, labels := map[string]bool{}, []string{}
	for _, w := range rep.Windows {
		keys[w.Key] = true
		labels = append(labels, w.Label)
	}
	if len(keys) != 3 || strings.Join(labels, "|") != "Weekly|Weekly, Opus|Weekly, model limit" {
		t.Errorf("windows = %v with %d distinct keys", labels, len(keys))
	}
	if rep.Credits == nil || *rep.Credits != 138.05 {
		t.Errorf("extra usage left = %v, want 138.05 dollars from cents", rep.Credits)
	}
}

// OpenCode writes milliseconds; read as seconds, an expired token would sort
// ahead of the CLI's live one.
func TestOpenCodeExpiryUnits(t *testing.T) {
	home := t.TempDir()
	writeCredentials(t, home, "cli", base.Add(time.Hour).UnixMilli())
	path := filepath.Join(t.TempDir(), "auth.json")
	raw, _ := json.Marshal(map[string]any{"anthropic": map[string]any{
		"type": "oauth", "access": "stale", "expires": base.Add(-time.Hour).UnixMilli()}})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	env := directEnv(home, func(k string) string {
		if k == "OPENCODE_AUTH" {
			return path
		}
		return ""
	}, nil)
	tokens, setup := (&oauthUsageCollector{env: env}).credentials()
	if setup != nil || len(tokens) != 2 || tokens[0].token != "cli" {
		t.Fatalf("tokens = %+v (%v), want the live CLI token first", tokens, setup)
	}
}

func TestManifestMarksEveryCredentialSecret(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Settings []struct {
			Key    string `json:"key"`
			Secret bool   `json:"secret"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range m.Settings {
		if strings.HasSuffix(s.Key, "_api_key") {
			n++
			if !s.Secret {
				t.Errorf("%s is shown in clear text", s.Key)
			}
		}
	}
	if n == 0 {
		t.Fatal("no credential settings found")
	}
}
