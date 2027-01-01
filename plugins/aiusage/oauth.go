package aiusage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// oauthUsageCollector reads the subscription-limit percentages the usage
// endpoint computes server-side, with the OAuth token the CLI stores on
// disk. It is server-authoritative: no pricing tables, no local math. The
// endpoint rate-limits hard, so the loop never polls it faster than its
// floor and never serves a fault from cache (stale data would mislead).
type oauthUsageCollector struct {
	env             Env
	base            string // injectable for httptest
	version         string // the User-Agent version the endpoint expects
	preferredSource string // last usable or next fallback source; avoids retaining the token
}

// NewOAuthUsage builds the oauth usage collector.
func NewOAuthUsage(env Env) Collector {
	c := &oauthUsageCollector{env: env, base: "https://api.anthropic.com", version: "2.1.0"}
	if v := probeCLIVersion("claude"); v != "" {
		c.version = v
	}
	return c
}

func (c *oauthUsageCollector) ID() string { return "claude" }

// Floor is the scheduler-level rate-limit discipline: the endpoint 429s
// aggressively (safe only at 180 s or slower per the prior-art design), so
// the loop never schedules this collector faster, whatever the setting says.
func (c *oauthUsageCollector) Floor() time.Duration { return 180 * time.Second }

// tokenCand is one credential candidate. expiresAtMS is epoch milliseconds,
// the shape the CLI writes.
type tokenCand struct {
	expiresAtMS int64
	token       string
	source      string
}

func openCodeAuthPath(env Env) string {
	if path := env.getenv("OPENCODE_AUTH"); path != "" {
		return path
	}
	dataDir := env.getenv("XDG_DATA_HOME")
	if dataDir == "" {
		dataDir = filepath.Join(env.home(), ".local", "share")
	}
	return filepath.Join(dataDir, "opencode", "auth.json")
}

// openCodeAPIKey reads one provider entry from OpenCode's API-key store.
func openCodeAPIKey(path, provider string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var entries map[string]struct {
		Type string `json:"type"`
		Key  string `json:"key"`
	}
	if json.Unmarshal(raw, &entries) != nil || entries[provider].Type != "api" {
		return ""
	}
	return strings.TrimSpace(entries[provider].Key)
}

// credentials reads the on-disk OAuth token. The path is recorded so the
// setup card can name exactly what was looked for and where.
func (c *oauthUsageCollector) credentials() ([]tokenCand, *ErrSetup) {
	tried := &ErrSetup{Tried: nil}
	var tokens []tokenCand

	// Source 1: the CLI's own store.
	claudePath := filepath.Join(c.env.home(), ".claude", ".credentials.json")
	tried.Tried = append(tried.Tried, claudePath)
	if raw, err := os.ReadFile(claudePath); err == nil {
		var file struct {
			ClaudeAiOauth struct {
				AccessToken string `json:"accessToken"`
				ExpiresAt   int64  `json:"expiresAt"` // epoch ms
			} `json:"claudeAiOauth"`
		}
		if json.Unmarshal(raw, &file) == nil && file.ClaudeAiOauth.AccessToken != "" {
			tokens = append(tokens, tokenCand{
				expiresAtMS: file.ClaudeAiOauth.ExpiresAt,
				token:       file.ClaudeAiOauth.AccessToken,
				source:      "claude-cli",
			})
		}
	}

	// Source 2: the opencode client's Anthropic OAuth token — either
	// client's token serves the same endpoint, so switching tools no longer
	// stales the widget (the DankClaudeUsage multi-source rule).
	opencodePath := openCodeAuthPath(c.env)
	tried.Tried = append(tried.Tried, opencodePath)
	if raw, err := os.ReadFile(opencodePath); err == nil {
		var file struct {
			Anthropic struct {
				Type    string `json:"type"`
				Access  string `json:"access"`
				Expires int64  `json:"expires"` // epoch ms; older files used seconds
			} `json:"anthropic"`
		}
		if json.Unmarshal(raw, &file) == nil && file.Anthropic.Type == "oauth" && file.Anthropic.Access != "" {
			expires := file.Anthropic.Expires
			if expires < 1e11 {
				expires *= 1000 // too small for a recent time in ms
			}
			tokens = append(tokens, tokenCand{
				expiresAtMS: expires,
				token:       file.Anthropic.Access,
				source:      "opencode",
			})
		}
	}

	if len(tokens) == 0 {
		return nil, tried
	}
	// Non-expired first, freshest expiry first; expired candidates stay as a
	// best-effort fallback — a token past its nominal expiry still serves.
	nowMS := c.env.now().UnixMilli()
	sort.SliceStable(tokens, func(i, j int) bool {
		vi, vj := tokens[i].expiresAtMS > nowMS, tokens[j].expiresAtMS > nowMS
		if vi != vj {
			return vi
		}
		return tokens[i].expiresAtMS > tokens[j].expiresAtMS
	})
	return tokens, nil
}

func (c *oauthUsageCollector) Fetch(ctx context.Context) (ProviderReport, error) {
	rep := ProviderReport{ID: "claude", Name: "Claude", UpdatedAt: c.env.now()}
	tokens, setup := c.credentials()
	if setup != nil {
		rep.State = StateNeedsSetup
		rep.Err = setup.Error()
		return rep, setup
	}
	index := 0
	for i, cand := range tokens {
		if cand.source == c.preferredSource {
			index = i
			break
		}
	}
	cand := tokens[index]
	windows, credit, msg := c.tryToken(ctx, cand.token)
	if msg == "" {
		c.preferredSource = cand.source
		rep.Windows = windows
		if credit != nil {
			rep.Credits, rep.CreditsLabel = credit, "Extra usage left"
		}
		rep.State = StateFresh
		return rep, nil
	}
	c.preferredSource = tokens[(index+1)%len(tokens)].source
	rep.State = StateFault
	rep.Err = Scrub(msg)
	return rep, fmt.Errorf("oauth usage: %s", rep.Err)
}

// tryToken issues the usage request with one credential. An empty message
// means success; anything else is the scrubbed reason the attempt failed.
// On success it returns the windows and the extra-usage credit balance.
func (c *oauthUsageCollector) tryToken(ctx context.Context, token string) ([]Window, *float64, string) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/oauth/usage", nil)
	if err != nil {
		return nil, nil, "usage request: " + err.Error()
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-code/"+c.version)
	resp, err := c.env.httpClient().Do(req)
	if err != nil {
		return nil, nil, "usage endpoint unreachable: " + err.Error()
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, nil, fmt.Sprintf("sign-in expired — run the sign-in flow (HTTP %d)", resp.StatusCode)
	case resp.StatusCode == 429:
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, nil, "the usage endpoint rate limited the request (HTTP 429)"
	case resp.StatusCode >= 500:
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, nil, fmt.Sprintf("usage endpoint error (HTTP %d)", resp.StatusCode)
	case resp.StatusCode != 200:
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, nil, fmt.Sprintf("usage endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, nil, "usage response: " + err.Error()
	}
	windows, ok := parseOAuthWindows(body)
	if !ok {
		return nil, nil, "usage response was not a quota body (an error page is not usage)"
	}
	return windows, credits(body), ""
}

// credits reads the extra-usage block: what is left of the monthly spending
// limit, in dollars, when the feature is enabled and the limit is positive,
// nil otherwise. The endpoint states both amounts in cents.
func credits(body []byte) *float64 {
	var wire oauthWire
	if json.Unmarshal(body, &wire) != nil || wire.ExtraUsage == nil || !wire.ExtraUsage.IsEnabled {
		return nil
	}
	if wire.ExtraUsage.MonthlyLimit <= 0 {
		return nil
	}
	var used float64
	if wire.ExtraUsage.UsedCredits != nil {
		used = *wire.ExtraUsage.UsedCredits
	}
	remaining := (wire.ExtraUsage.MonthlyLimit - used) / 100
	if remaining < 0 {
		remaining = 0
	}
	return &remaining
}

// oauthWire is the endpoint's response: either the newer canonical limits
// array or the older flat pair.
type oauthWire struct {
	Limits []struct {
		Kind string `json:"kind"`
		// The endpoint has shipped both spellings: the older limits array
		// carried utilization, the current one carries percent. Either is a
		// valid reading; a body with neither is not.
		Utilization *float64 `json:"utilization"`
		Percent     *float64 `json:"percent"`
		ResetsAt    string   `json:"resets_at"`
		// Scope names the model a weekly_scoped limit applies to.
		Scope json.RawMessage `json:"scope"`
	} `json:"limits"`
	FiveHour *struct {
		Utilization *float64 `json:"utilization"`
		ResetsAt    string   `json:"resets_at"`
	} `json:"five_hour"`
	SevenDay *struct {
		Utilization *float64 `json:"utilization"`
		ResetsAt    string   `json:"resets_at"`
	} `json:"seven_day"`
	// ExtraUsage is the prepaid-credits block the endpoint carries beside
	// the subscription windows; the balance is worth a row when enabled.
	ExtraUsage *struct {
		IsEnabled    bool     `json:"is_enabled"`
		MonthlyLimit float64  `json:"monthly_limit"`
		UsedCredits  *float64 `json:"used_credits"`
	} `json:"extra_usage"`
}

// parseOAuthWindows turns a valid quota body into windows. A valid body is
// an object carrying a quota block; error bodies are rejected, never
// rendered as zeros.
func parseOAuthWindows(body []byte) ([]Window, bool) {
	var wire oauthWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, false
	}
	if len(wire.Limits) > 0 {
		var out []Window
		scoped := 0
		for _, l := range wire.Limits {
			var key string
			var minutes int
			switch l.Kind {
			case "session":
				key, minutes = "primary", 300
			case "weekly_all":
				key, minutes = "secondary", 10080
			case "weekly_scoped":
				key, minutes = "tertiary", 10080
			default:
				continue
			}
			utilization := l.Utilization
			if utilization == nil {
				utilization = l.Percent
			}
			if utilization == nil {
				continue
			}
			w := windowFromUtilization(key, minutes, *utilization, l.ResetsAt)
			if l.Kind == "weekly_scoped" {
				// Several models can be capped beside the overall week, and a
				// second plain "Weekly" would not say which one is running out.
				scoped++
				if scoped > 1 {
					w.Key = fmt.Sprintf("tertiary-%d", scoped)
				}
				w.Label = "Weekly, model limit"
				if name := scopeName(l.Scope); name != "" {
					w.Label = "Weekly, " + name
					w.Identity = "weekly:" + strings.ToLower(name)
				}
			}
			out = append(out, w)
		}
		if len(out) > 0 {
			return out, true
		}
		// A limits array whose entries carry no reading is not a quota body
		// by itself; the flat pair beside it may still be one.
	}
	if wire.FiveHour == nil {
		return nil, false // an error body has no five_hour block
	}
	var out []Window
	if wire.FiveHour.Utilization != nil {
		out = append(out, windowFromUtilization("primary", 300, *wire.FiveHour.Utilization, wire.FiveHour.ResetsAt))
	}
	if wire.SevenDay != nil && wire.SevenDay.Utilization != nil {
		out = append(out, windowFromUtilization("secondary", 10080, *wire.SevenDay.Utilization, wire.SevenDay.ResetsAt))
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// scopeName reads a scoped limit's model name, empty when none is given.
func scopeName(raw json.RawMessage) string {
	var scope struct {
		Model struct {
			DisplayName string `json:"display_name"`
		} `json:"model"`
	}
	if json.Unmarshal(raw, &scope) != nil {
		return ""
	}
	return strings.TrimSpace(scope.Model.DisplayName)
}

func windowFromUtilization(key string, minutes int, utilization float64, resetsAt string) Window {
	label, short := LabelForMinutes(minutes)
	w := Window{
		Key:         key,
		Label:       label,
		ShortLabel:  short,
		HasPercent:  true,
		UsedPercent: math.Max(0, math.Min(100, math.Floor(utilization))),
	}
	if minutes > 0 {
		w.WindowMinutes = minutes
	}
	if t, err := time.Parse(time.RFC3339Nano, resetsAt); err == nil {
		w.ResetsAt = t.UTC()
	}
	return w
}

// claudeVersion is probed once per process: rebuilding collectors on
// settings changes must not fork a subprocess every time.
var claudeVersionOnce struct {
	once    sync.Once
	version string
}

// probeCLIVersion asks an installed CLI its version for the User-Agent the
// endpoint expects. Best-effort: any failure keeps the literal fallback.
func probeCLIVersion(command string) string {
	claudeVersionOnce.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, command, "--version").Output()
		if err != nil {
			return
		}
		claudeVersionOnce.version = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+`).FindString(strings.TrimSpace(string(out)))
	})
	return claudeVersionOnce.version
}
