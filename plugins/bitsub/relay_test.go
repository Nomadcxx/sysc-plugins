package bitsub

import (
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-plugins/plugins/bitsub/subs"
)

func TestFreshWindowAndOrder(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ns := []subs.Notification{
		{Seq: 7, SubscriptionID: "a", IssuedAt: now.Add(-time.Hour)},
		{Seq: 5, SubscriptionID: "a", IssuedAt: now.Add(-2 * time.Hour)},
		{Seq: 4, SubscriptionID: "a", IssuedAt: now.Add(-time.Minute)},    // already shown
		{Seq: 6, SubscriptionID: "a", IssuedAt: now.Add(-13 * time.Hour)}, // too old
		{Seq: 8, SubscriptionID: "a", IssuedAt: now.Add(-12 * time.Hour)}, // exactly 12h: still fresh
	}
	items := []subs.Item{{ID: "a", Intent: subs.Keep}}
	got := Fresh(ns, items, 4, now)
	var seqs []int64
	for _, n := range got {
		seqs = append(seqs, n.Seq)
	}
	if len(seqs) != 3 || seqs[0] != 5 || seqs[1] != 7 || seqs[2] != 8 {
		t.Fatalf("%v", seqs)
	}
	if len(Fresh(nil, items, 0, now)) != 0 {
		t.Fatal("nil")
	}
}

// A reminder whose question was answered while the plugin was away, or whose
// subscription has left the list, is not shown on reconnect (spec §7).
func TestFreshDropsSettledReminders(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ask := func(id string) []subs.Action {
		return []subs.Action{{Key: "keep:" + id, Label: "Keep"}, {Key: "cancel:" + id, Label: "Cancel"}}
	}
	done := func(id string) []subs.Action { return []subs.Action{{Key: "done:" + id, Label: "I've cancelled it"}} }
	items := []subs.Item{{ID: "u", Intent: subs.Undecided}, {ID: "k", Intent: subs.Keep}, {ID: "c", Intent: subs.Cancel}}
	ns := []subs.Notification{
		{Seq: 1, SubscriptionID: "u", Actions: ask("u")},       // still undecided: shown
		{Seq: 2, SubscriptionID: "k", Actions: ask("k")},       // kept since: dropped
		{Seq: 3, SubscriptionID: "c", Actions: done("c")},      // still cancelling: shown
		{Seq: 4, SubscriptionID: "u", Actions: done("u")},      // cancel was undone: dropped
		{Seq: 5, SubscriptionID: "gone", Actions: ask("gone")}, // deleted or confirmed cancelled: dropped
		{Seq: 6, SubscriptionID: "k"},                          // a keep reminder, item still listed: shown
	}
	for i := range ns {
		ns[i].IssuedAt = now.Add(-time.Hour)
	}
	var seqs []int64
	for _, n := range Fresh(ns, items, 0, now) {
		seqs = append(seqs, n.Seq)
	}
	if len(seqs) != 3 || seqs[0] != 1 || seqs[1] != 3 || seqs[2] != 6 {
		t.Fatalf("shown %v, want [1 3 6]", seqs)
	}
}
