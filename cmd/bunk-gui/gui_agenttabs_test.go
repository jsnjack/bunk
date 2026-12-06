package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tabsClaude is a "claude" on PATH for agent tabs: it says where it runs
// and with what, works for a second and reports that it is done, as
// Claude Code's hooks would, then waits for input.
const tabsClaude = `#!/bin/sh
echo "fake claude $* in $(pwd)"
"$BUNK_GUI_BIN" notify working </dev/null
sleep 1
"$BUNK_GUI_BIN" notify done Finished </dev/null
while read -r line; do :; done
`

// TestGUIAgentTabs: an agent asks for a batch of tabs with bunk-gui tab;
// the window lists them in a banner, and on Open they start after the
// agent's tab, in the background, each running its command in its own
// directory. bunk-gui tab --wait returns once their agents are done. A
// request the user denies opens nothing, and one its caller withdraws
// leaves the banner.
func TestGUIAgentTabs(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "bunk-gui", "jobs")
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(tabsClaude), 0o755))
	g := runGUI(t, scenario{
		cost: 3,
		args: []string{"--size", "100x30"},
		env: []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t),
			"PATH=" + bin + ":" + os.Getenv("PATH")},
		files: map[string]string{
			"alpha/.keep": "",
			"beta/.keep":  "",
			"batch.jsonl": `{"name":"alpha","dir":"alpha","argv":["claude","/y-upgrade-app"]}` + "\n" +
				`{"name":"beta","dir":"beta","argv":["claude","/y-upgrade-app"]}` + "\n",
		},
		script: []string{
			"wait tabs.#=1 focused.line=$",
			`type "$BUNK_GUI_BIN" tab - < batch.jsonl; echo "tab-exit-$?"\r`,
			`wait tab_ask.banner=true tab_ask.pending=1 tab_ask.text~"asks to open 2 tabs, outside its sandbox" tab_ask.text~"alpha — " tab_ask.text~"claude /y-upgrade-app"`,
			"snap banner",
			"tabs-banner open",
			`wait tabs.#=3 tab.2.name=alpha tab.3.name=beta tab.1.selected=true focused_pane=0 tab_ask.banner=false pane.0.screen~"Opened 2 tabs" pane.0.screen~tab-exit-0`,
			`wait pane.1.screen~"fake claude /y-upgrade-app in" pane.1.screen~/alpha pane.2.screen~/beta`,
			"snap opened",
			`type "$BUNK_GUI_BIN" tab --wait; echo "wait-exit-$?"\r`,
			`wait pane.0.screen~"alpha: done" pane.0.screen~"beta: done" pane.0.screen~wait-exit-0 tab_ask.waits=0`,
			"wait tab_ask.opened.0.state=done tab_ask.opened.1.state=done",
			// Denied: nothing opens.
			`type "$BUNK_GUI_BIN" tab --name gamma -- true; echo "deny-exit-$?"\r`,
			`wait tab_ask.banner=true tab_ask.text~"asks to open 1 tab," tab_ask.text~"gamma — "`,
			"tabs-banner deny",
			`wait tab_ask.banner=false pane.0.screen~"The user declined" pane.0.screen~deny-exit-1 tabs.#=3 focused_pane=0`,
			// Withdrawn by its caller: the banner goes.
			`type "$BUNK_GUI_BIN" tab --name delta -- true\r`,
			`wait tab_ask.banner=true tab_ask.text~"delta — "`,
			"key ctrl+c",
			"wait tab_ask.banner=false tab_ask.pending=0 tabs.#=3",
			"quit",
		},
	})
	if tabs := g.snap("opened").Tabs; len(tabs) == 3 && !tabs[0].Selected {
		t.Errorf("the new tabs took the selection: %+v", tabs)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("job root after the run: %s, %v", strings.Join(names, " "), err)
	}
}
