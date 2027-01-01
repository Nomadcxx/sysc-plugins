package aiusage

import (
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

var viewNow = time.Date(2026, 9, 19, 12, 0, 0, 0, time.UTC)

func viewConfig() Config {
	return Config{Warn: 85, Crit: 95, Refresh: time.Minute,
		Track: map[string]bool{"alpha": true, "beta": true}}
}

func viewReport() Report {
	return Report{Providers: []ProviderReport{
		{ID: "alpha", Name: "Alpha", Plan: "Pro", State: StateFresh, UpdatedAt: viewNow,
			Windows: []Window{
				{Key: "primary", Label: "Session", ShortLabel: "5h", HasPercent: true,
					UsedPercent: 40, WindowMinutes: 300, ResetsAt: viewNow.Add(90 * time.Minute)},
				{Key: "secondary", Label: "Weekly", ShortLabel: "Wk", HasPercent: true,
					UsedPercent: 12, WindowMinutes: 10080, ResetsAt: viewNow.Add(60 * time.Hour)},
			}},
		{ID: "beta", Name: "Beta", State: StateFresh, UpdatedAt: viewNow,
			Windows: []Window{
				{Key: "primary", Label: "Session", ShortLabel: "5h", HasPercent: true,
					UsedPercent: 90, WindowMinutes: 300, ResetsAt: viewNow.Add(2 * time.Hour)},
			}},
	}}
}

func countNodes(n *v1.Node) int {
	if n == nil {
		return 0
	}
	c := 1
	for _, ch := range n.Children {
		c += countNodes(ch)
	}
	return c
}

func treeDepth(n *v1.Node) int {
	if n == nil {
		return 0
	}
	d := 0
	for _, ch := range n.Children {
		if gd := treeDepth(ch); gd > d {
			d = gd
		}
	}
	return d + 1
}

func findByID(n *v1.Node, id string) *v1.Node {
	if n == nil {
		return nil
	}
	if n.ID == id {
		return n
	}
	for _, ch := range n.Children {
		if got := findByID(ch, id); got != nil {
			return got
		}
	}
	return nil
}

func findText(n *v1.Node, text string) *v1.Node {
	if n == nil {
		return nil
	}
	if n.Kind == v1.KindText && n.Text == text {
		return n
	}
	for _, ch := range n.Children {
		if got := findText(ch, text); got != nil {
			return got
		}
	}
	return nil
}

func TestBarTreeValidatesAcrossStates(t *testing.T) {
	t.Parallel()

	states := map[string]Report{
		"fresh":  viewReport(),
		"nodata": {Providers: []ProviderReport{{ID: "alpha", Name: "Alpha", State: StateNoData}}},
		"setup":  {Providers: []ProviderReport{{ID: "alpha", Name: "Alpha", State: StateNeedsSetup, Err: "setup required: /none"}}},
		"fault":  {Providers: []ProviderReport{{ID: "alpha", Name: "Alpha", State: StateFault, Stale: true, UpdatedAt: viewNow, Windows: viewReport().Providers[0].Windows}}},
		"empty":  {},
	}
	inst := DefaultInstance()
	inst.Extras = "both"
	cfg := viewConfig()
	for name, r := range states {
		if err := v1.Validate(BarTree(r, inst, cfg, viewNow), v1.ViewBar); err != nil {
			t.Errorf("%s: bar rejected: %v", name, err)
		}
	}
}

func TestNeedsSetupDetailListsSourcesAndOffersAWayOut(t *testing.T) {
	setup := &ErrSetup{Tried: []string{"plugin setting opencode_go_api_key", "env OPENCODE_GO_API_KEY"}}
	report := Report{Providers: []ProviderReport{{
		ID: "opencode-go", Name: "OpenCode Go", State: StateNeedsSetup, Err: setup.Error(),
	}}}
	tree := PanelTree(report, "opencode-go", nil, viewConfig(), viewNow)
	for _, id := range []string{"retry:opencode-go", "settings:detail"} {
		if findByID(tree, id) == nil {
			t.Errorf("setup detail has no %s action", id)
		}
	}
	for _, source := range setup.Tried {
		if findText(tree, "• "+source) == nil {
			t.Errorf("setup detail omits the source %q", source)
		}
	}
}

func TestNoDataDetailShowsTheWholeExplanation(t *testing.T) {
	const explanation = "Monthly usage is available, but its unit and limit are undocumented."
	report := Report{Providers: []ProviderReport{{
		ID: "ollama", Name: "Ollama", State: StateNoData, Err: explanation,
	}}}
	tree := PanelTree(report, "ollama", nil, viewConfig(), viewNow)
	for _, line := range wrapText(explanation, noticeColumns) {
		if findText(tree, line) == nil {
			t.Errorf("no-data detail hid %q", line)
		}
	}
}

func TestPanelRefreshShowsBusyState(t *testing.T) {
	tree := PanelTree(Report{Loading: true}, "", nil, viewConfig(), viewNow)
	button := findByID(tree, "refresh")
	if button == nil || !button.Disabled || button.Text != "Refreshing…" {
		t.Fatalf("busy refresh button = %+v", button)
	}
}

// A provider inside its request floor is healthy: the list says nothing, and
// the detail says when it can be asked again.
func TestDeferredProviderExplainsItselfInTheDetail(t *testing.T) {
	rep := viewReport()
	rep.Providers[0].DeferredUntil = viewNow.Add(time.Minute)
	if status, tone := rep.Providers[0].status(viewConfig(), viewNow); status != "Session · 1h 30m left" || tone != v1.ToneSubtle {
		t.Fatalf("deferred status = %q (%s)", status, tone)
	}
	tree := PanelTree(rep, "alpha", nil, viewConfig(), viewNow)
	if findTextContaining(tree, "can refresh in 1m") == nil {
		t.Fatal("detail does not say when the provider can be refreshed")
	}
}

func TestProviderRowSaysWhatItsNumberMeans(t *testing.T) {
	window := Window{Key: "primary", Label: "Session", HasPercent: true,
		UsedPercent: 10, WindowMinutes: 300, ResetsAt: viewNow.Add(time.Hour)}
	balance, large := 12.5, 98765.4
	cases := []struct {
		name            string
		provider        ProviderReport
		status, reading string
		meter           bool
	}{
		{"ready", ProviderReport{State: StateFresh, UpdatedAt: viewNow, Windows: []Window{window}}, "Session · 1h 0m left", "10%", true},
		{"wallet", ProviderReport{State: StateFresh, UpdatedAt: viewNow, Credits: &balance, Currency: "CNY", CreditsLabel: "Balance"}, "Balance", "¥12.50", false},
		{"large wallet", ProviderReport{State: StateFresh, UpdatedAt: viewNow, Credits: &large}, "Credits", "$98765", false},
		{"setup", ProviderReport{State: StateNeedsSetup}, "Needs setup", "--", false},
		{"fault", ProviderReport{State: StateFault, Err: "request failed"}, "Couldn't read usage", "--", false},
		{"no data", ProviderReport{State: StateNoData}, "No data yet", "--", false},
		{"stale", ProviderReport{State: StateFresh, Stale: true, UpdatedAt: viewNow.Add(-3 * time.Minute), Windows: []Window{window}}, "Last read 3m ago", "10%", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.provider.ID, tc.provider.Name = "commandcode", "Command Code"
			row := providerRow(tc.provider, false, viewConfig(), viewNow)
			if row.Kind != v1.KindButton || row.ID != "sel:commandcode" || !strings.Contains(row.Name, "Command Code") {
				t.Fatalf("row = %+v, want the whole row to be a named button", row)
			}
			for _, text := range []string{"Command Code", tc.status, tc.reading} {
				if findText(row, text) == nil {
					t.Errorf("row is missing %q", text)
				}
			}
			if got := findKind(row, v1.KindProgress) != nil; got != tc.meter {
				t.Errorf("row has a meter = %t, want %t", got, tc.meter)
			}
		})
	}
}

func findKind(n *v1.Node, kind v1.NodeKind) *v1.Node {
	if n == nil || n.Kind == kind {
		return n
	}
	for _, child := range n.Children {
		if found := findKind(child, kind); found != nil {
			return found
		}
	}
	return nil
}

func findTextContaining(n *v1.Node, text string) *v1.Node {
	if n == nil || n.Kind == v1.KindText && strings.Contains(n.Text, text) {
		return n
	}
	for _, child := range n.Children {
		if found := findTextContaining(child, text); found != nil {
			return found
		}
	}
	return nil
}

func TestBarTreeContentPerState(t *testing.T) {
	t.Parallel()

	cfg := viewConfig()
	inst := DefaultInstance()
	inst.Extras = "both" // countdown and pace slots are settings-fixed

	// Fresh, auto: the severity-ranked pick is beta at 90% (warning).
	bar := BarTree(viewReport(), inst, cfg, viewNow)
	var gaugeNode *v1.Node
	var walk func(n *v1.Node)
	walk = func(n *v1.Node) {
		if n.Kind == v1.KindGauge {
			gaugeNode = n
		}
		for _, ch := range n.Children {
			walk(ch)
		}
	}
	walk(bar)
	if gaugeNode == nil || gaugeNode.ValueText != "90" || gaugeNode.Absent || gaugeNode.Tone != v1.ToneWarning {
		t.Fatalf("auto gauge = %+v, want beta's 90%% in the warning tone", gaugeNode)
	}
	// The radial dial carries the number; a duplicate percent beside it is
	// exactly the noise the dial exists to remove.
	if findText(bar, "90%") != nil {
		t.Fatal("percent text duplicated beside the radial dial")
	}
	if findText(bar, "2h 0m") == nil {
		t.Fatal("countdown missing from the fresh bar")
	}

	// Pinned: the capsule follows the vendor even when another is worse.
	inst.Vendor = "alpha"
	bar = BarTree(viewReport(), inst, cfg, viewNow)
	gaugeNode = nil
	walk(bar)
	if gaugeNode == nil || gaugeNode.ValueText != "40" || gaugeNode.Tone != v1.ToneNormal {
		t.Fatalf("pinned gauge = %+v, want alpha's calm 40%%", gaugeNode)
	}
	if findText(bar, "1h 30m") == nil {
		t.Fatal("countdown missing from the pinned bar")
	}

	// The severity ramp, and a finished window that no longer alarms.
	for _, tc := range []struct {
		window Window
		want   v1.Tone
	}{
		{Window{HasPercent: true, UsedPercent: 40}, v1.ToneNormal},
		{Window{HasPercent: true, UsedPercent: 90}, v1.ToneWarning},
		{Window{HasPercent: true, UsedPercent: 96}, v1.ToneError},
		{Window{HasPercent: true, UsedPercent: 96, ResetsAt: viewNow.Add(-time.Hour)}, v1.ToneSubtle},
	} {
		if tone := severityTone(tc.window, cfg, viewNow); tone != tc.want {
			t.Errorf("%+v tone = %q, want %q", tc.window, tone, tc.want)
		}
	}

	// No data: the gauge is absent (box reserved, nothing painted) and the
	// percent slot holds "--" — the capsule is empty without losing nodes.
	bar = BarTree(Report{Providers: []ProviderReport{{ID: "alpha", Name: "Alpha", State: StateNoData}}},
		inst, cfg, viewNow)
	walk(bar)
	if gaugeNode == nil || !gaugeNode.Absent {
		t.Fatalf("no-data gauge = %+v", gaugeNode)
	}
	// No separate dash text beside the dial: the absent gauge reserves the
	// slot and paints nothing, leaving the glyph as the only mark — the
	// empty-capsule rule for a number nothing is refreshing.
}

func TestBarPillIsOneButton(t *testing.T) {
	inst := DefaultInstance()
	inst.Extras, inst.ShowName = "both", true
	bar := BarTree(viewReport(), inst, viewConfig(), viewNow)
	if len(bar.Children) != 1 || bar.Children[0].ID != "open" {
		t.Fatalf("bar = %+v, want a single button holding the whole pill", bar)
	}
	if findText(bar.Children[0], "Beta") == nil || findKind(bar.Children[0], v1.KindIcon) == nil {
		t.Fatal("pill content is not inside the button")
	}

	inst.ShowGlyph = false
	if findKind(BarTree(viewReport(), inst, viewConfig(), viewNow), v1.KindIcon) != nil {
		t.Error("the glyph is drawn with Show glyph off")
	}
	inst.Visualization = "meter"
	if meter := findKind(BarTree(viewReport(), inst, viewConfig(), viewNow), v1.KindProgress); meter == nil || meter.Width == 0 {
		t.Errorf("meter = %+v, want a fixed width: inside a button it has nothing to fill", meter)
	}
	balance := 12.5
	wallet := Report{Providers: []ProviderReport{{ID: "deepseek", Name: "DeepSeek", State: StateFresh, UpdatedAt: viewNow, Credits: &balance}}}
	if findText(BarTree(wallet, DefaultInstance(), viewConfig(), viewNow), "$12.50") == nil {
		t.Error("a wallet provider's pill hides its balance")
	}
	bare := Instance{Vendor: "auto", Visualization: "none"}
	if findKind(BarTree(viewReport(), bare, viewConfig(), viewNow), v1.KindIcon) == nil {
		t.Error("a pill with every part off has nothing left to click")
	}
}

func TestBarTreeNodeCountStability(t *testing.T) {
	t.Parallel()

	inst := DefaultInstance()
	cfg := viewConfig()
	fresh := BarTree(viewReport(), inst, cfg, viewNow)
	faulted := Report{Providers: []ProviderReport{{
		ID: "alpha", Name: "Alpha", State: StateFault, Stale: true, UpdatedAt: viewNow,
		Windows: viewReport().Providers[0].Windows, // last good carried forward
	}, {ID: "beta", Name: "Beta", State: StateFault, Stale: true, UpdatedAt: viewNow,
		Windows: viewReport().Providers[1].Windows}}}
	broken := BarTree(faulted, inst, cfg, viewNow)
	if countNodes(fresh) != countNodes(broken) {
		t.Fatalf("node count changed across the fault: %d → %d",
			countNodes(fresh), countNodes(broken))
	}
}

func TestPanelTreeValidatesAcrossStates(t *testing.T) {
	t.Parallel()

	states := map[string]Report{
		"fresh":  viewReport(),
		"setup":  {Providers: []ProviderReport{{ID: "alpha", Name: "Alpha", State: StateNeedsSetup, Err: "setup required: /none"}}},
		"fault":  {Providers: []ProviderReport{{ID: "alpha", Name: "Alpha", State: StateFault, Stale: true, UpdatedAt: viewNow, Err: "boom", Windows: viewReport().Providers[0].Windows}}},
		"nodata": {Providers: []ProviderReport{{ID: "alpha", Name: "Alpha", State: StateNoData}}},
		"empty":  {},
	}
	hist := []float64{10, 20, 40}
	for name, r := range states {
		if err := v1.Validate(PanelTree(r, "alpha", hist, viewConfig(), viewNow), v1.ViewPanel); err != nil {
			t.Errorf("%s: panel rejected: %v", name, err)
		}
	}
}

func TestPanelTreeStructure(t *testing.T) {
	t.Parallel()

	cfg := viewConfig()
	rep := viewReport()
	rep.Loading = true
	tree := PanelTree(rep, "alpha", []float64{10, 20, 40}, cfg, viewNow)

	// Refresh button is the busy state while a round runs.
	if btn := findByID(tree, "refresh"); btn == nil || !btn.Disabled {
		t.Fatalf("refresh button = %+v, want disabled while loading", btn)
	}

	// Rows are keyed and the selection is tinted.
	if !treeHasKey(tree, "provider-alpha") || !treeHasKey(tree, "provider-beta") {
		t.Fatal("provider rows missing their keys")
	}
	var alphaRow *v1.Node
	var walkKey func(n *v1.Node)
	walkKey = func(n *v1.Node) {
		if n.Key == "provider-alpha" {
			alphaRow = n
		}
		for _, ch := range n.Children {
			walkKey(ch)
		}
	}
	walkKey(tree)
	if alphaRow.Fill != "soft" {
		t.Fatalf("selected row fill = %q, want soft", alphaRow.Fill)
	}
	if btn := findByID(tree, "sel:beta"); btn == nil || len(btn.Events) == 0 {
		t.Fatalf("select button = %+v", btn)
	}

	// The hero gauge reads the headline window.
	var hero *v1.Node
	var walkGauge func(n *v1.Node)
	walkGauge = func(n *v1.Node) {
		if n.Kind == v1.KindGauge && n.Width == 64 {
			hero = n
		}
		for _, ch := range n.Children {
			walkGauge(ch)
		}
	}
	walkGauge(tree)
	if hero == nil || hero.ValueText != "40%" || hero.Absent {
		t.Fatalf("hero gauge = %+v", hero)
	}

	// The history sparkline renders the samples with a trend caption.
	var graph *v1.Node
	var walkGraph func(n *v1.Node)
	walkGraph = func(n *v1.Node) {
		if n.Kind == v1.KindGraph {
			graph = n
		}
		for _, ch := range n.Children {
			walkGraph(ch)
		}
	}
	walkGraph(tree)
	if graph == nil || len(graph.Values) != 3 || graph.Values[2] != 0.4 {
		t.Fatalf("graph = %+v", graph)
	}
	if findText(tree, "Session history · up 30 points over 3 readings") == nil {
		t.Fatal("trend caption missing")
	}

	// The faulted provider's detail carries a retry.
	rep2 := viewReport()
	rep2.Providers[1].State = StateFault
	rep2.Providers[1].Err = "boom"
	rep2.Providers[1].Stale = true
	tree = PanelTree(rep2, "beta", nil, cfg, viewNow)
	if btn := findByID(tree, "retry:beta"); btn == nil {
		t.Fatal("retry button missing on the faulted detail")
	}
	if findText(PanelTree(rep, "alpha", nil, cfg, viewNow), "Quota readings, not billing figures") == nil {
		t.Fatal("honesty footer missing")
	}
}

func TestDetailSummaryPairsIdentityFreshnessAndGauge(t *testing.T) {
	tree := PanelTree(viewReport(), "alpha", nil, viewConfig(), viewNow)
	summary := findByKey(tree, "provider-summary")
	if summary == nil {
		t.Fatal("provider summary row missing")
	}
	if findText(summary, "Alpha") == nil || findText(summary, "Updated just now · "+viewNow.Local().Format("15:04")) == nil {
		t.Fatal("provider identity and freshness are not grouped in the summary")
	}
	var gauge *v1.Node
	var walk func(*v1.Node)
	walk = func(n *v1.Node) {
		if n.Kind == v1.KindGauge && n.Width == 64 {
			gauge = n
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(summary)
	if gauge == nil || gauge.ValueText != "40%" {
		t.Fatalf("summary gauge = %+v, want the headline usage gauge", gauge)
	}
}

func TestPanelUsesFlatQuotaSectionsAndKeepsSelection(t *testing.T) {
	tree := PanelTree(viewReport(), "alpha", []float64{20, 40}, viewConfig(), viewNow)
	selected := findByKey(tree, "provider-alpha")
	unselected := findByKey(tree, "provider-beta")
	if selected == nil || selected.Fill != "soft" || selected.Shape == "card" {
		t.Fatalf("selected provider surface = %+v, want a tinted selection without a card", selected)
	}
	if unselected == nil || unselected.Fill != "card" || unselected.Stroke != 0 {
		t.Fatalf("unselected provider surface = %+v, want a quiet row", unselected)
	}
	var filledCards int
	var walk func(*v1.Node)
	walk = func(n *v1.Node) {
		if n.Kind != v1.KindButton && n.Fill == "card" {
			filledCards++
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(tree)
	if filledCards != 0 {
		t.Fatalf("panel contains %d repeated card surfaces", filledCards)
	}
	detail := findByKey(tree, "provider-detail")
	if detail == nil {
		t.Fatal("provider detail list missing")
	}
	separators := 0
	for _, child := range detail.Children {
		if child.Kind == v1.KindSeparator {
			separators++
		}
	}
	if separators != 2 {
		t.Fatalf("detail separators = %d, want one between the windows and one before the history", separators)
	}
}

func TestPanelTreeBudgetsWithSixProviders(t *testing.T) {
	t.Parallel()

	rep := Report{}
	for _, id := range []string{"claude", "codex", "commandcode", "minimax", "ollama", "synthetic"} {
		p := freshRep(id)
		p.Name = strings.ToUpper(id[:1]) + id[1:]
		rep.Providers = append(rep.Providers, p)
	}
	tree := PanelTree(rep, "claude", nil, viewConfig(), viewNow)
	if err := v1.Validate(tree, v1.ViewPanel); err != nil {
		t.Fatalf("six-provider panel rejected: %v", err)
	}
	if n := countNodes(tree); n > 1024 {
		t.Fatalf("panel holds %d nodes, past the %d budget", n, 1024)
	}
	if d := treeDepth(tree); d > 16 {
		t.Fatalf("panel depth %d, past the %d budget", d, 16)
	}
}

func TestPanelTreeHasSettingsButton(t *testing.T) {
	tree := PanelTree(viewReport(), "alpha", nil, viewConfig(), viewNow)
	button := findNodeID(tree, "settings")
	if button == nil || button.Kind != v1.KindButton || button.Icon != "settings" || button.Name == "" {
		t.Fatalf("settings action = %+v, want accessible settings icon button", button)
	}
}

func TestSettingsPanelHasBackButton(t *testing.T) {
	tree := SettingsPanelTree()
	button := findNodeID(tree, "back")
	if button == nil || button.Kind != v1.KindButton || button.Icon != "chevron_left" || button.Name == "" {
		t.Fatalf("back action = %+v, want accessible back icon button", button)
	}
}

func TestSettingsPanelHeaderUsesCardSurface(t *testing.T) {
	tree := SettingsPanelTree()
	if len(tree.Children) != 1 {
		t.Fatalf("settings header children = %d, want one surfaced header", len(tree.Children))
	}
	header := tree.Children[0]
	if header.Kind != v1.KindColumn || header.Fill != "card" || header.Shape != "card" {
		t.Fatalf("settings header = %+v, want themed card surface", header)
	}
	if findText(header, "Settings save automatically.") == nil {
		t.Fatal("settings header missing concise save guidance")
	}
}

func TestSettingsPanelHasCloseButton(t *testing.T) {
	button := findNodeID(SettingsPanelTree(), "close")
	if button == nil || button.Kind != v1.KindButton || button.Name == "" || button.Role != "button" ||
		len(button.Events) != 1 || button.Events[0] != v1.EventActivate {
		t.Fatalf("close action = %+v, want accessible close button", button)
	}
	if button.Width != 72 || button.Height != 32 || button.Padding != 8 {
		t.Fatalf("close geometry = %dx%d with %dpx padding, want 72x32 with 8px padding", button.Width, button.Height, button.Padding)
	}
}

func findNodeID(n *v1.Node, id string) *v1.Node {
	if n == nil {
		return nil
	}
	if n.ID == id {
		return n
	}
	for _, child := range n.Children {
		if found := findNodeID(child, id); found != nil {
			return found
		}
	}
	return nil
}

func TestPanelTreeGrowsToFitProviderRows(t *testing.T) {
	t.Parallel()

	const providers = 8
	rep := Report{}
	for i := 0; i < providers; i++ {
		p := freshRep(fmt.Sprintf("provider-%02d", i))
		p.Name = fmt.Sprintf("Provider %02d", i)
		rep.Providers = append(rep.Providers, p)
	}
	tree := PanelTree(rep, "provider-00", nil, viewConfig(), viewNow)
	if len(tree.Children) != 1 || len(tree.Children[0].Children) != 2 {
		t.Fatalf("panel tree shape changed: %+v", tree)
	}
	const want = panelHeaderHeight + providerListGap + fleetSummaryHeight + providers*(providerListGap+providerRowHeight)
	list, detail := tree.Children[0].Children[0], tree.Children[0].Children[1]
	if list.Height != want || detail.Height != want {
		t.Fatalf("pane heights = %d/%d, want %d to show all provider rows", list.Height, detail.Height, want)
	}
}

func TestPanelTreeKeepsTheHostFittedViewport(t *testing.T) {
	t.Parallel()

	rep := Report{}
	for i := 0; i < 12; i++ {
		rep.Providers = append(rep.Providers, ProviderReport{
			ID: fmt.Sprintf("provider-%02d", i), Name: fmt.Sprintf("Provider %02d", i), State: StateNeedsSetup,
		})
	}
	const fittedHeight = 300
	tree := PanelTreeAtSurfaceHeight(rep, "provider-00", nil, viewConfig(), viewNow,
		panelContentChrome+fittedHeight)
	row := tree.Children[0]
	if got := row.Children[0].Height; got != fittedHeight {
		t.Fatalf("provider viewport = %d, want fitted height %d", got, fittedHeight)
	}
	if got := row.Children[1].Height; got != fittedHeight {
		t.Fatalf("detail viewport = %d, want fitted height %d", got, fittedHeight)
	}
}

func TestResetClockIsShownInLocalTime(t *testing.T) {
	// The collectors normalise every reset instant to UTC, so the clock a
	// user reads off the card has to be converted back before it is printed.
	prev := time.Local
	time.Local = time.FixedZone("test", 5*3600+30*60)
	t.Cleanup(func() { time.Local = prev })

	w := Window{Key: "primary", Label: "Session", HasPercent: true, UsedPercent: 40,
		WindowMinutes: 300, ResetsAt: viewNow.Add(30 * time.Minute)}
	want := "Resets in 30m · " + w.ResetsAt.In(time.Local).Format("Mon 15:04")
	if got := w.resetLine(viewNow); got != want {
		t.Fatalf("resetLine() = %q, want %q", got, want)
	}

	rep := viewReport()
	rep.Providers[0].Windows[0] = w
	tree := PanelTree(rep, "alpha", nil, viewConfig(), viewNow)
	if findText(tree, want) == nil {
		t.Fatalf("card missing the local reset clock %q", want)
	}
}

func treeHasKey(n *v1.Node, key string) bool {
	if n == nil {
		return false
	}
	if n.Key == key {
		return true
	}
	for _, ch := range n.Children {
		if treeHasKey(ch, key) {
			return true
		}
	}
	return false
}

func findByKey(n *v1.Node, key string) *v1.Node {
	if n == nil {
		return nil
	}
	if n.Key == key {
		return n
	}
	for _, child := range n.Children {
		if found := findByKey(child, key); found != nil {
			return found
		}
	}
	return nil
}

func TestDetailExhaustedNoticeAndTooltip(t *testing.T) {
	t.Parallel()

	cfg := viewConfig()
	rep := viewReport()
	rep.Providers[0].Windows[0].UsedPercent = 100
	rep.Providers[0].Windows[0].ResetsAt = viewNow.Add(30 * time.Hour)
	tree := PanelTree(rep, "alpha", nil, cfg, viewNow)
	if findText(tree, "Session quota used up") == nil {
		t.Fatal("exhausted notice missing")
	}
	if findTextContaining(tree, "Resets in 1d 6h") == nil {
		t.Fatal("the window card should carry the renewal time")
	}

	// The tooltip view is text-only and names provider, window, and reset.
	// Auto picks the depleted window, so the tooltip leads with Alpha at
	// 100% — the bottleneck headline logic reaching the hover too.
	tt := TooltipTree(rep, DefaultInstance(), cfg, viewNow)
	if err := v1.Validate(tt, v1.ViewTooltip); err != nil {
		t.Fatalf("tooltip rejected: %v", err)
	}
	if !strings.Contains(tt.Children[0].Text, "Alpha · Session 100%") {
		t.Fatalf("tooltip line = %q", tt.Children[0].Text)
	}
}

func TestFinishedWindowIsNotReportedAsCurrent(t *testing.T) {
	t.Parallel()

	ended := Window{Key: "primary", Label: "Session", HasPercent: true,
		UsedPercent: 99, WindowMinutes: 300, ResetsAt: viewNow.Add(-time.Minute)}
	if findTextContaining(windowSection(ended, viewConfig(), viewNow), "Reset since this reading") == nil {
		t.Error("the section does not say its window is over")
	}
	if points, ok := Pace(ended, viewNow); ok {
		t.Errorf("finished window has a pace of %d", points)
	}
	p := ProviderReport{State: StateFresh, Windows: []Window{ended,
		{Key: "secondary", Label: "Weekly", HasPercent: true, UsedPercent: 12, WindowMinutes: 10080, ResetsAt: viewNow.Add(time.Hour)}}}
	if h := p.headline(viewNow); h.Label != "Weekly" {
		t.Errorf("headline = %s, want the window that is still running", h.Label)
	}
}

func TestFleetSummaryCountsWhatNeedsAttention(t *testing.T) {
	provider := func(id string, used float64) ProviderReport {
		// No window length: several APIs state a quota without one.
		return ProviderReport{ID: id, State: StateFresh, Windows: []Window{{Key: "primary", HasPercent: true, UsedPercent: used}}}
	}
	for _, tc := range []struct {
		want      string
		providers []ProviderReport
	}{
		{"All within limits", []ProviderReport{provider("a", 20)}},
		{"2 near limit", []ProviderReport{provider("a", 90), provider("b", 97), provider("c", 20)}},
		{"1 near limit · 1 needs attention", []ProviderReport{provider("a", 90), {ID: "b", State: StateFault}}},
		{"2 need attention", []ProviderReport{{ID: "a", State: StateNeedsSetup}, {ID: "b", State: StateFault}}},
		{"No quota readings yet", []ProviderReport{{ID: "a", State: StateNoData}}},
	} {
		if row := fleetSummary(Report{Providers: tc.providers}, viewConfig(), viewNow); findText(row, tc.want) == nil {
			t.Errorf("summary = %+v, want %q", row.Children[0].Text, tc.want)
		}
	}
}

func TestStaleDetailKeepsNumbersAndSaysWhy(t *testing.T) {
	rep := viewReport()
	rep.Providers[0].Stale = true
	rep.Providers[0].Err = "key rejected — replace it in settings (HTTP 401)"
	tree := PanelTree(rep, "alpha", nil, viewConfig(), viewNow)
	if findByID(tree, "retry:alpha") == nil || findTextContaining(tree, "Key rejected") == nil {
		t.Error("stale detail hides the reason or the retry")
	}
	if findByKey(tree, "window-primary") == nil {
		t.Error("stale detail dropped the last numbers")
	}
}

func TestPanelDefaultsToTheRowItShows(t *testing.T) {
	rep := viewReport()
	if got := ShownProvider(rep, "", viewConfig(), viewNow); got != "beta" {
		t.Fatalf("default provider = %q, want the worst one", got)
	}
	if got := ShownProvider(rep, "gone", viewConfig(), viewNow); got != "beta" {
		t.Fatalf("provider after untracking the selection = %q", got)
	}
	tree := PanelTree(rep, "", nil, viewConfig(), viewNow)
	if row := findByKey(tree, "provider-beta"); row.Fill != "soft" {
		t.Error("the row behind the default detail is not marked selected")
	}
}

func TestEmptyPanelTellsLoadingFromUntracked(t *testing.T) {
	if findText(PanelTree(Report{Loading: true}, "", nil, viewConfig(), viewNow), "No providers tracked") != nil {
		t.Error("first load claims nothing is tracked")
	}
	tree := PanelTree(Report{}, "", nil, viewConfig(), viewNow)
	if findText(tree, "No providers tracked") == nil || findByID(tree, "settings:detail") == nil {
		t.Error("the empty panel does not lead to settings")
	}
}

func TestQuotaPhrasing(t *testing.T) {
	for points, want := range map[int]string{
		1:  "40% of the window has passed · 1 point over pace",
		12: "40% of the window has passed · 12 points over pace",
		-5: "40% of the window has passed · 5 points under pace",
		0:  "40% of the window has passed · on pace",
	} {
		if got := paceLine(40, points); got != want {
			t.Errorf("paceLine(%d) = %q, want %q", points, got, want)
		}
	}
	for v, want := range map[float64]string{76.333: "76%", 99.7: "99%", 100: "100%", 0: "0%"} {
		if got := formatPercent(v); got != want {
			t.Errorf("formatPercent(%v) = %q, want %q", v, got, want)
		}
	}
	for age, want := range map[time.Duration]string{20 * time.Second: "just now", 3 * time.Minute: "3m ago", 3 * time.Hour: "3h ago"} {
		if got := ago(age); got != want {
			t.Errorf("ago(%s) = %q, want %q", age, got, want)
		}
	}
}

// TestSnapshotStalenessFollowsTheWindowNotTheCadence pins the codex fix: a
// local snapshot only moves when the tool runs, so the refresh cadence must
// not mark it stale while the window it describes is still open.
func TestSnapshotStalenessFollowsTheWindowNotTheCadence(t *testing.T) {
	cfg := viewConfig() // Refresh: time.Minute
	now := viewNow
	window := Window{Key: "primary", Label: "Session", HasPercent: true,
		UsedPercent: 9, WindowMinutes: 300, ResetsAt: now.Add(45 * time.Minute)}

	snap := ProviderReport{ID: "codex", Name: "Codex", State: StateFresh, Snapshot: true,
		UpdatedAt: now.Add(-3 * time.Hour), Windows: []Window{window}}
	if snap.staleFor(cfg, now) {
		t.Fatal("a snapshot inside its window is not stale")
	}

	rolled := snap
	rolled.Windows = []Window{window}
	rolled.Windows[0].ResetsAt = now.Add(-time.Minute)
	if !rolled.staleFor(cfg, now) {
		t.Fatal("a snapshot past its window reset is stale")
	}

	live := ProviderReport{ID: "claude", Name: "Claude", State: StateFresh,
		UpdatedAt: now.Add(-3 * time.Hour), Windows: []Window{window}}
	if !live.staleFor(cfg, now) {
		t.Fatal("a live reading older than the cadence is stale")
	}
}
