package aiusage

import "strings"

// ErrSetup reports a missing credential. It is a distinct type, never a
// message to sniff: the taxonomy is structured, and every path the collector
// tried is carried so the setup card can name them.
type ErrSetup struct{ Tried []string }

const setupPrefix = "setup required: "

func (e *ErrSetup) Error() string {
	return setupPrefix + strings.Join(e.Tried, "; ")
}

// setupSources recovers the places a setup message names, for the card that
// lists them: a report carries the message, not the error value.
func setupSources(msg string) []string {
	list, ok := strings.CutPrefix(msg, setupPrefix)
	if !ok || list == "" {
		return nil
	}
	return strings.Split(list, "; ")
}
