package main

import (
	"slices"
	"strconv"
	"strings"
)

// syncShared brings each pane's shared checkout badge up to date: where
// else in the window an agent works in the same git checkout.
func (a *App) syncShared() {
	for _, p := range a.panes {
		if p == nil || p.removeOnce || p.tab == nil {
			continue
		}
		if text := a.sharedWith(p); text != p.shared {
			p.shared = text
			p.syncBadges()
		}
	}
}

// sharedWith is the shared checkout badge's text for p (badges.Input.Shared).
func (a *App) sharedWith(p *Pane) string {
	st := p.status()
	if st.Agent == "" || st.Checkout == "" {
		return ""
	}
	here, tabs := false, []string(nil)
	for i, t := range a.tabs {
		for _, q := range t.panes() {
			if q == p || q.removeOnce {
				continue
			}
			if other := q.status(); !st.SharesCheckout(&other) {
				continue
			}
			if t == p.tab {
				here = true
			} else if n := strconv.Itoa(i + 1); !slices.Contains(tabs, n) {
				tabs = append(tabs, n)
			}
		}
	}
	var parts []string
	if here {
		parts = append(parts, "this tab")
	}
	switch len(tabs) {
	case 0:
	case 1:
		parts = append(parts, "tab "+tabs[0])
	default:
		parts = append(parts, "tabs "+strings.Join(tabs, ", "))
	}
	return strings.Join(parts, ", ")
}
