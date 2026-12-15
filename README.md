# bunk

bunk is a terminal multiplexer for Linux and macOS that shows which coding
agents need your attention.

![Five agent tabs in bunk-gui, with Claude Code editing an API beside a diagram of the proposed rate limit](assets/gui-hero.png)

In this `bunk-gui` window, Claude Code is working while Codex waits for
permission to run `npm install`. Press **Alt+A** to jump straight to Codex.

<details>
<summary>See bunk inside an existing terminal</summary>

![bunk split into three panes with Claude Code working, Codex waiting for permission and a shell showing the Git history](assets/tui.png)

</details>

## Install

### bunk-gui for the Linux desktop

On Fedora x86_64, download the `bunk-gui` RPM from the
[latest release](https://github.com/jsnjack/bunk/releases/latest)
and run these commands from the download directory.

```sh
sudo dnf install ./bunk-gui-*.x86_64.rpm
bunk-gui
```

### bunk for Linux and macOS terminals

If you use [grm](https://github.com/jsnjack/grm), install and start bunk in
your terminal.

```sh
grm install jsnjack/bunk
bunk
```

You can also unpack the [release archive](https://github.com/jsnjack/bunk/releases/latest)
for your system (`linux` or `darwin`, `amd64` or `arm64`) and run `./bunk`.

### Build from source

Both programs require Go 1.26 or later to build. From the repository root,
run `go build -o bin/bunk .` for the terminal version or `make gui` for
`bin/bunk-gui`. The [Linux desktop build](docs/development.md#building)
also needs GTK 4, libadwaita and WebKitGTK 6. At runtime it needs OpenGL 3.3.

## Work in panes

Each pane runs its own shell and shows the [status of the agent](docs/agent-status.md)
you start there. By default, bunk notifies you when an agent in another
pane needs you, finishes or fails.

| Default keys | Action in both versions |
| --- | --- |
| F1 | Split a wide pane side by side or a tall pane top to bottom. |
| Alt + arrow keys | Move between panes. |
| F12 | Zoom the active pane or return to the split view. |
| Alt+A | Visit agents waiting for you first, then those that finished. |
| Ctrl+F | Search the screen and scrollback. |
| Ctrl+C / Ctrl+V | Copy the selection or paste. With nothing selected, Ctrl+C goes to the program. |
| Ctrl+F12 | Send all other keys to the program. Press again to switch back. |
| Ctrl+Q | Quit. |

### Tabs in bunk-gui

The collapsed sidebar shows [one ring per tab](assets/gui-rail-ring.png).
In a split tab, each arc shows the status of the pane it faces.

![Six rings in the collapsed sidebar beside three panes running Claude Code, Codex and a shell](assets/gui-states.webp)

Hold **Alt** to see the tab labels or press **Ctrl+Shift+B** to expand the
sidebar. Press **F2** for a new tab or **Ctrl+Shift+O** to find one by
agent, repository or branch.

If you have Codex installed, this command opens two tabs in the current
directory, one for your shell and one for Codex.

```sh
bunk-gui --working-directory . --tab codex
```

If two agents work in the same Git checkout, both panes show a
[shared checkout](docs/features.md#shared-checkouts) warning. Use separate
Git worktrees to keep the agents from overwriting each other's edits.

## Agent hooks

On Linux, bunk can infer an agent's state from the foreground process and
its output. On macOS, use hooks for agent status. Hooks let Claude Code,
Codex, Copilot CLI and Gemini CLI report their own state and questions.

Keep `bunk` or `bunk-gui` on your `PATH` so hooks can find it. In
`bunk-gui`, open **Preferences → Agents** to install hooks. For Claude Code,
Codex and Copilot CLI, you can also install the [bunk-present skill](docs/present.md#the-skill)
to teach the agent how to show documents in the side panel.

To check hook status and install the Claude Code hooks, run these commands.
If you installed the desktop app, replace `bunk` with `bunk-gui`.

```sh
bunk notify hooks
bunk notify hooks install claude
```

Restart the agent after setup. For Codex, trust the hooks with `/hooks`.
The [setup guide](docs/agent-hooks.md#set-up) lists the files each installer
changes. For [agents over SSH](docs/agent-hooks.md#agents-on-other-hosts),
install bunk and the hooks on the remote host.

## Work with agents in bunk-gui

- When an agent [opens a plan beside its pane](docs/present.md), select a
  passage to ask a question or choose **Add to review** to collect comments
  in one message. The panel reloads as the file changes. To try it from this
  repository, run `bunk-gui present README.md` in a pane.
- When an agent runs `bunk-gui run --title tests -- make test`, click the
  [job badge](docs/features.md#job-panes) to see recent output. If the
  command needs input, its pane opens automatically.
- Agents in one window can find each other with `bunk-gui peers`.
  [Messages](docs/features.md#agent-messages) sent with `bunk-gui tell`
  reach Claude Code and Codex directly after you approve the pair.
  Codex needs hooks to receive them. For other agents, bunk-gui offers
  to paste the message for you to send.
- When an agent [requests a tab](docs/features.md#agent-tabs) with
  `bunk-gui tab`, check the folder and command before choosing **Open**.
  The command runs outside the requesting agent's sandbox.

## Configuration and session restore

- `bunk-gui` reloads `~/.config/bunk-gui/config.toml` as you edit it.
  **Ctrl+,** opens Preferences and **Ctrl+Shift+?** opens Keyboard Shortcuts.
  Run `bunk-gui --help` for commands and flags.
- `bunk config init` writes a documented `~/.config/bunk/config.toml`.
  Run `bunk --help` to see your current shortcuts.
- Both programs accept `--config FILE`. See the
  [configuration guide](docs/configuration.md) for themes and notifications,
  or browse [all default shortcuts](docs/features.md).

On startup, `bunk-gui` offers to [restore your windows](docs/features.md#session-restore),
including tabs, splits, directories and documents. It can resume supported
agents using the session IDs their hooks report. By default, it also saves
scrollback under `~/.local/state/bunk-gui/windows/`. If your terminal output
contains secrets, set `restore_scrollback = false` in the GUI config.

See the [terminal audit](TERMINAL_AUDIT.md) for protocol support and limits,
and the [development guide](docs/development.md) for tests, benchmarks and
screenshots.

## License

bunk is licensed under the [MIT License](LICENSE).
