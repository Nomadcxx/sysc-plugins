package aiusage

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	shelllint "github.com/Nomadcxx/sysc-shell/plugin/lint"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

func TestSpeechifyBrandingFitsPanel(t *testing.T) {
	dir, err := filepath.Abs("assets/logos")
	if err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(dir, "speechify.png")
	wordmark := filepath.Join(dir, "speechify-wordmark.png")
	previous := providerLogos
	providerLogos = func() map[string]string {
		return map[string]string{"speechify": mark, "speechify-wordmark": wordmark}
	}
	t.Cleanup(func() { providerLogos = previous })

	rep := Report{Providers: []ProviderReport{{
		ID: "speechify", Name: "Speechify TTS", State: StateNoData,
		Plan: "API connected", UpdatedAt: viewNow,
	}}}
	cfg := viewConfig()
	cfg.Track["speechify"] = true
	panel := PanelTree(rep, "speechify", nil, cfg, viewNow)
	row := findByKey(panel, "provider-speechify")
	if row == nil || findKind(row, v1.KindImage) == nil || findKind(row, v1.KindImage).Path != mark {
		t.Fatal("Speechify row is missing its logo")
	}
	heading := findByKey(findByKey(panel, "provider-summary"), "provider-wordmark")
	if heading == nil || heading.Kind != v1.KindImage || heading.Path != wordmark || heading.Name != "Speechify TTS" {
		t.Fatal("Speechify detail header is missing its accessible wordmark")
	}
	for _, path := range []string{mark, wordmark} {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = png.DecodeConfig(file)
		file.Close()
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	w, h := panelSize(t)
	if findings := shelllint.Tree(panel, v1.ViewPanel, w, h); len(findings) != 0 {
		t.Fatalf("Speechify panel layout: %v", findings)
	}
}

// panelSize reads the box the host opens this plugin's panel with. The
// manifest is the only declaration of it, so a test that hardcoded 750x430
// would drift the day the manifest moves.
func panelSize(t *testing.T) (int, int) {
	t.Helper()
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Panels []struct {
			ID            string `json:"id"`
			Width, Height int
		} `json:"panels"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Panels) == 0 {
		t.Fatal("manifest declares no panels")
	}
	return m.Panels[0].Width, m.Panels[0].Height
}

func TestManifestKeepsSettingsOffTheUsagePanel(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Panels []struct {
			ID              string `json:"id"`
			IncludeSettings bool   `json:"include_settings"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	entries := make(map[string]bool, len(manifest.Panels))
	for _, panel := range manifest.Panels {
		entries[panel.ID] = panel.IncludeSettings
	}
	main, ok := entries["panel"]
	if !ok || main {
		t.Fatal("usage panel still includes the settings form")
	}
	if !entries["settings"] {
		t.Fatal("dedicated settings panel is missing its settings form")
	}
}

// TestViewsFitTheirHostSlots lays every view the plugin can build out with the
// host's own rules, at the sizes the host uses. v1.Validate is geometry-blind
// and the host's layout stops at the first rejection, so this matrix — every
// state — is the panel's only whole check before a
// user sees it. The gap it closes reached a user once: a padded row declared
// Height 28 for controls that measure 16, and the panel was refused.
func TestViewsFitTheirHostSlots(t *testing.T) {
	panelW, panelH := panelSize(t)
	// The usage panel now carries the same combined inset in its own root.
	contentW, contentH := panelW, panelH
	states := map[string]Report{
		"fresh": viewReport(),
		"setup": {Providers: []ProviderReport{{ID: "alpha", Name: "Alpha",
			State: StateNeedsSetup, Err: "setup required: /none"}}},
		"fault": {Providers: []ProviderReport{{ID: "alpha", Name: "Alpha",
			State: StateFault, Stale: true, UpdatedAt: viewNow, Err: "boom",
			Windows: viewReport().Providers[0].Windows}}},
		"nodata": {Providers: []ProviderReport{{ID: "alpha", Name: "Alpha", State: StateNoData}}},
		"opencode-no-subscription": {Providers: []ProviderReport{{ID: "opencode-go", Name: "OpenCode Go",
			State: StateNoData, Err: "OpenCode Go subscription required (HTTP 403)"}}},
		"empty": {},
	}
	hist := []float64{10, 20, 40}
	for name, r := range states {
		{
			cfg := viewConfig()
			inst := DefaultInstance()
			bar := BarTree(r, inst, cfg, viewNow)
			button := findByID(bar, "open")
			for _, f := range shelllint.Tree(bar, v1.ViewBar, shelllint.BarWidth, shelllint.BarHeight) {
				t.Errorf("%s bar: %s", name, f)
			}
			for _, width := range []int{28, 32, 64} {
				sideBar := BarTreeAtWidth(r, inst, cfg, viewNow, width)
				if len(sideBar.Children) != 1 || sideBar.Children[0].Kind != v1.KindButton {
					t.Errorf("%s width %d: side bar has %d root children, want the launcher only", name, width, len(sideBar.Children))
				}
				sideButton := findByID(sideBar, "open")
				if button == nil || sideButton == nil || button.Name != sideButton.Name || button.Role != sideButton.Role || len(button.Events) != 1 || len(sideButton.Events) != 1 || button.Events[0] != sideButton.Events[0] || button.Tooltip != sideButton.Tooltip {
					t.Errorf("%s width %d changed the bar action or tooltip", name, width)
				}
				for _, f := range shelllint.Tree(sideBar, v1.ViewBar, width, shelllint.BarHeight) {
					t.Errorf("%s bar width %d: %s", name, width, f)
				}
			}
			panel := PanelTree(r, "alpha", hist, cfg, viewNow)
			for _, f := range shelllint.Tree(panel, v1.ViewPanel, contentW, contentH) {
				t.Errorf("%s panel: %s", name, f)
			}
			settings := SettingsPanelTree()
			for _, f := range shelllint.Tree(settings, v1.ViewPanel,
				contentW-2*panelContentInset, contentH-2*panelContentInset) {
				t.Errorf("%s settings panel: %s", name, f)
			}
		}
	}
}
