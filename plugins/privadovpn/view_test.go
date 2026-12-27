package privadovpn

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
	"github.com/Nomadcxx/sysc-shell/vpn/privado"
)

func server(country, city, host string, load int) privado.Server {
	return privado.Server{Country: country, City: city, Hostname: host + ".vpn.privado.io", Load: load}
}

func country(name, code string, cities ...privado.City) privado.Country {
	return privado.Country{Name: name, Code: code, Cities: cities}
}

func city(country, name, host string, load int) privado.City {
	return privado.City{Name: name, Servers: []privado.Server{server(country, name, host, load)}}
}

var (
	australia = country("Australia", "AU", city("Australia", "Melbourne", "mel-001", 40), city("Australia", "Sydney", "syd-001", 37))
	sweden    = country("Sweden", "SE", city("Sweden", "Stockholm", "arn-007", 19))
	zealand   = country("New Zealand", "NZ", city("New Zealand", "Auckland", "akl-001", 11))
	sydney    = privado.Place{City: "Sydney", Country: "Australia", Code: "AU"}
	stockholm = privado.Place{City: "Stockholm", Country: "Sweden", Code: "SE"}
)

func off() State {
	return State{Snap: privado.Snapshot{Countries: []privado.Country{australia, zealand, sweden}}}
}

func on() State {
	s := off()
	s.Snap.Status, s.Snap.Place, s.Snap.Up, s.Snap.Last = privado.Connected, sydney, sydney, sydney
	s.Snap.Address, s.Down, s.Up = "100.64.12.7", "1.2 MB/s", "84 KB/s"
	return s
}

func find(n *v1.Node, id string) *v1.Node {
	if n == nil || n.ID == id {
		return n
	}
	for _, c := range n.Children {
		if got := find(c, id); got != nil {
			return got
		}
	}
	return nil
}

func words(n *v1.Node) string {
	out := n.Text
	for _, c := range n.Children {
		out += "|" + words(c)
	}
	return out
}

func wantWords(t *testing.T, n *v1.Node, want ...string) {
	t.Helper()
	got := words(n)
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %s", w, got)
		}
	}
}

func count(n *v1.Node) int {
	total := 1
	for _, c := range n.Children {
		total += count(c)
	}
	return total
}

func TestBarSaysWhereYouAre(t *testing.T) {
	connecting := off()
	connecting.Snap.Status, connecting.Snap.Place = privado.Connecting, stockholm
	silent := on()
	silent.Snap.Status = privado.Silent
	for _, tc := range []struct {
		name, mode, want string
		state            State
		tone             v1.Tone
	}{
		{"off", "location", "off", off(), v1.ToneSubtle},
		{"on, location", "location", "🇦🇺 Sydney", on(), v1.ToneAccent},
		{"on, status", "status", "on", on(), v1.ToneAccent},
		{"connecting", "location", "Stockholm…", connecting, v1.ToneAccent},
		{"silent", "location", "🇦🇺 Sydney", silent, v1.ToneWarning},
	} {
		n := Bar(tc.state, 200, tc.mode)
		if err := v1.Validate(n, v1.ViewBar); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		b := find(n, "bar")
		if b.Children[0].Tone != tc.tone {
			t.Errorf("%s: shield tone %q, want %q", tc.name, b.Children[0].Tone, tc.tone)
		}
		if got := b.Children[1].Text; got != tc.want {
			t.Errorf("%s: label %q, want %q", tc.name, got, tc.want)
		}
	}
	if b := find(Bar(on(), 200, "icon"), "bar"); len(b.Children) != 1 || !strings.Contains(b.Name, "Sydney") {
		t.Errorf("icon only = %+v; the place belongs in its spoken name", b)
	}
}

func TestPanelHeader(t *testing.T) {
	wantWords(t, Panel(off()), "VPN is off", "Not used yet")
	last := off()
	last.Snap.Last = sydney
	wantWords(t, Panel(last), "Last used Sydney")
	wantWords(t, Panel(on()), "🇦🇺", "Sydney, Australia", "Connected", "100.64.12.7", "1.2 MB/s", "84 KB/s")
	switching := on()
	switching.Snap.Status, switching.Snap.Place = privado.Connecting, stockholm
	wantWords(t, Panel(switching), "Switching to Stockholm", "Still on Sydney until it answers")
	silent := on()
	silent.Snap.Status = privado.Silent
	wantWords(t, Panel(silent), "Sydney isn’t answering", "Traffic is held, not sent unprotected")

	if p := find(Panel(off()), "power"); p.Role != "switch" || !strings.HasSuffix(p.Name, "off") {
		t.Errorf("switch while off = %+v", p)
	}
	if p := find(Panel(on()), "power"); !strings.HasSuffix(p.Name, "on") {
		t.Errorf("switch while on is called %q", p.Name)
	}
}

func rowOrder(n *v1.Node) []string {
	var names []string
	for _, r := range find(n, "locations").Children {
		names = append(names, r.Key)
	}
	return names
}

func TestCountryList(t *testing.T) {
	s := on()
	s.Failures = map[string]Failure{"Sweden": {City: "Stockholm", Err: privado.ErrNoAnswer}}
	n := Panel(s)
	if got := strings.Join(rowOrder(n), ","); got != "country:Australia,country:Sweden,country:New Zealand" {
		t.Errorf("order = %s; the connected country leads, then one that failed", got)
	}
	wantWords(t, n, "Stockholm · didn’t answer", "Auckland · 11% busy", "Sydney · 37% busy")
	if find(n, "country:Australia") != nil {
		t.Error("the connected country still offers Connect")
	}
	if b := find(n, "country:Sweden"); b == nil || b.Text != "Retry" {
		t.Errorf("failed country offers %+v, want Retry", b)
	}
	s.Expanded = "Australia"
	n = Panel(s)
	if find(n, "city:Australia|Melbourne") == nil || find(n, "city:Australia|Sydney") != nil {
		t.Error("the open country should offer Melbourne and mark Sydney")
	}
}

func TestWaitingBlocksOtherChoices(t *testing.T) {
	s := off()
	s.Snap.Status, s.Snap.Place = privado.Connecting, stockholm
	n := Panel(s)
	if b := find(n, "country:New Zealand"); b == nil || !b.Disabled {
		t.Errorf("another country can be chosen while connecting: %+v", b)
	}
	if !find(n, "least-busy").Disabled || find(n, "cancel") == nil {
		t.Error("connecting should block Least busy and offer Cancel")
	}
}

func TestSearch(t *testing.T) {
	s := off()
	s.Query = "syd"
	n := Panel(s)
	if got := strings.Join(rowOrder(n), ","); got != "country:Australia,city:Australia|Sydney" {
		t.Errorf("search for a city lists %s", got)
	}
	s.Query = "atlantis"
	wantWords(t, Panel(s), "No country or city matches that")
}

func TestListProblems(t *testing.T) {
	wantWords(t, Panel(State{}), "Loading locations…")
	failed := State{Snap: privado.Snapshot{ListErr: errors.New("dial tcp: secret detail")}}
	n := Panel(failed)
	wantWords(t, n, "Couldn’t load locations")
	if find(n, "reload") == nil || strings.Contains(words(n), "secret detail") {
		t.Error("want Try again, and no raw error")
	}
	broken := State{Unavailable: true}
	wantWords(t, Panel(broken), "NetworkManager isn’t available")
}

func TestSignInNeverShowsThePassword(t *testing.T) {
	s := off()
	target := sweden.Cities[0].Servers[0]
	s.SignIn, s.Username = &target, "someone"
	n := Panel(s)
	wantWords(t, n, "Sign in to connect to Stockholm", "Your PrivadoVPN login, not the SOCKS5 one")
	p := find(n, "password")
	if p == nil || !p.Masked || p.Text != "" {
		t.Errorf("password field = %+v", p)
	}
	if find(n, "sign-in") == nil || find(n, "sign-in-cancel") == nil {
		t.Error("the form needs both buttons")
	}
}

// Every state has to fit the panel's box and the protocol's limits.
func TestPanelsAreValid(t *testing.T) {
	big := off()
	big.Snap.Countries = nil
	for i := range 60 {
		c := country(fmt.Sprintf("Land %02d", i), "SE")
		for j := range 4 {
			c.Cities = append(c.Cities, city(c.Name, fmt.Sprintf("Land town %d", j), fmt.Sprintf("x%d-%d", i, j), j))
		}
		big.Snap.Countries = append(big.Snap.Countries, c)
	}
	search := big
	search.Query = "land"
	form, target := off(), sweden.Cities[0].Servers[0]
	form.SignIn, form.Notice = &target, "Enter your username and password."
	for name, s := range map[string]State{"off": off(), "on": on(), "empty": {}, "unavailable": {Unavailable: true}, "big": big, "search": search, "form": form} {
		n := Panel(s)
		if err := v1.Validate(n, v1.ViewPanel); err != nil {
			t.Errorf("%s: %v (%d nodes)", name, err, count(n))
		}
	}
	wantWords(t, Panel(search), "Keep typing to narrow the list")
}

func TestTooltip(t *testing.T) {
	n := Tooltip(on())
	if err := v1.Validate(n, v1.ViewTooltip); err != nil {
		t.Fatal(err)
	}
	wantWords(t, n, "PrivadoVPN · Connected", "Sydney, Australia", "100.64.12.7", "1.2 MB/s")
	wantWords(t, Tooltip(off()), "PrivadoVPN · Off")
}

func TestSpeed(t *testing.T) {
	for bps, want := range map[float64]string{0: "0 B/s", 999: "999 B/s", 84_000: "84 KB/s", 1_250_000: "1.2 MB/s"} {
		if got := Speed(bps); got != want {
			t.Errorf("Speed(%v) = %q, want %q", bps, got, want)
		}
	}
}
