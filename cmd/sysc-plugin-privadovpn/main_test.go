package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
	"github.com/Nomadcxx/sysc-shell/vpn/privado"
)

var (
	sydney    = privado.Server{Country: "Australia", City: "Sydney", Hostname: "syd-001.vpn.privado.io", Load: 37}
	stockholm = privado.Server{Country: "Sweden", City: "Stockholm", Hostname: "arn-007.vpn.privado.io", Load: 19}
)

// fakeVPN records what the plugin asks for.
type fakeVPN struct {
	mu       sync.Mutex
	snap     privado.Snapshot
	calls    []string
	err      error // returned by the next connection change
	failures map[string]error
	login    privado.Login
	changes  chan struct{}
}

func newFakeVPN() *fakeVPN {
	return &fakeVPN{changes: make(chan struct{}, 1), failures: map[string]error{}, snap: privado.Snapshot{Countries: []privado.Country{
		{Name: "Australia", Code: "AU", Cities: []privado.City{{Name: "Sydney", Servers: []privado.Server{sydney}}}},
		{Name: "Sweden", Code: "SE", Cities: []privado.City{{Name: "Stockholm", Servers: []privado.Server{stockholm}}}},
	}}}
}

func (f *fakeVPN) record(call string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	return f.err
}

func (f *fakeVPN) set(change func()) {
	f.mu.Lock()
	change()
	f.mu.Unlock()
	select {
	case f.changes <- struct{}{}:
	default:
	}
}

func (f *fakeVPN) Snapshot() privado.Snapshot { f.mu.Lock(); defer f.mu.Unlock(); return f.snap }
func (f *fakeVPN) Failure(country string) (privado.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.failures[country]; err != nil {
		return stockholm, err
	}
	return privado.Server{}, nil
}
func (f *fakeVPN) Refresh(context.Context) error { _ = f.record("refresh"); return nil }
func (f *fakeVPN) Connect(_ context.Context, servers []privado.Server) error {
	var hosts []string
	for _, s := range servers {
		hosts = append(hosts, s.City)
	}
	return f.record("connect " + strings.Join(hosts, ","))
}
func (f *fakeVPN) SignIn(_ context.Context, login privado.Login, servers []privado.Server) error {
	f.mu.Lock()
	f.login = login
	f.mu.Unlock()
	return f.record("sign in " + servers[0].City)
}
func (f *fakeVPN) TurnOn(context.Context) error { return f.record("on") }
func (f *fakeVPN) TurnOff() error               { return f.record("off") }
func (f *fakeVPN) Changes() <-chan struct{}     { return f.changes }
func (f *fakeVPN) Close()                       { _ = f.record("close") }

type harness struct {
	t         *testing.T
	input     io.WriteCloser
	snapshots chan v1.ViewSnapshot
	calls     chan v1.HostCall
	current   v1.ViewSnapshot
	wire      *safeBuffer
}

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *safeBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func start(t *testing.T, env environment) *harness {
	t.Helper()
	reader, input := io.Pipe()
	output, sink := io.Pipe()
	h := &harness{t: t, input: input, snapshots: make(chan v1.ViewSnapshot, 256), calls: make(chan v1.HostCall, 16), wire: &safeBuffer{}}
	done := make(chan error, 1)
	go func() { err := runPlugin(reader, sink, env); _ = sink.Close(); done <- err }()
	go func() {
		scanner := bufio.NewScanner(io.TeeReader(output, h.wire))
		scanner.Buffer(nil, 1<<20)
		for scanner.Scan() {
			var message struct{ Type string }
			_ = json.Unmarshal(scanner.Bytes(), &message)
			switch message.Type {
			case "host.call":
				var call v1.HostCall
				_ = json.Unmarshal(scanner.Bytes(), &call)
				h.send(v1.HostReply{Type: "host.reply", ID: call.ID, OK: true})
				h.calls <- call
			case "view.snapshot":
				var snap v1.ViewSnapshot
				_ = json.Unmarshal(scanner.Bytes(), &snap)
				h.snapshots <- snap
			}
		}
	}()
	h.send(map[string]any{"type": "host.hello", "supported": []v1.Version{{Major: 1, Minor: 28}}, "capabilities": []string{"panels", "settings"}})
	t.Cleanup(func() {
		h.send(v1.HostShutdown{Type: "host.shutdown"})
		_ = input.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("shutdown hung")
		}
		_ = output.Close()
	})
	return h
}

func (h *harness) send(value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		h.t.Fatal(err)
	}
	_, _ = h.input.Write(append(raw, '\n'))
}

func (h *harness) open(kind v1.ViewKind) {
	h.send(v1.ViewOpen{Type: "view.open", ViewID: string(kind), View: kind, Width: 460, Height: 580})
}

func (h *harness) await(view, what string, ok func(*v1.Node) bool) {
	h.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case snap := <-h.snapshots:
			if snap.ViewID != view {
				continue
			}
			h.current = snap
			if ok(snap.Root) {
				return
			}
		case <-deadline:
			raw, _ := json.Marshal(h.current.Root)
			h.t.Fatalf("never saw %s; last = %s", what, raw)
		}
	}
}

func (h *harness) event(node string, kind v1.EventKind, text string) {
	h.send(v1.InputEvent{Type: "input.event", ViewID: h.current.ViewID, Revision: h.current.Revision, Node: node, Event: kind, Text: text})
}

func has(text string) func(*v1.Node) bool {
	return func(n *v1.Node) bool {
		return strings.Contains(n.Text, text) || slices.ContainsFunc(n.Children, func(c *v1.Node) bool { return has(text)(c) })
	}
}

func hasNode(id string) func(*v1.Node) bool {
	return func(n *v1.Node) bool {
		return n.ID == id || slices.ContainsFunc(n.Children, func(c *v1.Node) bool { return hasNode(id)(c) })
	}
}

func (f *fakeVPN) await(t *testing.T, call string) {
	t.Helper()
	for range 500 {
		f.mu.Lock()
		found := slices.Contains(f.calls, call)
		f.mu.Unlock()
		if found {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%q was never asked for; calls = %q", call, f.calls)
}

func with(f *fakeVPN) environment {
	return environment{open: func() (vpn, error) { return f, nil }}
}

// The bar alone must not contact PrivadoVPN; opening the panel may.
func TestNothingIsFetchedUntilThePanelOpens(t *testing.T) {
	f := newFakeVPN()
	h := start(t, with(f))
	h.open(v1.ViewBar)
	h.await("bar", "the bar", has("off"))
	f.mu.Lock()
	early := slices.Clone(f.calls)
	f.mu.Unlock()
	if len(early) != 0 {
		t.Fatalf("the bar alone caused %q", early)
	}
	h.event("bar", v1.EventActivate, "")
	if call := <-h.calls; call.Call != v1.CallPanelOpen {
		t.Fatalf("clicking the bar asked for %q", call.Call)
	}
	h.open(v1.ViewPanel)
	f.await(t, "refresh")
}

func TestSwitchTurnsOnAndOff(t *testing.T) {
	f := newFakeVPN()
	h := start(t, with(f))
	h.open(v1.ViewPanel)
	h.await("panel", "off", has("VPN is off"))
	h.event("power", v1.EventActivate, "")
	f.await(t, "on")
	place := privado.Place{City: "Sydney", Country: "Australia", Code: "AU"}
	f.set(func() { f.snap.Status, f.snap.Place, f.snap.Up = privado.Connected, place, place })
	h.await("panel", "Sydney", has("Sydney, Australia"))
	h.event("power", v1.EventActivate, "")
	f.await(t, "off")
}

func TestChoosingAPlace(t *testing.T) {
	f := newFakeVPN()
	h := start(t, with(f))
	h.open(v1.ViewPanel)
	h.await("panel", "the list", hasNode("country:Sweden"))
	h.event("country:Sweden", v1.EventActivate, "")
	f.await(t, "connect Stockholm")
	h.event("least-busy", v1.EventActivate, "")
	f.await(t, "connect Sydney,Stockholm")
}

func TestSearchNarrowsTheList(t *testing.T) {
	h := start(t, with(newFakeVPN()))
	h.open(v1.ViewPanel)
	h.await("panel", "the list", hasNode("country:Sweden"))
	h.event("search", v1.EventChange, "swe")
	h.await("panel", "only Sweden", func(n *v1.Node) bool { return hasNode("country:Sweden")(n) && !hasNode("country:Australia")(n) })
}

func TestSignIn(t *testing.T) {
	f := newFakeVPN()
	f.err = &privado.SignInError{Server: stockholm}
	h := start(t, with(f))
	h.open(v1.ViewPanel)
	h.await("panel", "the list", hasNode("country:Sweden"))
	h.event("country:Sweden", v1.EventActivate, "")
	h.await("panel", "the form", has("Sign in to connect to Stockholm"))
	f.set(func() { f.err = nil })

	h.event("sign-in", v1.EventActivate, "")
	h.await("panel", "a hint", has("Enter your username and password."))
	h.event("username", v1.EventChange, " someone ")
	h.await("panel", "the username", hasNode("password"))
	h.event("password", v1.EventSubmit, "hunter2")
	f.await(t, "sign in Stockholm")
	h.await("panel", "the list again", hasNode("country:Sweden"))
	f.mu.Lock()
	login := f.login
	f.mu.Unlock()
	if login.Username != "someone" || login.Password != "hunter2" {
		t.Error("the login did not arrive as typed")
	}
	if strings.Contains(h.wire.String(), "hunter2") {
		t.Error("the password was sent back to the shell")
	}
}

// Sending a refused login again would only be refused again.
func TestRetryAfterARefusedLoginAsksForANewOne(t *testing.T) {
	f := newFakeVPN()
	f.failures["Sweden"] = privado.ErrLoginRefused
	h := start(t, with(f))
	h.open(v1.ViewPanel)
	h.await("panel", "the failure", has("login refused"))
	h.event("country:Sweden", v1.EventActivate, "")
	h.await("panel", "the form", hasNode("password"))
}

func TestErrorsAreShownInWords(t *testing.T) {
	f := newFakeVPN()
	f.err = fmt.Errorf("secret detail: %w", privado.ErrLoginNotSaved)
	h := start(t, with(f))
	h.open(v1.ViewPanel)
	h.await("panel", "off", has("VPN is off"))
	h.event("power", v1.EventActivate, "")
	h.await("panel", "the notice", has("your login couldn’t be saved"))
	if strings.Contains(h.wire.String(), "secret detail") {
		t.Error("a raw error reached the panel")
	}
}

func TestWithoutNetworkManager(t *testing.T) {
	f, tries := newFakeVPN(), 0
	h := start(t, environment{open: func() (vpn, error) {
		if tries++; tries == 1 {
			return nil, errors.New("no bus")
		}
		return f, nil
	}})
	h.open(v1.ViewPanel)
	h.await("panel", "the reason", has("NetworkManager isn’t available"))
	h.event("reload", v1.EventActivate, "")
	h.await("panel", "the list", hasNode("country:Sweden"))
}

func TestSpeeds(t *testing.T) {
	f := newFakeVPN()
	f.snap.Status, f.snap.Interface = privado.Connected, "privado0"
	f.snap.Place = privado.Place{City: "Sydney"}
	f.snap.Up = f.snap.Place
	now, rx := time.Unix(1000, 0), uint64(0)
	env := with(f)
	env.now = func() time.Time { now = now.Add(time.Second); return now }
	env.traffic = func(string) (uint64, uint64, error) { rx += 1_500_000; return rx, rx / 1000, nil }
	env.tick = 10 * time.Millisecond
	h := start(t, env)
	h.open(v1.ViewPanel)
	h.await("panel", "the speed", has("1.5 MB/s"))
}

func TestBarModeSetting(t *testing.T) {
	f := newFakeVPN()
	f.snap.Status, f.snap.Place = privado.Connected, privado.Place{City: "Sydney", Code: "AU"}
	h := start(t, with(f))
	h.open(v1.ViewBar)
	h.await("bar", "the place", has("Sydney"))
	h.send(v1.SettingsChanged{Type: "settings.changed", Values: map[string]any{"bar_mode": "status"}})
	h.await("bar", "the state", has("on"))
}
