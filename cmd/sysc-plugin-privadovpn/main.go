// Command sysc-plugin-privadovpn turns PrivadoVPN on and off from the bar and
// chooses its location. NetworkManager holds the tunnel, so it stays as it is
// when the plugin or the shell restarts.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Nomadcxx/sysc-plugins/internal/hostcall"
	"github.com/Nomadcxx/sysc-plugins/internal/identity"
	"github.com/Nomadcxx/sysc-plugins/plugins/privadovpn"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
	"github.com/Nomadcxx/sysc-shell/vpn/privado"
)

func main() {
	if err := runPlugin(os.Stdin, os.Stdout, environment{}); err != nil {
		os.Exit(1)
	}
}

// vpn is what the plugin needs of privado.Client.
type vpn interface {
	Snapshot() privado.Snapshot
	Failure(country string) (privado.Server, error)
	Refresh(ctx context.Context) error
	Connect(ctx context.Context, servers []privado.Server) error
	SignIn(ctx context.Context, login privado.Login, servers []privado.Server) error
	TurnOn(ctx context.Context) error
	TurnOff() error
	Changes() <-chan struct{}
	Close()
}

type environment struct {
	open    func() (vpn, error)
	traffic func(iface string) (rx, tx uint64, err error)
	now     func() time.Time
	tick    time.Duration
}

type view struct {
	kind    v1.ViewKind
	width   int
	rev     uint64
	root    *v1.Node
	encoded []byte
}

// sample is a tunnel's counters at one moment.
type sample struct {
	iface  string
	at     time.Time
	rx, tx uint64
}

type session struct {
	env     environment
	ctx     context.Context
	client  *v1.Client
	vpn     vpn // nil until NetworkManager has been reached
	views   map[string]*view
	results chan func()
	workers sync.WaitGroup
	barMode string

	state    privadovpn.State // Snap and Failures are read anew each time
	password string
	last     sample
}

func runPlugin(in io.Reader, out io.Writer, env environment) error {
	if env.open == nil {
		env.open = func() (vpn, error) { return privado.Open() }
	}
	if env.traffic == nil {
		env.traffic = privado.Traffic
	}
	if env.now == nil {
		env.now = time.Now
	}
	if env.tick == 0 {
		env.tick = time.Second
	}
	c := v1.NewClient(in, out)
	if _, err := c.Handshake(identity.FromManifest(v1.Identity{ID: "org.sysc.privadovpn", Name: "PrivadoVPN", Version: "0.1.0"})); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{env: env, ctx: ctx, client: c, views: map[string]*view{}, results: make(chan func(), 16), barMode: "location"}
	defer func() {
		cancel()
		if closer, ok := in.(io.Closer); ok {
			_ = closer.Close()
		}
		s.workers.Wait()
		if s.vpn != nil {
			s.vpn.Close()
		}
	}()
	incoming := make(chan v1.Message, 32)
	go func() {
		for {
			msg, err := c.Recv()
			if err != nil {
				cancel()
				return
			}
			select {
			case incoming <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	s.connectToSystem()
	ticker := time.NewTicker(env.tick)
	defer ticker.Stop()
	for {
		var changes <-chan struct{}
		if s.vpn != nil {
			changes = s.vpn.Changes()
		}
		select {
		case <-ctx.Done():
			return nil
		case msg := <-incoming:
			if _, stop := msg.(*v1.HostShutdown); stop {
				return nil
			}
			s.receive(msg)
		case apply := <-s.results:
			apply()
		case <-changes:
		case <-ticker.C:
			s.measure()
		}
		if err := s.publish(); err != nil {
			return err
		}
	}
}

// launch runs work away from the loop, and what it returns on the loop.
func (s *session) launch(work func() func()) {
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		apply := work()
		select {
		case s.results <- apply:
		case <-s.ctx.Done():
		}
	}()
}

func (s *session) connectToSystem() {
	s.launch(func() func() {
		client, err := s.env.open()
		return func() {
			s.state.Unavailable = err != nil
			if err == nil {
				s.vpn = client
				s.refresh()
			}
		}
	})
}

func (s *session) panelOpen() bool {
	for _, v := range s.views {
		if v.kind == v1.ViewPanel {
			return true
		}
	}
	return false
}

// refresh fetches the list of locations, which contacts PrivadoVPN, so it
// waits until the panel is open.
func (s *session) refresh() {
	if s.vpn == nil || !s.panelOpen() {
		return
	}
	client := s.vpn
	s.launch(func() func() {
		_ = client.Refresh(s.ctx) // the list shows its own error
		return func() {}
	})
}

func (s *session) receive(msg v1.Message) {
	switch m := msg.(type) {
	case *v1.ViewOpen:
		if m.View != v1.ViewPanel && m.View != v1.ViewBar && m.View != v1.ViewTooltip {
			return
		}
		s.views[m.ViewID] = &view{kind: m.View, width: m.Width}
		if m.View == v1.ViewPanel {
			s.reset()
			s.refresh()
		}
	case *v1.ViewClose:
		delete(s.views, m.ViewID)
		if !s.panelOpen() {
			s.reset()
		}
	case *v1.ViewResync:
		if v := s.views[m.ViewID]; v != nil {
			v.encoded = nil
		}
	case *v1.InputEvent:
		if v := s.views[m.ViewID]; v != nil && m.Revision == v.rev && allowedInput(v.root, m) {
			s.handle(m)
		}
	case *v1.SettingsChanged:
		if mode, ok := m.Values["bar_mode"].(string); ok && (mode == "icon" || mode == "status" || mode == "location") {
			s.barMode = mode
		}
	}
}

// reset forgets what was typed and opened in the panel.
func (s *session) reset() {
	s.closeSignIn()
	s.state.Query, s.state.Expanded, s.state.Notice = "", "", ""
	s.state.SearchSeed++
}

func (s *session) closeSignIn() {
	s.state.SignIn, s.state.Username, s.password = nil, "", ""
	s.state.LoginSeed++
}

func (s *session) openSignIn(server privado.Server) {
	s.closeSignIn()
	s.state.SignIn, s.state.Notice = &server, ""
}

// allowedInput reports whether the view on screen offers this event.
func allowedInput(root *v1.Node, event *v1.InputEvent) bool {
	if root == nil {
		return false
	}
	if root.ID == event.Node && !root.Disabled {
		for _, kind := range root.Events {
			if kind == event.Event {
				return true
			}
		}
	}
	for _, c := range root.Children {
		if allowedInput(c, event) {
			return true
		}
	}
	return false
}

func (s *session) handle(event *v1.InputEvent) {
	switch event.Node {
	case "search":
		s.state.Query = event.Text
		return
	case "username":
		s.state.Username = event.Text
		return
	case "password":
		s.password = event.Text
		if event.Event == v1.EventSubmit {
			s.submitSignIn()
		}
		return
	}
	verb, value, _ := strings.Cut(event.Node, ":")
	switch verb {
	case "bar":
		if _, err := hostcall.Call(s.ctx, s.client, v1.CallPanelOpen, v1.PanelParams{Entry: "panel", Output: event.Output,
			Generation: event.Generation, Instance: event.ViewID}); err != nil {
			s.state.Notice = "The panel couldn’t open."
		}
	case "reload":
		if s.vpn == nil {
			s.connectToSystem()
		}
		s.refresh()
	case "sign-in":
		s.submitSignIn()
	case "sign-in-cancel":
		s.closeSignIn()
		s.state.Notice = ""
	case "expand":
		if s.state.Expanded == value {
			value = ""
		}
		s.state.Expanded = value
	}
	if s.vpn == nil {
		return
	}
	client := s.vpn
	switch verb {
	case "power":
		if client.Snapshot().Status == privado.Off {
			s.change(client.TurnOn)
			return
		}
		s.change(func(context.Context) error { return client.TurnOff() })
	case "cancel":
		s.change(func(context.Context) error { return client.TurnOff() })
	case "least-busy":
		s.connect(privado.AllServers(client.Snapshot().Countries))
	case "country":
		if server, err := client.Failure(value); errors.Is(err, privado.ErrLoginRefused) {
			// Sending the stored login again would be refused again.
			s.openSignIn(server)
			return
		}
		for _, c := range client.Snapshot().Countries {
			if c.Name == value {
				s.connect(privado.CountryServers(c))
			}
		}
	case "city":
		country, name, _ := strings.Cut(value, "|")
		if server, err := client.Failure(country); server.City == name && errors.Is(err, privado.ErrLoginRefused) {
			s.openSignIn(server)
			return
		}
		for _, c := range client.Snapshot().Countries {
			for _, city := range c.Cities {
				if c.Name == country && city.Name == name {
					s.connect(city.Servers)
				}
			}
		}
	}
}

func (s *session) connect(servers []privado.Server) {
	client := s.vpn
	s.change(func(ctx context.Context) error { return client.Connect(ctx, servers) })
}

func (s *session) submitSignIn() {
	if s.state.SignIn == nil || s.vpn == nil {
		return
	}
	login := privado.Login{Username: strings.TrimSpace(s.state.Username), Password: s.password}
	if login.Username == "" || login.Password == "" {
		s.state.Notice = "Enter your username and password."
		return
	}
	client, servers := s.vpn, []privado.Server{*s.state.SignIn}
	s.closeSignIn()
	s.change(func(ctx context.Context) error { return client.SignIn(ctx, login, servers) })
}

// change runs a connection change and puts its error where the user is
// looking: the sign-in form, the location's own row, or the line at the top.
func (s *session) change(run func(context.Context) error) {
	s.state.Notice = ""
	s.launch(func() func() {
		err := run(s.ctx)
		return func() {
			if err == nil || errors.Is(err, context.Canceled) {
				return
			}
			if server, ok := privado.NeedsSignIn(err); ok {
				if s.panelOpen() {
					s.openSignIn(server)
				}
				return
			}
			for _, c := range s.vpn.Snapshot().Countries {
				if _, failed := s.vpn.Failure(c.Name); failed != nil && errors.Is(err, failed) {
					return
				}
			}
			s.state.Notice = notice(err)
		}
	})
}

func notice(err error) string {
	switch {
	case errors.Is(err, privado.ErrLoginNotSaved):
		return "Connected, but your login couldn’t be saved in the keyring."
	case errors.Is(err, privado.ErrBusy):
		return "Another VPN connection is in progress."
	case errors.Is(err, privado.ErrTunnelInWay):
		return "Turn off the current VPN first."
	}
	reason := privadovpn.Reason(err)
	return strings.ToUpper(reason[:1]) + reason[1:] + "."
}

// measure works out the tunnel's speeds while something shows them.
func (s *session) measure() {
	watched := false
	for _, v := range s.views {
		watched = watched || v.kind != v1.ViewBar
	}
	iface := ""
	if watched && s.vpn != nil {
		iface = s.vpn.Snapshot().Interface
	}
	next := sample{iface: iface, at: s.env.now()}
	var err error
	if iface != "" {
		next.rx, next.tx, err = s.env.traffic(iface)
	}
	s.state.Down, s.state.Up = "", ""
	if iface == "" || err != nil {
		s.last = sample{}
		return
	}
	elapsed := next.at.Sub(s.last.at).Seconds()
	if s.last.iface == iface && elapsed > 0 && next.rx >= s.last.rx && next.tx >= s.last.tx {
		s.state.Down = privadovpn.Speed(float64(next.rx-s.last.rx) / elapsed)
		s.state.Up = privadovpn.Speed(float64(next.tx-s.last.tx) / elapsed)
	}
	s.last = next
}

func (s *session) publish() error {
	if s.vpn != nil {
		s.state.Snap = s.vpn.Snapshot()
		s.state.Failures = map[string]privadovpn.Failure{}
		for _, c := range s.state.Snap.Countries {
			if server, err := s.vpn.Failure(c.Name); err != nil {
				s.state.Failures[c.Name] = privadovpn.Failure{City: server.City, Err: err}
			}
		}
	}
	for id, v := range s.views {
		var tree *v1.Node
		switch v.kind {
		case v1.ViewPanel:
			tree = privadovpn.Panel(s.state)
		case v1.ViewBar:
			tree = privadovpn.Bar(s.state, v.width, s.barMode)
		case v1.ViewTooltip:
			tree = privadovpn.Tooltip(s.state)
		}
		encoded, err := json.Marshal(tree)
		if err != nil {
			return err
		}
		if bytes.Equal(encoded, v.encoded) {
			continue
		}
		v.rev++
		v.root, v.encoded = tree, encoded
		if err := s.client.Snapshot(id, v.rev, tree); err != nil {
			return err
		}
	}
	return nil
}
