package privadovpn

import (
	"os"
	"testing"

	"github.com/Nomadcxx/sysc-plugins/internal/capture"
	"github.com/Nomadcxx/sysc-shell/vpn/privado"
)

// TestCapturePanel writes plugins/privadovpn/screenshot.png when CAPTURE=1.
// CAPTURE_STATE picks another state to look at.
func TestCapturePanel(t *testing.T) {
	s := on()
	s.Snap.Countries = []privado.Country{
		country("Argentina", "AR", city("Argentina", "Buenos Aires", "eze-001", 24)),
		australia,
		country("Austria", "AT", city("Austria", "Vienna", "vie-001", 17)),
		country("Canada", "CA", city("Canada", "Montreal", "yul-001", 31), city("Canada", "Toronto", "yyz-001", 22), city("Canada", "Vancouver", "yvr-001", 28)),
		country("Japan", "JP", city("Japan", "Tokyo", "nrt-001", 12)),
		zealand,
		sweden,
	}
	s.Expanded = "Canada"
	switch os.Getenv("CAPTURE_STATE") {
	case "off":
		s.Snap.Status, s.Snap.Up, s.Snap.Address, s.Down, s.Up, s.Expanded = privado.Off, privado.Place{}, "", "", "", ""
	case "switching":
		s.Snap.Status, s.Snap.Place, s.Expanded = privado.Connecting, stockholm, "Australia"
		s.Failures = map[string]Failure{"Japan": {City: "Tokyo", Err: privado.ErrNoAnswer}}
	case "signin":
		target := sweden.Cities[0].Servers[0]
		s.SignIn, s.Notice = &target, "Enter your username and password."
	case "loading":
		s = State{}
	}
	capture.Panel(t, "privadovpn", Panel(s))
}
