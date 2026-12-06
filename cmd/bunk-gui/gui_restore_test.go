package main

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bunk/internal/restore"
)

// fakeClaude is a "claude" on PATH: it logs its arguments, reports a
// session ID through bunk-gui's hook CLI as Claude Code's hooks would,
// and waits for input.
const fakeClaude = `#!/bin/sh
echo "$*" >> "$CLAUDE_LOG"
printf '{"session_id":"sess-%s","prompt":"hi"}' "${CLAUDE_ID:-resumed}" | "$BUNK_GUI_BIN" notify working -
echo "fake claude $*"
while read -r line; do :; done
`

// restoreEnv returns the environment of a scenario whose windows are
// saved in state, with the fake claude on PATH logging to the file it
// returns.
func restoreEnv(t *testing.T, state string) (env []string, claudeLog string) {
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755))
	claudeLog = filepath.Join(bin, "claude.log")
	return []string{"XDG_STATE_HOME_TEST=" + state, "PATH=" + bin + ":" + os.Getenv("PATH"),
		"CLAUDE_LOG=" + claudeLog, "BUNK_GUI_BIN=" + guiBinary(t)}, claudeLog
}

// savedWindows lists the snapshots in state, as a later start sees them.
func savedWindows(t *testing.T, state string) []restore.Saved {
	st, err := restore.Open(restore.DefaultDir(func(k string) string {
		if k == "XDG_STATE_HOME" {
			return state
		}
		return ""
	}))
	must(t, err)
	return st.Saved()
}

// TestGUIRestoreSession: a window with a split running an agent and a
// second, named tab quits; the next start offers it in a banner, and
// Restore brings back the tabs, the split, the directory, the scrollback
// and the agent's conversation (claude --resume with the session ID its
// hook reported), in place of the fresh tab.
func TestGUIRestoreSession(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	env, claudeLog := restoreEnv(t, state)
	runGUI(t, scenario{
		cost:   3,
		env:    env,
		config: "[keys]\nrename_tab = \"ctrl+shift+e\"\n",
		args:   []string{"--size", "100x30"},
		files:  map[string]string{"notes.md": "# Notes\n\nKept across restarts.\n"},
		script: []string{
			"wait tabs.#=1 focused.line=$ restore.slot!=\"\" restore.banner=false",
			`type cd /tmp && echo first-pane-marker\r`,
			"wait focused.status.cwd=/tmp focused.screen~first-pane-marker",
			"split",
			"wait panes.#=2 focused.line=$",
			`type CLAUDE_ID=one claude\r`,
			"wait focused.status.agent=claude focused.status.session=sess-one",
			"new-tab",
			"wait tabs.#=2 selected_tab=2 focused.line=$",
			"kbd ctrl+shift+e",
			"wait rename.ready=true keyboard_focus=rename",
			`kbd-type logs\r`,
			"wait rename=null tab.2.name=logs",
			`type cd "$BUNK_TEST_DIR" && echo in-test-dir\r`,
			"wait focused.screen~in-test-dir",
			"present notes.md",
			"wait tab.2.panel.open=true tab.2.panel.docs.0.loaded=true",
			// The panel's tab restores in the background.
			"select-tab 1",
			"wait selected_tab=1",
			"restore save",
			"wait restore.saves>0",
			"quit",
		},
	})
	saved := savedWindows(t, state)
	if len(saved) != 1 {
		t.Fatalf("saved %d windows, want 1", len(saved))
	}
	first, w := saved[0].ID, saved[0].Window
	if len(w.Tabs) != 2 || w.Selected != 0 || w.Tabs[1].Name != "logs" {
		t.Fatalf("snapshot %+v", w)
	}
	if pn := w.Tabs[1].Panel; pn == nil || !pn.Open || len(pn.Docs) != 1 || filepath.Base(pn.Docs[0]) != "notes.md" || w.Tabs[0].Panel != nil {
		t.Errorf("document panels: tab 1 %+v, tab 2 %+v", w.Tabs[0].Panel, w.Tabs[1].Panel)
	}
	root := w.Tabs[0].Root
	if root.Pane != nil || root.A.Pane == nil || root.B.Pane == nil || root.Ratio < 0.3 || root.Ratio > 0.7 || w.Tabs[0].Focus != 1 {
		t.Fatalf("tab 1: %+v, focus %d; want a split near half", root, w.Tabs[0].Focus)
	}
	if a, b := root.A.Pane, root.B.Pane; a.Cwd != "/tmp" || a.History == "" || b.Agent != "claude" || b.AgentSession != "sess-one" {
		t.Errorf("tab 1 panes %+v and %+v", *a, *b)
	}

	g := runGUI(t, scenario{
		cost: 3,
		env:  env,
		args: []string{"--size", "100x30"},
		script: []string{
			"wait tabs.#=1 focused.line=$ restore.banner=true",
			"snap offered",
			"restore accept",
			"wait tabs.#=2 restore.banner=false restore.answer=restored selected_tab=1 tab.2.name=logs",
			"select-tab 2",
			"wait selected_tab=2 tab.2.panel.open=true tab.2.panel.docs.0.loaded=true",
			"present-eval document.querySelector('#bunk-doc h1').textContent",
			"wait tab.2.panel.eval=Notes",
			"snap panel",
			"select-tab 1",
			"wait tab.1.panes.#=2 tab.1.agent=claude restore.typed.#=1",
			"wait focused.status.session=sess-resumed",
			"snap restored",
			"quit",
		},
	})
	if offer := g.snap("offered").Restore.Offer; !strings.Contains(offer, "2 tabs, 1 agent") {
		t.Errorf("banner offers %q", offer)
	}
	// The panel of a tab first shown after the restore keeps its width.
	if pn := g.snap("panel").Tabs[1].Panel; pn == nil || pn.Rect == nil || math.Abs(pn.Rect.W-float64(w.Tabs[1].Panel.Width)) > 2 {
		t.Errorf("restored panel %+v, saved %d wide", pn, w.Tabs[1].Panel.Width)
	}
	s := g.snap("restored")
	if typed := s.Restore.Typed; len(typed) != 1 || typed[0].Text != "claude --resume sess-one\r" {
		t.Errorf("typed %+v, want claude --resume sess-one", typed)
	}
	log, err := os.ReadFile(claudeLog)
	must(t, err)
	if lines := strings.Split(strings.TrimSpace(string(log)), "\n"); lines[len(lines)-1] != "--resume sess-one" {
		t.Errorf("claude ran with %q, want --resume sess-one last", lines)
	}
	if s.Tree == nil || s.Tree.Split != "h" || s.Tree.A == nil || s.Tree.B == nil {
		t.Fatalf("tab 1 tree %+v, want two panes side by side", s.Tree)
	}
	shell := s.pane(t, *s.Tree.A.Pane)
	screen := strings.Join(shell.Text, "\n")
	if shell.Status.Cwd != "/tmp" || !strings.Contains(screen, "first-pane-marker") || !strings.Contains(screen, "── restored from") {
		t.Errorf("restored shell in %q shows:\n%s", shell.Status.Cwd, screen)
	}
	if agent := s.pane(t, *s.Tree.B.Pane); !agent.Focused || strings.Contains(strings.Join(agent.Text, "\n"), "restored from") {
		t.Errorf("agent pane: focused %v, text %q; want focused, without the old scrollback", agent.Focused, agent.Text)
	}
	if slices.Contains(s.Tabs[0].Panes, 0) || slices.Contains(s.Tabs[1].Panes, 0) {
		t.Errorf("the fresh tab's pane 0 stayed: %+v", s.Tabs)
	}
	// The restored window's own snapshot replaced the one it came from.
	own := g.snap("offered").Restore.Slot
	if saved := savedWindows(t, state); len(saved) != 1 || saved[0].ID != own || len(saved[0].Window.Tabs) != 2 {
		t.Errorf("after the restored run: %+v, want only %s (was %s)", saved, own, first)
	}
}

// writeSnapshot saves w in state as a window that has quit.
func writeSnapshot(t *testing.T, state string, w restore.Window) string {
	st, err := restore.Open(filepath.Join(state, "bunk-gui", "windows"))
	must(t, err)
	sl, err := st.New()
	must(t, err)
	must(t, sl.Save(w))
	sl.Release()
	return sl.ID()
}

func onePane(cwd string) restore.Tab {
	return restore.Tab{Root: &restore.Node{Pane: &restore.Pane{Cwd: cwd}}}
}

// TestGUIRestoreWindows: with two saved windows, Restore builds the newer
// one here and opens the other in a window of its own, which --restore
// builds without a banner; Dismiss deletes what was offered.
func TestGUIRestoreWindows(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	env, _ := restoreEnv(t, state)
	older := writeSnapshot(t, state, restore.Window{Tabs: []restore.Tab{onePane("/"), onePane("/tmp")}, Selected: 1})
	newer := writeSnapshot(t, state, restore.Window{Tabs: []restore.Tab{
		{Name: "ssh", Root: &restore.Node{Pane: &restore.Pane{Cwd: "/tmp", Remote: []string{"ssh", "-p", "2222", "gpu 01"}}}},
	}})
	g := runGUI(t, scenario{
		env:  env,
		args: []string{"--size", "100x30"},
		script: []string{
			"wait tabs.#=1 restore.banner=true",
			"snap offered",
			"restore accept",
			"wait tabs.#=1 tab.1.name=ssh restore.typed.#=1",
			`wait focused.line~"ssh -p 2222 'gpu 01'"`,
			"snap restored",
			"quit",
		},
	})
	if offer := g.snap("offered").Restore.Offer; !strings.Contains(offer, "2 windows, 3 tabs") {
		t.Errorf("banner offers %q", offer)
	}
	if s := g.snap("restored").Restore; !slices.Equal(s.Spawned, []string{older}) {
		t.Errorf("opened %v in new windows, want %s (and %s here)", s.Spawned, older, newer)
	}

	g = runGUI(t, scenario{
		env:  env,
		args: []string{"--size", "100x30", "--restore", older},
		script: []string{
			"wait tabs.#=2 selected_tab=2 focused.status.cwd=/tmp",
			"snap restored",
			"quit",
		},
	})
	if s := g.snap("restored").Restore; s.Banner || s.Slot != older {
		t.Errorf("--restore: %+v, want slot %s and no banner", s, older)
	}

	// Two windows have quit since: the one --restore ran in, and the
	// first run's own. Dismiss deletes both.
	if n := len(savedWindows(t, state)); n != 2 {
		t.Fatalf("%d saved windows, want 2", n)
	}
	runGUI(t, scenario{
		env:    env,
		args:   []string{"--size", "100x30"},
		script: []string{"wait restore.banner=true", "restore dismiss", "wait restore.banner=false restore.answer=dismissed", "quit"},
	})
	if saved := savedWindows(t, state); len(saved) != 1 {
		t.Errorf("after Dismiss: %d saved windows, want only the last run's", len(saved))
	}
}

// TestGUIRestoreClosedTogether: the user quits the main window while a
// second one still runs, then closes the second; the next start offers
// both. A window closed hours before them is deleted, not offered.
func TestGUIRestoreClosedTogether(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	env, _ := restoreEnv(t, state)
	st, err := restore.Open(filepath.Join(state, "bunk-gui", "windows"))
	must(t, err)
	old := restore.Window{Tabs: []restore.Tab{onePane("/var")}, Closed: time.Now().Add(-3 * time.Hour)}
	oldSlot, err := st.New()
	must(t, err)
	must(t, oldSlot.Save(old))
	oldSlot.Release()
	// The second window runs while the main one quits.
	stray, err := st.New()
	must(t, err)
	must(t, stray.Save(restore.Window{Tabs: []restore.Tab{onePane("/tmp")}}))
	runGUI(t, scenario{
		env:  env,
		args: []string{"--size", "100x30"},
		script: []string{
			"wait tabs.#=1 focused.line=$",
			"new-tab",
			"wait tabs.#=2 focused.line=$",
			"quit",
		},
	})
	must(t, stray.Save(restore.Window{Tabs: []restore.Tab{onePane("/tmp")}, Closed: time.Now()}))
	stray.Release()

	g := runGUI(t, scenario{
		env:    env,
		args:   []string{"--size", "100x30"},
		script: []string{"wait restore.banner=true", "snap offered", "restore dismiss", "wait restore.banner=false", "quit"},
	})
	if offer := g.snap("offered").Restore.Offer; !strings.Contains(offer, "2 windows, 3 tabs") {
		t.Errorf("banner offers %q, want the main window's 2 tabs and the stray one", offer)
	}
	if _, err := os.Stat(filepath.Join(st.Dir(), oldSlot.ID()+".json")); err == nil {
		t.Error("the window closed hours before stayed")
	}
}

// TestGUIRestoreBesideRunning: the user closes one window while another
// still runs, then opens a new one; it offers the closed window, not the
// running one, and Restore builds it here.
func TestGUIRestoreBesideRunning(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	env, _ := restoreEnv(t, state)
	st, err := restore.Open(filepath.Join(state, "bunk-gui", "windows"))
	must(t, err)
	running, err := st.New() // held until the test ends, as a running window holds it
	must(t, err)
	t.Cleanup(running.Release)
	must(t, running.Save(restore.Window{Tabs: []restore.Tab{onePane("/")}}))
	closed := writeSnapshot(t, state, restore.Window{Tabs: []restore.Tab{onePane("/"), onePane("/tmp")}, Selected: 1, Closed: time.Now()})

	g := runGUI(t, scenario{
		env:  env,
		args: []string{"--size", "100x30"},
		script: []string{
			"wait tabs.#=1 restore.banner=true",
			"snap offered",
			"restore accept",
			"wait tabs.#=2 selected_tab=2 focused.status.cwd=/tmp",
			"snap restored",
			"quit",
		},
	})
	if offer := g.snap("offered").Restore.Offer; !strings.Contains(offer, ": 2 tabs?") {
		t.Errorf("banner offers %q, want the closed window's 2 tabs alone", offer)
	}
	if s := g.snap("restored").Restore; len(s.Spawned) != 0 {
		t.Errorf("opened %v in new windows, want the closed window here only (not %s)", s.Spawned, closed)
	}
	if _, err := os.Stat(filepath.Join(st.Dir(), running.ID()+".json")); err != nil {
		t.Errorf("the running window's snapshot: %v", err)
	}
}

// TestGUIRestoreOff: restore = false neither offers nor saves.
func TestGUIRestoreOff(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	env, _ := restoreEnv(t, state)
	writeSnapshot(t, state, restore.Window{Tabs: []restore.Tab{onePane("/")}})
	g := runGUI(t, scenario{
		env:    env,
		config: "restore = false\n",
		script: []string{"wait tabs.#=1 focused.line=$", "snap s", "quit"},
	})
	if r := g.snap("s").Restore; r.Banner || r.Slot != "" {
		t.Errorf("restore off: %+v", r)
	}
	if n := len(savedWindows(t, state)); n != 1 {
		t.Errorf("%d saved windows, want the one written before", n)
	}
}

// fakeResumable is a program on PATH that logs its arguments, reports
// through OSC 7577 how to resume it, as the protocol's wrapper example
// does, and waits for input. Its resume command holds an argument that a
// shell would expand.
const fakeResumable = `#!/bin/sh
printf '%s\n' "$*" >> "$PROG_LOG"
if [ -n "$OSC7577_TOKEN" ]; then
  args=$(for a in fakeprog --resumed 'a b $(touch pwned)'; do printf '%s' "$a" | base64 | tr -d '\n'; echo; done | paste -sd, -)
  body=$(printf 'pid=%s:time=%s:argv=%s' "$$" "$(date +%s)" "$args")
  mac=$(printf '%s:%s' "$body" "$OSC7577_TOKEN" | sha256sum | cut -c1-64)
  printf '\033]7577;%s:mac=%s\033\\' "$body" "$mac"
fi
echo "fakeprog ready"
while read -r line; do :; done
`

// TestGUIRestoreResumeProtocol: a program that reports its resume command
// through OSC 7577 is saved with it, and Restore runs that command through
// bunk-gui resume, each argument as it was reported, never as shell text.
func TestGUIRestoreResumeProtocol(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	env, _ := restoreEnv(t, state)
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "fakeprog"), []byte(fakeResumable), 0o755))
	progLog := filepath.Join(bin, "prog.log")
	work := t.TempDir()
	env = append(env, "PATH="+bin+":"+os.Getenv("PATH"), "PROG_LOG="+progLog)
	runGUI(t, scenario{
		env:  env,
		args: []string{"--size", "100x30"},
		script: []string{
			"wait tabs.#=1 focused.line=$",
			`type cd ` + work + ` && fakeprog first\r`,
			"wait focused.screen~\"fakeprog ready\"",
			"restore save",
			"wait restore.saves>0",
			"quit",
		},
	})
	saved := savedWindows(t, state)
	if len(saved) != 1 {
		t.Fatalf("saved %d windows, want 1", len(saved))
	}
	rp := saved[0].Window.Tabs[0].Root.Pane
	if rp == nil || rp.Resume == nil || strings.Join(rp.Resume.Argv, "|") != "fakeprog|--resumed|a b $(touch pwned)" || rp.Resume.Cwd != work {
		t.Fatalf("saved pane %+v, resume %+v", rp, rp.Resume)
	}

	g := runGUI(t, scenario{
		env:  env,
		args: []string{"--size", "100x30"},
		script: []string{
			"wait tabs.#=1 focused.line=$ restore.banner=true",
			"restore accept",
			"wait restore.typed.#=1 focused.screen~\"fakeprog ready\"",
			"snap resumed",
			"quit",
		},
	})
	typed := g.snap("resumed").Restore.Typed
	if len(typed) != 1 || !strings.Contains(typed[0].Text, " resume ") || strings.Contains(typed[0].Text, "fakeprog") {
		t.Errorf("typed %+v, want bunk-gui resume FILE without the program's arguments", typed)
	}
	log, err := os.ReadFile(progLog)
	must(t, err)
	if lines := strings.Split(strings.TrimSpace(string(log)), "\n"); len(lines) != 2 || lines[1] != "--resumed a b $(touch pwned)" {
		t.Errorf("fakeprog ran with %q, want first, then the reported arguments", lines)
	}
	if _, err := os.Stat(filepath.Join(work, "pwned")); err == nil {
		t.Error("an argument ran as shell text")
	}
}
