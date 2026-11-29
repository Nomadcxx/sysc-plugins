package bitsub

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-plugins/plugins/bitsub/subs"
)

// FreshWindow: a notification older than this is not shown on reconnect.
const FreshWindow = 12 * time.Hour

// Fresh is the notifications newer than lastShown, issued within
// FreshWindow and still needing attention, in seq order. items is the
// snapshot's list, which holds only active subscriptions.
func Fresh(ns []subs.Notification, items []subs.Item, lastShown int64, now time.Time) []subs.Notification {
	var out []subs.Notification
	for _, n := range ns {
		if n.Seq > lastShown && now.Sub(n.IssuedAt) <= FreshWindow && needsAttention(n, items) {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, b subs.Notification) int { return cmp.Compare(a.Seq, b.Seq) })
	return out
}

// needsAttention reports whether the question a notification asks is still
// open: its subscription is still listed, a Keep/Cancel question is still
// undecided, and an "I've cancelled it" nag still has a cancel intent.
func needsAttention(n subs.Notification, items []subs.Item) bool {
	i := slices.IndexFunc(items, func(it subs.Item) bool { return it.ID == n.SubscriptionID })
	if i < 0 {
		return false
	}
	for _, a := range n.Actions {
		switch verb, _, _ := strings.Cut(a.Key, ":"); verb {
		case "keep", "cancel":
			return items[i].Intent == subs.Undecided
		case "done":
			return items[i].Intent == subs.Cancel
		}
	}
	return true
}
