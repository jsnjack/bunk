package main

// Agent tabs (docs/gui.md, Agent tabs): an agent asks its window for tabs
// with "bunk-gui tab", which files a request beside the jobs
// (internal/jobs, tabs.go). The window that issued the request's token
// lists the tabs in a banner, and opens them, after the asking pane's tab
// and without taking the focus, only when the user chooses Open: the tabs
// run outside the agent's sandbox with the user's rights. Each tab starts
// the user's shell in its directory and types the line that runs its
// command through a launch file, as session restore does, so no shell
// text is ever built from the request. "bunk-gui tab --wait" waits until
// the tabs a pane's requests opened have finished.

import (
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"

	"bunk/internal/jobs"
	"bunk/internal/restore"
	"bunk/internal/session"
)

const (
	// tabSettle is how long a tab's agent must stay done, failed or idle
	// before a wait counts it as finished, so a pause between two steps
	// does not end the wait.
	tabSettle = 3 * time.Second
	// bannerTabs is how many tabs the banner lists; its tooltip lists all.
	bannerTabs = 8
)

// tabAsk holds the window's tab requests.
type tabAsk struct {
	banner  *banner
	pending []*tabRequest // waiting for the user, the one shown first
	// opened lists the tabs each pane's requests opened, by the pane's
	// token, for its waits.
	opened map[string][]*agentTab
	waits  []*tabWait
	tick   coreglib.SourceHandle // checks the waits; 0 when none run
}

// tabRequest is a request for tabs that waits for the user.
type tabRequest struct {
	dir    string
	req    jobs.Request
	owner  *Pane // the asking pane
	expire coreglib.SourceHandle
}

// agentTab is a tab a request opened.
type agentTab struct {
	pane      *Pane // the pane it opened with
	name, dir string
	typed     time.Time // when its command line was typed; zero before
	sawAgent  bool      // an agent has run in it
	sawWork   bool      // the agent has worked or asked
	state     string    // its last state (agentTabState)
	since     time.Time // when state last changed
}

// tabWait is a "bunk-gui tab --wait" that waits for its pane's tabs.
type tabWait struct {
	dir      string
	token    string
	deadline time.Time // zero without a timeout
}

// takeRequest takes the request in dir when one of this window's panes
// filed it: for tabs here, for the window's agents or a message to one in
// agentpeers.go.
func (a *App) takeRequest(dir string) {
	if a.finished || a.requestsTaken[dir] || slices.ContainsFunc(a.tabAsk.pending, func(r *tabRequest) bool { return r.dir == dir }) ||
		slices.ContainsFunc(a.tabAsk.waits, func(w *tabWait) bool { return w.dir == dir }) {
		return // seen already
	}
	req, err := jobs.OpenRequest(a.jobsRoot, dir)
	if err != nil {
		slog.Debug("tab request: refused", "dir", dir, "err", err)
		return
	}
	owner := a.paneByToken(req.Token)
	if owner == nil {
		return // another window's
	}
	if err := jobs.MarkSeen(dir); err != nil {
		slog.Warn("tab request", "dir", dir, "err", err)
		return
	}
	if a.requestsTaken == nil {
		a.requestsTaken = map[string]bool{}
	}
	a.requestsTaken[dir] = true
	switch {
	case req.Peers:
		a.replyPeers(dir, owner)
		return
	case req.Tell != nil:
		a.takeMessage(dir, req.Tell, owner)
		return
	}
	if req.Wait {
		a.addTabWait(dir, req)
		return
	}
	for _, t := range req.Tabs {
		if fi, err := os.Stat(t.Dir); err != nil || !fi.IsDir() {
			a.replyTabs(dir, jobs.Reply{Answer: jobs.AnswerRefused, Reason: t.Dir + ": no such directory"})
			return
		}
	}
	slog.Debug("tab request", "pane", owner.id, "tabs", len(req.Tabs))
	for _, r := range slices.Clone(a.tabAsk.pending) {
		if r.req.Token == req.Token {
			a.answerTabRequest(r, jobs.Reply{Answer: jobs.AnswerReplaced})
		}
	}
	r := &tabRequest{dir: dir, req: req, owner: owner}
	r.expire = coreglib.TimeoutSecondsAdd(uint(jobs.AnswerWithin/time.Second), func() bool {
		r.expire = 0
		a.answerTabRequest(r, jobs.Reply{Answer: jobs.AnswerExpired})
		return false
	})
	a.tabAsk.pending = append(a.tabAsk.pending, r)
	a.showTabRequest()
}

// replyTabs answers the request in dir.
func (a *App) replyTabs(dir string, reply jobs.Reply) {
	if err := jobs.SendReply(a.jobsRoot, dir, reply); err != nil {
		slog.Debug("tab request: no reply", "dir", dir, "err", err)
	}
}

// answerTabRequest answers r and shows the next request, if any.
func (a *App) answerTabRequest(r *tabRequest, reply jobs.Reply) {
	slog.Debug("tab request answered", "pane", r.owner.id, "answer", reply.Answer)
	a.replyTabs(r.dir, reply)
	a.dropTabRequest(r)
}

// dropTabRequest forgets r and shows the next request, if any.
func (a *App) dropTabRequest(r *tabRequest) {
	if r.expire != 0 {
		coreglib.SourceRemove(r.expire)
		r.expire = 0
	}
	a.tabAsk.pending = slices.DeleteFunc(a.tabAsk.pending, func(x *tabRequest) bool { return x == r })
	a.showTabRequest()
}

// showTabRequest shows the first waiting request in the banner, or hides
// the banner.
func (a *App) showTabRequest() {
	b := a.tabAsk.banner
	if b == nil {
		return
	}
	if len(a.tabAsk.pending) == 0 {
		b.hide()
		b.label.SetTooltipText("")
		return
	}
	text, all := a.tabRequestText(a.tabAsk.pending[0])
	b.show(text)
	b.label.SetTooltipText(all)
}

// tabRequestText is the banner's text for r, with at most bannerTabs of
// its tabs, and the list of all of them.
func (a *App) tabRequestText(r *tabRequest) (text, all string) {
	st := r.owner.status()
	who := st.Agent
	if who == "" {
		who = st.Process
	}
	if who == "" {
		who = "A program"
	}
	n := len(r.req.Tabs)
	tabs := "1 tab"
	if n != 1 {
		tabs = fmt.Sprintf("%d tabs", n)
	}
	head := fmt.Sprintf("%s in tab %d asks to open %s, outside its sandbox:", who, a.tabIndex(r.owner.tab)+1, tabs)
	lines := make([]string, n)
	for i, t := range r.req.Tabs {
		name := t.Name
		if name == "" {
			name = "(no name)"
		}
		lines[i] = fmt.Sprintf("%s — %s — %s", name, tildePath(t.Dir), restore.ShellQuote(t.Argv))
	}
	shown := lines[:min(n, bannerTabs)]
	text = head + "\n" + strings.Join(shown, "\n")
	if n > bannerTabs {
		text += fmt.Sprintf("\nand %d more (hover to list them)", n-bannerTabs)
	}
	return text, strings.Join(lines, "\n")
}

// acceptTabRequest opens the tabs of the request the banner shows.
func (a *App) acceptTabRequest() {
	if len(a.tabAsk.pending) == 0 {
		return
	}
	r := a.tabAsk.pending[0]
	if r.owner.removeOnce || !jobs.Pending(r.dir) {
		a.dropTabRequest(r)
		a.toast("The request for tabs was withdrawn")
		return
	}
	after, opened := r.owner.tab, 0
	for _, spec := range r.req.Tabs {
		if t := a.openAgentTab(after, spec, r.req.Token); t != nil {
			after, opened = t, opened+1
		}
	}
	if opened == 0 {
		a.answerTabRequest(r, jobs.Reply{Answer: jobs.AnswerRefused, Reason: "no tab could start"})
	} else {
		a.answerTabRequest(r, jobs.Reply{Answer: jobs.AnswerOpened, Opened: opened})
	}
	a.refocusActive()
}

// denyTabRequest declines the request the banner shows.
func (a *App) denyTabRequest() {
	if len(a.tabAsk.pending) > 0 {
		a.answerTabRequest(a.tabAsk.pending[0], jobs.Reply{Answer: jobs.AnswerDenied})
	}
	a.refocusActive()
}

// refocusActive gives the keyboard back to the selected tab's pane after a
// banner's button.
func (a *App) refocusActive() {
	if p := a.activePane(); p != nil {
		p.widget.GrabFocus()
	}
}

// openAgentTab opens a tab for spec after the tab after, without selecting
// it: the user's shell in spec.Dir, which runs spec's command once it is
// ready. token names the asking pane.
func (a *App) openAgentTab(after *Tab, spec jobs.TabSpec, token string) *Tab {
	line := resumeLine(&restore.Resume{Argv: spec.Argv, Cwd: spec.Dir, CwdReported: true})
	if line == "" {
		slog.Warn("tab request: cannot start", "argv", spec.Argv)
		return nil
	}
	t := a.newTabShell()
	cols, rows := a.initCols, a.initRows
	if cur := a.activePane(); cur != nil && cur.cols > 1 {
		cols, rows = cur.cols, cur.rows
	}
	p := a.newPane(t, nil, spec.Dir, cols, rows)
	if p == nil {
		return nil
	}
	t.id, t.root, t.focus = p.id, &node{pane: p}, p
	t.holder.Append(p.frame)
	i := a.tabIndex(after) + 1
	if i == 0 {
		i = len(a.tabs)
	}
	a.tabs = slices.Insert(a.tabs, i, t)
	a.stack.AddChild(t.page)
	at := &agentTab{pane: p, name: spec.Name, dir: spec.Dir}
	p.agentTab = at
	if a.tabAsk.opened == nil {
		a.tabAsk.opened = map[string][]*agentTab{}
	}
	a.tabAsk.opened[token] = append(a.tabAsk.opened[token], at)
	a.setTabName(t, spec.Name)
	a.typeWhenReady(p, line+"\r")
	a.refreshChrome()
	slog.Debug("agent tab", "tab", t.id, "name", spec.Name, "dir", spec.Dir)
	return t
}

// addTabWait answers a wait once its pane's tabs have finished.
func (a *App) addTabWait(dir string, req jobs.Request) {
	if len(a.tabAsk.opened[req.Token]) == 0 {
		a.replyTabs(dir, jobs.Reply{Answer: jobs.AnswerNoTabs})
		return
	}
	w := &tabWait{dir: dir, token: req.Token}
	if req.Timeout > 0 {
		w.deadline = time.Now().Add(req.Timeout)
	}
	a.tabAsk.waits = append(a.tabAsk.waits, w)
	a.checkTabWaits()
	if a.tabAsk.tick == 0 && len(a.tabAsk.waits) > 0 {
		a.tabAsk.tick = coreglib.TimeoutAdd(500, func() bool {
			a.checkTabWaits()
			if len(a.tabAsk.waits) == 0 {
				a.tabAsk.tick = 0
				return false
			}
			return true
		})
	}
}

// checkTabWaits answers the waits whose tabs have all finished, or whose
// timeout has passed, and forgets those their caller withdrew.
func (a *App) checkTabWaits() {
	now := time.Now()
	a.tabAsk.waits = slices.DeleteFunc(a.tabAsk.waits, func(w *tabWait) bool {
		if !jobs.Pending(w.dir) {
			return true
		}
		tabs := a.tabAsk.opened[w.token]
		states, all := make([]jobs.TabState, len(tabs)), true
		for i, t := range tabs {
			s, done := a.agentTabState(t, now)
			states[i] = jobs.TabState{Name: t.name, Dir: t.dir, State: s}
			all = all && done
		}
		switch {
		case all:
			a.replyTabs(w.dir, jobs.Reply{Answer: jobs.AnswerFinished, Tabs: states})
		case !w.deadline.IsZero() && now.After(w.deadline):
			a.replyTabs(w.dir, jobs.Reply{Answer: jobs.AnswerTimeout, Tabs: states})
		default:
			return false
		}
		return true
	})
}

// noteAgentTab records what p's new status shows of the tab p opened
// with, when a request opened it.
func (a *App) noteAgentTab(p *Pane) {
	t := p.agentTab
	if t == nil {
		return
	}
	if st := p.status(); st.Agent != "" {
		t.sawAgent = true
		switch st.State {
		case session.AgentWorking, session.AgentNeedsYou, session.AgentDone, session.AgentFailed:
			t.sawWork = true
		}
	}
	a.agentTabState(t, time.Now())
}

// agentTabState is t's state for a wait's reply, and whether t has
// finished: its agent is done, failed or idle after working, or its
// command or agent ended, for tabSettle; or the tab is closed.
func (a *App) agentTabState(t *agentTab, now time.Time) (string, bool) {
	p := t.pane
	if p.removeOnce || a.tabIndex(p.tab) < 0 {
		return "closed", true
	}
	st := p.status()
	var s string
	switch {
	case st.Agent != "":
		switch st.State {
		case session.AgentNeedsYou:
			s = "needs you"
		case session.AgentDone:
			s = "done"
		case session.AgentFailed:
			s = "failed"
		case session.AgentIdle:
			s = "starting"
			if t.sawWork {
				s = "idle"
			}
		default:
			s = "working"
		}
	case t.sawAgent || p.exited:
		s = "exited" // the agent ended, and its shell is back
	case t.typed.IsZero():
		s = "starting"
	case !st.Running.Started.IsZero():
		s = "working"
	case st.Command.Ended.After(t.typed):
		s = "exited"
		if st.Command.Failed() {
			s = "failed"
		}
	default:
		s = "starting"
	}
	if s != t.state {
		t.state, t.since = s, now
	}
	switch s {
	case "done", "failed", "idle", "exited":
		return s, now.Sub(t.since) >= tabSettle
	}
	return s, false
}

// requestGone forgets the request in dir, whose caller removed it: it has
// its reply, or withdrew.
func (a *App) requestGone(dir string) {
	delete(a.requestsTaken, dir)
	a.messageGone(dir)
	for _, r := range a.tabAsk.pending {
		if r.dir == dir {
			slog.Debug("tab request withdrawn", "pane", r.owner.id)
			a.dropTabRequest(r)
			break
		}
	}
	a.tabAsk.waits = slices.DeleteFunc(a.tabAsk.waits, func(w *tabWait) bool { return w.dir == dir })
}

// tabAskPaneGone forgets the requests and the tabs of p, which closed:
// its callers end with it.
func (a *App) tabAskPaneGone(p *Pane) {
	if p.token == "" {
		return
	}
	for _, r := range slices.Clone(a.tabAsk.pending) {
		if r.owner == p {
			a.dropTabRequest(r)
		}
	}
	a.tabAsk.waits = slices.DeleteFunc(a.tabAsk.waits, func(w *tabWait) bool { return w.token == p.token })
	delete(a.tabAsk.opened, p.token)
}

// closeTabAsk answers the requests and waits the window still holds, as it
// closes.
func (a *App) closeTabAsk() {
	closed := jobs.Reply{Answer: jobs.AnswerRefused, Reason: "the window closed"}
	for _, r := range slices.Clone(a.tabAsk.pending) {
		a.answerTabRequest(r, closed)
	}
	for _, w := range a.tabAsk.waits {
		a.replyTabs(w.dir, closed)
	}
	a.tabAsk.waits = nil
}

// tabAskReport is the tab requests as --report shows them.
type tabAskReport struct {
	Banner  bool             `json:"banner"`
	Text    string           `json:"text"`
	Pending int              `json:"pending"`
	Waits   int              `json:"waits"`
	Opened  []agentTabReport `json:"opened"` // every pane's, in the order they opened
}

type agentTabReport struct {
	Tab   int    `json:"tab"` // 1-based index; 0 once closed
	Name  string `json:"name"`
	Dir   string `json:"dir"`
	State string `json:"state"`
}

func (a *App) tabAskReport() tabAskReport {
	r := tabAskReport{Banner: a.tabAsk.banner.shown(), Pending: len(a.tabAsk.pending), Waits: len(a.tabAsk.waits), Opened: []agentTabReport{}}
	if r.Banner && len(a.tabAsk.pending) > 0 {
		r.Text, _ = a.tabRequestText(a.tabAsk.pending[0])
	}
	var all []*agentTab
	for _, tabs := range a.tabAsk.opened {
		all = append(all, tabs...)
	}
	slices.SortFunc(all, func(x, y *agentTab) int { return x.pane.id - y.pane.id })
	now := time.Now()
	for _, t := range all {
		s, _ := a.agentTabState(t, now)
		r.Opened = append(r.Opened, agentTabReport{Tab: a.tabIndex(t.pane.tab) + 1, Name: t.name, Dir: t.dir, State: s})
	}
	return r
}
