package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bunk/internal/notify"
)

// TestGUIHooksPrefs: the Agents page of the preferences lists every agent
// without hooks in an empty home directory. Set up writes Copilot CLI's
// hooks file and skill, Copy puts Claude Code's snippet on the clipboard
// with where it goes, the guide button opens the setup docs, and the
// switch turns the reminder off in config.toml.
func TestGUIHooksPrefs(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	claude, _ := notify.HookSnippet("claude")
	copilot, _ := notify.HookSnippet("copilot")
	g := runGUI(t, scenario{
		cost:   3,
		config: "# mine\n",
		args:   []string{"--size", "100x30", "--agent-home", home},
		script: []string{
			"maximize", "wait window.maximized=true window.w>1800",
			"kbd ctrl+comma",
			"wait prefs!=null prefs.hooks.#=4",
			"snap before",
			"pref-scroll setup-copilot",
			"ptr-at pref setup-copilot", "ptr-click",
			"wait prefs.hooks.2.state=installed prefs.skills.2.state=installed prefs.setup_note~Installed",
			"snap installed",
			"pref-scroll hooks-claude-copy",
			"ptr-at pref hooks-claude-copy", "ptr-click",
			"wait prefs.setup_note~\"Copied the claude snippet\" clipboard " + strconv.Quote(claude),
			"snap copied",
			"pref-scroll hooks-guide",
			"ptr-at pref hooks-guide", "ptr-click",
			"wait run.opened.#=1",
			"pref-scroll hooks-hint",
			"ptr-at pref hooks-hint", "ptr-click",
			"wait prefs.hooks_hint=false run.reloads>=1",
			"pref-scroll jobs-badges",
			"snap behaviour",
			"ptr-at pref jobs-badges", "ptr-click",
			"wait prefs.jobs=badges settings.jobs=badges",
			"dialog-close",
			"wait prefs=null",
			"quit",
		},
	})
	if cut := g.snap("behaviour").Prefs.Cut; len(cut) > 0 {
		t.Errorf("Agents page cuts %q short", cut)
	}
	before := g.snap("before").Prefs
	if before == nil || !before.HooksHint || before.Jobs != "panes" {
		t.Fatalf("preferences opened with %+v", before)
	}
	var agents []string
	for _, h := range before.Hooks {
		agents = append(agents, h.Agent)
		if h.State != "missing" || !h.Installable || !strings.HasPrefix(h.Path, home) {
			t.Errorf("before: %+v", h)
		}
	}
	if !slices.Equal(agents, []string{"claude", "codex", "copilot", "gemini"}) {
		t.Errorf("agents %q", agents)
	}
	if note := g.snap("installed").Prefs.SetupNote; note != "Copilot CLI: Installed ~/.copilot/hooks/bunk.json. "+
		"Installed the skill in ~/.copilot/skills/bunk-present/SKILL.md. New sessions use it." {
		t.Errorf("set-up note %q", note)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".copilot", "hooks", "bunk.json")); err != nil || string(data) != copilot {
		t.Errorf("copilot hooks file: %v\n%s", err, data)
	}
	if note := g.snap("copied").Prefs.SetupNote; !strings.Contains(note, `merge its "hooks" key into ~/.claude/settings.json`) {
		t.Errorf("copy note %q", note)
	}
	if !slices.Equal(g.Opened, []string{hooksDocsURL}) {
		t.Errorf("opened %q, want the setup guide", g.Opened)
	}
	if got := readFile(t, g.file("config.toml")); got != "hooks_hint = false\njobs = \"badges\"\n\n# mine\n" {
		t.Errorf("config.toml:\n%s", got)
	}
}

// TestGUIHooksHint: an agent whose hooks and skill are missing brings the
// setup banner once, for its first tab only, and Set up installs both.
// With them installed, or with hooks_hint = false, no banner comes; with
// only the skill missing, the banner offers the skill alone. The hint
// runs when the tab first shows the agent, so the snapshot right after
// that wait has the banner.
func TestGUIHooksHint(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	writeAgent(t, bin, "claude", "go")
	path := agentPath(t, bin)
	for _, tc := range []struct {
		name   string
		config string
		home   string // "" keeps the harness's, with every agent's hooks
		banner bool
	}{
		{name: "missing", home: t.TempDir(), banner: true},
		{name: "skill missing", home: hooksOnlyHome(t), banner: true},
		{name: "installed"},
		{name: "turned off", config: "hooks_hint = false\n", home: t.TempDir()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := []string{"--size", "100x30", "--tab", ""}
			if tc.home != "" {
				args = append(args, "--agent-home", tc.home)
			}
			script := []string{
				"wait focused.line=$ hooks.banner=false",
				"type claude\\r",
				"wait tab.1.status.agent=claude",
				"snap first",
				"kbd alt+2",
				"wait selected_tab=2 focused.line=$",
				"type claude\\r",
				"wait tab.2.status.agent=claude",
				"snap second",
			}
			if tc.banner {
				script = append(script, "hooks-banner accept", "wait hooks.banner=false hooks.result~Installed", "snap installed")
			}
			g := runGUI(t, scenario{cost: 2, config: tc.config, args: args, env: []string{path}, script: append(script, "quit")})
			for _, snap := range []string{"first", "second"} {
				h := g.snap(snap).Hooks
				want := "Set up bunk for claude (hooks not set up, skill missing)?"
				files := "This changes ~/.claude/settings.json, keeping a copy; ~/.claude/skills/bunk-present/SKILL.md."
				if tc.name == "skill missing" {
					want, files = "Set up bunk for claude (skill missing)?", "This changes ~/.claude/skills/bunk-present/SKILL.md."
				}
				if h.Banner != tc.banner || tc.banner && (!slices.Equal(h.Agents, []string{"claude"}) ||
					!slices.Equal(h.Skills, []string{"claude"}) || !strings.HasPrefix(h.Text, want) ||
					!strings.HasSuffix(h.Text, files) || !strings.Contains(h.Text, "bunk-present skill")) {
					t.Errorf("%s: setup banner %+v", snap, h)
				}
			}
			if len(g.Toasts) != 0 && !tc.banner {
				t.Errorf("toasts %q", g.Toasts)
			}
			if tc.banner {
				if h, _ := notify.CheckHook(notify.Dirs{Home: tc.home}, "claude"); h.State != notify.HooksInstalled {
					t.Errorf("after Set up: %+v", h)
				}
				if s, _ := notify.CheckSkill(notify.Dirs{Home: tc.home}, "claude"); s.State != notify.HooksInstalled {
					t.Errorf("skill after Set up: %+v", s)
				}
				if !slices.Equal(g.Toasts, []string{"Installed. New agent sessions use it."}) {
					t.Errorf("toasts %q", g.Toasts)
				}
			}
		})
	}
}

// TestGUIHooksOutdatedAtStart: bunk hooks older than the current snippet
// bring the banner at start, before any agent runs; Update merges the new
// hooks into Claude Code's settings.json, keeping its other settings and a
// copy of the old file. Not now leaves the file alone.
func TestGUIHooksOutdatedAtStart(t *testing.T) {
	t.Parallel()
	old := `{
  "model": "opus",
  "hooks": {
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "bunk-gui notify working"}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "afplay done.wav"}]}]
  }
}
`
	for _, accept := range []bool{true, false} {
		t.Run(strconv.FormatBool(accept), func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			settings := filepath.Join(home, ".claude", "settings.json")
			must(t, os.MkdirAll(filepath.Dir(settings), 0o755))
			must(t, os.WriteFile(settings, []byte(old), 0o600))
			step := "hooks-banner dismiss"
			if accept {
				step = "hooks-banner accept"
			}
			g := runGUI(t, scenario{
				args:   []string{"--size", "100x30", "--agent-home", home},
				script: []string{"wait focused.line=$ hooks.banner=true", "snap offered", step, "wait hooks.banner=false", "quit"},
			})
			if h := g.snap("offered").Hooks; !slices.Equal(h.Agents, []string{"claude"}) || !strings.HasPrefix(h.Text, "Set up bunk for claude (hooks outdated, skill missing)?") {
				t.Errorf("banner %+v", h)
			}
			got := readFile(t, settings)
			if !accept {
				if got != old {
					t.Errorf("Not now changed settings.json:\n%s", got)
				}
				return
			}
			if h, _ := notify.CheckHook(notify.Dirs{Home: home}, "claude"); h.State != notify.HooksInstalled {
				t.Errorf("after Update: %+v", h)
			}
			for _, want := range []string{`"model": "opus"`, `"afplay done.wav"`} {
				if !strings.Contains(got, want) {
					t.Errorf("settings.json lost %s:\n%s", want, got)
				}
			}
			if backup := readFile(t, settings+notify.BackupSuffix); backup != old {
				t.Errorf("backup:\n%s", backup)
			}
			if fi, err := os.Stat(settings); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("mode %v, %v; want the file's own 0600", fi.Mode(), err)
			}
		})
	}
}

// hooksOnlyHome is an agent home with every agent's hooks and no skill.
func hooksOnlyHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	must(t, installAllHooks(home))
	for _, s := range notify.CheckSkills(notify.Dirs{Home: home}) {
		must(t, os.Remove(s.Path))
	}
	return home
}

// TestGUICodexSettingAtStart: Codex hooks whose config.toml leaves its
// shared daemon on are outdated, so the setup banner comes at start and
// names config.toml. Update adds daemon_auto_start = false beside the
// user's settings, keeps a copy, and leaves hooks.json as it was, so
// Codex need not trust the hooks again. The preferences show the setting.
func TestGUICodexSettingAtStart(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	must(t, installAllHooks(home))
	d := notify.Dirs{Home: home}
	codex, _ := notify.CheckHook(d, "codex")
	const mine = "model = \"o3\"\n"
	must(t, os.WriteFile(codex.SettingPath, []byte(mine), 0o600))
	hooksJSON := readFile(t, codex.Path)
	g := runGUI(t, scenario{
		args: []string{"--size", "100x30", "--agent-home", home},
		script: []string{
			"wait focused.line=$ hooks.banner=true", "snap offered",
			"hooks-banner accept", "wait hooks.banner=false hooks.result~Installed", "snap installed",
			"kbd ctrl+comma", "wait prefs!=null prefs.hooks.#=4", "snap prefs",
			"dialog-close", "wait prefs=null", "quit",
		},
	})
	if h := g.snap("offered").Hooks; !slices.Equal(h.Agents, []string{"codex"}) || len(h.Skills) != 0 ||
		h.Text != "Update bunk for codex (hooks outdated)? Without current hooks, states are guessed and restored agents can't resume their conversations. "+
			"Update also sets daemon_auto_start = false under [features] for Codex, so each session reports to its own pane rather than through Codex's shared daemon. "+
			"This changes ~/.codex/hooks.json; ~/.codex/config.toml, keeping a copy." {
		t.Errorf("banner %+v", h)
	}
	if r := g.snap("installed").Hooks.Result; !strings.Contains(r, "Set daemon_auto_start = false under [features] in ~/.codex/config.toml") ||
		!strings.Contains(r, "The old file is in ~/.codex/config.toml"+notify.BackupSuffix) {
		t.Errorf("result %q", r)
	}
	if got := readFile(t, codex.SettingPath); got != mine+"\n[features]\ndaemon_auto_start = false\n" {
		t.Errorf("config.toml:\n%s", got)
	}
	if got := readFile(t, codex.SettingPath+notify.BackupSuffix); got != mine {
		t.Errorf("backup:\n%s", got)
	}
	if got := readFile(t, codex.Path); got != hooksJSON {
		t.Errorf("hooks.json changed:\n%s", got)
	}
	if h, _ := notify.CheckHook(d, "codex"); h.State != notify.HooksInstalled {
		t.Errorf("after Update: %+v", h)
	}
	for _, h := range g.snap("prefs").Prefs.Hooks {
		if want := map[string]string{"codex": "set"}[h.Agent]; h.Setting != want || h.State != "installed" {
			t.Errorf("preferences row %+v, want setting %q", h, want)
		}
	}
}

// TestGUISkillOutdatedAtStart: a bunk-present skill older than bunk's
// brings the setup banner at start, which updates it alone.
func TestGUISkillOutdatedAtStart(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	must(t, installAllHooks(home))
	d := notify.Dirs{Home: home}
	old, _ := notify.CheckSkill(d, "codex")
	must(t, os.WriteFile(old.Path, []byte("---\nname: bunk-present\n---\nolder\n"), 0o644))
	g := runGUI(t, scenario{
		args:   []string{"--size", "100x30", "--agent-home", home},
		script: []string{"wait focused.line=$ hooks.banner=true", "snap offered", "hooks-banner accept", "wait hooks.banner=false hooks.result~Installed", "quit"},
	})
	if h := g.snap("offered").Hooks; !slices.Equal(h.Agents, []string{"codex"}) || !slices.Equal(h.Skills, []string{"codex"}) ||
		h.Text != "Update bunk for codex (skill outdated)? The bunk-present skill tells agents how to show you documents in the side panel. This changes ~/.codex/skills/bunk-present/SKILL.md." {
		t.Errorf("banner %+v", h)
	}
	if s, _ := notify.CheckSkill(d, "codex"); s.State != notify.HooksInstalled {
		t.Errorf("after Update: %+v", s)
	}
	if h, _ := notify.CheckHook(d, "claude"); h.State != notify.HooksInstalled {
		t.Errorf("claude's hooks changed: %+v", h)
	}
}
