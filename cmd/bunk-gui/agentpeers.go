package main

// Agent messages (docs/gui.md, Agent messages): "bunk-gui peers" lists the
// window's agents and "bunk-gui tell" sends one a message (internal/jobs,
// peers.go). The window delivers it through the receiving agent's own
// inbox (internal/inbox). A message can lead a less restricted agent to do
// what its sender's sandbox forbids, so the user allows each pair of
// agents to talk first, in a banner, and confirms again when they go on
// without the user. An agent without an inbox gets the message pasted into
// its prompt when the user says so, for the user to send.

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"

	"bunk/internal/badges"
	"bunk/internal/inbox"
	"bunk/internal/jobs"
	"bunk/internal/vt10x"
)

const (
	// talkLimit is how many messages two agents may exchange before the
	// user types to either of them or lets them go on: two agents that
	// answer each other would otherwise use tokens without end.
	talkLimit = 10
	// pendingMax is how many messages of one pane may wait for the user.
	pendingMax = 8
	// previewLines and previewRunes cap how much of a message the banner
	// shows; its tooltip shows tooltipRunes.
	previewLines = 6
	previewRunes = 400
	tooltipRunes = 3000
)

// peerAsk holds the window's agent messages.
type peerAsk struct {
	banner  *banner
	pending []*peerMessage // waiting for the user, the one shown first
	talks   map[[2]int]*peerTalk
	sent    []peerSent // for --report
}

// peerTalk is two panes whose agents the user lets talk, keyed by the
// panes' IDs, the lower first.
type peerTalk struct {
	agents [2]string // who ran there then: another agent asks again
	n      int       // messages since the user last typed to either
}

// peerQuestion is what a message waits for the user to say.
type peerQuestion uint8

const (
	askTalk  peerQuestion = iota // may these two talk?
	askGoOn                      // may they go on after talkLimit messages?
	askPaste                     // paste it into the agent's prompt?
)

// peerMessage is a message that waits for the user.
type peerMessage struct {
	dir      string
	text     string
	from, to *Pane
	question peerQuestion
	expire   coreglib.SourceHandle
}

// peerOf describes p for an agent in the pane asker.
func (a *App) peerOf(p, asker *Pane) jobs.Peer {
	st := p.status()
	who := st.Agent
	if who == "" {
		who = st.Process
	}
	if who == "" {
		who = "a program"
	}
	_, state, _, ok := badges.AgentLook(st.State)
	if !ok {
		state = "idle"
	}
	mine := asker.status()
	return jobs.Peer{ID: jobs.PeerID(p.id + 1), Tab: a.tabIndex(p.tab) + 1, Name: p.tab.name, Agent: who, State: state,
		Dir: tildePath(st.Cwd), Branch: st.Branch, Host: st.Host, Self: p == asker, Shared: p != asker && mine.SharesCheckout(&st)}
}

// peersOf lists the window's agents, tab by tab, for an agent in the pane
// asker, and their panes.
func (a *App) peersOf(asker *Pane) (peers []jobs.Peer, panes []*Pane) {
	for _, t := range a.tabs {
		for _, p := range t.panes() {
			if p.removeOnce || p.job != nil || p.status().Agent == "" {
				continue
			}
			peers, panes = append(peers, a.peerOf(p, asker)), append(panes, p)
		}
	}
	return peers, panes
}

// replyPeers answers "bunk-gui peers".
func (a *App) replyPeers(dir string, owner *Pane) {
	peers, _ := a.peersOf(owner)
	a.replyTabs(dir, jobs.Reply{Answer: jobs.AnswerPeers, Peers: peers})
}

// takeMessage delivers the message in dir from the pane owner, or asks the
// user about it first.
func (a *App) takeMessage(dir string, m *jobs.Message, owner *Pane) {
	refuse := func(reason string) {
		a.replyTabs(dir, jobs.Reply{Answer: jobs.AnswerRefused, Reason: reason})
	}
	peers, panes := a.peersOf(owner)
	i, err := jobs.FindPeer(peers, m.To)
	if err != nil {
		refuse(err.Error())
		return
	}
	waiting := 0
	for _, x := range a.peerAsk.pending {
		if x.from == owner {
			waiting++
		}
	}
	if waiting >= pendingMax {
		refuse(fmt.Sprintf("%d messages from this pane already wait for the user", waiting))
		return
	}
	a.routeMessage(&peerMessage{dir: dir, text: m.Text, from: owner, to: panes[i]})
}

// routeMessage sends m when its agents may talk, and asks the user
// otherwise.
func (a *App) routeMessage(m *peerMessage) {
	talk := a.talkOf(m.from, m.to)
	switch {
	case !inboxOf(m.to).Reachable():
		a.askToPaste(m)
	case talk == nil:
		a.askAbout(m, askTalk)
	case talk.n >= talkLimit:
		a.askAbout(m, askGoOn)
	default:
		talk.n++
		a.sendMessage(m)
	}
}

// talkKey is the key of p and q in peerAsk.talks, and the agents that run
// there now in its order.
func talkKey(p, q *Pane) ([2]int, [2]string) {
	if p.id > q.id {
		p, q = q, p
	}
	return [2]int{p.id, q.id}, [2]string{p.status().Agent, q.status().Agent}
}

// talkOf is the talk the user allowed between p's and q's agents, or nil.
func (a *App) talkOf(p, q *Pane) *peerTalk {
	key, agents := talkKey(p, q)
	if t := a.peerAsk.talks[key]; t != nil && t.agents == agents {
		return t
	}
	return nil
}

// inboxOf is where p's agent takes messages. A remote agent's inbox is out
// of reach, and the process ID of one in a container is another there.
func inboxOf(p *Pane) inbox.Target {
	st := p.status()
	t := inbox.Target{Agent: st.Agent}
	if st.Host != "" || p.s == nil {
		return t
	}
	t.Session = st.AgentSession
	if st.Container == "" {
		t.PID = p.s.ForegroundPID()
	}
	return t
}

// sendMessage delivers m. When the agent's CLI does not take it, the user
// may paste it instead.
func (a *App) sendMessage(m *peerMessage) {
	target, text := inboxOf(m.to), a.envelope(m)
	go func() {
		err := inbox.Send(context.Background(), target, text)
		coreglib.IdleAdd(func() {
			switch {
			case a.finished || !jobs.Pending(m.dir):
				return
			case err == nil:
				a.messageDone(m, jobs.AnswerSent)
			case m.to.removeOnce || m.from.removeOnce:
				a.replyTabs(m.dir, jobs.Reply{Answer: jobs.AnswerRefused, Reason: "the agent's pane closed"})
			default:
				slog.Info("agent message: not delivered", "agent", target.Agent, "pane", m.to.id, "err", err)
				a.askToPaste(m)
			}
		})
	}()
}

// envelope is m's text as its agent gets it.
func (a *App) envelope(m *peerMessage) string {
	return jobs.Envelope(a.peerOf(m.from, m.to), m.text)
}

// messageDone answers m's sender once its agent has the message.
func (a *App) messageDone(m *peerMessage, answer jobs.Answer) {
	slog.Debug("agent message", "from", m.from.id, "to", m.to.id, "answer", answer, "bytes", len(m.text))
	a.peerAsk.sent = append(a.peerAsk.sent, peerSent{From: m.from.id, To: m.to.id, Answer: string(answer)})
	a.replyTabs(m.dir, jobs.Reply{Answer: answer, Peers: []jobs.Peer{a.peerOf(m.to, m.from)}})
}

// bracketedPaste reports whether p's program takes a paste as one piece.
// Without it every line of a message would run as if the user had typed
// it.
func (p *Pane) bracketedPaste() bool {
	if p.s == nil {
		return false
	}
	p.s.Lock()
	defer p.s.Unlock()
	return p.s.Term.Mode()&vt10x.ModeSetPaste != 0
}

// askToPaste offers to paste m into its agent's prompt.
func (a *App) askToPaste(m *peerMessage) {
	if !m.to.bracketedPaste() {
		a.replyTabs(m.dir, jobs.Reply{Answer: jobs.AnswerRefused, Reason: m.to.status().Agent + " takes no messages"})
		return
	}
	a.askAbout(m, askPaste)
}

// askAbout shows m in the banner, after the messages that wait already.
func (a *App) askAbout(m *peerMessage, q peerQuestion) {
	m.question = q
	m.expire = coreglib.TimeoutSecondsAdd(uint(jobs.AnswerWithin/time.Second), func() bool {
		m.expire = 0
		a.answerMessage(m, jobs.Reply{Answer: jobs.AnswerExpired})
		return false
	})
	a.peerAsk.pending = append(a.peerAsk.pending, m)
	a.showMessage()
}

// answerMessage answers m's sender and forgets m.
func (a *App) answerMessage(m *peerMessage, reply jobs.Reply) {
	slog.Debug("agent message answered", "from", m.from.id, "to", m.to.id, "answer", reply.Answer)
	a.replyTabs(m.dir, reply)
	a.dropMessage(m)
}

// dropMessage forgets m and shows the next message, if any.
func (a *App) dropMessage(m *peerMessage) {
	if m.expire != 0 {
		coreglib.SourceRemove(m.expire)
		m.expire = 0
	}
	a.peerAsk.pending = slices.DeleteFunc(a.peerAsk.pending, func(x *peerMessage) bool { return x == m })
	a.showMessage()
}

// showMessage shows the first waiting message in the banner, or hides the
// banner.
func (a *App) showMessage() {
	b := a.peerAsk.banner
	if b == nil {
		return
	}
	if len(a.peerAsk.pending) == 0 {
		b.hide()
		b.label.SetTooltipText("")
		return
	}
	m := a.peerAsk.pending[0]
	text, button := a.messageText(m)
	b.accept.SetLabel(button)
	b.show(text)
	b.label.SetTooltipText(cutRunes(m.text, tooltipRunes))
}

// messageText is the banner's text for m and its accept button's label.
func (a *App) messageText(m *peerMessage) (text, button string) {
	at := func(p *Pane) string {
		return a.peerOf(p, p).Agent + " in tab " + strconv.Itoa(a.tabIndex(p.tab)+1)
	}
	from, to := at(m.from), at(m.to)
	switch m.question {
	case askGoOn:
		text, button = fmt.Sprintf("%s and %s have exchanged %d messages without you. The next one:", from, to, talkLimit), "Continue"
	case askPaste:
		text, button = fmt.Sprintf("%s has a message for %s, which bunk cannot deliver. Paste puts it into its prompt, for you to send:", from, to), "Paste"
	default:
		text, button = fmt.Sprintf("%s wants to send %s a message. Allow lets the two talk until one of them closes:", from, to), "Allow"
	}
	return text + "\n" + preview(m.text), button
}

// preview is the start of a message as the banner shows it: quoted line by
// line, so that no message passes for the banner's own words.
func preview(text string) string {
	text = strings.TrimSpace(text)
	short := text
	if lines := strings.Split(text, "\n"); len(lines) > previewLines {
		short = strings.Join(lines[:previewLines], "\n")
	}
	short = cutRunes(short, previewRunes)
	if short != text {
		short = strings.TrimSuffix(short, "…") + "… (hover to read on)"
	}
	return "> " + strings.ReplaceAll(short, "\n", "\n> ")
}

// cutRunes is s cut to at most n runes, with an ellipsis when it was
// longer.
func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// acceptMessage does what the banner's accept button says for the message
// it shows.
func (a *App) acceptMessage() {
	if len(a.peerAsk.pending) == 0 {
		return
	}
	m := a.peerAsk.pending[0]
	switch {
	case !jobs.Pending(m.dir):
		a.dropMessage(m)
		a.toast("The message was withdrawn")
	case m.to.status().Agent == "":
		a.answerMessage(m, jobs.Reply{Answer: jobs.AnswerRefused, Reason: "the agent has ended"})
	case m.question == askPaste:
		a.pasteMessage(m)
		return // the agent's pane has the focus, for the user to send it
	default:
		key, agents := talkKey(m.from, m.to)
		if a.peerAsk.talks == nil {
			a.peerAsk.talks = map[[2]int]*peerTalk{}
		}
		a.peerAsk.talks[key] = &peerTalk{agents: agents}
		// The answer holds for every message between the two.
		for _, x := range slices.Clone(a.peerAsk.pending) {
			if k, _ := talkKey(x.from, x.to); k == key && x.question != askPaste {
				a.dropMessage(x)
				a.routeMessage(x)
			}
		}
	}
	a.refocusActive()
}

// pasteMessage puts m into its agent's prompt and shows the pane.
func (a *App) pasteMessage(m *peerMessage) {
	if !m.to.bracketedPaste() {
		a.answerMessage(m, jobs.Reply{Answer: jobs.AnswerRefused, Reason: m.to.status().Agent + " takes no messages"})
		return
	}
	text := a.envelope(m)
	a.dropMessage(m)
	a.selectTab(m.to.tab)
	if m.to.tab.focus != m.to {
		m.to.widget.GrabFocus()
	}
	a.onPaneFocus(m.to)
	m.to.paste(text)
	a.messageDone(m, jobs.AnswerPasted)
}

// denyMessage declines the message the banner shows.
func (a *App) denyMessage() {
	if len(a.peerAsk.pending) > 0 {
		a.answerMessage(a.peerAsk.pending[0], jobs.Reply{Answer: jobs.AnswerDenied})
	}
	a.refocusActive()
}

// userTyped starts the count of p's talks again: the user is with one of
// the two agents.
func (a *App) userTyped(p *Pane) {
	for key, t := range a.peerAsk.talks {
		if key[0] == p.id || key[1] == p.id {
			t.n = 0
		}
	}
}

// messageGone forgets the message in dir, whose sender withdrew it.
func (a *App) messageGone(dir string) {
	for _, m := range a.peerAsk.pending {
		if m.dir == dir {
			a.dropMessage(m)
			return
		}
	}
}

// peerPaneGone forgets the talks of p, which closed, and the messages from
// it, and refuses those to it.
func (a *App) peerPaneGone(p *Pane) {
	for _, m := range slices.Clone(a.peerAsk.pending) {
		switch p {
		case m.from:
			a.dropMessage(m)
		case m.to:
			a.answerMessage(m, jobs.Reply{Answer: jobs.AnswerRefused, Reason: "the agent's pane closed"})
		}
	}
	for key := range a.peerAsk.talks {
		if key[0] == p.id || key[1] == p.id {
			delete(a.peerAsk.talks, key)
		}
	}
}

// closePeerAsk answers the messages that still wait as the window closes.
func (a *App) closePeerAsk() {
	for _, m := range slices.Clone(a.peerAsk.pending) {
		a.answerMessage(m, jobs.Reply{Answer: jobs.AnswerRefused, Reason: "the window closed"})
	}
}

// peerAskReport is the agent messages as --report shows them.
type peerAskReport struct {
	Banner  bool       `json:"banner"`
	Text    string     `json:"text"`
	Button  string     `json:"button"`
	Pending int        `json:"pending"`
	Sent    []peerSent `json:"sent"`
}

// peerSent is a message an agent got; From and To are pane IDs.
type peerSent struct {
	From   int    `json:"from"`
	To     int    `json:"to"`
	Answer string `json:"answer"` // "sent" or "pasted"
}

func (a *App) peerAskReport() peerAskReport {
	r := peerAskReport{Banner: a.peerAsk.banner.shown(), Pending: len(a.peerAsk.pending), Sent: append([]peerSent{}, a.peerAsk.sent...)}
	if r.Banner && len(a.peerAsk.pending) > 0 {
		r.Text, r.Button = a.messageText(a.peerAsk.pending[0])
	}
	return r
}
