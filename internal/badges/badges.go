// Package badges decides the status badges at the top right of a pane:
// which show, their order, their text and how they shrink to fit. Both
// front ends draw the Row that Layout returns, so a badge reads and fits
// the same in bunk's TUI and in bunk-gui. Each front end paints a badge
// by its Role, in the colours internal/theme gives the role.
package badges

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rivo/uniseg"

	"bunk/internal/session"
)

// Role is what a badge shows; each front end picks the badge's colours
// from it.
type Role uint8

// Badge roles. Each kind of badge has its own; the agent badge has one per
// state and the context badge one per colour it can take.
const (
	RoleNone       Role = iota
	RolePass            // keyboard passthrough
	RoleScroll          // lines scrolled back
	RoleWorking         // agent working
	RoleIdle            // agent idle
	RoleNeedsYou        // agent needs the user
	RoleDone            // agent reported a finished turn
	RoleFailed          // agent's command failed
	RoleSudo            // context: sudo or su in the foreground
	RoleSSH             // context: ssh in the foreground
	RoleContainer       // context: a container, no ssh, sudo or su
	RoleMosh            // context: mosh outside a container
	RoleZoom            // the pane is zoomed
	RoleFlash           // a short message, such as Copied
	RoleWhere           // where an agent or a full-screen program works
	RoleJobRunning      // a job the agent runs (Input.Jobs), running
	RoleJobNeeds        // a job waiting for input
	RoleJobDone         // a job that succeeded
	RoleJobFailed       // a job that failed
	RoleJobTray         // the jobs that do not fit, counted by state
	RoleShared          // another agent works in the agent's checkout
)

var roleNames = [...]string{
	RoleNone: "none", RolePass: "pass", RoleScroll: "scroll",
	RoleWorking: "agent-working", RoleIdle: "agent-idle", RoleNeedsYou: "agent-needs",
	RoleDone: "agent-done", RoleFailed: "agent-failed",
	RoleSudo: "sudo", RoleSSH: "ssh", RoleContainer: "container", RoleMosh: "mosh",
	RoleZoom: "zoom", RoleFlash: "flash", RoleWhere: "where",
	RoleJobRunning: "job-running", RoleJobNeeds: "job-needs", RoleJobDone: "job-done", RoleJobFailed: "job-failed",
	RoleJobTray: "job-tray", RoleShared: "shared",
}

// Roles lists every role a badge can have.
var Roles = []Role{RolePass, RoleScroll, RoleWorking, RoleIdle, RoleNeedsYou, RoleDone, RoleFailed,
	RoleSudo, RoleSSH, RoleContainer, RoleMosh, RoleZoom, RoleFlash, RoleWhere,
	RoleJobRunning, RoleJobNeeds, RoleJobDone, RoleJobFailed, RoleJobTray, RoleShared}

// String returns the role's name, such as "pass" or "agent-needs".
func (r Role) String() string {
	if int(r) < len(roleNames) {
		return roleNames[r]
	}
	return "role-" + strconv.Itoa(int(r))
}

// AgentState returns the agent state an agent badge's role shows; false
// for the other roles.
func (r Role) AgentState() (session.AgentState, bool) {
	switch r {
	case RoleWorking:
		return session.AgentWorking, true
	case RoleIdle:
		return session.AgentIdle, true
	case RoleNeedsYou:
		return session.AgentNeedsYou, true
	case RoleDone:
		return session.AgentDone, true
	case RoleFailed:
		return session.AgentFailed, true
	}
	return session.AgentNone, false
}

// CommandLook returns the dot and the label that show a command mark's
// state (alert.Mark), and the badge's role: an agent state's dot and
// colours, labelled "running", "done", "failed" and, for a command waiting
// for input, "needs you". ok is false for other states: no command badge.
// A job's badge looks different (JobLook).
func CommandLook(state session.AgentState) (dot, label string, role Role, ok bool) {
	switch state {
	case session.AgentWorking:
		dot, _, role, ok = AgentLook(state)
		return dot, "running", role, ok
	case session.AgentDone, session.AgentFailed, session.AgentNeedsYou:
		return AgentLook(state)
	}
	return "", "", RoleNone, false
}

// JobLook returns the dot and the label that show a job's state
// (Input.Jobs), and its badge's role. A job has roles of its own, so it
// never looks like its agent: running, done and failed jobs are coloured
// text on the pane's background, and only one waiting for input is
// filled, as an agent that needs you is. ok is false for other states.
func JobLook(state session.AgentState) (dot, label string, role Role, ok bool) {
	switch state {
	case session.AgentWorking:
		return "●", "running", RoleJobRunning, true
	case session.AgentNeedsYou:
		return "◐", "needs you", RoleJobNeeds, true
	case session.AgentDone:
		return "✓", "done", RoleJobDone, true
	case session.AgentFailed:
		return "✕", "failed", RoleJobFailed, true
	}
	return "", "", RoleNone, false
}

// AgentLook returns the dot and the label that show an agent state, and
// the agent badge's role. ok is false for AgentNone: no agent badge.
func AgentLook(state session.AgentState) (dot, label string, role Role, ok bool) {
	switch state {
	case session.AgentWorking:
		return "●", "working", RoleWorking, true
	case session.AgentIdle:
		return "○", "idle", RoleIdle, true
	case session.AgentNeedsYou:
		return "◐", "needs you", RoleNeedsYou, true
	case session.AgentDone:
		return "✓", "done", RoleDone, true
	case session.AgentFailed:
		return "✕", "failed", RoleFailed, true
	}
	return "", "", RoleNone, false
}

const (
	// Copied is the flash text after a copy.
	Copied = "COPIED"
	// FlashFor is how long a flash shows.
	FlashFor = 3 * time.Second

	// noticeSep joins the agent badge and its notice.
	noticeSep = " · "
	// minNoticeCells is the narrowest notice worth showing.
	minNoticeCells = 8
	// minWhereCells is the narrowest where badge text worth showing.
	minWhereCells = 8
	// noticeKeep is how much of the notice the jobs leave room for.
	noticeKeep = 24
)

// Input is the state of one pane that its badges show.
type Input struct {
	Passthrough  bool
	ScrollOffset int                // lines above the live view; 0 in the live view
	Agent        string             // agent name (session.Status.Agent)
	State        session.AgentState // AgentNone: no agent badge
	Notice       string             // the agent's latest notice
	Process      string             // foreground process name
	// ContainerType is "toolbox", "distrobox", "podman", "lxd" or "" outside
	// a container; ContainerID names the container.
	ContainerType, ContainerID string
	SSHHost                    string // ssh or mosh destination
	// CommandState is the shell's command mark when no agent runs
	// (alert.Mark): AgentWorking while a command runs long, AgentDone or
	// AgentFailed after one ended unwatched, AgentNone for no badge.
	// Command names the command; "" when unknown.
	CommandState session.AgentState
	Command      string
	Zoomed       bool
	Flash        string // a short message such as Copied; "" for none
	// Where names where the pane's program works (WhereOf); "" when
	// unknown. It shows while an agent runs or AltScreen is set.
	Where     string
	AltScreen bool // the program draws on the alternate screen (vim, btop)
	Width     int  // the pane's width in cells, its scrollbar column included
	// Jobs are commands the pane's agent runs that show no pane of their
	// own (bunk-gui's job panes), in the order they started: a badge
	// each after the context badge, or a count in the tray (Layout). An
	// entry with State AgentNone is empty.
	Jobs [MaxJobs]Job
	// Shared says where another agent works in the same git checkout as
	// the pane's, such as "tab 2" (session.Status.SharesCheckout); "" when
	// none does.
	Shared string
}

// MaxJobs is how many jobs a pane's badges count.
const MaxJobs = 8

// Job is a command an agent runs, as its badge shows it: its title and
// AgentWorking while it runs, AgentNeedsYou while it waits for input, then
// AgentDone or AgentFailed. Minutes is how long it has run, in whole
// minutes; a running job's badge shows it in place of "running".
type Job struct {
	State   session.AgentState
	Title   string
	Minutes int
}

// Badge is one badge as drawn. Text includes the padding spaces at both
// ends.
type Badge struct {
	Text string
	Role Role
	// Job is 1 + the index in Input.Jobs of the job a job badge shows; 0
	// for the other badges, the tray included.
	Job int
}

// Span is a run of a badge's text in one role's colours.
type Span struct {
	Text string
	Role Role
}

// Spans splits b into the runs a front end colours: the whole badge for
// most badges; for the tray, each count in its job state's colours and
// the rest in the tray's.
func (b Badge) Spans() []Span {
	if b.Role != RoleJobTray {
		return []Span{{b.Text, b.Role}}
	}
	var out []Span
	add := func(text string, role Role) {
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Text += text
			return
		}
		out = append(out, Span{text, role})
	}
	for rest := b.Text; rest != ""; {
		tok, after, cut := strings.Cut(rest, " ")
		role := RoleJobTray
		for _, st := range jobOrder {
			if dot, _, r, _ := JobLook(st); tok != "" && strings.HasPrefix(tok, dot) {
				role = r
			}
		}
		if tok != "" {
			add(tok, role)
		}
		if cut {
			add(" ", RoleJobTray)
		}
		rest = after
	}
	return out
}

// String is the badge's text, then its role and job when it has them,
// as test failures show it.
func (b Badge) String() string {
	s := b.Text + " " + b.Role.String()
	if b.Job > 0 {
		s += " job " + strconv.Itoa(b.Job)
	}
	return s
}

// Row is the badges of a pane that fit its width.
type Row struct {
	// Badges run right to left: Badges[0] touches the right edge, less
	// Inset.
	Badges []Badge
	// Inset is the cells left free at the right edge: the scrollbar column
	// while the pane is scrolled back.
	Inset int
}

// Cells returns the width of the badges in cells.
func (r Row) Cells() int {
	n := 0
	for _, b := range r.Badges {
		n += uniseg.StringWidth(b.Text)
	}
	return n
}

// candidate is a badge before fitting: its forms, widest first.
type candidate struct {
	forms []string
	role  Role
	job   int // Badge.Job
}

// Layout returns the badges of a pane in right-to-left order:
//
//	PASS              keyboard passthrough
//	-N                lines scrolled back
//	● claude working  the agent, its state, then its notice when there is room;
//	                  without an agent, a command mark: ● make running, ✓ make done
//	⬡ box · ⇄ host    container, ssh or mosh host, sudo or su
//	✕ lint ● tests 2m the jobs the agent runs without a pane of their own
//	●2 ✓1             the tray: the jobs that do not fit, counted by state
//	bunk ⎇ main       where an agent or a full-screen program works
//	ZOOM              the pane is zoomed
//	COPIED            a flash message
//	shared checkout · tab 2  another agent works in the same git checkout
//
// A badge that does not fit hides itself and every badge after it, except
// the where badge: it takes what room the others leave, cut to fit, and
// gives up alone. The agent badge drops the agent's name, then its label,
// before it gives up. The where badge, then the notice, take the room
// left over, up to two thirds of the row, so the pane's own top line stays
// partly visible. The shared checkout badge comes last of all: it shortens
// to leave the where badge whole and the notice up to noticeKeep cells, and
// shows only when every other badge does.
//
// Jobs fit as a group (layJobs): those waiting for input and those that
// failed come first, beside the agent and by name, then running jobs, then
// done ones; whatever does not fit is counted in the tray, so no job
// disappears. The jobs leave the notice up to noticeKeep cells before
// they show more than the tray, and they give that room up before a job
// that needs the user loses its title.
func Layout(in Input) Row {
	var cands []candidate
	add := func(role Role, forms ...string) {
		cands = append(cands, candidate{forms: forms, role: role})
	}
	if in.Passthrough {
		add(RolePass, " PASS ")
	}
	if in.ScrollOffset > 0 {
		add(RoleScroll, " -"+strconv.Itoa(in.ScrollOffset)+" ")
	}
	agentAt := -1
	if dot, label, role, ok := AgentLook(in.State); ok {
		agentAt = len(cands)
		add(role,
			" "+dot+" "+in.Agent+" "+label+" ",
			" "+dot+" "+label+" ",
			" "+dot+" ")
	} else if dot, label, role, ok := CommandLook(in.CommandState); ok {
		forms := []string{" " + dot + " " + label + " ", " " + dot + " "}
		if in.Command != "" {
			forms = append([]string{" " + dot + " " + in.Command + " " + label + " "}, forms...)
		}
		add(role, forms...)
	}
	if text, role := contextBadge(in); text != "" {
		add(role, text)
	}
	jobsAt := len(cands) // the jobs go after the badges so far
	if in.Zoomed {
		add(RoleZoom, " ZOOM ")
	}
	if in.Flash != "" {
		add(RoleFlash, " "+in.Flash+" ")
	}
	jobs := jobCands(in.Jobs)

	var row Row
	if in.ScrollOffset > 0 {
		row.Inset = 1
	}
	where := in.Where != "" && (in.Agent != "" && in.State != session.AgentNone || in.AltScreen)
	if len(cands) == 0 && len(jobs) == 0 && !where {
		return row
	}
	room := in.Width - row.Inset
	used := 0
	whereAt := -1 // where the where badge goes: after the jobs, once they all fit
	keep := 0     // the notice's room that the jobs leave
	all := false  // every badge so far fits
	for i := 0; i <= len(cands); i++ {
		if i == jobsAt {
			if agentAt >= 0 && agentAt < len(row.Badges) && in.Notice != "" && row.Badges[agentAt].Text == cands[agentAt].forms[0] {
				keep = max(min(uniseg.StringWidth(in.Notice), noticeKeep), minNoticeCells) + uniseg.StringWidth(noticeSep)
			}
			if len(jobs) > 0 {
				// The badges after the jobs, such as ZOOM, keep their room.
				tail := 0
				for _, c := range cands[jobsAt:] {
					tail += uniseg.StringWidth(c.forms[len(c.forms)-1])
				}
				if used+tail > room {
					tail = 0
				}
				placed, w, ok := layJobs(jobs, room-used-tail, keep)
				if !ok {
					break
				}
				row.Badges = append(row.Badges, placed...)
				used += w
			}
			whereAt = len(row.Badges)
		}
		if i == len(cands) {
			all = true
			break
		}
		c := cands[i]
		text := ""
		for _, f := range c.forms {
			if used+uniseg.StringWidth(f) <= room {
				text = f
				break
			}
		}
		if text == "" {
			break
		}
		row.Badges = append(row.Badges, Badge{Text: text, Role: c.role, Job: c.job})
		used += uniseg.StringWidth(text)
	}
	if where && whereAt >= 0 {
		if spare := max(used, room*2/3) - used - 2; spare >= minWhereCells || spare >= uniseg.StringWidth(in.Where) {
			text := " " + fitCells(in.Where, spare) + " "
			row.Badges = slices.Insert(row.Badges, whereAt, Badge{Text: text, Role: RoleWhere})
			used += uniseg.StringWidth(text)
		}
	}
	if in.Shared != "" && in.State != session.AgentNone && all {
		limit := max(used, room*2/3)
		notice := 0 // what the notice below needs, when it has room to show
		if keep > 0 && limit-used-uniseg.StringWidth(noticeSep) >= minNoticeCells {
			notice = keep
		}
		const short = " shared "
		text := ""
		for _, f := range []string{" shared checkout · " + in.Shared + " ", " shared checkout ", short} {
			if used+uniseg.StringWidth(f)+notice <= limit {
				text = f
				break
			}
		}
		if text == "" && notice == 0 && used+uniseg.StringWidth(short) <= room {
			text = short
		}
		if text != "" {
			row.Badges = append(row.Badges, Badge{Text: text, Role: RoleShared})
			used += uniseg.StringWidth(text)
		}
	}

	if agentAt >= 0 && agentAt < len(row.Badges) && in.Notice != "" && row.Badges[agentAt].Text == cands[agentAt].forms[0] {
		spare := max(used, room*2/3) - used - uniseg.StringWidth(noticeSep)
		if keep > 0 && len(jobs) > 0 {
			spare = min(max(spare, keep-uniseg.StringWidth(noticeSep)), room-used-uniseg.StringWidth(noticeSep))
		}
		if spare >= minNoticeCells {
			b := &row.Badges[agentAt]
			b.Text = strings.TrimSuffix(b.Text, " ") + noticeSep + fitCells(in.Notice, spare) + " "
		}
	}
	return row
}

// jobOrder is the order of the job states in the row, from the agent
// outward, and in the tray: what needs the user first.
var jobOrder = [...]session.AgentState{session.AgentNeedsYou, session.AgentFailed, session.AgentWorking, session.AgentDone}

// jobCand is a job before fitting: its index in Input.Jobs, its forms
// (widest, with the title, the dot alone) and its role.
type jobCand struct {
	i     int
	state session.AgentState
	forms [3]string
	role  Role
}

// urgent reports whether the job needs the user: it waits for input or
// failed.
func (c jobCand) urgent() bool {
	return c.state == session.AgentNeedsYou || c.state == session.AgentFailed
}

// jobCands returns the jobs of jobs, in jobOrder and then in the order
// they started. The widest form of a running job shows how long it has
// run, of one waiting for input "needs you", of a failed one "failed".
func jobCands(jobs [MaxJobs]Job) []jobCand {
	var out []jobCand
	for _, st := range jobOrder {
		for i, j := range jobs {
			if j.State != st {
				continue
			}
			dot, label, role, _ := JobLook(st)
			name, extra := j.Title, ""
			switch {
			case name == "":
				name = label
			case st == session.AgentNeedsYou || st == session.AgentFailed:
				extra = " " + label
			}
			if st == session.AgentWorking && j.Minutes > 0 {
				extra = " " + minutes(j.Minutes)
			}
			out = append(out, jobCand{i: i, state: st, role: role, forms: [3]string{
				" " + dot + " " + name + extra + " ", " " + dot + " " + name + " ", " " + dot + " "}})
		}
	}
	return out
}

// minutes is how long a job has run as its badge shows it: 5m, or 2h
// from an hour on.
func minutes(m int) string {
	if m < 60 {
		return strconv.Itoa(m) + "m"
	}
	return strconv.Itoa(m/60) + "h"
}

// trayText is the tray's text for jobs: a count for each state in
// jobOrder, after "jobs" when word is set, such as " ✕1 ●2 ✓1 ".
func trayText(jobs []jobCand, word bool) string {
	var b strings.Builder
	b.WriteString(" ")
	if word {
		b.WriteString("jobs ")
	}
	for _, st := range jobOrder {
		n := 0
		for _, c := range jobs {
			if c.state == st {
				n++
			}
		}
		if n > 0 {
			dot, _, _, _ := JobLook(st)
			b.WriteString(dot + strconv.Itoa(n) + " ")
		}
	}
	return b.String()
}

// layJobs fits the jobs into room cells, keep of them left for the
// notice where it can, and returns their badges, right to left, and the
// cells they take. ok is false when not even the tray fits.
//
// The jobs that need the user get a badge each, by title, then by dot
// alone; the others get one by title while they fit, the rest a count in
// the tray. Room left over widens the badges, those that need the user
// first. When no badge fits beside the tray, the tray counts every job.
func layJobs(jobs []jobCand, room, keep int) (out []Badge, used int, ok bool) {
	var urgent, calm []jobCand
	for _, c := range jobs {
		if c.urgent() {
			urgent = append(urgent, c)
		} else {
			calm = append(calm, c)
		}
	}
	width := func(cs []jobCand, form int) int {
		n := 0
		for _, c := range cs {
			n += uniseg.StringWidth(c.forms[form])
		}
		return n
	}
	tray := func(cs []jobCand) int {
		if len(cs) == 0 {
			return 0
		}
		return uniseg.StringWidth(trayText(cs, false))
	}
	form, shown, reserve, cost := -1, 0, 0, 0
plan:
	for _, f := range []int{1, 2} {
		for _, r := range []int{keep, min(keep, minNoticeCells+uniseg.StringWidth(noticeSep)), 0} {
			for k := len(calm); k >= 0; k-- {
				if c := width(urgent, f) + width(calm[:k], 1) + tray(calm[k:]); c+r <= room {
					form, shown, reserve, cost = f, k, r, c
					break plan
				}
			}
		}
	}
	if form < 0 {
		for _, word := range []bool{true, false} {
			if t := trayText(jobs, word); uniseg.StringWidth(t) <= room {
				return []Badge{{Text: t, Role: RoleJobTray}}, uniseg.StringWidth(t), true
			}
		}
		return nil, 0, false
	}
	placed := append(slices.Clone(urgent), calm[:shown]...)
	forms := make([]int, len(placed))
	for i, c := range placed {
		forms[i] = 1
		if c.urgent() {
			forms[i] = form
		}
	}
	for i, c := range placed {
		for f := 0; f < forms[i]; f++ {
			if d := uniseg.StringWidth(c.forms[f]) - uniseg.StringWidth(c.forms[forms[i]]); cost+d+reserve <= room {
				forms[i], cost = f, cost+d
				break
			}
		}
	}
	for i, c := range placed {
		out = append(out, Badge{Text: c.forms[forms[i]], Role: c.role, Job: c.i + 1})
	}
	if rest := calm[shown:]; len(rest) > 0 {
		out = append(out, Badge{Text: trayText(rest, false), Role: RoleJobTray})
	}
	return out, cost, true
}

// Place is where a pane's program runs, as its context badge names it: a
// container (Icon ⬡, or ▣ for distrobox) or a host that ssh or mosh
// reached (⇄).
type Place struct {
	Icon, Name string
}

func (p Place) String() string { return p.Icon + " " + p.Name }

// Places returns the places the context badge shows: the container, then
// the host of ssh or mosh in the foreground. sudo and su are not places.
// bunk-gui's tabs list their panes' places.
func Places(in Input) []Place {
	var out []Place
	if in.ContainerType != "" {
		icon := "⬡"
		if in.ContainerType == "distrobox" {
			icon = "▣"
		}
		name := in.ContainerType
		if in.ContainerID != "" {
			name = in.ContainerID
		}
		out = append(out, Place{icon, name})
	}
	if in.Process == "ssh" || in.Process == "mosh" {
		host := in.SSHHost
		if host == "" {
			host = in.Process
		}
		out = append(out, Place{"⇄", host})
	}
	return out
}

// Where names where a program works, as the where badge and bunk-gui's
// tabs show it: "repo ⎇ branch" in a git work tree, else the directory,
// with "~" for home when home is set. It returns "" without a directory.
func Where(repo, branch, cwd, home string) string {
	switch {
	case repo != "" && branch != "":
		return repo + " ⎇ " + branch
	case repo != "":
		return repo
	case home != "" && (cwd == home || strings.HasPrefix(cwd, home+"/")):
		return "~" + strings.TrimPrefix(cwd, home)
	}
	return cwd
}

// WhereOf is Where for a pane's status. While ssh or mosh runs in the
// foreground the local directory says nothing about the remote program,
// so it returns "" unless a remote agent reported its own (Status.Host).
// A terminal multiplexer (bunk, tmux, zellij, screen) gets "" too: its
// panes work elsewhere, and the badge would cover the badges and status
// line it draws itself.
func WhereOf(st session.Status, home string) string {
	switch st.Process {
	case "ssh", "mosh", "mosh-client":
		if st.Host == "" {
			return ""
		}
	case "bunk", "tmux", "zellij", "screen":
		return ""
	}
	if strings.HasPrefix(st.Process, "tmux:") { // tmux names its client "tmux: client"
		return ""
	}
	return Where(st.Repo, st.Branch, st.Cwd, home)
}

// contextBadge returns the text and role of the context badge: the
// places, then sudo or su, joined by " · ". It returns "" when there is
// no context to show.
func contextBadge(in Input) (string, Role) {
	var parts []string
	for _, p := range Places(in) {
		parts = append(parts, p.String())
	}
	if in.Process == "sudo" || in.Process == "su" {
		parts = append(parts, in.Process)
	}
	if len(parts) == 0 {
		return "", RoleNone
	}
	role := RoleMosh
	switch {
	case in.Process == "sudo" || in.Process == "su":
		role = RoleSudo
	case in.Process == "ssh":
		role = RoleSSH
	case in.ContainerType != "":
		role = RoleContainer
	}
	return " " + strings.Join(parts, " · ") + " ", role
}

// fitCells returns s, or s cut to at most width cells with an ellipsis.
func fitCells(s string, width int) string {
	if uniseg.StringWidth(s) <= width {
		return s
	}
	var b strings.Builder
	used := 0
	state := -1
	for s != "" {
		var g string
		var w int
		g, s, w, state = uniseg.FirstGraphemeClusterInString(s, state)
		if used+w > width-1 {
			break
		}
		b.WriteString(g)
		used += w
	}
	return strings.TrimRight(b.String(), " ") + "…"
}
