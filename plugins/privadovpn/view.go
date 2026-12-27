// Package privadovpn draws the PrivadoVPN plugin: a shield in the bar, and a
// panel to choose where traffic goes.
package privadovpn

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Nomadcxx/sysc-plugins/internal/barwidth"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
	"github.com/Nomadcxx/sysc-shell/vpn/privado"
)

// The panel is 460 by 580 with the shell's own padding and gaps. A column does
// not refuse an overflow, so the list takes what the rest leaves.
const (
	gap      = 9
	pagePad  = 13
	content  = 460 - 2*pagePad
	bodyH    = 580 - 2*pagePad
	control  = 36
	buttonH  = 30
	rowH     = 48
	flagW    = 36
	rowW     = content - 8 // clear of the list's scrollbar
	headerH  = 40 + 1 + 34 + 2*gap + 2*gap
	connectW = 76
	// maxRows keeps a broad search under the protocol's node limit.
	maxRows = 70
)

// Failure is why the last attempt at a country failed, and in which city.
type Failure struct {
	City string
	Err  error
}

type State struct {
	Snap        privado.Snapshot
	Failures    map[string]Failure // by country
	Unavailable bool               // NetworkManager cannot be reached
	Down, Up    string
	Query       string
	Expanded    string // the country whose cities show
	Notice      string
	SearchSeed  uint64

	SignIn    *privado.Server // the server that asked for a login
	Username  string
	LoginSeed uint64
}

func text(s string, tone v1.Tone) *v1.Node { return &v1.Node{Kind: v1.KindText, Text: s, Tone: tone} }

func bold(s string) *v1.Node { return &v1.Node{Kind: v1.KindText, Text: s, Bold: true} }

func caption(s string, tone v1.Tone) *v1.Node {
	return &v1.Node{Kind: v1.KindText, Text: s, Tone: tone, Size: "caption", Tabular: true}
}

func row(gap int, children ...*v1.Node) *v1.Node {
	return &v1.Node{Kind: v1.KindRow, Gap: gap, Children: children}
}

func column(gap int, children ...*v1.Node) *v1.Node {
	return &v1.Node{Kind: v1.KindColumn, Gap: gap, Children: children}
}

// sized fixes a box: a filled node stretches to its row or column otherwise.
func sized(w, h int, child *v1.Node) *v1.Node {
	return &v1.Node{Kind: v1.KindColumn, Width: w, Height: h, Children: []*v1.Node{child}}
}

func card(children ...*v1.Node) *v1.Node {
	return &v1.Node{Kind: v1.KindColumn, Fill: "card", Shape: "card", Padding: gap, Gap: gap, Children: children}
}

func button(id, label, name, fill string, width, height int) *v1.Node {
	return &v1.Node{Kind: v1.KindButton, ID: id, Name: name, Role: "button", Text: label, Width: width, Height: height, Fill: fill,
		Events: []v1.EventKind{v1.EventActivate}}
}

// flagText is a two-letter country code as an emoji flag, or "".
func flagText(code string) string {
	if len(code) != 2 {
		return ""
	}
	var flag []rune
	for _, c := range strings.ToUpper(code) {
		if c < 'A' || c > 'Z' {
			return ""
		}
		flag = append(flag, c-'A'+0x1F1E6)
	}
	return string(flag)
}

func flag(code string) *v1.Node {
	n := &v1.Node{Kind: v1.KindText, Text: flagText(code), Size: "headline", CenterX: true}
	if n.Text == "" {
		n = &v1.Node{Kind: v1.KindIcon, Icon: "public", IconSize: 20, CenterX: true}
	}
	return &v1.Node{Kind: v1.KindColumn, Width: flagW, Children: []*v1.Node{n}}
}

func title(p privado.Place) string {
	if p.Country == "" {
		return p.City
	}
	return p.City + ", " + p.Country
}

// look is the state as one shield, tone and word, so that the bar and the
// tooltip never disagree.
func look(s State) (icon string, tone v1.Tone, word string) {
	switch s.Snap.Status {
	case privado.Connected:
		return "verified_user", v1.ToneAccent, "Connected"
	case privado.Connecting:
		return "shield", v1.ToneAccent, "Connecting"
	case privado.Silent:
		return "gpp_maybe", v1.ToneWarning, "Not answering"
	}
	return "shield", v1.ToneSubtle, "Off"
}

// Bar is the shield, with the place or the state beside it when there is room.
func Bar(s State, width int, mode string) *v1.Node {
	icon, tone, word := look(s)
	name, label := "PrivadoVPN: "+word, "off"
	if s.Snap.Status != privado.Off {
		name += ", " + title(s.Snap.Place)
		label = "on"
		switch {
		case s.Snap.Status == privado.Connecting:
			label = s.Snap.Place.City + "…"
		case mode == "location":
			label = strings.TrimSpace(flagText(s.Snap.Place.Code) + " " + s.Snap.Place.City)
		case s.Snap.Status == privado.Silent:
			label = "no answer"
		}
	}
	b := &v1.Node{Kind: v1.KindButton, ID: "bar", Name: name, Role: "button", Events: []v1.EventKind{v1.EventActivate},
		Children: []*v1.Node{{Kind: v1.KindIcon, Icon: icon, Tone: tone}}}
	if mode != "icon" && !barwidth.Compact(width) {
		if width <= 0 {
			width = barwidth.StandardWidth
		}
		t := text(label, v1.ToneNormal)
		t.MaxWidth = min(width, barwidth.StandardWidth) - 36
		b.Children = append(b.Children, t)
	}
	return row(0, b)
}

func Tooltip(s State) *v1.Node {
	_, _, word := look(s)
	n := column(2, bold("PrivadoVPN · "+word))
	if s.Snap.Status == privado.Off {
		return n
	}
	n.Children = append(n.Children, text(title(s.Snap.Place), v1.ToneNormal))
	if s.Snap.Address != "" {
		n.Children = append(n.Children, text(s.Snap.Address, v1.ToneSubtle))
	}
	if s.Down != "" {
		n.Children = append(n.Children, text("Down "+s.Down+" · Up "+s.Up, v1.ToneSubtle))
	}
	return n
}

// Panel is the server browser, or the sign-in form when a login is needed.
func Panel(s State) *v1.Node {
	root := column(gap, header(s))
	root.Padding = pagePad
	height := bodyH - headerH - gap
	if s.Notice != "" {
		n := caption(s.Notice, v1.ToneError)
		n.Height = 16
		root.Children = append(root.Children, n)
		height -= 16 + gap
	}
	switch {
	case s.Unavailable:
		root.Children = append(root.Children, message("NetworkManager isn’t available", "PrivadoVPN connects through it.", "reload"))
	case s.SignIn != nil:
		root.Children = append(root.Children, signIn(s))
	case len(s.Snap.Countries) > 0:
		root.Children = append(root.Children, search(s), locations(s, height-control-gap))
	case s.Snap.ListErr != nil:
		root.Children = append(root.Children, message("Couldn’t load locations", "Check your connection. The switch above still works.", "reload"))
	default:
		root.Children = append(root.Children, message("Loading locations…", "privadovpn.com", ""))
	}
	return root
}

func message(head, detail, action string) *v1.Node {
	n := card(bold(head), caption(detail, v1.ToneSubtle))
	if action != "" {
		n.Children = append(n.Children, row(0, button(action, "Try again", "Try again", "chip", 96, buttonH)))
	}
	return n
}

func header(s State) *v1.Node {
	icon, tone, _ := look(s)
	lead := &v1.Node{Kind: v1.KindColumn, Width: flagW, Children: []*v1.Node{{Kind: v1.KindIcon, Icon: icon, IconSize: 28, Tone: tone, CenterX: true}}}
	head, detail := "VPN is off", "Not used yet"
	if s.Snap.Last.City != "" {
		detail = "Last used " + s.Snap.Last.City
	}
	place, up := s.Snap.Place, s.Snap.Up
	switch s.Snap.Status {
	case privado.Connected:
		lead, head, detail = flag(place.Code), title(place), "Connected"
	case privado.Silent:
		lead, head, detail = flag(place.Code), place.City+" isn’t answering", "Traffic is held, not sent unprotected"
	case privado.Connecting:
		lead, head, detail = flag(place.Code), "Connecting to "+place.City, "Waiting for a reply"
		if up.City != "" {
			lead, head, detail = flag(up.Code), "Switching to "+place.City, "Still on "+up.City+" until it answers"
		}
	}
	t := &v1.Node{Kind: v1.KindText, Text: head, Size: "title", Bold: true, MaxWidth: content - 2*gap - flagW - switchW - 2*gap}
	top := &v1.Node{Kind: v1.KindRow, Gap: gap, Height: 40, PinEnd: true, Children: []*v1.Node{
		row(gap, lead, column(2, t, caption(detail, v1.ToneSubtle))),
		power(s.Snap.Status != privado.Off, s.Unavailable),
	}}
	figure := func(label, value string) *v1.Node {
		if value == "" {
			value = "—"
		}
		return &v1.Node{Kind: v1.KindColumn, Gap: 2, Width: (content - 4*gap) / 3, Children: []*v1.Node{
			caption(label, v1.ToneSubtle), {Kind: v1.KindText, Text: value, Size: "label", Tabular: true},
		}}
	}
	n := card(top, &v1.Node{Kind: v1.KindSeparator},
		&v1.Node{Kind: v1.KindRow, Gap: gap, Height: 34, Children: []*v1.Node{figure("VPN address", s.Snap.Address), figure("Down", s.Down), figure("Up", s.Up)}})
	n.Height = headerH
	return n
}

const switchW, switchH = 44, 24

// power is a switch, which the protocol has no kind for. Its knob is a filled
// circle at the end that says the state, in the colour that fill's text takes.
func power(on, disabled bool) *v1.Node {
	const pad, knob = 2, switchH - 4
	fill, state := "chip", "off"
	dot := row(0, &v1.Node{Kind: v1.KindIcon, Icon: "record", IconSize: knob})
	if on {
		fill, state = "accent", "on"
		before := &v1.Node{Kind: v1.KindColumn, Width: switchW - 2*pad - knob, Height: 1}
		dot.Children = append([]*v1.Node{before}, dot.Children...)
	}
	b := button("power", "", "PrivadoVPN, "+state, fill, switchW, switchH)
	b.Role, b.Shape, b.Padding, b.Disabled = "switch", "stadium", pad, disabled
	b.Children = []*v1.Node{dot}
	return sized(switchW, switchH+8, column(0, &v1.Node{Kind: v1.KindColumn, Height: 8}, b))
}

func search(s State) *v1.Node {
	const leastW = 104
	field := &v1.Node{Kind: v1.KindTextInput, ID: "search", Key: "search", Name: "Search", Role: "textbox", Text: s.Query, Reseed: s.SearchSeed,
		Placeholder: "Search country or city", Width: content - gap - leastW, Height: control, Events: []v1.EventKind{v1.EventChange, v1.EventSubmit}}
	least := button("least-busy", "Least busy", "Connect to the least busy location", "chip", leastW, control)
	least.Disabled = s.Snap.Status == privado.Connecting
	return &v1.Node{Kind: v1.KindRow, Gap: gap, Height: control, Children: []*v1.Node{field, least}}
}

// locations lists the connected country first, then one that is connecting or
// has failed, then the rest by name.
func locations(s State, height int) *v1.Node {
	query := strings.ToLower(strings.TrimSpace(s.Query))
	matches := func(name string) bool { return strings.Contains(strings.ToLower(name), query) }
	rank := func(c privado.Country) int {
		_, failed := s.Failures[c.Name]
		switch {
		case c.Name == s.Snap.Up.Country:
			return 0
		case s.Snap.Status == privado.Connecting && c.Name == s.Snap.Place.Country:
			return 1
		case failed:
			return 2
		}
		return 3
	}
	countries := slices.Clone(s.Snap.Countries)
	slices.SortStableFunc(countries, func(a, b privado.Country) int { return rank(a) - rank(b) })

	list := &v1.Node{Kind: v1.KindList, ID: "locations", Height: height, Gap: 4}
	for _, c := range countries {
		var cities []privado.City
		for _, city := range c.Cities {
			if query != "" && matches(city.Name) {
				cities = append(cities, city)
			}
		}
		found := len(cities) > 0
		if !found && !matches(c.Name) {
			continue
		}
		many := len(c.Cities) > 1
		if !found && many && s.Expanded == c.Name {
			cities = c.Cities
		}
		list.Children = append(list.Children, countryRow(s, c, many && !found, len(cities) > 0))
		if many {
			for _, city := range cities {
				list.Children = append(list.Children, cityRow(s, c, city))
			}
		}
	}
	if len(list.Children) == 0 {
		list.Children = []*v1.Node{message("No country or city matches that", "Try a different spelling.", "")}
	}
	if len(list.Children) > maxRows {
		list.Children = append(list.Children[:maxRows], caption("Keep typing to narrow the list", v1.ToneSubtle))
	}
	return list
}

func busy(what string, load int) string { return fmt.Sprintf("%s · %d%% busy", what, load) }

func connect(s State, id, place string, failed bool) *v1.Node {
	label, fill := "Connect", "accent"
	if failed {
		label = "Retry"
	}
	b := button(id, label, label+" "+place, fill, connectW, buttonH)
	b.Disabled = s.Snap.Status == privado.Connecting
	return b
}

func check() *v1.Node {
	n := sized(connectW, buttonH, &v1.Node{Kind: v1.KindIcon, Icon: "check", IconSize: 20, Tone: v1.ToneAccent, CenterX: true, Name: "Connected"})
	n.Padding = (buttonH - 20) / 2
	return n
}

func countryRow(s State, c privado.Country, expander, open bool) *v1.Node {
	best := leastBusy(privado.CountryServers(c))
	detail, tone := busy(best.City, best.Load), v1.ToneSubtle
	if len(c.Cities) > 1 {
		detail = busy(fmt.Sprintf("%d cities", len(c.Cities)), best.Load)
	}
	failure, failed := s.Failures[c.Name]
	if failed {
		detail, tone = failure.City+" · "+Reason(failure.Err), v1.ToneError
	}
	action := connect(s, "country:"+c.Name, c.Name, failed)
	switch {
	case s.Snap.Status == privado.Connecting && c.Name == s.Snap.Place.Country:
		detail, tone = s.Snap.Place.City+" · connecting", v1.ToneSubtle
		action = button("cancel", "Cancel", "Cancel connecting", "chip", connectW, buttonH)
	case c.Name == s.Snap.Up.Country:
		if !failed {
			detail = busy(s.Snap.Up.City, cityLoad(c, s.Snap.Up.City))
		}
		action = check()
	}
	width := connectW
	trailing := row(gap, action)
	if expander {
		icon, name := "chevron_right", "Show cities in "+c.Name
		if open {
			icon, name = "expand_more", "Hide cities in "+c.Name
		}
		b := button("expand:"+c.Name, "", name, "", buttonH, buttonH)
		b.Icon = icon
		trailing.Children = []*v1.Node{b, action}
		width += buttonH + gap
	}
	return listRow("country:"+c.Name, "card", flag(c.Code), c.Name, detail, tone, trailing, width)
}

func cityRow(s State, c privado.Country, city privado.City) *v1.Node {
	servers := "1 server"
	if n := len(city.Servers); n != 1 {
		servers = fmt.Sprintf("%d servers", n)
	}
	detail, tone := busy(servers, leastBusy(city.Servers).Load), v1.ToneSubtle
	failure, failed := s.Failures[c.Name]
	if failed = failed && failure.City == city.Name; failed {
		detail, tone = Reason(failure.Err), v1.ToneError
	}
	id := "city:" + c.Name + "|" + city.Name
	action := connect(s, id, city.Name, failed)
	if s.Snap.Up.Country == c.Name && s.Snap.Up.City == city.Name {
		action = check()
	}
	return listRow(id, "", &v1.Node{Kind: v1.KindColumn, Width: flagW, Height: 1}, city.Name, detail, tone, action, connectW)
}

func listRow(key, fill string, lead *v1.Node, name, detail string, tone v1.Tone, trailing *v1.Node, trailingW int) *v1.Node {
	room := rowW - 2*gap - flagW - trailingW - 2*gap
	head, sub := bold(name), caption(detail, tone)
	head.MaxWidth, sub.MaxWidth = room, room
	// The two lines are 38 high and the button 30, and a row aligns to the top.
	const pad, inner = 5, rowH - 2*5
	end := sized(trailingW, inner, trailing)
	end.Padding = (inner - buttonH) / 2
	end.Width += 2 * end.Padding
	lead = column(0, &v1.Node{Kind: v1.KindColumn, Height: 3, Width: flagW}, lead)
	return &v1.Node{Kind: v1.KindRow, Key: key, Children: []*v1.Node{
		{Kind: v1.KindColumn, Fill: fill, Shape: "small", Width: rowW, Height: rowH, Padding: pad, Children: []*v1.Node{
			{Kind: v1.KindRow, Gap: gap, PinEnd: true, Height: inner, Children: []*v1.Node{
				row(gap, lead, column(2, head, sub)), end,
			}},
		}},
	}}
}

func leastBusy(servers []privado.Server) (best privado.Server) {
	for i, s := range servers {
		if i == 0 || s.Load < best.Load {
			best = s
		}
	}
	return best
}

func cityLoad(c privado.Country, name string) int {
	for _, city := range c.Cities {
		if city.Name == name {
			return leastBusy(city.Servers).Load
		}
	}
	return 0
}

// Reason is an error in words that fit a row. An error it does not know may
// hold anything, so its text is not shown.
func Reason(err error) string {
	switch {
	case errors.Is(err, privado.ErrLoginRefused):
		return "login refused"
	case errors.Is(err, privado.ErrKeyUnavailable):
		return "couldn’t get a key"
	case errors.Is(err, privado.ErrNoAnswer):
		return "didn’t answer"
	case errors.Is(err, privado.ErrTunnelInWay):
		return "turn off the current VPN first"
	case errors.Is(err, privado.ErrKeyringLocked):
		return "keyring is locked"
	}
	return "couldn’t connect"
}

func signIn(s State) *v1.Node {
	const width = content - 2*gap
	field := func(id, label, value string, masked bool) *v1.Node {
		return column(4, caption(label, v1.ToneNormal), &v1.Node{Kind: v1.KindTextInput, ID: id, Key: id, Name: label, Role: "textbox", Text: value,
			Placeholder: " ", Masked: masked, SubmitOnEnter: true, Reseed: s.LoginSeed, Width: width, Height: control,
			Events: []v1.EventKind{v1.EventChange, v1.EventSubmit}})
	}
	head := &v1.Node{Kind: v1.KindText, Text: "Sign in to connect to " + s.SignIn.City, Size: "title", Bold: true, MaxWidth: width}
	return card(
		column(2, head, caption("Your PrivadoVPN login, not the SOCKS5 one", v1.ToneSubtle)),
		field("username", "Username", s.Username, false),
		field("password", "Password", "", true),
		column(2, caption("Saved in your desktop keyring. Only used to get a key", v1.ToneSubtle), caption("from servers you connect to.", v1.ToneSubtle)),
		&v1.Node{Kind: v1.KindRow, Gap: gap, PinEnd: true, Height: control, Children: []*v1.Node{
			button("sign-in-cancel", "Cancel", "Cancel", "chip", 84, control),
			button("sign-in", "Sign in and connect", "Sign in and connect", "accent", 168, control),
		}},
	)
}

// Speed is bytes a second in words, like "1.2 MB/s".
func Speed(bps float64) string {
	switch {
	case bps >= 1e6:
		return fmt.Sprintf("%.1f MB/s", bps/1e6)
	case bps >= 1e3:
		return fmt.Sprintf("%.0f KB/s", bps/1e3)
	}
	return fmt.Sprintf("%.0f B/s", bps)
}
