// Command sysc-plugin-aiusage is the AI Usage plugin process: it speaks the
// plugin/v1 wire protocol, drives the collector loop, publishes the bar and
// panel views, and delivers threshold alerts.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-plugins/internal/hostcall"
	identity "github.com/Nomadcxx/sysc-plugins/internal/identity"
	"github.com/Nomadcxx/sysc-plugins/plugins/aiusage"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}

type refreshRequest struct {
	loop             *aiusage.Loop
	sequence         uint64
	configGeneration uint64
	config           aiusage.Config
	force            bool
	retryProviderIDs []string
}

type refreshCompletion struct {
	sequence         uint64
	configGeneration uint64
	report           aiusage.Report
	warmStart        bool
}

type panelResizeResult struct {
	viewID string
	target int
	reply  v1.HostReply
	err    error
}

type panelActionResult struct {
	action string
	err    error
}

func queueRefresh(requests chan refreshRequest, request refreshRequest) {
	select {
	case requests <- request:
		return
	default:
	}
	select {
	case pending := <-requests:
		request.force = request.force || pending.force
		request.retryProviderIDs = mergeRetryProviderIDs(request.retryProviderIDs, pending.retryProviderIDs)
	default:
	}
	select {
	case requests <- request:
	default:
	}
}

func mergeRetryProviderIDs(groups ...[]string) []string {
	known := registry()
	seen := make(map[string]struct{}, len(known))
	merged := make([]string, 0, len(known))
	for _, group := range groups {
		for _, id := range group {
			if _, ok := known[id]; !ok {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			merged = append(merged, id)
		}
	}
	return merged
}

func runRefreshWorker(
	ctx context.Context,
	requests <-chan refreshRequest,
	completions chan<- refreshCompletion,
) {
	var currentLoop *aiusage.Loop
	var currentGeneration uint64
	configured, warmed := false, false
	for {
		select {
		case <-ctx.Done():
			return
		case request := <-requests:
			if ctx.Err() != nil || request.loop == nil {
				continue
			}
			if currentLoop != request.loop {
				currentLoop = request.loop
				configured, warmed = false, false
			}
			if !configured || currentGeneration != request.configGeneration {
				currentLoop.Reconfigure(registry(), request.config)
				currentGeneration = request.configGeneration
				configured = true
			}
			if !warmed {
				warmed = true
				warm := refreshCompletion{
					sequence: request.sequence, configGeneration: request.configGeneration,
					report: currentLoop.WarmStart(), warmStart: true,
				}
				select {
				case completions <- warm:
				case <-ctx.Done():
					return
				}
			}
			for _, id := range request.retryProviderIDs {
				currentLoop.Force(id)
			}
			report := currentLoop.Round(ctx, request.force)
			completion := refreshCompletion{
				sequence: request.sequence, configGeneration: request.configGeneration,
				report: report,
			}
			select {
			case completions <- completion:
			case <-ctx.Done():
				return
			}
		}
	}
}

func run(in, out *os.File) error {
	c := v1.NewClient(in, out)
	_, err := c.Handshake(identity.FromManifest(v1.Identity{ID: "org.sysc.aiusage", Name: "AI Usage", Version: "0.2.0"}))
	if err != nil {
		return err
	}

	cacheDir := os.Getenv("XDG_CACHE_HOME")
	if cacheDir == "" {
		home, _ := os.UserHomeDir()
		cacheDir = filepath.Join(home, ".cache")
	}
	paths := struct{ cache, history string }{
		filepath.Join(cacheDir, "sysc-shell", "plugins", "aiusage", "report.json"),
		filepath.Join(cacheDir, "sysc-shell", "plugins", "aiusage", "history.jsonl"),
	}

	var (
		loop               *aiusage.Loop
		settings           = newSettingsState()
		selected           string
		ledger             = aiusage.Ledger{}
		report             aiusage.Report
		loading            bool
		settingsGeneration uint64
		refreshSequence    uint64
	)

	ensure := func() {
		if loop == nil {
			loop = aiusage.NewLoop(registry(), settings.config, aiusage.Env{}, paths.cache, paths.history)
		}
	}

	type view struct {
		kind          v1.ViewKind
		entry         string
		rev           uint64
		instance      string
		width         int
		height        int
		resizeTarget  int
		resizePending int
	}
	views := map[string]view{}
	ctx, cancel := context.WithCancel(context.Background())
	saves := hostcall.NewStateSaver(ctx, c)
	refreshRequests := make(chan refreshRequest, 1)
	refreshCompletions := make(chan refreshCompletion, 1)
	resizeResults := make(chan panelResizeResult, 8)
	panelResults := make(chan panelActionResult, 8)
	ledgerResults := make(chan json.RawMessage, 1)
	ledgerLoaded := false
	pendingRound := false
	pendingForce := false
	var pendingRetryIDs []string
	refreshWorkerDone := make(chan struct{})
	go func() {
		defer close(refreshWorkerDone)
		runRefreshWorker(ctx, refreshRequests, refreshCompletions)
	}()
	defer func() {
		cancel()
		<-refreshWorkerDone
		saves.Flush(time.Second)
	}()
	incoming := make(chan v1.Message, 8)
	go func() {
		for {
			msg, err := c.Recv()
			if err != nil {
				cancel()
				return
			}
			incoming <- msg
		}
	}()

	publish := func() {
		if loop == nil {
			return
		}
		rep := report
		rep.Loading = loading
		now := time.Now()
		hist := loop.History(aiusage.ShownProvider(rep, selected, settings.config, now), 30)
		for id, v := range views {
			var root *v1.Node
			switch v.kind {
			case v1.ViewBar:
				root = aiusage.BarTreeAtWidth(rep, settings.instance(v.instance), settings.config, now, v.width)
			case v1.ViewTooltip:
				// The shell auto-opens this view under the bar widget; a
				// text-only tree is what it can paint.
				root = aiusage.TooltipTree(rep, settings.instance(v.instance), settings.config, now)
			default:
				if v.entry == "settings" {
					root = aiusage.SettingsPanelTree()
					break
				}
				wantHeight := aiusage.PanelPreferredSurfaceHeight(rep, settings.config, now)
				if v.height > 0 && v.width >= 64 && wantHeight != v.resizeTarget && v.resizePending == 0 {
					v.resizePending = wantHeight
					go func(viewID string, width, target int) {
						callCtx, stop := context.WithTimeout(ctx, 2*time.Second)
						reply, err := c.Call(callCtx, v1.CallPanelResize,
							v1.PanelResizeParams{Width: width, Height: target})
						stop()
						select {
						case resizeResults <- panelResizeResult{viewID: viewID, target: target, reply: reply, err: err}:
						case <-ctx.Done():
						}
					}(id, v.width, wantHeight)
				}
				if v.height <= 0 {
					v.height = wantHeight
				}
				root = aiusage.PanelTreeAtSurfaceHeight(rep, selected, hist, settings.config, now, v.height)
			}
			v.rev++
			views[id] = v
			_ = c.Snapshot(id, v.rev, root)
		}
	}

	requestRound := func(force bool, retryProviderIDs ...string) {
		if loop == nil {
			return
		}
		if !ledgerLoaded {
			pendingRound = true
			pendingForce = pendingForce || force
			pendingRetryIDs = mergeRetryProviderIDs(pendingRetryIDs, retryProviderIDs)
			loading = true
			publish()
			return
		}
		refreshSequence++
		loading = true
		publish()
		queueRefresh(refreshRequests, refreshRequest{
			loop: loop, sequence: refreshSequence, configGeneration: settingsGeneration,
			config: settings.config, force: force,
			retryProviderIDs: mergeRetryProviderIDs(retryProviderIDs),
		})
	}

	// The alert ledger survives restarts via plugin state. The read runs off
	// the owner loop, and refresh waits so an early alert cannot overwrite it.
	loadLedger := func() {
		go func() {
			callCtx, stop := context.WithTimeout(ctx, 2*time.Second)
			defer stop()
			var raw json.RawMessage
			if reply, err := c.Call(callCtx, v1.CallStateGet, v1.StateGetParams{Key: "alerts"}); err == nil && reply.OK && len(reply.Result) > 0 {
				var result v1.StateGetResult
				if json.Unmarshal(reply.Result, &result) == nil && result.Found {
					raw = append(json.RawMessage(nil), result.Value...)
				}
			}
			select {
			case ledgerResults <- raw:
			case <-ctx.Done():
			}
		}()
	}

	// The clock drives wake-from-suspend detection and countdown re-renders.
	clock := time.NewTicker(time.Minute)
	defer clock.Stop()
	// Wall time: the monotonic reading stops during suspend, which is exactly
	// the gap this measures.
	lastTick := time.Now().Round(0)
	schedule := time.NewTimer(time.Minute)
	defer schedule.Stop()

	started := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg := <-incoming:
			switch m := msg.(type) {
			case *v1.HostShutdown:
				return nil
			case *v1.ViewOpen:
				if loop == nil {
					ensure() // defaults are used only if no plugin settings arrived
				}
				firstView := !started
				if firstView {
					started = true
					loadLedger()
				}
				views[m.ViewID] = view{
					kind: m.View, entry: m.Entry, instance: m.Instance,
					width: m.Width, height: m.Height, resizeTarget: m.Height,
				}
				if firstView {
					// Warm-start and due checks run on the refresh worker. The
					// busy snapshot reaches the new view before any collector starts.
					requestRound(false)
				} else {
					publish()
				}
			case *v1.ViewClose:
				closed := views[m.ViewID]
				delete(views, m.ViewID)
				if closed.instance != "" {
					stillOpen := false
					for _, v := range views {
						if v.instance == closed.instance {
							stillOpen = true
							break
						}
					}
					if !stillOpen {
						settings.forgetInstance(closed.instance)
					}
				}
			case *v1.ViewResync:
				if v, ok := views[m.ViewID]; ok {
					v.rev = 0
					views[m.ViewID] = v
				}
				publish()
			case *v1.InputEvent:
				if m.Event != v1.EventActivate {
					continue
				}
				switch {
				case m.Node == "open":
					// A pill pinned to one provider opens the panel on it.
					if vendor := settings.instance(views[m.ViewID].instance).Vendor; vendor != "auto" {
						selected = vendor
						publish()
					}
					hostcall.Async(ctx, c, v1.CallPanelOpen, v1.PanelParams{Entry: "panel", Output: m.Output, Instance: m.ViewID})
				case m.Node == "settings" || m.Node == "settings:detail" || m.Node == "back":
					source := views[m.ViewID]
					params := v1.PanelParams{
						Entry: source.entry, Output: m.Output,
						Generation: m.Generation, Instance: source.instance,
					}
					go func(action string) {
						err := switchPanel(ctx, c.Call, action, params)
						select {
						case panelResults <- panelActionResult{action: action, err: err}:
						case <-ctx.Done():
						}
					}(m.Node)
				case m.Node == "close":
					source := views[m.ViewID]
					params := v1.PanelParams{
						Entry: source.entry, Output: m.Output,
						Generation: m.Generation, Instance: source.instance,
					}
					go func() {
						err := closePanel(ctx, c.Call, params)
						select {
						case panelResults <- panelActionResult{action: "close", err: err}:
						case <-ctx.Done():
						}
					}()
				case m.Node == "refresh":
					// Manual refresh overrides cadence/backoff; the loop still
					// defers providers inside a hard request floor.
					requestRound(true)
				case m.Node == "export":
					if path, err := loop.ExportCSV(""); err == nil {
						hostcall.Async(ctx, c, v1.CallNotify, v1.NotifyParams{
							Summary: "Usage history exported",
							Body:    path,
						})
					} else {
						hostcall.Async(ctx, c, v1.CallNotify, v1.NotifyParams{
							Summary: "Export failed", Body: err.Error(), Urgency: v1.UrgencyCritical})
					}
				case strings.HasPrefix(m.Node, "retry:"):
					// Retry re-arms exactly the failed collector — the
					// zeroed next-due makes it due, the others keep theirs.
					requestRound(false, strings.TrimPrefix(m.Node, "retry:"))
				case strings.HasPrefix(m.Node, "sel:"):
					selected = strings.TrimPrefix(m.Node, "sel:")
					publish()
				}
			case *v1.SettingsChanged:
				if settings.apply(m) {
					settingsGeneration++
					schedule.Reset(settings.config.Refresh)
					if started {
						// Reconfigure makes whatever the change affects due, so
						// editing one setting does not re-query every provider.
						requestRound(false)
					}
				} else if m.Scope == v1.ScopeInstance {
					publish()
				}
			}
		case completion := <-refreshCompletions:
			if completion.configGeneration != settingsGeneration {
				continue
			}
			report = completion.report
			if completion.warmStart {
				loading = true
				publish()
				continue
			}
			loading = completion.sequence != refreshSequence
			if settings.config.AlertsEnabled {
				ac := aiusage.AlertConfig{
					Warn: settings.config.Warn, Crit: settings.config.Crit,
					PerProvider: settings.config.AlertPerProvider,
					Scope:       settings.config.AlertScope,
					Cooldown:    settings.config.AlertCooldown,
				}
				for _, n := range aiusage.CheckAlerts(report, ac, ledger, time.Now()) {
					urgency := v1.UrgencyNormal
					if n.Critical {
						urgency = v1.UrgencyCritical
					}
					hostcall.Async(ctx, c, v1.CallNotify, v1.NotifyParams{
						Summary: n.Summary, Body: n.Body, Urgency: urgency,
					})
				}
				if raw, err := json.Marshal(ledger); err == nil {
					saves.Save("alerts", raw)
				}
			}
			publish()
		case result := <-resizeResults:
			v, ok := views[result.viewID]
			if !ok || v.resizePending != result.target {
				continue
			}
			v.resizePending = 0
			if result.err == nil && result.reply.OK {
				// ponytail: legacy hosts return null, so keep the bounded
				// ViewOpen viewport and let the panes scroll; fitted-size replies
				// enable growth on current hosts.
				var size struct {
					Width  int `json:"width"`
					Height int `json:"height"`
				}
				if json.Unmarshal(result.reply.Result, &size) == nil && size.Height >= 64 {
					v.height = size.Height
				}
				v.resizeTarget = result.target
				views[result.viewID] = v
				publish()
			} else {
				views[result.viewID] = v
			}
		case raw := <-ledgerResults:
			if len(raw) > 0 {
				var led aiusage.Ledger
				if json.Unmarshal(raw, &led) == nil {
					ledger = led
				}
			}
			ledgerLoaded = true
			if pendingRound {
				force, retries := pendingForce, pendingRetryIDs
				pendingRound, pendingForce, pendingRetryIDs = false, false, nil
				requestRound(force, retries...)
			} else {
				loading = false
				publish()
			}
		case result := <-panelResults:
			if result.err == nil {
				continue
			}
			if result.action == "close" {
				fmt.Fprintf(os.Stderr, "aiusage: close settings popup failed: %v\n", result.err)
			} else {
				fmt.Fprintf(os.Stderr, "aiusage: panel action %q failed: %v\n", result.action, result.err)
			}
		case <-clock.C:
			now := time.Now().Round(0)
			gap := now.Sub(lastTick)
			lastTick = now
			if gap > 2*time.Minute {
				// The shell was asleep: the data is old, refresh now.
				requestRound(false)
			} else {
				publish() // countdowns re-render locally, never re-fetching
			}
		case <-schedule.C:
			lastTick = time.Now().Round(0)
			requestRound(false)
			schedule.Reset(settings.config.Refresh)
		}
	}
}

func panelEntryForAction(action string) string {
	switch action {
	case "settings", "settings:detail":
		return "settings"
	case "back":
		return "panel"
	default:
		return ""
	}
}

func switchPanel(
	ctx context.Context,
	call func(context.Context, v1.CallKind, any) (v1.HostReply, error),
	action string,
	source v1.PanelParams,
) error {
	target := panelEntryForAction(action)
	if target == "" {
		return fmt.Errorf("unknown panel action %q", action)
	}
	if source.Entry == "" {
		return fmt.Errorf("source panel entry is empty")
	}
	if source.Entry == target {
		return nil
	}

	source.Entry = target
	// ponytail: let the host replace entries in one operation; a separate close
	// can race its asynchronous surface teardown with the newly opened view.
	return callPanel(ctx, call, v1.CallPanelOpen, source)
}

func closePanel(
	ctx context.Context,
	call func(context.Context, v1.CallKind, any) (v1.HostReply, error),
	panel v1.PanelParams,
) error {
	return callPanel(ctx, call, v1.CallPanelClose, panel)
}

func callPanel(
	ctx context.Context,
	call func(context.Context, v1.CallKind, any) (v1.HostReply, error),
	kind v1.CallKind,
	params v1.PanelParams,
) error {
	reply, err := call(ctx, kind, params)
	if err != nil {
		return err
	}
	if !reply.OK {
		return fmt.Errorf("host rejected panel call: %s", reply.Error)
	}
	return nil
}

// settingsState keeps plugin-wide collection settings separate from each
// widget placement's presentation preferences.
type settingsState struct {
	config    aiusage.Config
	instances map[string]aiusage.Instance
}

func newSettingsState() *settingsState {
	return &settingsState{
		config:    resolveConfig(nil),
		instances: map[string]aiusage.Instance{},
	}
}

// apply returns true only when plugin-wide settings changed and collectors
// must be reconfigured.
func (s *settingsState) apply(m *v1.SettingsChanged) bool {
	if m == nil {
		return false
	}
	switch m.Scope {
	case v1.ScopePlugin:
		s.config = resolveConfig(m.Values)
		return true
	case v1.ScopeInstance:
		if m.Instance != "" {
			s.instances[m.Instance] = resolveInstance(m.Values)
		}
	}
	return false
}

func (s *settingsState) instance(id string) aiusage.Instance {
	if inst, ok := s.instances[id]; ok {
		return inst
	}
	return aiusage.DefaultInstance()
}

func (s *settingsState) forgetInstance(id string) {
	delete(s.instances, id)
}

// registry maps the provider ids the settings name onto constructors.
func registry() aiusage.Registry {
	return aiusage.Registry{
		"claude":      aiusage.NewOAuthUsage,
		"codex":       aiusage.NewSnapshot,
		"commandcode": aiusage.NewCommandCode,
		"copilot":     aiusage.NewCopilot,
		"minimax":     aiusage.NewMinimax,
		"ollama":      aiusage.NewOllama,
		"opencode-go": aiusage.NewOpenCodeGo,
		"synthetic":   aiusage.NewSynthetic,
		"speechify":   aiusage.NewSpeechify,
		"kimi":        aiusage.NewKimi,
		"zai":         aiusage.NewZAI,
		"deepseek":    aiusage.NewDeepSeek,
		"alibaba":     aiusage.NewAlibaba,
	}
}

// resolveConfig reads the committed settings into the loop's config.
func resolveConfig(values map[string]any) aiusage.Config {
	b := func(key string, d bool) bool {
		if v, ok := values[key].(bool); ok {
			return v
		}
		return d
	}
	i := func(key string, d int) int {
		if v, ok := values[key].(float64); ok {
			return int(v)
		}
		return d
	}
	s := func(key string) string {
		if v, ok := values[key].(string); ok {
			return v
		}
		return ""
	}
	// The nudge is applied once here so views and alerts agree on the
	// thresholds the settings commit to.
	warn, crit := aiusage.FixThresholds(i("warn_threshold", 85), i("critical_threshold", 95))
	// Per-provider warn overrides arrive as a "provider:percent" CSV.
	perProvider := map[string]int{}
	for _, entry := range strings.Split(s("alert_thresholds"), ",") {
		id, value, ok := strings.Cut(entry, ":")
		id = strings.ToLower(strings.TrimSpace(id))
		pct, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(value), "%"))
		if ok && err == nil && id != "" && pct > 0 && pct < 100 {
			perProvider[id] = pct
		}
	}
	cooldown := 0
	switch s("alert_cooldown") {
	case "60":
		cooldown = 60
	case "360":
		cooldown = 360
	case "1440":
		cooldown = 1440
	}
	retention := i("history_retention", 2000)
	if value, ok := values["history_retention"].(string); ok {
		switch value {
		case "500":
			retention = 500
		case "2000":
			retention = 2000
		case "10000":
			retention = 10000
		}
	}
	return aiusage.Config{
		Track: map[string]bool{
			"claude":      b("track_claude", true),
			"codex":       b("track_codex", true),
			"commandcode": b("track_commandcode", true),
			"copilot":     b("track_copilot", false),
			"minimax":     b("track_minimax", false),
			"ollama":      b("track_ollama", false),
			"opencode-go": b("track_opencode_go", false),
			"synthetic":   b("track_synthetic", false),
			"speechify":   b("track_speechify", false),
			"kimi":        b("track_kimi", false),
			"zai":         b("track_zai", false),
			"deepseek":    b("track_deepseek", false),
			"alibaba":     b("track_alibaba", false),
		},
		Keys: map[string]string{
			"commandcode": s("commandcode_api_key"),
			"ollama":      s("ollama_api_key"),
			"opencode-go": s("opencode_go_api_key"),
			"minimax":     s("minimax_api_key"),
			"synthetic":   s("synthetic_api_key"),
			"speechify":   s("speechify_api_key"),
			"kimi":        s("kimi_api_key"),
			"zai":         s("zai_api_key"),
			"deepseek":    s("deepseek_api_key"),
			"alibaba":     s("alibaba_api_key"),
		},
		Refresh:          time.Duration(max(i("refresh_interval", 300), 60)) * time.Second,
		Warn:             warn,
		Crit:             crit,
		AlertsEnabled:    b("alerts_enabled", true),
		AlertPerProvider: perProvider,
		AlertScope:       s("alert_window_scope"),
		AlertCooldown:    time.Duration(cooldown) * time.Minute,
		HistoryRetention: retention,
	}
}

// resolveInstance reads the bar instance's settings.
func resolveInstance(values map[string]any) aiusage.Instance {
	b := func(key string, d bool) bool {
		if v, ok := values[key].(bool); ok {
			return v
		}
		return d
	}
	s := func(key, d string) string {
		if v, ok := values[key].(string); ok && v != "" {
			return v
		}
		return d
	}
	inst := aiusage.DefaultInstance()
	inst.Vendor = s("vendor", "auto")
	inst.Visualization = s("visualization", "radial")
	inst.GlyphPosition = s("glyph_position", "before")
	inst.Extras = s("extras", "none")
	inst.ShowValue = b("show_value", true)
	inst.ShowGlyph = b("show_glyph", true)
	inst.ShowName = b("show_name", false)
	return inst
}
