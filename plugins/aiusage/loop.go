package aiusage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Floored is implemented by collectors whose source rate-limits harder than
// the refresh interval. The floor is scheduler-level: even an explicit
// refresh defers the request until it clears, avoiding needless errors.
type Floored interface {
	Floor() time.Duration
}

// Config is the resolved settings the loop and views run on.
type Config struct {
	Track         map[string]bool
	Keys          map[string]string // pasted keys by provider id
	Refresh       time.Duration
	Warn          int
	Crit          int
	AlertsEnabled bool

	// Alert surface: per-provider warn overrides ("provider:percent" CSV),
	// which windows alert, and the re-fire cooldown.
	AlertPerProvider map[string]int
	AlertScope       string        // "all" | "primary"
	AlertCooldown    time.Duration // 0 = once per window per level

	// History keeps this many lines per trim cycle (500 / 2000 / 10000).
	HistoryRetention int
}

// historyCap is the steady-state line budget; the file is trimmed only when
// it exceeds twice this.
const historyCap = 2000

// crossInstanceGuard is how young a cache snapshot must be before a reload
// trusts it instead of refetching: the usage endpoints rate-limit hard, and
// shells reload far more often than quotas move.
const crossInstanceGuard = 150 * time.Second

// Loop owns the collectors, the fetch rounds, the per-collector
// schedule (floors and backoff), the warm-start cache, and the usage
// history. One round runs at a time; the service loop in main.go drives it.
type Loop struct {
	env         Env
	cfg         Config
	cachePath   string
	historyPath string

	mu         sync.Mutex
	snapshot   atomic.Pointer[Report]
	history    atomic.Pointer[historySnapshot]
	collectors map[string]Collector
	order      []string // sorted tracked ids, so rounds are deterministic
	nextDue    map[string]time.Time
	floorUntil map[string]time.Time
	failures   map[string]int
	lastGood   map[string]ProviderReport
	latest     map[string]ProviderReport
	last       Report
}

// ponytail: defer constructors until the refresh worker first inspects or uses
// a collector, so opening a view does not run provider setup commands.
type deferredCollector struct {
	build     func(Env) Collector
	env       Env
	once      sync.Once
	collector Collector
}

func (c *deferredCollector) get() Collector {
	c.once.Do(func() { c.collector = c.build(c.env) })
	return c.collector
}

func (c *deferredCollector) ID() string { return c.get().ID() }

func (c *deferredCollector) Fetch(ctx context.Context) (ProviderReport, error) {
	return c.get().Fetch(ctx)
}

func (c *deferredCollector) Floor() time.Duration {
	if floored, ok := c.get().(Floored); ok {
		return floored.Floor()
	}
	return 0
}

// NewLoop builds the loop and defers collector construction until the first refresh.
func NewLoop(reg Registry, cfg Config, env Env, cachePath, historyPath string) *Loop {
	if cfg.Keys != nil {
		env.Keys = cfg.Keys
	}
	l := &Loop{
		env: env, cfg: cfg,
		cachePath: cachePath, historyPath: historyPath,
		collectors: map[string]Collector{},
		nextDue:    map[string]time.Time{},
		floorUntil: map[string]time.Time{},
		failures:   map[string]int{},
		lastGood:   map[string]ProviderReport{},
		latest:     map[string]ProviderReport{},
	}
	l.rebuild(reg)
	return l
}

// rebuild (re)constructs the tracked collector set. Untracked providers
// vanish; newly tracked ones join sorted.
func (l *Loop) rebuild(reg Registry) {
	l.collectors = map[string]Collector{}
	l.order = nil
	for id := range l.cfg.Track {
		if !l.cfg.Track[id] {
			continue
		}
		if build, ok := reg[id]; ok {
			l.collectors[id] = &deferredCollector{build: build, env: l.env}
			l.order = append(l.order, id)
		}
	}
	sort.Strings(l.order)
}

// Reconfigure applies changed settings: tracking, keys, thresholds, refresh.
// Only what the change affects comes due: a provider whose key changed is
// fetched on the next round, and a shorter interval pulls due times in.
func (l *Loop) Reconfigure(reg Registry, cfg Config) {
	l.mu.Lock()
	defer l.mu.Unlock()
	latest := l.env.now().Add(cfg.Refresh)
	for id, due := range l.nextDue {
		if due.After(latest) {
			l.nextDue[id] = latest
		}
	}
	for id, tracked := range cfg.Track {
		if tracked && !l.cfg.Track[id] {
			delete(l.nextDue, id) // just switched on: show it now
			delete(l.failures, id)
		}
	}
	for id, key := range cfg.Keys {
		if key != l.cfg.Keys[id] {
			delete(l.nextDue, id)
			delete(l.floorUntil, id)
			delete(l.failures, id)
		}
	}
	l.cfg = cfg
	if cfg.Keys != nil {
		l.env.Keys = cfg.Keys
	}
	l.rebuild(reg)
}

// WarmStart loads the cache so a shell restart shows numbers immediately.
// A snapshot older than twice the interval is flagged stale, still drawn.
func (l *Loop) WarmStart() Report {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last = l.loadCache()
	l.reloadHistory()
	l.storeSnapshotLocked()
	return l.last
}

func (l *Loop) loadCache() Report {
	raw, err := os.ReadFile(l.cachePath)
	if err != nil {
		return Report{}
	}
	var r Report
	if err := json.Unmarshal(raw, &r); err != nil {
		return Report{} // a torn cache degrades to a cold start
	}
	// A cache older than the cadence is stale for a live source, but a
	// snapshot source is judged against the window it describes, so the
	// decision is per provider rather than one blanket age.
	now := l.env.now()
	r.Providers = slices.DeleteFunc(r.Providers, func(p ProviderReport) bool {
		return !l.cfg.Track[p.ID] // tracking was turned off since the capture
	})
	for i := range r.Providers {
		p := &r.Providers[i]
		if p.UpdatedAt.IsZero() {
			// Older or partial cache entries may only carry the report capture
			// time; use it as their conservative per-provider age.
			p.UpdatedAt = r.CapturedAt
		}
		if p.State == StateFresh && p.staleFor(l.cfg, now) {
			p.Stale = true
		}
	}
	for i := range r.Providers {
		p := r.Providers[i]
		l.latest[p.ID] = p
		if p.State != StateFresh {
			continue
		}
		l.lastGood[p.ID] = p
		// A warm cache counts as a reading: the collector's next due moment
		// runs from the capture, and never sooner than the cross-instance
		// guard — a reload inside the guard serves the cache and touches
		// no endpoint.
		due := p.UpdatedAt
		if due.Before(r.CapturedAt) {
			due = r.CapturedAt
		}
		floorFrom := due.Add(l.floorOf(p.ID))
		if guard := r.CapturedAt.Add(crossInstanceGuard); floorFrom.Before(guard) {
			floorFrom = guard
		}
		l.floorUntil[p.ID] = floorFrom
		due = due.Add(maxDuration(l.cfg.Refresh, l.floorOf(p.ID)))
		if earliest := r.CapturedAt.Add(crossInstanceGuard); due.Before(earliest) {
			due = earliest
		}
		l.nextDue[p.ID] = due
	}
	return r
}

// floorOf returns the collector's rate-limit floor, if it declares one.
func (l *Loop) floorOf(id string) time.Duration {
	if col, ok := l.collectors[id]; ok {
		if f, isFloored := col.(Floored); isFloored {
			return f.Floor()
		}
	}
	return 0
}

// Force queues a per-provider forced fetch on the next round.
func (l *Loop) Force(providerID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.nextDue[providerID] = time.Time{} // due immediately, backoff overridden
	l.failures[providerID] = 0
}

// Snapshot returns the most recent report.
func (l *Loop) Snapshot() Report {
	if snapshot := l.snapshot.Load(); snapshot != nil {
		return *snapshot
	}
	return Report{}
}

func (l *Loop) storeSnapshotLocked() {
	snapshot := l.last
	l.snapshot.Store(&snapshot)
}

// Round fetches every due provider, concurrently so one slow endpoint cannot
// hold up the rest, and settles the results in sorted order. force overrides
// ordinary cadence and retry backoff, but never a collector's hard request
// floor or the cross-instance cache guard.
func (l *Loop) Round(ctx context.Context, force bool) Report {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.env.now()
	var due []string
	for _, id := range l.order {
		wanted := force || !now.Before(l.nextDue[id])
		if !wanted {
			continue
		}
		if now.Before(l.floorUntil[id]) {
			if p, ok := l.latest[id]; ok {
				p.DeferredUntil = l.floorUntil[id]
				l.latest[id] = p
			}
			continue
		}
		due = append(due, id)
	}

	type result struct {
		rep ProviderReport
		err error
	}
	results := make([]result, len(due))
	var wg sync.WaitGroup
	for i, id := range due {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i].rep, results[i].err = l.collectors[id].Fetch(ctx)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		// Shutdown cut the requests short. Their errors say nothing about the
		// providers, so neither the report nor the cache may keep them.
		return l.last
	}

	var recorded []ProviderReport
	for i, id := range due {
		previous := l.latest[id]
		rep := l.settle(id, results[i].rep, results[i].err, now)
		// A local snapshot is re-read every round but only moves when its tool
		// runs: recording it again would flatten the trend.
		if !rep.Snapshot || !rep.UpdatedAt.Equal(previous.UpdatedAt) {
			recorded = append(recorded, rep)
		}
	}
	var providers []ProviderReport
	for _, id := range l.order {
		if p, ok := l.latest[id]; ok {
			providers = append(providers, p)
		}
	}
	report := Report{Providers: providers, CapturedAt: now}
	l.writeCache(report)
	l.appendHistory(Report{Providers: recorded, CapturedAt: now})
	l.reloadHistory()
	l.last = report
	l.storeSnapshotLocked()
	return report
}

// settle files one fetch result: it schedules the next fetch and stores, as
// the provider's latest report, what the views should show for it.
func (l *Loop) settle(id string, rep ProviderReport, err error, now time.Time) ProviderReport {
	floor := l.floorOf(id)
	if rep.ID == "" {
		rep.ID = id
	}
	if err != nil && rep.Err == "" {
		// The collector's own message is written for the user; the bare error
		// is only the fallback.
		rep.Err = err.Error()
	}
	scrubProvider(&rep)
	rep.DeferredUntil = time.Time{}
	switch {
	case isSetup(err):
		// The instruction is the whole point of the card: never retain.
		rep.State = StateNeedsSetup
		l.nextDue[id] = now.Add(l.cfg.Refresh)
	case err != nil:
		rep.State = StateFault
		l.floorUntil[id] = now.Add(floor)
		l.failures[id]++
		l.nextDue[id] = now.Add(l.backoffWait(id, floor))
		// The last good reading carries forward with the reason it is old.
		if lg, ok := l.lastGood[id]; ok {
			lg.Stale = true
			lg.Err = rep.Err
			rep = lg
		}
	default:
		// A wallet is a complete report without windows, so a balance alone
		// survives; a truly empty Fresh is No Data.
		if rep.State == StateFresh && len(rep.Windows) == 0 && rep.Credits == nil {
			rep.State = StateNoData
		}
		l.failures[id] = 0
		l.nextDue[id] = now.Add(maxDuration(l.cfg.Refresh, floor))
		l.floorUntil[id] = now.Add(floor)
		if rep.State == StateFresh {
			l.lastGood[id] = rep
		}
	}
	l.latest[id] = rep
	return rep
}

func isSetup(err error) bool {
	var setup *ErrSetup
	return errors.As(err, &setup)
}

// backoffWait doubles per consecutive failure from the second one, capped at
// fifteen minutes: one failure keeps the normal cadence, a streak escalates.
func (l *Loop) backoffWait(id string, floor time.Duration) time.Duration {
	shift := l.failures[id] - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 8 {
		shift = 8
	}
	wait := l.cfg.Refresh << shift // interval · 2^(n-1)
	const cap = 15 * time.Minute
	if wait > cap {
		wait = cap
	}
	return maxDuration(wait, floor)
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// scrubProvider runs the credential scrub over every provider-derived string
// entering a report. The cache invariant rests on this, not on providers
// never echoing secrets.
func scrubProvider(p *ProviderReport) {
	p.Err = Scrub(p.Err)
	p.Plan = Scrub(p.Plan)
	p.Account = Scrub(p.Account)
	p.Name = Scrub(p.Name)
	for j := range p.Windows {
		p.Windows[j].ResetDescription = Scrub(p.Windows[j].ResetDescription)
		p.Windows[j].DisplayValue = Scrub(p.Windows[j].DisplayValue)
	}
}

// writeCache persists the snapshot atomically, 0600. Only normalized
// reports are cached — never token material.
func (l *Loop) writeCache(r Report) {
	raw, err := json.Marshal(r)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(l.cachePath), 0o700); err != nil {
		return
	}
	tmp := l.cachePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, l.cachePath)
}

// historyLine is one recorded sample.
type historyLine struct {
	TS            int64   `json:"ts"`
	Provider      string  `json:"provider"`
	Window        string  `json:"window"`
	Identity      string  `json:"identity,omitempty"`
	WindowMinutes int     `json:"window_minutes,omitempty"`
	Pct           float64 `json:"pct"`
}

type historySnapshot struct {
	lines []historyLine
}

// appendHistory records one line per tracked window carrying a meaningful
// percent. Percent-less and unbounded windows are skipped so trends stay
// meaningful; the file is trimmed only when it exceeds twice the cap.
func (l *Loop) appendHistory(r Report) {
	var lines []byte
	for _, p := range r.Providers {
		if p.State != StateFresh || p.Stale {
			continue // carried-forward stale numbers would double-count
		}
		for _, w := range p.Windows {
			if !w.HasPercent || w.WindowMinutes <= 0 {
				continue
			}
			line, err := json.Marshal(historyLine{
				TS: r.CapturedAt.Unix(), Provider: p.ID, Window: w.Key,
				Identity: w.Identity, WindowMinutes: w.WindowMinutes, Pct: w.UsedPercent,
			})
			if err != nil {
				continue
			}
			lines = append(append(lines, line...), '\n')
		}
	}
	if len(lines) == 0 {
		return
	}
	if err := os.MkdirAll(filepath.Dir(l.historyPath), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(l.historyPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Write(lines); err != nil {
		return
	}
	l.trimHistory()
}

// trimHistory keeps the file at the retention once it doubles over.
func (l *Loop) trimHistory() {
	retention := l.cfg.HistoryRetention
	if retention <= 0 {
		retention = historyCap
	}
	raw, err := os.ReadFile(l.historyPath)
	if err != nil {
		return
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) <= 2*retention {
		return
	}
	kept := strings.Join(lines[len(lines)-retention:], "\n") + "\n"
	tmp := l.historyPath + ".tmp"
	if os.WriteFile(tmp, []byte(kept), 0o600) == nil {
		_ = os.Rename(tmp, l.historyPath)
	}
}

// ExportCSV writes the whole history as timestamp,provider,window,percent
// rows into dir (default: the download directory), returning the path.
// Malformed lines drop individually instead of aborting the export.
func (l *Loop) ExportCSV(dir string) (string, error) {
	raw, err := os.ReadFile(l.historyPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("no usage history has been recorded yet")
	}
	if err != nil {
		return "", err
	}
	if dir == "" {
		dir = os.Getenv("XDG_DOWNLOAD_DIR")
	}
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, "Downloads")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	out := filepath.Join(dir, "aiusage-history-"+time.Now().Format("20060102-150405")+".csv")
	var b strings.Builder
	b.WriteString("timestamp_iso,timestamp_epoch,provider,window,percent\n")
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		var h historyLine
		if json.Unmarshal([]byte(line), &h) != nil || h.Provider == "" {
			continue // a bad line drops one record, not the export
		}
		window := h.Window
		if h.Identity != "" {
			window = h.Identity
			if h.Identity == quotaIdentity(h.WindowMinutes) {
				if label, _ := LabelForMinutes(h.WindowMinutes); label != "" {
					window = label
				}
			}
		}
		b.WriteString(fmt.Sprintf("%s,%d,%s,%s,%v\n",
			time.Unix(h.TS, 0).UTC().Format(time.RFC3339), h.TS, h.Provider, window, h.Pct))
	}
	if err := os.WriteFile(out, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	return out, nil
}

// History returns the provider's last n recorded primary-window percents,
// oldest first — the sparkline's data.
func (l *Loop) History(provider string, n int) []float64 {
	if n <= 0 {
		return nil
	}
	snapshot := l.history.Load()
	if snapshot == nil {
		return nil
	}
	identity, found := "", false
	for i := len(snapshot.lines) - 1; i >= 0; i-- {
		h := snapshot.lines[i]
		if h.Provider == provider && h.Window == "primary" {
			identity, found = h.stableIdentity(), true
			break
		}
	}
	if !found {
		return nil
	}
	var out []float64
	for _, h := range snapshot.lines {
		if h.Provider == provider && h.stableIdentity() == identity {
			out = append(out, h.Pct)
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

func (h historyLine) stableIdentity() string {
	if h.Identity != "" {
		return h.Identity
	}
	return h.Window
}

// reloadHistory runs with the refresh worker; rendering reads only the
// immutable atomic snapshot and never opens or parses the history file.
func (l *Loop) reloadHistory() {
	raw, err := os.ReadFile(l.historyPath)
	if err != nil {
		l.history.Store(&historySnapshot{})
		return
	}
	snapshot := &historySnapshot{}
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		var h historyLine
		if json.Unmarshal([]byte(line), &h) == nil {
			snapshot.lines = append(snapshot.lines, h)
		}
	}
	l.history.Store(snapshot)
}
