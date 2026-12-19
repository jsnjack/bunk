# bunk-gui

The design decisions of bunk-gui (`cmd/bunk-gui`), the GTK4 front end: its
keys, pointer and focus handling, windows and processes, tabs and the rail,
context menus, session restore, and how it draws images, box drawing, wide
glyphs and colour emoji. Read it before changing `cmd/bunk-gui` or
`internal/restore`, and before changing a default key.

The other files in docs/: [architecture.md](architecture.md) is the file
index, [terminal.md](terminal.md) covers the emulator, sessions and bunk's
TUI, [gui.md](gui.md) covers bunk-gui,
[badges-and-themes.md](badges-and-themes.md) the badges and themes both front
ends share, [agent-internals.md](agent-internals.md) agent status, hooks and
notifications in the code, and [testing.md](testing.md) the tests, benchmarks
and test recipes. [features.md](features.md),
[configuration.md](configuration.md), [agent-status.md](agent-status.md) and
[agent-hooks.md](agent-hooks.md) are the user guides,
[remote-agent-status.md](remote-agent-status.md) records how remote agent
status was designed, and [development.md](development.md) is the short tour of
the code.

## Default keys

- bunk-gui's default keys are the keys the user presses today in bunk's
  TUI inside Ptyxis. They are bunk's TUI defaults plus Ptyxis's shortcuts,
  with the user's own Ptyxis keys: F2 opens a tab and Ctrl+Left/Right
  switch tabs. Ctrl+Up/Down switch tabs too, at the user's request, to
  match the rail's vertical list. A change to a default needs the user's
  agreement; `TestDefaultKeys` lists every action's keys.
  - Ctrl+C copies only while text is selected, and ends the selection, so
    the next Ctrl+C reaches the program; with nothing selected it sends ^C.
    Ctrl+Shift+C always copies. The rule follows `keyCombo.collides`: a copy
    key a terminal program may use falls through without a selection. Any
    key sent to the program ends the selection too, as in bunk's TUI.
  - Ctrl+V and Ctrl+Shift+V paste text. An image goes as the path of a PNG
    file in the temporary directory, as in bunk's TUI, and agents attach
    it. PNG bytes on the clipboard, as screenshot tools offer them, go to
    the file as they are; other images are decoded and saved as PNG. With
    neither on the clipboard, Ctrl+V sends ^V; Ctrl+Shift+V sends nothing.
  - While the find bar has the keyboard, Ctrl+C and Ctrl+V edit its text,
    and Ctrl+N, Ctrl+P, Enter and Esc step through matches and close it.
    Elsewhere Ctrl+N, Ctrl+P, Enter and Esc reach the program.
  - Ctrl+Shift+PgUp/PgDn move the selected tab in `App.tabs`, which orders
    the rail, the bar, Alt+1…0 and the report's tabs. Dragging a tab moves
    it too (`tabdrag.go`): a gesture on the tab list claims the press past
    8 px, so the tab's button never clicks. A line marks the slot, and the
    release moves the tab. Chrome rebuilds wait while a tab is pressed, so
    a status change cannot replace the button being clicked.
  - The shortcuts window marks keys terminal programs use (Ctrl+C, Alt+A,
    F2 and others) with ⚠. Passthrough (Ctrl+F12) sends all of them to the
    program. Each key is a chip: a click captures a key in its place, ×
    removes it, and + adds one. A row's chips are rebuilt only when its
    keys change, because a button replaced under the pointer can miss the
    next click.
  - The switcher lists the tabs in their order (`App.tabs`), and a
    status change never moves a row: a notice takes the directory's
    place on the second line, and the state label has a fixed width.
    Up and Down move a cursor, which starts on the first match and stays
    on its tab as rows are rebuilt; Enter opens its tab. A row's × closes
    its tab as the rail's × does, without asking; the switcher stays open,
    the filter field keeps the keyboard, and a cursor whose tab closed
    stays at its place (`TestGUISwitcherClose`).

## Pointer and focus

- bunk-gui's pointer and focus handling matches bunk's TUI. The
  scrollbar thumb can be dragged while it shows (`grabThumb`). A selection
  dragged to the top or bottom row keeps scrolling (`edgeScroll`), and the
  wheel during a drag moves the selection's end with the view. Shift+PgUp
  and Shift+PgDn scroll half a page. Focus events (DECSET 1004) go to the
  focused pane of the selected tab in the active window
  (`focusreport.go`). `TestGUIScrollbarDrag`, `TestGUISelectionDrag` and
  `TestGUIFocusReports` check them.

## Divider shares

- While a divider is held, bunk-gui shows the split's shares on it
  (`splitratio.go`). A legacy event controller written in C sees the press
  first, because gotk4 v0.4.1 passes a GdkEvent to Go handlers as a
  GObject and GLib asserts. GtkPaned's `position` updates the label, and
  the release hides it. `gtk_widget_measure` includes the margins that
  place the label, so they are subtracted. bunk's TUI has no divider to
  drag.

## One process per window

- Each bunk-gui window is its own process. The application is non-unique,
  and each process has its own notify socket. New window (Ctrl+Shift+N,
  the menu) starts bunk-gui again with `--working-directory` set to
  `new_dir` (home by default), in a new session, with an XDG activation
  token so the window takes the focus. A window started any other way
  starts its first tabs in `new_dir` itself (`startDir`). The
  desktop entry's `new-window` action gives GNOME Shell's app menu the same
  item: Shell offers no New Window for a running GTK application without
  one. On the test compositor the window is recorded in `--report`
  (`windows`) and not started.

## A systemd scope per pane

- Each bunk-gui pane runs in a systemd scope of its own (`scope.go`), as
  VTE's terminals do. GNOME starts bunk-gui in
  `app-gnome-<app ID>-<PID>.scope` with `OOMPolicy=stop`. A program that
  the kernel's OOM killer ended in a pane therefore stopped that scope,
  which closed bunk-gui with every pane.
  - `newPane` asks the user's systemd on the session bus
    (`StartTransientUnit`) to move the child into
    `bunk-gui-<PID>-pane-<ID>.scope` in `app.slice`.
  - `OOMPolicy=continue` ends only the process the kernel picked, so the
    pane's shell and agents go on. `CollectMode=inactive-or-failed` removes
    the unit when its last process ends, also after a kill.
  - systemd moves the child about 15 ms after it starts. A process forked
    before then stays in bunk-gui's scope.
  - Without systemd on the bus, as on the window tests' bus, the pane stays
    in bunk-gui's scope, logged at debug level. `TestPaneScope` checks the
    call against a fake systemd.
  - bunk's TUI is unchanged: its panes share the host terminal's scope.

## Tabs with several agents, and the rail

- A bunk-gui tab can hold several agents in split panes. Its label keeps
  the name and repo of the first pane with an agent (`Tab.agentPane`),
  so it does not change as the agents change state. Its location lists
  every pane's places as the pane's context badge names them
  (`badges.Places`: the container, then the ssh or mosh host; sudo and su
  are left out), so the tab and the badges agree (`tabLoc`). Each kind
  shows once, with its names in pane order, the agent's first: "⬡ fedora
  · ⇄ ti-ci, int-build". The open rail wraps it onto a second line, the
  switcher cuts it at 36 characters, and the tooltip holds all of it
  (`TestGUITabHosts`).
  "+N" counts the agents in its other panes. The dot and its colour show
  the most urgent state among them (`stateOrder`): needs-you is the amber
  of the dot, ring and label, never a fill, because only the selected tab
  is filled in the bar and the rail (`TestGUIRailSelectedOnly`), and the
  rail shows that agent's notice as "agent: notice". The tooltip lists
  every agent. Notifications are per pane, as in the TUI, and Alt+A
  focuses the pane that needs the user. The collapsed rail draws every
  tab as one ring (`railring.go`, `rail_style = "ring"`, the default):
  closed for one pane, else an equal arc per pane in its state's
  colour, a plain shell's arc dimmed, around an empty centre. Each arc
  faces its pane (`ringArcs`): with each split halved, as in the map,
  the arcs go round in the order of the panes' directions from the
  tab's middle, turned to lie as close to them as they can, so panes
  side by side get the left and right halves. Past 6 panes the count shows under it.
  With `rail_style = "map"` (Preferences offer both) a tab shows its
  state glyph, and a tab of 2 to 4 panes is drawn as a map (`railMap`): a cell per pane, placed as the
  splits place the panes with each split halved, holding its agent's or
  command's dot, or ○ for a plain shell as in a one-pane tab. More
  panes show the most urgent dot over the pane count. A click still
  selects the tab. A pane without an agent takes part with its command
  mark (`alert.Mark`): running, or done or failed
  until the user looks at it, labelled by the command's name. The ring,
  the map, the pane count and the tab's state come from the panes in
  sight (`Tab.inSight`, a copy of the tree without the job panes that
  `outOfSight` hides), since a job pane out of sight is a badge on its
  agent's pane; a zoom still counts every pane.
  - Holding Alt alone for `rail_peek_delay` (200 ms by default) labels each ring
    (`railpeek.go`) with its Alt+N key and two lines. The first names
    the place, because most tabs run the same agent and the place is
    what tells them apart: the tab's name if the user gave one, then the
    repo in bold and its branch in amber (grey for main and master, so
    a feature branch stands out), or a folder with its parent dimmed and
    its last part in bold. The second, smaller, holds the state dot, the
    agent and the places it runs. The labels are 38 px tall, inside the
    rail's 44 px pitch, and all as wide as the widest, so the places
    start in one column. Another key first,
    such as Alt+A or a shell's Alt+B, shows none. The labels float in
    `App.overlay`, so the panes keep their size, and take no clicks.
    Under them a scrim, the switcher's backdrop, dims everything right
    of the rail, so pane text does not crowd the labels; it starts at
    the rail's edge, so the rings stay bright beside their labels.
    Alt+N under them switches tabs. Releasing Alt, an inactive window,
    a dialog, the switcher and leaving the collapsed rail hide them.
    after-paint places them beside their items, because GTK knows the
    items' places only once it lays them out. `GtkFixed` gives a child
    its minimum width, an ellipsizing label's "…", so each label asks
    for its natural width; `TestGUIRailPeek` checks none is cut.

## Tab names

- The user can name a bunk-gui tab (`tabname.go`): a double-click on it,
  "Rename tab…" in the menu, or `rename_tab`, which has no default key.
  The name (`Tab.name`) replaces the agent or process name in the rail,
  the bar and the switcher; the dot, state, repo ⎇ branch, location and
  notice stay, and the tooltip starts with the name, then the agent. An
  empty name gives the automatic one back. The double-click is watched
  on the tab list, like tab dragging: the first click selects the tab and
  rebuilds the items, so the tab is the one under GTK's first press. The
  dialog's sheet maps its content a frame after it opens, and GTK drops
  keys for unmapped widgets although the entry already has the focus;
  window tests wait for `rename.ready` before they type.

## Context menus

- bunk-gui has context menus (`ctxmenu.go`). Their popover hangs on the
  root box, because refreshChrome replaces the tab items under it.
  - A right-click on a tab, caught on the tab list like the rename and
    drag gestures, opens its menu without selecting it: Rename…, Copy
    directory, Mark as seen, Mute notifications, Show documents, Open in
    panel…, Close tab and Close other tabs.
  - Mark as seen does what looking at each pane does (`AckSeen`, and
    the tracker sees the panes watched once): done and inferred needs-you
    clear, command marks clear and notifications go. A reported needs-you
    stays, as the agent still waits.
  - A muted tab's panes run the tracker with notifications off, so a
    shown notification is withdrawn and marks stay. Muting lasts for the
    window's life and is not restored.
  - A right-click in a pane opens its menu, the link under the pointer
    first. While the program reports the mouse, the right-click goes to
    it and Shift+right-click opens the menu, as in VTE.
  - Closing from a menu asks while a pane runs more than an idle shell
    (`Pane.busy`, as quitting does); the close_tab key does not ask.
  - The switcher marks the selected tab's row as current, and its cursor
    starts on the first other row, so the switcher's key and Enter switch
    away. `TestGUITabMenu`, `TestGUIPaneMenu` and
    `TestGUISwitcherCurrent` check them.

## Preferences

- The preferences window (`prefs.go`) is an `AdwPreferencesDialog`, built
  from libadwaita's widgets, with four pages: General (tabs, new tabs,
  session restore, the settings file and the shortcuts), Appearance
  (themes and text), Notifications and Agents. Each section is a group of
  rows, and each row is one setting: its title on the left, one control on
  the right, and any explanation or unit in its subtitle. Hand-placed
  labels and boxes in one long column made the window hard to read, and a
  row also makes its title clickable and searchable (the dialog's search
  finds rows by title on every page).
  - The themes are a grid of cards, each drawn as a small terminal in the
    theme's colours (`themeCard`), the chosen one outlined in the accent.
  - The Agents page has one expander row per agent for its hooks and its
    bunk-present skill, which the banner already sets up together: its
    subtitle sums up both, Set up (or Update) installs what is missing or
    outdated, and the expanded row shows each file and Copy snippet.
  - A change is written at once and needs no message, because the
    control shows it. Refusals, warnings and errors are toasts at the
    foot of the dialog; `--report` keeps the last one in `prefs.message`,
    and a plain save clears it.
  - Two-way choices are toggle groups, a few choices are radio rows, and
    on/off settings are switch rows. A setting that depends on another is
    insensitive while it does not apply: the rail's rows while the tabs
    are on top, scrollback without restore, the agent states without
    desktop notifications. Long commands' mark does not depend on
    notifications, so its row stays usable.
  - Text fields are `AdwEntryRow`s with an apply button, so a typed value
    that is not saved yet shows a ✓; Enter applies too.
  - The font is chosen in GTK's font dialog at the family level, limited
    to monospace families. In GTK 4.24, Enter on a row the keyboard
    focused but did not select closes the dialog unchanged and logs a
    GLib critical; Space selects the row first, as the test does.
- Tests reach the controls by name (`controls`). The name points at the
  part a click edits: a spin row's text, a toggle's label, a switch or
  radio row. `pref-scroll` (and `showPreferencesAt`) shows the control's
  page, expands the rows it is in, moves the focus to it and scrolls it
  into view, and finishes only once it is laid out there; without the
  focus move, the viewport scrolls back to the widget that had it. A row
  that expands can reach past the dialog's edge, so a test scrolls to a
  field after expanding its row. `prefs.animating` is true while a row
  expands or collapses, and `prefs.font_dialog` while the font dialog is
  open.

## The document panel

bunk-gui shows documents that agents present in a side panel per tab
(`panel.go`, `docs/present.md`). The panel sits beside the tab's panes
in `Tab.page`, a GtkPaned: the pane tree is untouched, and hiding the
panel gives the panes their width back.

- Documents are HTML and Markdown (`present.Kind.Document`), which
  agents write and hooks report; the skill and the session note ask for
  HTML first, because it can be interactive. Any other file the user
  previews (`present.Preview`): images, video and audio in a page that
  loads the file, text highlighted by its name, all served at
  `doc-N/NAME?bunk-preview` (`present.RenderPreview`); a PDF loads as it
  is into WebKit's PDF viewer. A response WebKit cannot show is refused,
  not downloaded, and the status line says so.
- "Open in panel…" (`open_in_panel`, the header, the tab's menu, the
  main menu, `documents` in a tab without documents) opens a GtkFileDialog
  in the focused pane's directory; files dropped on `Tab.page` preview
  too. Their questions go to the tab's agent.
- HTML pages get bunk's assets (`present.AssetsURL`, allowed by
  `htmlCSP`) and the theme's colours first in their head
  (`present.ThemeCSS`, `present.InsertHead`); the page runtime works on
  any page. A browser gets a copy of such a page that loads the assets
  from disk (`present.NeedsPage`, `WriteStandalone`), with a policy first
  in its head that keeps it off the network (`standaloneHTMLCSP`).
- Browser copies follow their file: `openExternal` marks the document
  (`panelDoc.browser`), and each change of its file writes the copy again
  off the main loop (`refreshCopy`). `WriteStandalone` writes a new
  `version.js` (`bunkVersion("…")`) with every page, and the copy's
  `bunk-live.js` loads it as a script every 1.5 s, since a file: page
  cannot fetch, and reloads when the version changes.
- "Save to share…" (`pickExport`, a GtkFileDialog that offers
  `present.ExportName`) and `bunk present export` write a copy that holds
  everything (`present.Export`): bunk-doc.js and the stylesheets inline,
  each with `data-bunk-asset`, and the libraries the page names
  (`libraryUse`, matched on the page and its own scripts, not on asset
  URLs) as gzipped base64 in `<script type="application/x-bunk-asset">`.
  `<meta name="bunk-export">` turns the runtime's `load` into `unpack`
  (`DecompressionStream`, then the code as an inline script), so the copy
  works under `htmlCSP` too, which allows inline scripts but not `data:`
  ones. Its own policy (`exportCSP`) allows nothing from outside. Images
  become `data:` URLs; files go by `present.DocFile`, the panel's own
  rule. `TestGUIPresentExport` draws both kinds of copy in the panel from
  another directory.
- Pages for a browser follow the system's colour scheme
  (`present.Options.System`): the panel's theme for its own darkness and
  bunk's default theme for the other, the dark one under
  `@media screen and (prefers-color-scheme: dark)` so print is light, each
  code style only in its own scheme, and no `data-bunk-theme`, so the runtime reads `--bunk-dark`.
  When the scheme changes, the runtime draws Mermaid diagrams again from
  their kept source (`data-bunk-src`). Pages in the panel keep the theme.
- `bunk-doc.css` keeps text at a readable width, the measure
  (`--bunk-measure`, 80 characters with the padding), and makes
  `#bunk-doc` at least that wide. The article grows to fit a table, or
  a block that holds one, up to the width of the page, so a wide table
  scrolls only when the panel or browser window is too narrow for it.
  Other blocks keep to the measure; headings and rules span the article
  without widening it (`contain: inline-size`). File previews
  (`.bunk-file`) fill the page. `TestGUIPresentMarkdown` measures both
  widths.
- A document counts as loaded only once a load of its address committed
  (`panel.committed`): a load that a newer one cancelled still finishes.
- `bunk present FILE` (or `bunk-gui present`) sends a present request
  over the notify socket with the pane's token. bunk-gui answers
  "shown" and opens the file in the panel of that pane's tab. bunk's TUI
  has no presenter and answers "unsupported", so the CLI opens the
  browser: a Markdown file rendered by `present.WriteStandalone`. For
  "unknown" or a closed socket it opens the browser too, and prints a
  line that says why (`panelMissed`); under Codex's shared daemon
  (`codexDaemonAbove`, which walks `/proc` for `codex app-server
  --managed-daemon`) another line names the setting that turns it off.
  EPERM or EACCES from the socket means a sandbox blocks it, as Codex's
  does: the CLI exits 1 and asks to be run outside the sandbox, rather
  than open a browser.
- Documents show in WebKitGTK 6 views (`webview.go`, cgo). One
  ephemeral network session and web context serve them all; WebKit runs
  page content in its sandboxed web process. Permission requests are
  denied, and a navigation leaves the document only when the user
  clicks a link, which opens in the browser.
- While the keyboard is in the panel (`App.focusedPanel`), the search
  action opens a find bar over the page (`panelFind`, WebKit's find
  controller: case-insensitive, wrapping, counted through
  `counted-matches`, which does not name its query, so only the last
  search's count is taken), and the text size actions zoom the panel's pages
  through `zoomSteps` (`panel.zoom`, kept by session restore), and the
  zoom action gives the panel the whole tab (`setFocusMode`: the panes'
  holder hidden, so the panes keep their size and their programs see no
  resize; the panel's width comes back through `place`). A question or a
  review pasted into a pane ends it. Passthrough of the focused pane does
  not hold keys there. The keys stay the user's: no action got a new
  default key.
- A link the user clicks to another file of the document's origin is
  presented as a document of its own (`panel.follow`), under the panel's
  limits (`docFile`), and scrolls to the link's fragment (`anchor`). Had
  it loaded in place, the panel would reload and ask about the first file
  while showing the second. Navigations the user did not start, by
  scripts or in frames, still load in place: WebKit does not say whether
  one is the main frame's. Back (`panel.history`) shows the documents
  shown before; each document keeps its scroll position (`lastY`), read
  just before another document loads.
- The header's drop-down lists the tab's documents. A choice in it shows
  the document from an idle callback, and `syncPick` splices its one
  StringList only when the names change. The choice arrives while GTK is
  still in the drop-down's list; replacing the model there freed rows the
  list went on to use, which logged a failed GObject assertion and
  crashed a long-running bunk-gui (`TestGUIPresentPick`).
- Pages load through `bunk-present://` (`presentserve.go`): `assets/`
  serves the page runtime, Mermaid, KaTeX, ECharts, Graphviz (Viz.js),
  D3 and highlight.js embedded in
  `internal/present`; `doc-N/` serves document N's directory, each
  document its own origin. Hidden files, symbolic links out of the
  directory and, for a document in the home directory or `/` (compared
  with symbolic links resolved), every file but the document itself are
  refused. HTML gets a Content-Security-Policy, as a header and first
  in its head, that blocks the network, `file://` and form submission.
  Markdown passes only attribute-free structural tags of raw HTML
  (`present/rawhtml.go`, `<details open>` aside) and turns GitHub's
  alerts into callouts (`callout`). Files are read and rendered
  off the main loop: a 2 MiB Markdown file with code takes 1.5 s.
- The directory is watched (GFileMonitor). A change of the file, of an
  image the Markdown names (`mentions`) or, for HTML, of an image or a
  page's code, style, font or media reloads after
  250 ms: Markdown swaps the article in place (`bunkDoc.replace`),
  keeps the reader at the same heading and marks the sections whose
  `data-bunk-hash` changed; HTML loads again and scrolls back. A page
  whose web process ends loads again once until its file changes.
- The page runtime's kit (`bunk-doc.js`, `kit`): components switched on
  by markup (sortable and filterable tables, tabs, steps, an outline,
  diffs, copy buttons) and set up once per element (`data-bunk-kit`), so
  `bunkDoc.replace` and repeated renders leave them be. Markdown pages
  carry `class="bunk-md"` on the article, which makes every table
  sortable and long ones filterable. Copy uses the async clipboard API
  from the click, which needs no clipboard access setting; where it fails,
  the code is selected for Ctrl+C.
- Mermaid diagrams in hidden places (`drawDiagram` in `bunk-doc.js`):
  Mermaid measures labels as it lays a diagram out, and in a hidden tab or
  step, or a closed `<details>`, everything measures 0. Mermaid 11.4.1
  then fails on any flowchart with an edge label ("Could not find a
  suitable point for the given distance") and draws its "Syntax error in
  text" picture. So a diagram without a layout box is drawn in a copy
  laid out out of sight (a `div`, which the `pre.mermaid` selectors miss),
  and the drawing moves into place. Drawing it when its tab opens instead
  would come after `data-bunk-rendered`, too late for `bunk present` to
  hear of its problems. An error while drawing is a page problem, like
  one while parsing.
- Diagrams and graphs (`fitDiagram`, `openZoom` in `bunk-doc.js`): once
  drawn, each SVG gets its own width (Graphviz's width attribute, else
  the viewBox, since Mermaid's width is 100%) and a max-width of
  `max(100%, 3/4 of it)`. Shrinking any further left a wide flowchart's
  text a few pixels high, and the panel's zoom could not help, because the
  drawing shrank again to fit. Its `.bunk-diagram` box widens the article
  as a table does, and a drawing that still scrolls sideways counts as a
  page problem, so an agent learns to lay it out top to bottom. The zoom
  view draws a copy of the SVG over the page (`position: fixed`) and
  sizes it, rather than scaling it with a transform, so its text stays
  sharp at every scale. The copy's duplicate ids still resolve, to the
  original's identical markers. `bunkDoc.replace` and a change of colour
  scheme close the view. `TestGUIPresentDiagrams` covers both.
- The list of documents (`restore.Doc`, `documents.json` beside the
  windows' directory, so the window store never reads it as a window):
  every window records each document a panel lists (`recordDoc`, off the
  main loop under `documents.lock`), with the presenting pane's repository
  or folder and its agent's conversation. A person reopening a document
  keeps the conversation that presented it; a restored window changes
  nothing (`keep`). The Documents page is a panel mode, not a document
  (`panel.home`, `cur` nil): `bunk-present://documents/` renders the list
  off the main loop (`present.RenderDocuments`, its filter in the asset
  `bunk-documents.js`, as the page's policy allows no inline script), and
  its `open?path=` links show a document only while the page is up, so no
  other page opens files through them. The conversation's documents come
  back through the SessionStart hook (`internal/notify`), which lists them
  with ordinary present requests, rather than through bunk-gui watching
  statuses: agents report their session ID at the first prompt, the hook
  at resume. `TestGUIPresentDocumentsPage` and `TestSessionStartDocs`.
- Page problems (`present/problems.go`): every view runs
  `ProblemCatcherScript` in bunk's isolated world before the page's own
  scripts; DOM events reach every world, so it records the page's script
  errors, unhandled rejections and policy violations. The page runtime
  records diagrams that do not parse or draw, and formulas that do not
  parse, in `<html data-bunk-problems>` and sets `data-bunk-rendered` once it has drawn.
  Files of the document's origin that were not served come from
  `serveScheme` (`webView.notServed`). `panel.collect` reads them all once
  the page has drawn (`ProblemsScript`, at most `collectWait`), shows the
  count in the status line and answers the checks of `bunk present`
  (`notify.Presenter`'s check, `addCheck`); `panelDoc.pending` keeps a
  check from reading a page while its new version loads. A change of the
  file while its page is still loading whole (`inFlight`) loads it again,
  rather than swap the new text into the page on its way.
- What an edit changed (`changes.go`): `present.SectionsScript` reads
  the page's sections (text from one h1-h4 heading to the next, diagrams,
  charts, graphs and math as their source, the kit's controls left out)
  before an HTML page loads again or Markdown swaps its content
  (`saveSections`) and after (`compareChanges`). `compareSections` keys
  sections by heading id, else title; `wordDiff` is an LCS over words,
  bounded by `maxDiffCells`, and the "N changed" popover shows it as Pango
  markup. HTML headings get `data-bunk-changed` (`MarkChangesScript`);
  Markdown keeps the runtime's own marks.
- Before an HTML page loads again, or another document takes the view,
  `present.SaveStateScript` reads in bunk's isolated world which
  `<details>` are open, what form controls hold and which tabs
  (`role="tab"`) are selected; `RestoreStateScript` gives it back once the
  page has loaded, before the scroll: it sets the controls with input and
  change events and clicks the tabs, so the page's scripts follow. Elements
  match by id, a control by name and value, else by place.
- Closing a tab ends its view's web process (`closeWebView`); `--report`
  counts the live views (`run.web_views`) and the web processes running
  (`res.web_processes`).
- A panel out of sight, in a hidden tab or closed, ends its page's web
  process after `--panel-suspend` (5 minutes; `panelsuspend.go`). Each page
  holds 40 to 150 MB and as much again in GPU buffers, which an integrated
  GPU takes from the same memory. The view's unmap, and any load out of
  sight, start the wait; its map ends it. `suspend` keeps the reader's place
  as `leave` does (the scroll position, `SaveStateScript`) and the sections
  (`saveSections`), waits while the page loads or a check waits for its
  problems, and marks the document not loaded, so `present`, `toggle` and
  `reload` treat it as a document not shown yet. `crashed` ignores the end it
  asked for. `resume` shows the document again; when its file changed
  meanwhile, the load compares sections as a reload would
  (`TestGUIPresentSuspend`).
- "Ask the agent" (the header button, or the context menu on selected
  text) reads the selection and its heading in an isolated script world
  (`present.SelectionScript`), which page scripts cannot change. The
  question is pasted into the pane that presented the document, else the
  tab's agent, as one bracketed paste without Enter; the pane takes the
  focus, and the user sends it. Without bracketed paste it is one line.
- The question box is a GtkTextView: Enter pastes, Shift+Enter starts a
  line. "Add to review" keeps the question as a `reviewItem`; the Review
  button lists them and pastes `reviewMessage` to the first comment's
  pane. Passages are highlighted with the CSS Custom Highlight API
  (`present.MarkQuotesScript`, isolated world), which leaves the page's
  DOM alone, and marked again after each load and swap. A review lives as
  long as the window: session restore does not keep it.
- Page replies: each view registers the script message handler
  `bunkReply` in the page's world; `bunkDoc.reply` and `[data-bunk-reply]`
  post `{text, section}`, and `panel.pageReply` opens the question
  popover with it, without a quote. A legacy event controller written in C
  (`bp_input`, as gotk4 cannot pass a GdkEvent to Go) stamps the user's
  clicks and keys in the page, and a reply more than `replyGrace` (2 s)
  after the last is dropped, so a page cannot open the popover by itself;
  the user still pastes it, and sends it in the pane.
- Hook snippets run `present --hook AGENT -` after the agents'
  file-writing tools. A reported Markdown or HTML file is listed in the
  panel; `[present] auto` opens the panel for it. Without it, a document
  new to a hidden panel counts in `panel.unseen` (the menus' "Show
  documents (N new)") and gets a toast with Show (`noticeListed`), which
  later listings retitle while it is up rather than queue toasts. Before a plan approval
  (Claude Code's ExitPlanMode, with `planFilePath`; Copilot CLI's
  exit_plan_mode, with the session's `plan.md`) the same command shows
  the plan with the panel open.
- Agents cannot see their environment, so the snippets' SessionStart hook
  (`present --session-start AGENT -`) tells them, in a bunk-gui pane
  only (`TERM_PROGRAM=bunk-gui`), that the panel is there and how to
  present (`sessionHint`), in each agent's additionalContext form. The
  same note tells them to run long commands with `bunk-gui run` (Job
  panes), and the skill's "Long commands" section has the details: the
  skill's description names that task too, so agents load it for it.
- `bunk present install AGENT` writes the bunk-present skill
  (`skills/bunk-present/SKILL.md` for claude, codex and copilot), which
  tells agents when and how to present; Preferences offers it too. Its
  description names the task, not the environment variable, because
  agents choose skills by it.
- Session restore keeps each tab's documents, the one shown, the panel's
  width and whether it is open. Restored questions go to the tab's agent.
  A tab not shown yet has no width, so the panel takes its width when
  GTK first lays the tab out (`max-position`), as restored splits do; a
  hidden panel loads its document when it opens.
- Window tests drive the panel with `present`, `present-eval`,
  `present-wait`, `present-select`, `present-ask`, `present-toggle` and
  `present-back`, point at an element of the page with
  `ptr-at doc SELECTOR` and at the drop-down with `ptr-at panel-pick`
  (`TestGUIPresentMarkdown`, `TestGUIPresentHTML`, `TestGUIPresentListed`,
  `TestGUIPresentLinks`, `TestGUIPresentFindZoom`). `keyboard_focus` is
  `panel` or `panel find` there.

## Job panes

- An agent runs a long command (tests, a build, a dev server) as
  `bunk-gui run [--title T] -- CMD` (`cmd_run.go`, `internal/jobs`), and
  CMD shows in a job pane below the agent's pane (`jobpane.go`).
  - `jobs.Run` starts CMD on a PTY of its own, inside the agent's sandbox
    and process tree, so the agent's time limits and stop button still
    apply; it passes SIGINT, SIGTERM, SIGHUP and SIGQUIT on to CMD's
    process group. It keeps a job directory, `job-*` under
    `/tmp/bunk-gui-UID/jobs`: `job.json` (the pane's notify token, the
    command, the title, Run's pid), `out` (CMD's terminal output as it
    came, started again past 64 MiB), the FIFO `in` (frames of keys and
    the pane's size) and `exit` (the status, written last). Run fills a
    hidden `.job-*` directory and renames it, so a window sees each job
    once, complete.
  - Files connect the two sides, not the notify socket, because Codex's
    sandbox refuses to connect to a Unix socket but lets commands write
    to /tmp; `$XDG_RUNTIME_DIR` is closed to it too. The root and every
    file in it must be the user's own and private (0700, 0600), and both
    sides check it. `BUNK_GUI_JOBS_DIR` moves the root, for the window
    tests.
  - The agent gets CMD's output as plain text on Run's stdout: escape
    sequences go, a line that a carriage return or an erase starts again
    keeps its last state, and a line that has not ended (a prompt) follows
    after 300 ms. Run exits with CMD's status, 128+N for a signal. CMD's
    standard input is the pane; PAGER and GIT_PAGER are cat, so nothing
    waits on a pager.
  - Without a notify token, or where the root cannot be made or is not
    private, as in Codex's read-only sandbox, Run makes no job and
    bunk-gui run execs CMD directly (`TestRunOutsidePane`).
  - Every window watches the root with a GFileMonitor, and only the window
    whose pane holds the job's token opens a pane for it. The pane is an
    ordinary pane whose child is `bunk-gui job-attach DIR`
    (`jobs.Attach`): it puts its terminal in raw mode, follows `out` with
    inotify, sends the keys it reads and its size after each SIGWINCH
    through `in`, and exits with CMD's status. Query replies of the pane's
    session travel back the same way, so CMD gets its answers.
  - The first job opens below its agent's pane with a third of its
    height, and later ones beside the last job pane, without moving the
    keyboard focus (`insertPane` with `focus` false). Moving panes
    between GtkPaneds drops the window's focus, and `dropFocus` gives it
    back: to the tab's focused pane in the tab shown, else to the widget
    that had it. An agent in a tab the user is not looking at opens,
    reuses and closes job panes without taking the focus from the pane
    the user types in (`TestGUIJobKeepsFocus`). The job panes of
    the row then share its width equally, and again when one closes or
    shows (`balanceJobs`, `Tab.syncJobs`); a pane that waits to show
    takes no share (`jobColumns`). GTK scales a laid-out split's position
    with its width, so each laid-out split gets its share of the width it
    has now; a new split gets its share of the width it will have, and
    its ratio again once laid out (`newPaned`). While the tab is zoomed,
    or its job panes are hidden, a new job pane stays out of sight.
  - The `jobs` setting chooses when a job pane shows. The pane is in the
    tree from the start, so the session, the size and the query replies
    work as for any pane, but `Tab.outOfSight` keeps it hidden while it
    waits to show (`jobPane.hidden`):
    - `"panes"`: the pane is `pending` until the command
      has run for the reveal delay (2 s), then shows. A command that
      succeeds sooner never shows, and its pane closes at once; one that
      fails sooner shows at once.
    - `"badges"` (the default): the pane is a `ghost`. The agent's pane shows a badge
      for it (`Tab.jobBadges`, `badges.Input.Jobs`): `● tests 3m`,
      `◐ … needs you`, `✓ …`, `✕ … failed`, or a count in the tray
      (docs/badges-and-themes.md). The minutes come from `jobPane.badge`;
      `watchJobInput` syncs the agent's badges when they change, as its
      pane may draw nothing for minutes. The pointer is a hand over a job
      badge or the tray (`Pane.overBadge`, `syncCursor`). A click on the
      badge (`jobBadgeAt` in `mousePress`) opens the peek (`jobpeek.go`): a
      popover with how the job goes and the last 12 lines of its screen,
      read from the hidden pane's session every 500 ms, with Show pane
      (`pinJob`, which also ends a zoom and shows hidden job panes) and,
      once the job has ended, Close. A click on the tray opens the list
      (`openJobsPeek`): a row per job the badges show or count, in their
      order (`listJobs`), with its summary, which peeks at that job, the
      last line of its screen, Show pane and Close, and Close finished
      below. Rows are rebuilt only when the jobs change, so they do not
      move while the user reads them.
    - A hidden pane is never laid out, so it would keep the size of its
      split, which halves with each job beside it; a pending or ghost
      pane gets the agent's width and three tenths of its height
      instead, and its real size once it shows.
    - A ghost whose command fails keeps no pane (`retireGhost`): its pane
      would hold only output the agent already has. The job, with the
      last 12 lines of its screen, moves to its agent's pane
      (`Pane.endedJobs`, at most `badges.MaxJobs`), whose badge and peek
      read it from there; the peek offers Close but no Show pane. Close,
      Close finished job panes or a rerun of the same argv in the same
      directory drops it. The badges are `*jobPane`s, so a job keeps its
      badge without a pane.
    - The agent's pane shows a badge for each of its jobs that is out of
      sight for any reason but a pending reveal: a ghost, hidden job
      panes or a zoom. At most `badges.MaxJobs` (8), the newest. The
      rail adds a line below the tab's notice (`tabJobs`): the first two
      jobs that wait or failed by name, the rest counted, `✕ lint  ●2 ✓1`.
    - In both modes, a job that waits for input shows its pane
      (`watchJobInput`): every 250 ms while jobs run, a command that has
      been quiet for the quiet delay (1.5 s) and whose screen waits for
      input (`jobWaits`: the alternate screen, or a visible cursor after
      a prompt such as `? `, `: `, `] `, `> `, `) `, `$ `, `# `) counts as
      `waiting`; its badges say needs you until it writes again or the
      user types into it (`jobAnswered`). A progress line (`45%`,
      `Building...`) and a hidden cursor do not count.
    - A rerun that takes a shown pane's place shows at once.
    - When an agent's pane closes, its jobs that wait to show show, since
      their badges went with it.
  - A pane whose command succeeded closes after the close delay (5 s)
    (`closeJobLater`), whatever the mode, but not while the user is in
    it (`jobInUse`): it has the focus or the pointer, is scrolled back,
    holds a selection or is peeked at, or the tab is zoomed, since
    closing a pane ends a zoom. It looks again after each further delay.
    `closeJob` keeps a pane alone in its tab and puts the keyboard focus
    back where it was, say in the document panel. A failed job's pane
    stays until the user closes it or a later job takes its place, except
    a ghost's, which leaves only its badge.
  - Finished jobs are news only while someone watches, because a
    success leaves at once and a failure stays: without these two rules
    a tab whose last run passed shows only the failures of the attempts
    before it, and looks broken.
    - A success supersedes the agent's earlier failures
      (`supersedeFailures`, `superseded`): those whose command ended
      before the success's started, in the same directory or one inside
      or above it (`relatedDirs`). Their badges go (`dropEndedJobs`) and
      their panes close as a success's do (`closeJobLater`). The order
      comes from Run's own times, `Started` in job.json and the exit
      file's time (`jobs.EndedAt`), because the window sees a job end
      only once job-attach exits, which can be after the agent's next
      job started; a job without them goes by the window's. A failure
      that overlaps the success, say tests run beside a lint, stays.
    - A tab the user left for the away delay (1 minute) is away
      (`tabAway`, `Tab.left`, which `selectTab` sets through
      `leaveTab`); a tab never shown is away from the start.
      `tidyAway` then closes its finished job panes with `closeJob` and
      drops its failed ghosts' badges, and `jobEnded` calls it for every
      job that ends there, so the job leaves nothing. Running jobs and
      jobs that wait for input stay. A zoomed tab keeps its finished job
      panes, since closing a pane ends the zoom, and so does a job the
      user peeks at.
  - `--job-delays REVEAL,CLOSE,QUIET[,AWAY]` (hidden, `2s,5s,1500ms,1m`)
    sets the four delays; 0 shows at once, never closes, never looks for
    input and never tidies a tab left; without AWAY it is 0.
    `TestGUIJobPanes` and `TestGUIJobPaneReuse` pass `0,0,0`, so they
    see the layout without the timers.
  - A new job takes the place of a finished job pane of the same agent
    (`reusedJobPane`, `replaceJob`), so reruns do not pile up: the pane
    whose job ran the same argv in the same directory, whatever its
    title; else, once the agent has three job panes (`maxJobPanes`), the
    oldest whose job succeeded, then the oldest whose job failed. A
    running job, the tab's focused pane and its zoomed pane keep their
    place; with none to take, the job gets a pane of its own. The new
    pane goes into the old one's node, so the layout stays.
  - The badge is the command mark's: `● TITLE running`, `◐ TITLE needs
    you` while it waits for input, then `✓ TITLE done` or `✕ TITLE
    failed`. When job-attach exits, the pane keeps its output, a dim
    last line (`✓ done in 2m 14s`, `✕ exit 2 after 14s`) and no cursor,
    takes no input, and its job directory goes. Closing a job pane while
    CMD runs only stops showing it; the command goes on in the agent, and
    quit and close never ask about it.
  - `toggle_jobs` (no default key; "Hide job panes" in the main menu and
    the pane's menu while the tab has job panes) hides the tab's job panes
    together: each part of the tree that holds only job panes hides, with
    its divider. A focused job pane gives the focus to its agent's pane.
    Zoom and hidden job panes share `Tab.syncVisible`.
  - `close_finished_jobs` (no default key; "Close finished job panes" in
    the main menu and the pane's menu while the tab has one) closes the
    tab's job panes whose jobs have ended, except a pane alone in its tab,
    and drops the badges of failed ghosts.
  - Job panes are not restored, and RemoveStale drops job directories a
    day old when a window starts. `TestGUIJobPanes` runs two jobs from a
    shell, answers one in its pane, and checks the layout, the focus, the
    badges, hiding and a zoom. `TestGUIJobPaneReuse` checks which pane a
    new job takes, the equal widths, and Close finished job panes;
    `TestReusedJobPane` the choice of pane case by case.
    `TestGUIJobTidy` checks that a quick success never shows, that a
    longer job shows after the reveal delay and closes once the user
    leaves it, and that a failure stays; `TestGUIJobBadges` the badge, the
    peek, Show pane, a prompt that shows its pane, a failure that keeps
    its badge but not its pane, a rerun that takes its place, Close, and
    that the rail draws a ghost's tab as one closed ring. `TestGUIJobTray`
    runs six jobs in a 40-column pane: the failure by name, three running
    badges and the tray, the hand pointer over it, the list with the
    failure first and every row's last line, Close finished, and the
    rail's jobs line. `TestGUIJobAway` checks that a success takes away
    a failed badge and a failed pane in the same directory but not one
    in another checkout, that a return within the away delay keeps a
    failure, and that past it the failure goes, a running job stays and
    a job that fails leaves nothing. `TestInSight` checks the tree the
    rail draws. `TestJobWaits`, `TestJobVisibility`, `TestLastLines`,
    `TestSuperseded` and `TestRelatedDirs` check the rules case by
    case.

## Agent tabs

- An agent asks its window for tabs, each running a command in its own
  directory, with `bunk-gui tab` (`cmd_tab.go`, `internal/jobs/tabs.go`):
  `--name N --dir D -- CMD` for one, `bunk-gui tab -` for a batch of JSON
  lines (`{"name","dir","argv"}`) on stdin. The window opens them only
  once the user chooses Open in a banner (`agenttabs.go`), because the
  tabs run outside the agent's sandbox with the user's rights; there is
  no "always allow". Orchestrators use it to fan out, one tab per app,
  and steer the agents there.
  - `jobs.Ask` files a request beside the jobs, `req-*` under the job
    root (filled as `.req-*` and renamed): `request.json` (the pane's
    token, the tabs or a wait), then `seen` from the window that issued
    the token and `reply`, written all at once. Ask removes the directory
    once it has the reply, and on SIGINT, SIGTERM or SIGHUP; the window
    sees it go and withdraws the banner. Files, not the socket, for the
    reason job panes use them: a Codex agent in its workspace-write
    sandbox can ask too.
  - Both sides check the request (`Request.Check`): at most 32 tabs, each
    with a clean absolute directory and a command a launch file can run
    (`session.ValidResume`), and no control or bidi formatting characters
    in names, directories and arguments, so the banner shows exactly what
    runs. The client resolves `~/` and relative directories and refuses a
    missing one; the window checks again before it shows the request.
  - Without a notify token, or when no window marks the request `seen`
    within 3 s (bunk's TUI, another machine), it prints `No bunk-gui
    window here` and exits 2.
  - The banner names the asking pane's agent (or process) and tab, and
    lists each tab as `name — dir — command` (the command shell-quoted),
    the first eight with the rest in its tooltip. One request shows at a
    time; a new request from the same pane replaces the older one
    (`replaced`), and one without an answer expires after 10 minutes. The
    banner is window-wide, so it shows whichever tab is selected.
  - Open starts each tab after the asking pane's tab, in order, without
    selecting it: the user's shell in its directory, which types
    `bunk-gui resume FILE` once its prompt is quiet (`typeWhenReady`), as
    session restore does, so no shell text is built from the request.
    `--name` becomes the tab's name. When the command ends, the tab stays
    at its shell's prompt.
  - `bunk-gui tab --wait [--timeout D]` waits for the tabs that the
    pane's requests opened (`tabAsk.opened`, by token). A tab has
    finished when its agent is done, failed or idle after working, or its
    command or agent ended, for 3 s (`tabSettle`, so a pause between steps
    does not count), or when it closed. The reply lists `NAME: STATE
    (DIR)`; with `--timeout` the window answers with the states so far,
    and the client exits 3. The waits are checked every 500 ms while any
    runs. Long waits suit an agent's background command, or a loop of
    `--wait --timeout 9m` under a command time limit.
  - A closing window answers its requests and waits with `refused` ("the
    window closed"). `TestGUIAgentTabs` opens a batch, checks the
    banner, the tabs' order, names, directories and focus, waits for two
    fake agents that report done, then denies one request and withdraws
    another.

## Agent messages

- The agents in a window list and message each other with `bunk-gui peers`
  and `bunk-gui tell AGENT` (`cmd_peers.go`, `agentpeers.go`,
  `internal/jobs/peers.go`). Both file a request as `bunk-gui tab` does,
  because Codex's sandbox refuses Unix sockets and local HTTP alike. The
  window knows the sender by its pane's token, so a sender cannot pose as
  another pane.
  - A peer's ID is `a` and its pane's ID plus one, so that it never reads
    as a tab number. `jobs.FindPeer` takes an ID, a tab's name or number,
    or an agent's name, and refuses an ambiguous one with the IDs.
  - `tell` takes the text on standard input alone. As an argument, the
    shell runs what stands in backquotes: in a trial, Codex's answer lost
    its value that way. `Message.check` refuses control and bidi
    formatting characters, so a message cannot act as keys when pasted nor
    change what the banner shows.
  - `internal/inbox` delivers through the agent's own CLI, never by typing
    into the terminal, where a message could land in a half-written prompt
    or answer a permission question. Claude Code: the session's Unix
    socket, found by session ID, else process ID, in
    `~/.claude/sessions/*.json`. Its documentation describes the socket but
    not the registry nor the message line, so an update can break it.
    Codex: `codex queue --thread ID`, with the program of the pane's own
    process. It works with the shared daemon off, as bunk sets it. The
    text is in that command's arguments, which other users of the machine
    can read in /proc while it runs.
  - `jobs.Envelope` names the sender, says that the message is not from
    the user, and quotes it line by line. Codex shows a queued message as
    one the user typed, and Claude Code calls every sender "another Claude
    session", so the text is the only place that says it.
  - The banner asks before two agents first talk (`askTalk`): the receiver
    may have rights that the sender's sandbox denies. The answer is kept
    per pair of panes (`peerAsk.talks`), for both directions, until a pane
    closes or runs another agent. After `talkLimit` messages since the
    user last typed to either (`userTyped`, from `AckAnswer`), it asks
    again (`askGoOn`).
  - An agent without an inbox, a remote one, and one whose CLI did not
    take the message get `askPaste`: Paste shows the pane and pastes the
    envelope without Enter. It needs bracketed paste; without it every
    line would run by itself, so the message is refused.
  - A2A (Agent2Agent) was considered for the transport and not used. It
    needs an HTTP server per agent; neither CLI has one, and Codex's
    sandbox cannot reach one on localhost.
  - `TestGUIAgentMessages` runs fake agents in three tabs: the list, the
    first approval, the answer, the limit, Paste and the shared checkout
    badges. Neither it nor any other test runs the real CLIs. After a Claude Code
    or Codex update, check one message each way by hand.

## Session restore

- bunk-gui restores sessions (`restore.go`, `internal/restore`).
  - Each window holds a slot in `$XDG_STATE_HOME/bunk-gui/windows`:
    `<id>.json` (tabs, split ratios, focus, zoom, and each pane's
    directory, agent, agent session ID, the command its program reported
    through OSC 7577, and ssh or mosh argv), `<id>/`
    with each pane's scrollback (`Session.History`), and `<id>.lock`,
    which the running window holds with flock. Files are 0600, in a 0700
    directory.
  - The layout is written every 2 s when it changed, and scrollback of
    panes with new output every 30 s, off the main thread, and both once
    more as bunk-gui quits. Agent panes skip scrollback: the agent prints
    its conversation again.
  - A start whose slot is new lists the slots no lock holds and shows a
    banner over the panes. Restore builds the newest here, in place of a
    first tab nobody typed in, and starts `bunk-gui --restore ID` for each
    other; Dismiss deletes them. New window (Ctrl+Shift+N) offers them
    too.
  - A restored pane starts the shell in its directory, replays its
    scrollback with a "restored from" line, and types its command once the
    shell has been quiet for 300 ms (at most 5 s): the agent's resume
    command with Enter, or the ssh or mosh command line without it.
    `restore.ResumeCommands` uses the session ID that hooks report
    (`Status.AgentSession`), else the directory's latest conversation
    when no other pane ran that agent there. Remote agents are not
    resumed.
  - A command a program reported through OSC 7577 (`Session.Resume`, Rex's
    Program Resume Protocol) wins over the agent's. Panes get a token only
    while restore is on (`Options.ResumeReports`). The protocol forbids
    building shell text from its arguments, so the pane writes them to a
    0600 launch file under `$XDG_RUNTIME_DIR/bunk-gui/` and types
    `bunk-gui resume FILE` (`restore.WriteLaunch`). That hidden command
    reads and removes the file, changes to the reported directory (one the
    program reported that is gone stops it), finds the program on the
    shell's PATH and execs it, so the program runs once, as a job of the
    shell, after its start-up files. `TestGUIRestoreResumeProtocol`
    restores a script that reports a command with `$(…)` in an argument.
  - A split's ratio is applied when GTK first lays it out (`node.ratio`,
    `newPaned`), so tabs not shown yet get theirs when selected. The
    containers' focus children point at the focused pane, or GTK would
    focus the first pane when the tab is shown.
  - Every orderly end (a quit, the last tab closed, SIGTERM or SIGHUP at
    logout) keeps the slot and stamps `Window.Closed`; a window without a
    live pane leaves none. `restore.Offer` offers the windows closed
    together: the last one closed and each closed within `CloseGap` (1
    min) of the next, so the order the user closes them in does not
    matter. A window closed earlier is deleted. Closed windows are offered
    while other windows run too, so a window closed beside others comes
    back in the next one opened; a crashed or killed one is always offered.
  - Window tests get their own state directory: the harness sets
    `XDG_STATE_HOME_TEST`, which `scripts/headless-gui.sh` turns into
    `XDG_STATE_HOME`. `TestGUIRestoreSession` saves, quits and restores
    with a fake `claude` on PATH that reports a session ID.

## Terminal render textures

- Each terminal view renders into a pool of OpenGL textures (`view.go`,
  `pane.go`). GTK can hold a published texture after the pane disappears.
  On widget teardown, a texture and its GPU fence stay alive until GTK
  releases them. The release callback schedules cleanup on the GTK thread
  with their original GL context. A widget that realizes again gets fresh
  slots so it can draw while GTK still holds an earlier frame.
- A hidden tab keeps no frame (`Pane.unmapped`): GTK still holds the last
  one when the view unmaps, so that texture is retired as on teardown and
  deleted once GTK lets go. Kept for reuse instead, it left every hidden
  tab a texture the size of its pane, about 15 MB at 2496x1600. The
  release callback clears the token's retired texture, because a hidden
  view publishes through the same token again. `--report` counts frames
  no pane shows as `hidden_frames` (`TestGUIViewTextures`,
  `TestGUIHiddenTabsKeepNoFrame`). The GPU memory amdgpu reports did not
  drop with it: each tab still adds 15 to 18 MB maximized, about 5 MB in a
  small window, held below bunk's own GL objects (GTK or Mesa).

## Images and links

- bunk-gui draws image cells as textured quads (`cmd/bunk-gui/images.go`).
  Each placement gets a texture, uploaded on first draw. Drawing uses
  texelFetch when the cell size matches the placement's and linear
  filtering otherwise. Textures of dropped placements are freed; textures
  not on screen are freed oldest first past `--image-gpu-bytes` (256 MiB per
  pane). Links are handled in `links.go`. Ctrl+hover underlines OSC 8 links
  and plain URLs, and Ctrl+click opens them in their default application
  through `gio.AppInfoLaunchDefaultForURIAsync` behind `openURL`;
  Ctrl+Shift+click does the same while the application reports the mouse.
  `gtk.UriLauncher` would go through the desktop portal, which asks which
  application to use until the user has picked one a few times, and fails
  when that dialog is dismissed. `launchRefused` keeps the launcher off the test compositor;
  window tests read the links from `--report` (`opened`).

## Box drawing

- bunk-gui draws box drawing and similar characters itself
  (`internal/boxdraw`), as kitty and VTE do. A font's glyphs for them
  seldom reach the cell's edges, so neighbouring cells showed seams.
  - The set is kitty's 1,098 characters: box drawing, blocks and shades,
    braille, the symbols for legacy computing and their supplement,
    powerline separators, Fira Code's progress bar and spinner, and the
    branch drawing symbols of git graphs.
  - `Atlas.add` puts the mask into the glyph's slot on first use, so a
    frame costs what it did. Bold draws the same mask, and a character
    with a combining mark still goes to the font.
  - A light line is `LineWidth(cellW)` pixels wide: the cell width / 6.5,
    at least 1. A heavy line keeps the light line's parity, so both share
    a centre. A double line is two light lines a light line apart.
  - Fractions of the cell round through one function (`part`), so a half
    block ends where the second row of quarter blocks does. Shades are
    flat coverage (25, 50 and 75%), not dither patterns.
  - Curves, diagonals and triangles are antialiased from signed distance
    functions. Where a line leaves the cell it has the straight line's
    edge, so it meets the next cell's line. `TestLinesMeet` checks every
    edge, and `TestGUIBoxDrawing` compares the window's pixels with the
    masks.
  - bunk's TUI is unchanged: there the host terminal draws every glyph.

## Glyphs wider than a cell

- bunk-gui fits glyphs that are wider than their cell. A fallback font
  draws the symbols that the terminal font lacks, often wider than a cell:
  Noto Sans Math's ⟳ is 21 px wide in a 12 px cell, and the atlas kept
  only its first 12 px.
  - The rasterizer measures each glyph's ink (`fitInk`, atlas.go). Ink
    within a pixel of the cell (cellW/8) keeps its place, so the terminal
    font draws as before. Wider ink moves into the cell, and shrinks when
    it is wider than the cell.
  - Such a glyph (`flagOverflow`) draws across the next cell at full size
    when that cell is blank (`blankAt`, term.go), as in WezTerm; the
    atlas keeps both forms. In the last column or before a character, it
    draws fitted into its own cell.
  - A pictograph (Extended_Pictographic, such as ⚠ ★ ☑ ⚙ ⏺) that the
    terminal font lacks comes from a symbol font (`symbolFamilies`: Noto
    Sans Symbols 2, Noto Sans Symbols, Symbola, DejaVu Sans) before
    fontconfig's fallback. For Noto Sans Mono that fallback is Adwaita
    Mono, which squeezes pictographs into its cell: its ⚠ was a triangle
    10 px wide and 16 px tall. The fonts are named because after a
    monospace font, fontconfig ranks monospace fonts first even for
    "sans-serif". The RPM recommends the two Noto fonts; with none of the
    four installed, the fallback is fontconfig's, as before. Other
    symbols, such as Claude Code's ⎿ ✓ ❯, keep the monospace fallback,
    whose glyphs fit a cell; Noto Sans Symbols' ⎿ does not reach the
    cell's edges. `TestAtlasPictographs` checks the fonts and ⚠'s shape.
  - `TestAtlasFitsWideInk` draws every symbol of the arrow, mathematical,
    technical and dingbat blocks with the real fonts and checks that no
    ink leaves its slot. About 420 of their 1,840 symbols overflow a cell.

## Colour emoji

- bunk-gui draws colour emoji in their own colours. The atlas has two
  pages (`atlas.go`): coverage (R8), which the text shader tints with the
  cell's foreground, and premultiplied RGBA (`Atlas.Color`).
  - The rasterizer draws every glyph white on an ARGB32 surface. A glyph
    whose pixels are not grey came from a colour font, so it goes to the
    colour page and its slot gets `flagColor`; any other keeps its
    coverage, the alpha channel. The font decides, not a code point
    range: ❤ alone stays text, ❤️ with VS16 is colour.
  - The colour page is a second texture on unit 2. Its slots number from
    1 like the coverage page's, and the text shader picks the texture by
    the flag. Colour glyphs fade with an inactive pane and spread over a
    blank cell like other overflowing glyphs.
  - `TestAtlasColorEmoji` checks the real fonts, and `TestGUIColorEmoji`
    the window's pixels. Before, every emoji showed as U+FFFD.

## TERM_PROGRAM in panes

- bunk-gui's panes get `TERM_PROGRAM=bunk-gui` and `TERM_PROGRAM_VERSION`
  in place of inherited ones, so shell start-up files can skip starting
  bunk's TUI there (README). bunk's TUI passes an inherited `TERM_PROGRAM`
  on: Claude Code sends OSC notifications only to terminals it recognises
  by it, such as iTerm on macOS.
