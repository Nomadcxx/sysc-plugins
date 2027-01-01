package aiusage

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Nomadcxx/sysc-plugins/internal/barwidth"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

const (
	panelPaneHeight           = 406
	panelContentInset         = 22 // retain the shell panel/card inset without the settings wrapper
	panelContentChrome        = 2 * panelContentInset
	panelHeaderHeight         = 32
	settingsPanelHeaderHeight = 36
	listWidth                 = 290
	detailWidth               = 412
	providerRowHeight         = 54
	fleetSummaryHeight        = 20
	providerListGap           = 4
	// scrollGutter keeps content clear of the scrollbar, which the host paints
	// over a list's right edge.
	scrollGutter  = 8
	noticePadding = 12
	// noticeColumns is how many caption characters a notice line holds.
	noticeColumns = 58
)

// View builders turn a Report snapshot into plugin/v1 view trees. They are
// pure functions: every data-dependent value is an argument, every
// settings-dependent value comes from Instance/Config.
//
// The bar tree is node-count stable across state transitions — a failure
// recolors and refills in place, never adds or removes nodes (the
// ai-usagebar invariant). The panel tree is stateful by nature; its list
// keeps setup and no-data rows so the instruction is never lost.

// Instance is one bar widget instance's settings slice.
type Instance struct {
	Vendor        string // "auto" or a provider id
	Visualization string // "radial" | "meter" | "none"
	GlyphPosition string // "before" | "after"
	Extras        string // "none" | "countdown" | "pace" | "both"
	ShowValue     bool
	ShowGlyph     bool
	ShowName      bool
}

// DefaultInstance is the manifest's instance-setting defaults.
func DefaultInstance() Instance {
	return Instance{
		Vendor: "auto", Visualization: "radial", GlyphPosition: "before",
		Extras: "none", ShowValue: true, ShowGlyph: true,
	}
}

// selectProvider resolves the capsule's provider: a pinned id or the
// severity-ranked auto pick. A pinned vendor with no live read returns nil —
// the capsule goes empty rather than holding a number nothing is refreshing.
func selectProvider(r Report, vendor string, cfg Config, now time.Time) *ProviderReport {
	if vendor == "" || vendor == "auto" {
		vendor = ShownProvider(r, "", cfg, now)
	}
	for i := range r.Providers {
		if r.Providers[i].ID == vendor {
			return &r.Providers[i]
		}
	}
	return nil
}

// ShownProvider is the provider the detail pane shows: the selected one while
// it is tracked, otherwise the first row, so the pane is never empty while
// rows exist. Empty means there are no rows.
func ShownProvider(r Report, selected string, cfg Config, now time.Time) string {
	if slices.ContainsFunc(r.Providers, func(p ProviderReport) bool { return p.ID == selected }) {
		return selected
	}
	rows := slices.Clone(r.Providers)
	sortProviderRows(rows, cfg, now)
	if len(rows) == 0 {
		return ""
	}
	return rows[0].ID
}

// severityTone maps the alert ladder onto the wire's tone vocabulary: calm
// text, warning at warn, error at critical and depleted.
func severityTone(w Window, cfg Config, now time.Time) v1.Tone {
	if !w.HasPercent || w.rolledOver(now) {
		return v1.ToneSubtle
	}
	switch Severity(w.UsedPercent, cfg.Warn, cfg.Crit) {
	case 3, 2:
		return v1.ToneError
	case 1:
		return v1.ToneWarning
	default:
		return v1.ToneNormal
	}
}

// BarTree builds the bar pill. Fixed slots keep the node count identical
// across states; missing data renders as "--", a dimmed gauge, and muted
// tones instead of vanishing nodes.
func BarTree(r Report, inst Instance, cfg Config, now time.Time) *v1.Node {
	return BarTreeAtWidth(r, inst, cfg, now, barwidth.StandardWidth)
}

// BarTreeAtWidth keeps the launch affordance in side bars and moves the
// configured usage details to the tooltip and panel.
func BarTreeAtWidth(r Report, inst Instance, cfg Config, now time.Time, width int) *v1.Node {
	p := selectProvider(r, inst.Vendor, cfg, now)

	tone, cdTone := v1.ToneSubtle, v1.ToneSubtle
	pct, value, absent := "--", 0.0, true
	countdown, pace, name := "", "", ""
	wallet := false
	tooltip := "No readings yet"
	if p != nil {
		name = p.Name
		tooltip = p.Name + " · " + p.reading(now)
		if p.staleFor(cfg, now) {
			// The numbers are the point, with a caveat attached: it rides the
			// tooltip and recolors the countdown, never adding a node.
			tooltip += " · last read " + ago(now.Sub(p.UpdatedAt))
			cdTone = v1.ToneWarning
		}
		if h := p.headline(now); h != nil {
			if h.HasPercent {
				pct, value, absent = formatPercent(h.UsedPercent), h.UsedPercent/100, false
				tone = severityTone(*h, cfg, now)
			}
			countdown = FormatCountdown(h.ResetsAt, now)
			if points, ok := Pace(*h, now); ok {
				pace = fmt.Sprintf("↑%d", points)
				if points < 0 {
					pace = fmt.Sprintf("↓%d", -points)
				}
			}
		} else if p.Credits != nil {
			wallet, pct, tone = true, shortMoney(*p.Credits, p.Currency), v1.ToneNormal
		}
	}

	glyph := &v1.Node{Kind: v1.KindIcon, Icon: "ai-usage"}
	// One button holds the whole pill, so every part of it opens the panel.
	button := &v1.Node{
		Kind: v1.KindButton, ID: "open", Gap: 6,
		Name: "Open AI usage", Role: "button", Tooltip: tooltip,
		Events: []v1.EventKind{v1.EventActivate},
	}
	pill := &v1.Node{Kind: v1.KindRow, Children: []*v1.Node{button}}
	if barwidth.Compact(width) {
		button.Children = []*v1.Node{glyph}
		return pill
	}
	var parts []*v1.Node
	switch {
	case inst.Visualization == "none" || wallet: // a balance has no full mark
	case inst.Visualization == "meter":
		parts = append(parts, &v1.Node{Kind: v1.KindProgress, Key: "pill", Animate: true,
			Value: value, Height: 5, Width: 60, Tone: tone})
	default:
		parts = append(parts, &v1.Node{Kind: v1.KindGauge, Key: "pill", Animate: true, Width: 22, Height: 22,
			Value: value, ValueText: strings.TrimSuffix(pct, "%"), Absent: absent, Tone: tone})
	}
	if inst.ShowGlyph && inst.GlyphPosition == "after" {
		parts = append(parts, glyph)
	} else if inst.ShowGlyph {
		parts = append([]*v1.Node{glyph}, parts...)
	}
	if inst.ShowName {
		parts = append(parts, &v1.Node{Kind: v1.KindText, Text: name, Tone: tone})
	}
	if inst.ShowValue && (wallet || inst.Visualization != "radial") {
		// The radial dial carries its own center label; a separate percent
		// beside it would say the same thing twice. A balance has no dial.
		parts = append(parts, &v1.Node{Kind: v1.KindText, Text: pct, Tabular: true, Tone: tone})
	}
	if inst.Extras == "countdown" || inst.Extras == "both" {
		parts = append(parts, &v1.Node{Kind: v1.KindText, Text: countdown, Tabular: true, Tone: cdTone})
	}
	if inst.Extras == "pace" || inst.Extras == "both" {
		parts = append(parts, &v1.Node{Kind: v1.KindText, Text: pace, Tone: v1.ToneSubtle})
	}
	if len(parts) == 0 {
		parts = append(parts, glyph) // every part switched off still needs a way in
	}
	button.Children = parts
	return pill
}

// monogram is the provider identity disc: a circle with the id's first
// letter. Catalogue glyphs can replace it per provider later.
func monogram(id string) *v1.Node {
	letter := "?"
	if id != "" {
		letter = strings.ToUpper(id[:1])
	}
	return &v1.Node{
		Kind: v1.KindColumn, Width: 26, Height: 26,
		Shape: "circle", Fill: "accent",
		Name: "provider " + id, Role: "img",
		Children: []*v1.Node{
			{Kind: v1.KindText, Text: letter, CenterX: true, Height: 26},
		},
	}
}

// providerLogos maps a provider id to its shipped mark. The binary lives in
// <plugin>/bin/, so the marks sit one level up in assets/logos; the directory
// is read once and a missing one simply leaves the monogram in place.
var providerLogos = sync.OnceValue(scanProviderLogos)

func scanProviderLogos() map[string]string {
	out := map[string]string{}
	exe, err := os.Executable()
	if err != nil {
		return out
	}
	dir := filepath.Join(filepath.Dir(exe), "..", "assets", "logos")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".png" {
			continue
		}
		out[strings.TrimSuffix(e.Name(), ".png")] = filepath.Join(dir, e.Name())
	}
	return out
}

// providerIcon is the provider's mark: its shipped logo when one exists,
// otherwise the letter disc. The host decodes the file asynchronously and
// reserves the box either way, so the row never reflows on decode.
func providerIcon(id string) *v1.Node {
	if path := providerLogos()[id]; path != "" {
		return &v1.Node{
			Kind: v1.KindImage, Path: path, ImageSize: 26,
			Name: "provider " + id, Role: "img",
		}
	}
	return monogram(id)
}

// fleetSummary is the list's one-line answer to "is anything wrong": how many
// providers are near a limit and how many could not be read.
func fleetSummary(r Report, cfg Config, now time.Time) *v1.Node {
	if len(r.Providers) == 0 {
		return nil
	}
	near, failing, read := 0, 0, 0
	for _, p := range r.Providers {
		if p.State == StateNeedsSetup || p.State == StateFault || p.Stale && p.Err != "" {
			failing++
			continue
		}
		if h := p.headline(now); h != nil && h.HasPercent && !h.rolledOver(now) {
			read++
			if h.UsedPercent >= float64(cfg.Warn) {
				near++
			}
		}
	}
	var parts []string
	tone := v1.ToneSubtle
	if near > 0 {
		parts = append(parts, fmt.Sprintf("%d near limit", near))
		tone = v1.ToneWarning
	} else if read > 0 {
		parts = append(parts, "All within limits")
	}
	if failing > 0 {
		verb := "need"
		if failing == 1 {
			verb = "needs"
		}
		parts = append(parts, fmt.Sprintf("%d %s attention", failing, verb))
	}
	if len(parts) == 0 {
		parts = append(parts, "No quota readings yet")
	}
	return &v1.Node{Kind: v1.KindColumn, Key: "fleet-summary", Height: fleetSummaryHeight, Children: []*v1.Node{
		caption(strings.Join(parts, " · "), tone),
	}}
}

// PanelTree builds the master/detail panel: provider rows on the left,
// the selected provider's detail on the right. The panel root must be a
// column (the host converter refuses a row root), so the side-by-side
// master/detail row is its single child.
func PanelTree(r Report, selected string, hist []float64, cfg Config, now time.Time) *v1.Node {
	return PanelTreeAtSurfaceHeight(r, selected, hist, cfg, now, PanelPreferredSurfaceHeight(r, cfg, now))
}

// SettingsPanelTree is the plugin-owned header above the shell's validated
// settings form. The host supplies the form for this manifest entry.
func SettingsPanelTree() *v1.Node {
	return &v1.Node{Kind: v1.KindColumn, Children: []*v1.Node{{
		Kind: v1.KindColumn, Fill: "card", Shape: "card", Padding: 12, Gap: 8,
		Children: []*v1.Node{
			{Kind: v1.KindRow, Gap: 8, Height: settingsPanelHeaderHeight, PinEnd: true, Children: []*v1.Node{
				{Kind: v1.KindRow, Gap: 8, Children: []*v1.Node{
					{Kind: v1.KindButton, ID: "back", Icon: "chevron_left",
						Name: "Back to AI Usage", Role: "button", Tooltip: "Return to AI Usage",
						Events: []v1.EventKind{v1.EventActivate}},
					{Kind: v1.KindIcon, Icon: "settings"},
					{Kind: v1.KindColumn, Width: 180, Children: []*v1.Node{
						{Kind: v1.KindText, Text: "AI Usage Settings", Bold: true, Size: "title"},
					}},
				}},
				{Kind: v1.KindButton, ID: "close", Text: "Close", Fill: "chip",
					Width: 72, Height: 32, Padding: 8,
					Name: "Close AI Usage settings", Role: "button", Tooltip: "Close settings popup",
					Events: []v1.EventKind{v1.EventActivate}},
			}},
			{Kind: v1.KindText, Text: "Settings save automatically.", Tone: v1.ToneSubtle, Size: "caption"},
		},
	}}}
}

// PanelPreferredSurfaceHeight is the surface needed to show the header, the
// summary and every provider row, with the manifest viewport as a minimum.
func PanelPreferredSurfaceHeight(r Report, cfg Config, now time.Time) int {
	height := panelHeaderHeight
	if fleetSummary(r, cfg, now) != nil {
		height += providerListGap + fleetSummaryHeight
	}
	height += len(r.Providers) * (providerListGap + providerRowHeight)
	return max(panelPaneHeight, height) + panelContentChrome
}

// PanelTreeAtSurfaceHeight builds the panel for the surface height fitted by
// the host. If the output allows less than the preferred height, both panes
// keep their scroll behavior within that viewport.
func PanelTreeAtSurfaceHeight(r Report, selected string, hist []float64, cfg Config, now time.Time, surfaceHeight int) *v1.Node {
	paneHeight := max(surfaceHeight-panelContentChrome, 1)
	refreshLabel := "Refresh"
	if r.Loading {
		refreshLabel = "Refreshing…"
	}
	refresh := actionButton("refresh", refreshLabel, "Refresh all providers", 108)
	refresh.Disabled = r.Loading
	refresh.Tooltip = "Check every provider now. One that limits how often it can be asked waits its turn."
	rows := []*v1.Node{
		{Kind: v1.KindRow, Gap: 8, Height: panelHeaderHeight, PinEnd: true, Children: []*v1.Node{
			{Kind: v1.KindRow, Gap: 8, Children: []*v1.Node{
				{Kind: v1.KindIcon, Icon: "ai-usage"},
				{Kind: v1.KindText, Text: "AI Usage", Bold: true, Size: "title"},
			}},
			{Kind: v1.KindRow, Gap: 4, Children: []*v1.Node{
				refresh,
				{Kind: v1.KindButton, ID: "settings", Icon: "settings", Width: 32, Height: 28,
					Name: "AI Usage settings", Role: "button", Tooltip: "Provider and alert settings",
					Events: []v1.EventKind{v1.EventActivate}},
			}},
		}},
	}
	if summary := fleetSummary(r, cfg, now); summary != nil {
		rows = append(rows, summary)
	}

	providers := slices.Clone(r.Providers)
	sortProviderRows(providers, cfg, now)
	shown := ShownProvider(r, selected, cfg, now)
	var detail []*v1.Node
	for _, p := range providers {
		rows = append(rows, providerRow(p, p.ID == shown, cfg, now))
		if p.ID == shown {
			detail = detailPane(p, hist, cfg, now)
		}
	}
	if shown == "" {
		detail = emptyPane(r.Loading)
	}

	return &v1.Node{Kind: v1.KindColumn, Padding: panelContentInset, Children: []*v1.Node{
		{Kind: v1.KindRow, Gap: 12, Children: []*v1.Node{
			scrollPane("provider-list", listWidth, paneHeight, providerListGap, rows),
			scrollPane("provider-detail", detailWidth, paneHeight, 10, detail),
		}},
	}}
}

// scrollPane is a list whose content stops short of its scrollbar. A list
// stretches its children, so the fixed width lives on a column in a row.
func scrollPane(key string, width, height, gap int, children []*v1.Node) *v1.Node {
	return &v1.Node{Kind: v1.KindList, Width: width, Height: height, Children: []*v1.Node{
		{Kind: v1.KindRow, Children: []*v1.Node{
			{Kind: v1.KindColumn, Key: key, Width: width - scrollGutter, Gap: gap, Children: children},
		}},
	}}
}

// sortProviderRows orders the list severity-first, percent-second; setup and
// no-data rows stay (their instruction is the point).
func sortProviderRows(providers []ProviderReport, cfg Config, now time.Time) {
	rank := func(p ProviderReport) (int, float64) {
		h := p.headline(now)
		if h == nil || !h.HasPercent || h.rolledOver(now) {
			return 0, -1
		}
		return Severity(h.UsedPercent, cfg.Warn, cfg.Crit), h.UsedPercent
	}
	sort.SliceStable(providers, func(a, b int) bool {
		sa, pa := rank(providers[a])
		sb, pb := rank(providers[b])
		if sa != sb {
			return sa > sb
		}
		if pa != pb {
			return pa > pb
		}
		return providers[a].ID < providers[b].ID
	})
}

// providerRow is one whole-row button: identity and status lead, the reading
// trails. A row with nothing to measure shows no meter, because an empty one
// reads as zero used.
func providerRow(p ProviderReport, selected bool, cfg Config, now time.Time) *v1.Node {
	status, statusTone := p.status(cfg, now)
	lead := &v1.Node{Kind: v1.KindRow, Gap: 10, Children: []*v1.Node{
		providerIcon(p.ID),
		{Kind: v1.KindColumn, Width: 156, Gap: 2, Children: []*v1.Node{
			{Kind: v1.KindText, Text: p.Name, Bold: true},
			caption(status, statusTone),
		}},
	}}
	trail := &v1.Node{Kind: v1.KindColumn, Width: 64, Gap: 6}
	h := p.headline(now)
	switch {
	case h != nil && h.HasPercent:
		tone := severityTone(*h, cfg, now)
		trail.Children = []*v1.Node{
			atEnd(formatPercent(h.UsedPercent), tone),
			{Kind: v1.KindProgress, Key: "row:" + p.ID, Animate: true, Value: h.UsedPercent / 100, Height: 4, Tone: tone},
		}
	case p.Credits != nil:
		trail.Children = []*v1.Node{atEnd(shortMoney(*p.Credits, p.Currency), v1.ToneNormal)}
	default:
		trail.Children = []*v1.Node{atEnd("--", v1.ToneSubtle)}
	}

	row := &v1.Node{
		Kind: v1.KindButton, ID: "sel:" + p.ID, Key: "provider-" + p.ID,
		Name: "Show " + p.Name + ", " + p.reading(now), Role: "button",
		Tooltip: p.tooltip(cfg, now), Events: []v1.EventKind{v1.EventActivate},
		Fill: "card", Shape: "medium", Padding: 8, Height: providerRowHeight,
		// The column is what makes the host keep the vertical inset: around a
		// bare row, a fixed-height button drops it and the text rides the top.
		Children: []*v1.Node{{Kind: v1.KindColumn, Children: []*v1.Node{
			{Kind: v1.KindRow, Gap: 8, PinEnd: true, Children: []*v1.Node{lead, trail}},
		}}},
	}
	if selected {
		row.Fill, row.Stroke, row.StrokeFill = "soft", 1, "accent"
	}
	return row
}

// staleFor flags a report the loop marked, or one simply too old: past
// twice the refresh interval the numbers are stale however fresh the state
// claims (the AIOC 2× rule).
func (p ProviderReport) staleFor(cfg Config, now time.Time) bool {
	if p.Stale {
		return true
	}
	if p.UpdatedAt.IsZero() {
		return false
	}
	if p.Snapshot {
		// A local snapshot only moves when the tool runs, so the refresh
		// cadence says nothing about it. It is stale once the window it
		// describes has reset; without a reset time, a day is the ceiling.
		if h := p.headline(now); h != nil && !h.ResetsAt.IsZero() {
			return h.rolledOver(now)
		}
		return now.Sub(p.UpdatedAt) > 24*time.Hour
	}
	return now.Sub(p.UpdatedAt) > 2*cfg.Refresh
}

// status is the row's caption: which quota the number is and when it resets,
// or why there is no number to trust.
func (p ProviderReport) status(cfg Config, now time.Time) (string, v1.Tone) {
	switch p.State {
	case StateNeedsSetup:
		return "Needs setup", v1.ToneWarning
	case StateFault:
		return "Couldn't read usage", v1.ToneError
	case StateNoData:
		if p.Plan != "" {
			return p.Plan, v1.ToneSubtle
		}
		return "No data yet", v1.ToneSubtle
	}
	if p.staleFor(cfg, now) {
		return "Last read " + ago(now.Sub(p.UpdatedAt)), v1.ToneWarning
	}
	h := p.headline(now)
	if h == nil {
		return p.creditsLabel(), v1.ToneSubtle
	}
	if cd := FormatCountdown(h.ResetsAt, now); cd != "" {
		// Days alone past the first: the row is narrow and the detail is exact.
		if days, _, ok := strings.Cut(cd, "d "); ok {
			cd = days + "d"
		}
		return h.Label + " · " + cd + " left", v1.ToneSubtle
	}
	return h.Label, v1.ToneSubtle
}

// reading is the provider's state in one plain sentence, shared by the bar
// tooltip, the row and its accessible name.
func (p ProviderReport) reading(now time.Time) string {
	h := p.headline(now)
	switch {
	case h == nil && p.Credits != nil:
		return p.creditsLabel() + " " + formatMoney(*p.Credits, p.Currency)
	case h == nil && p.State == StateNeedsSetup:
		return "needs setup"
	case h == nil && p.Err != "":
		return p.Err
	case h == nil:
		return "no readings yet"
	}
	line := h.Label
	if h.HasPercent {
		line += " " + formatPercent(h.UsedPercent)
	} else if h.DisplayValue != "" {
		line += " " + h.DisplayValue
	}
	if h.rolledOver(now) {
		return line + " · has since reset"
	}
	if cd := FormatCountdown(h.ResetsAt, now); cd != "" {
		line += " · resets in " + cd
	}
	return line
}

func (p ProviderReport) creditsLabel() string {
	if p.CreditsLabel != "" {
		return p.CreditsLabel
	}
	return "Credits"
}

func (p ProviderReport) tooltip(cfg Config, now time.Time) string {
	parts := []string{p.Name}
	if p.Plan != "" {
		parts = append(parts, p.Plan)
	}
	parts = append(parts, p.reading(now))
	if p.State == StateFresh && p.staleFor(cfg, now) {
		parts = append(parts, "last read "+ago(now.Sub(p.UpdatedAt)))
		if p.Err != "" {
			parts = append(parts, p.Err)
		}
	}
	return strings.Join(parts, " · ")
}

// emptyPane stands in for the detail while there are no rows at all.
func emptyPane(loading bool) []*v1.Node {
	if loading {
		return []*v1.Node{caption("Checking your providers…", v1.ToneSubtle)}
	}
	return []*v1.Node{notice("No providers tracked", v1.ToneNormal,
		[]string{"Turn on the tools you use to see their quotas here."},
		actionButton("settings:detail", "Settings", "Open AI Usage settings", 88))}
}

// detailPane renders the shown provider.
func detailPane(p ProviderReport, hist []float64, cfg Config, now time.Time) []*v1.Node {
	stale := p.State == StateFresh && p.staleFor(cfg, now)
	pane := []*v1.Node{detailHeader(p, stale, cfg, now)}

	retry := actionButton("retry:"+p.ID, "Try again", "Try reading "+p.Name+" again", 88)
	settings := actionButton("settings:detail", "Settings", "Open AI Usage settings", 88)
	switch {
	case p.State == StateNeedsSetup:
		lines := []string{"No credential was found. Add a key in settings, or sign in with the tool. Places checked:"}
		for _, source := range setupSources(p.Err) {
			lines = append(lines, "• "+source)
		}
		pane = append(pane, notice("Needs setup", v1.ToneWarning, lines, settings, retry))
	case p.State == StateFault:
		pane = append(pane, notice("Couldn't read usage", v1.ToneError, []string{sentence(p.Err)}, retry, settings))
	case p.State == StateNoData:
		msg := "Nothing recorded yet. Use the tool once and its quota will appear here."
		if p.Err != "" {
			msg = sentence(p.Err)
		}
		for _, line := range wrapText(msg, noticeColumns) {
			pane = append(pane, caption(line, v1.ToneSubtle))
		}
	case stale && p.Err != "":
		pane = append(pane, notice("Couldn't refresh", v1.ToneWarning,
			[]string{sentence(p.Err), "The numbers below are from the last reading."}, retry, settings))
	}

	if p.State == StateFresh {
		for _, w := range p.Windows {
			if w.HasPercent && w.UsedPercent >= 100 && !w.rolledOver(now) {
				pane = append(pane, &v1.Node{
					Kind: v1.KindColumn, Fill: "error-container", Shape: "medium", Padding: 10,
					Children: []*v1.Node{
						{Kind: v1.KindText, Text: w.Label + " quota used up", Tone: v1.ToneError, Bold: true},
					},
				})
				break // the blocking window is the story; one notice covers it
			}
		}
		for i, w := range p.Windows {
			if i > 0 {
				pane = append(pane, &v1.Node{Kind: v1.KindSeparator})
			}
			pane = append(pane, windowSection(w, cfg, now))
		}
		if p.Credits != nil {
			if len(p.Windows) > 0 {
				pane = append(pane, &v1.Node{Kind: v1.KindSeparator})
			}
			pane = append(pane, labelledValue(p.creditsLabel(), formatMoney(*p.Credits, p.Currency), v1.ToneNormal))
		}
		if label, ok := p.historyLabel(); ok && len(hist) >= 2 {
			values := make([]float64, 0, len(hist))
			for _, pct := range hist {
				values = append(values, pct/100)
			}
			pane = append(pane, &v1.Node{Kind: v1.KindSeparator}, &v1.Node{
				Kind: v1.KindColumn, Key: "usage-history", Gap: 4, Children: []*v1.Node{
					caption(label+" history · "+trendCaption(hist), v1.ToneSubtle),
					{Kind: v1.KindGraph, Values: values, Height: 40},
				}})
		}
	}

	// The honesty footer, with the history export beside it. PinEnd reserves
	// the button's width so the caption clips rather than pushing it out.
	if p.State != StateFresh || len(p.Windows) == 0 {
		return pane // nothing measured here to qualify or export
	}
	export := actionButton("export", "Export CSV", "Export usage history as CSV", 104)
	export.Tooltip = "Save every recorded reading as a CSV file in your downloads folder"
	return append(pane, &v1.Node{Kind: v1.KindRow, Gap: 8, Height: 28, PinEnd: true, Children: []*v1.Node{
		caption("Quota readings, not billing figures", v1.ToneSubtle), export,
	}})
}

// detailHeader pairs the provider's identity and freshness with the gauge of
// its headline quota, when it has one.
func detailHeader(p ProviderReport, stale bool, cfg Config, now time.Time) *v1.Node {
	const identityWidth = 282
	title := &v1.Node{Kind: v1.KindText, Text: p.Name, Bold: true, Size: "headline", MaxWidth: identityWidth}
	lead := &v1.Node{Kind: v1.KindRow, Gap: 10, Children: []*v1.Node{providerIcon(p.ID)}}
	if path := providerLogos()[p.ID+"-wordmark"]; path != "" {
		// In a row: a column would stretch the picture to its own width.
		title = &v1.Node{Kind: v1.KindRow, Children: []*v1.Node{{
			Kind: v1.KindImage, Key: "provider-wordmark", Path: path,
			ImageW: 160, ImageH: 34, Name: p.Name, Role: "img",
		}}}
		lead.Children = nil
	}
	identity := &v1.Node{Kind: v1.KindColumn, Gap: 2, Width: identityWidth, Children: []*v1.Node{title}}
	if p.Plan != "" {
		identity.Children = append(identity.Children, caption(p.Plan, v1.ToneSubtle))
	}
	if !p.UpdatedAt.IsZero() {
		verb, tone := "Updated", v1.ToneSubtle
		switch {
		case stale:
			verb, tone = "Last read", v1.ToneWarning
		case p.State != StateFresh:
			verb = "Checked"
		}
		line := fmt.Sprintf("%s %s · %s", verb, ago(now.Sub(p.UpdatedAt)), p.UpdatedAt.Local().Format("15:04"))
		if p.DeferredUntil.After(now) {
			line += " · can refresh in " + humanizeAge(p.DeferredUntil.Sub(now))
		}
		identity.Children = append(identity.Children, caption(line, tone))
	}
	lead.Children = append(lead.Children, identity)

	header := &v1.Node{Kind: v1.KindRow, Key: "provider-summary", Gap: 8, Children: []*v1.Node{lead}}
	if h := p.headline(now); p.State == StateFresh && h != nil && h.HasPercent {
		header.PinEnd = true
		header.Children = append(header.Children, &v1.Node{
			Kind: v1.KindGauge, Key: "hero", Animate: true, Width: 64, Height: 64,
			Value: h.UsedPercent / 100, ValueText: formatPercent(h.UsedPercent),
			Name: h.Label + " usage", Role: "img", Tone: severityTone(*h, cfg, now),
		})
	}
	return header
}

// windowSection is one quota: how much is used over how much of the window
// has passed, then when it resets and whether use is outrunning the clock.
func windowSection(w Window, cfg Config, now time.Time) *v1.Node {
	tone := severityTone(w, cfg, now)
	pct := "--"
	if w.HasPercent {
		pct = formatPercent(w.UsedPercent)
	}
	section := &v1.Node{Kind: v1.KindColumn, Key: "window-" + w.Key, Gap: 4, Children: []*v1.Node{
		labelledValue(w.Label, pct, tone),
	}}
	add := func(n *v1.Node) { section.Children = append(section.Children, n) }
	if w.HasPercent {
		add(&v1.Node{Kind: v1.KindProgress, Key: "meter:" + w.Key, Animate: true,
			Value: w.UsedPercent / 100, Height: 6, Tone: tone})
	}
	if w.rolledOver(now) {
		add(caption("Reset since this reading · waiting for new data", v1.ToneSubtle))
		return section
	}
	if points, ok := Pace(w, now); ok {
		elapsed, _ := ElapsedPercent(w, now)
		add(&v1.Node{Kind: v1.KindProgress, Key: "elapsed:" + w.Key, Animate: true,
			Value: elapsed / 100, Height: 2})
		add(caption(paceLine(elapsed, points), v1.ToneSubtle))
	}
	add(caption(w.resetLine(now), v1.ToneSubtle))
	if w.DisplayValue != "" {
		add(caption(w.DisplayValue, v1.ToneSubtle))
	}
	return section
}

func (w Window) resetLine(now time.Time) string {
	if cd := FormatCountdown(w.ResetsAt, now); cd != "" {
		return "Resets in " + cd + " · " + w.ResetsAt.Local().Format("Mon 15:04")
	}
	if w.ResetDescription != "" {
		return w.ResetDescription
	}
	return "Reset time unknown"
}

// paceLine names the thin bar and says what the gap between the two means.
func paceLine(elapsed float64, points int) string {
	line := formatPercent(elapsed) + " of the window has passed · "
	switch {
	case points >= 1:
		return line + fmt.Sprintf("%s over pace", plural(points, "point"))
	case points <= -1:
		return line + fmt.Sprintf("%s under pace", plural(-points, "point"))
	}
	return line + "on pace"
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func caption(text string, tone v1.Tone) *v1.Node {
	return &v1.Node{Kind: v1.KindText, Text: text, Tone: tone, Size: "caption"}
}

// labelledValue puts a value at the far end of its label's line. The host
// right-aligns the last text of a row.
func labelledValue(label, value string, tone v1.Tone) *v1.Node {
	return &v1.Node{Kind: v1.KindRow, Gap: 8, Children: []*v1.Node{
		{Kind: v1.KindText, Text: label, Bold: true},
		{Kind: v1.KindText, Text: value, Bold: true, Tabular: true, Tone: tone},
	}}
}

// atEnd right-aligns one value in its column.
func atEnd(value string, tone v1.Tone) *v1.Node {
	return &v1.Node{Kind: v1.KindRow, PinEnd: true, Children: []*v1.Node{
		{Kind: v1.KindText, Text: " "},
		{Kind: v1.KindText, Text: value, Bold: true, Tabular: true, Tone: tone},
	}}
}

// actionButton is a quiet button: the accent stays with the readings.
func actionButton(id, text, name string, width int) *v1.Node {
	return &v1.Node{
		Kind: v1.KindButton, ID: id, Text: text, Name: name, Role: "button",
		Fill: "chip", Width: width, Height: 28,
		Events: []v1.EventKind{v1.EventActivate},
	}
}

// notice is a card that names a problem, explains it and offers the way out.
func notice(title string, tone v1.Tone, lines []string, actions ...*v1.Node) *v1.Node {
	card := &v1.Node{Kind: v1.KindColumn, Key: "notice", Fill: "card", Shape: "medium",
		Padding: noticePadding, Gap: 4, Children: []*v1.Node{
			{Kind: v1.KindText, Text: title, Bold: true, Tone: tone},
		}}
	for _, line := range lines {
		for _, part := range wrapText(line, noticeColumns) {
			card.Children = append(card.Children, caption(part, v1.ToneNormal))
		}
	}
	card.Children = append(card.Children,
		&v1.Node{Kind: v1.KindRow, Gap: 8, Height: 34, Children: actions})
	return card
}

// wrapText breaks prose at spaces: a text node clips, and an explanation cut
// mid-sentence is the one thing these lines exist to avoid.
func wrapText(s string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// sentence capitalizes a fault message for display.
func sentence(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 {
		return "The read failed without a reason."
	}
	return string(unicode.ToUpper(r)) + s[size:]
}

// trendCaption is the sparkline's one-line read: the change across it.
func trendCaption(hist []float64) string {
	span := fmt.Sprintf("over %d readings", len(hist))
	delta := int(hist[len(hist)-1]+0.5) - int(hist[0]+0.5)
	switch {
	case delta > 0:
		return fmt.Sprintf("up %s %s", plural(delta, "point"), span)
	case delta < 0:
		return fmt.Sprintf("down %s %s", plural(-delta, "point"), span)
	}
	return "level " + span
}

// historyLabel names the window the history follows, the primary one.
func (p ProviderReport) historyLabel() (string, bool) {
	for _, w := range p.Windows {
		if w.Key == "primary" {
			return w.Label, true
		}
	}
	return "", false
}

// humanizeAge renders a duration for status lines.
func humanizeAge(d time.Duration) string {
	if d < time.Minute {
		return "under a minute"
	}
	start := time.Unix(0, 0)
	return strings.TrimSuffix(FormatCountdown(start.Add(d), start), " 0m")
}

func ago(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	return humanizeAge(d) + " ago"
}

// TooltipTree is the hover content the shell opens for the bar widget: a
// text-only view (tooltips reject interactive nodes) naming the displayed
// provider, its headline window, and the reset.
func TooltipTree(r Report, inst Instance, cfg Config, now time.Time) *v1.Node {
	col := &v1.Node{Kind: v1.KindColumn, Gap: 2}
	p := selectProvider(r, inst.Vendor, cfg, now)
	if p == nil {
		col.Children = []*v1.Node{{Kind: v1.KindText, Text: "No readings yet", Tone: v1.ToneSubtle}}
		return col
	}
	tone := v1.ToneNormal
	if p.headline(now) == nil && p.Credits == nil {
		tone = v1.ToneSubtle
	}
	col.Children = []*v1.Node{{Kind: v1.KindText, Text: p.Name + " · " + p.reading(now), Tone: tone}}
	if p.State == StateFresh && p.staleFor(cfg, now) {
		col.Children = append(col.Children, caption("Last read "+ago(now.Sub(p.UpdatedAt)), v1.ToneWarning))
	}
	return col
}
