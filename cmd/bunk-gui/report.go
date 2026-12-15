package main

// --report FILE writes a JSON record of a run for the automated tests
// (gui_test.go): renderer names, --verify results, frame and allocation
// counters at named marks, latency percentiles, and snapshots of the UI
// state taken by the "snap" script action. Geometry is given in logical
// window coordinates and in device pixels of a "shot FILE window" image, so
// tests can sample pixels where widgets are.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"bunk/internal/alert"
	"bunk/internal/badges"
	"bunk/internal/session"
)

type runReport struct {
	Reason      string               `json:"reason"`
	GLRenderer  string               `json:"gl_renderer"`
	GLVersion   string               `json:"gl_version"`
	GSKRenderer string               `json:"gsk_renderer"`
	Race        bool                 `json:"race"`
	ActiveMs    int64                `json:"active_ms"` // launch to the start of --do (after --wait-focus)
	Verify      *verifyReport        `json:"verify,omitempty"`
	Frames      int                  `json:"frames"`
	ClockFrames int                  `json:"clock_frames"`
	AllocProbe  bool                 `json:"alloc_probe"`
	Marks       []markReport         `json:"marks"`
	Latency     map[string]latReport `json:"latency_us"`
	Snapshots   []*uiSnapshot        `json:"snapshots"`
	Final       *uiSnapshot          `json:"final"`
	Errors      []string             `json:"errors"`
	Toasts      []string             `json:"toasts"`
	Settings    map[string]any       `json:"settings"`
	ConfigError string               `json:"config_error"`
	Reloads     int                  `json:"reloads"`   // config.toml reloads after a change
	WebViews    int                  `json:"web_views"` // document views alive (webview.go)
	Opened      []string             `json:"opened"`    // links opened (openURL)
	Windows     []string             `json:"windows"`   // directories of new windows (App.openWindow)
	// Desktop notification calls (postAlert, withdrawAlert) and clicks.
	Notifications []alertRecord `json:"notifications"`
}

type verifyReport struct {
	FramePixels      int `json:"frame_pixels"`
	FrameDiffer      int `json:"frame_differ"`
	FrameMaxDelta    int `json:"frame_max_delta"`
	CheckerPixels    int `json:"checker_pixels"`
	CheckerDiffer    int `json:"checker_differ"`
	CheckerMaxDelta  int `json:"checker_max_delta"`
	CheckerNonBinary int `json:"checker_non_binary"`
}

// markReport is the counters at a "mark" action; tests subtract two marks.
type markReport struct {
	Name          string `json:"name"`
	TMs           int64  `json:"t_ms"`
	Frames        int    `json:"frames"`
	ClockFrames   int    `json:"clock_frames"`
	RenderMallocs int64  `json:"render_mallocs"` // objects allocated under (*Pane).render; -1 without --alloc-probe
	BadgeMallocs  int64  `json:"badge_mallocs"`  // objects allocated by badge syncs (badge.go); -1 without --alloc-probe
	Mallocs       uint64 `json:"mallocs"`        // whole process
	KeyRenders    int    `json:"key_renders"`    // key writes drawn so far
	// Resources held, for leak tests (leak_test.go).
	FDs        int `json:"fds"` // open file descriptors
	Goroutines int `json:"goroutines"`
	Children   int `json:"children"` // child processes, zombies included
	Zombies    int `json:"zombies"`  // exited children nobody waited for
	Panes      int `json:"panes"`    // panes not yet freed
	Textures   int `json:"textures"` // GL textures the panes hold
	// HiddenFrames counts the frames no pane shows: render textures of
	// panes not on screen, and textures waiting for GTK to let go.
	HiddenFrames int `json:"hidden_frames"`
	WebProcesses int `json:"web_processes"` // WebKit web processes of the document panels
}

type latReport struct {
	N    int     `json:"n"`
	P50  float64 `json:"p50"`
	P99  float64 `json:"p99"`
	Max  float64 `json:"max"`
	Mean float64 `json:"mean"`
}

type rectReport struct {
	X  float64 `json:"x"` // logical, window coordinates
	Y  float64 `json:"y"`
	W  float64 `json:"w"`
	H  float64 `json:"h"`
	DX int     `json:"dx"` // device pixels in a window shot
	DY int     `json:"dy"`
	DW int     `json:"dw"`
	DH int     `json:"dh"`
}

type statusReport struct {
	Reported  bool   `json:"reported"` // from the agent's own hook report
	Agent     string `json:"agent"`
	State     string `json:"state"`
	Process   string `json:"process"`
	Notice    string `json:"notice"`
	Repo      string `json:"repo"`
	Branch    string `json:"branch"`
	Cwd       string `json:"cwd"`
	Container string `json:"container"`
	SSHHost   string `json:"ssh_host"`
	Host      string `json:"host"`    // a remote agent's machine, from its in-band report
	Session   string `json:"session"` // the agent's own session ID (Status.AgentSession)
	Command   string `json:"command"` // name of the last command that ended
	Running   string `json:"running"` // line of the command running (Status.Running), else its name
}

// commandMarkReport is a pane's command mark (alert.Mark).
type commandMarkReport struct {
	State   string `json:"state"` // working while a command runs long, done or failed after, none
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

type tabReport struct {
	Index    int          `json:"index"` // 1-based
	ID       int          `json:"id"`
	Notified bool         `json:"notified"` // a desktop notification of one of its panes is up
	Title    string       `json:"title"`
	Agent    string       `json:"agent"` // the agent, else the process
	Name     string       `json:"name"`  // the user's name for the tab, shown in place of Agent
	More     int          `json:"more"`  // agents in its other panes ("+N")
	State    string       `json:"state"` // the most urgent of its agents'
	Label    string       `json:"label"`
	Dot      string       `json:"dot"`
	Map      string       `json:"map"`  // the map of its panes (paneMap), "" for one pane or over 4; drawn with rail_style = "map"
	Ring     string       `json:"ring"` // the collapsed rail's ring (ringDots), "" with rail_style = "map"
	Repo     string       `json:"repo"` // as shown: "repo ⎇ branch" or the directory
	Branch   string       `json:"branch"`
	Loc      string       `json:"loc"`
	Notice   string       `json:"notice"`
	Jobs     string       `json:"jobs"` // the rail's line of its jobs (tabJobs)
	Tooltip  string       `json:"tooltip"`
	Selected bool         `json:"selected"`
	Needs    bool         `json:"needs"`
	Panes    []int        `json:"panes"`
	Focus    int          `json:"focus"`
	Zoomed   int          `json:"zoomed"` // pane id, -1 when none
	Item     *rectReport  `json:"item,omitempty"`
	NaturalW int          `json:"natural_w"` // the width its content asks for, logical px
	Close    *rectReport  `json:"close,omitempty"`
	Status   statusReport `json:"status"`          // of the agent pane
	Pass     bool         `json:"pass"`            // shows the PASS tag
	Muted    bool         `json:"muted"`           // its panes send no desktop notifications (ctxmenu.go)
	Progress string       `json:"progress"`        // OSC 9;4 as shown: "42%", "failed at 42%", "paused at 42%", "busy" (progressName)
	Panel    *panelReport `json:"panel,omitempty"` // the document panel, once a document was presented (panel.go)
	// JobsHidden: the user hid the tab's job panes (jobpane.go).
	JobsHidden bool `json:"jobs_hidden"`
}

type paneReport struct {
	ID       int         `json:"id"`
	Tab      int         `json:"tab"`
	Rect     *rectReport `json:"rect,omitempty"` // nil when not shown
	Texture  [4]int      `json:"texture"`        // device rect of the texture in a window shot
	Cols     int         `json:"cols"`
	Rows     int         `json:"rows"`
	Cell     [2]int      `json:"cell"`      // device pixels of a cell, as the session reports them
	Focused  bool        `json:"focused"`   // the tab's focused pane
	HasFocus bool        `json:"has_focus"` // GTK keyboard focus
	Dimmed   bool        `json:"dimmed"`
	Zoomed   bool        `json:"zoomed"`
	Visible  bool        `json:"visible"`
	Override bool        `json:"override"`
	Pass     bool        `json:"passthrough"`
	Notified bool        `json:"notified"` // its desktop notification is up
	// Status badges as shown: right to left, Badges[0] at the right edge,
	// and BadgeRow, their texts left to right as on screen. BadgeInput is
	// the state they were laid out from (internal/badges).
	Badges      []badgeReport     `json:"badges"`
	BadgeRow    string            `json:"badge_row"`
	BadgeInput  badgeInputReport  `json:"badge_input"`
	Status      statusReport      `json:"status"`
	CommandMark commandMarkReport `json:"command_mark"` // as its badge and tab show it
	Title       string            `json:"title"`
	Scroll      int               `json:"scroll"`
	// ScrollbackRows is the rows kept in the pane's scrollback.
	ScrollbackRows int      `json:"scrollback"`
	Text           []string `json:"text"`      // live grid rows, trailing blanks trimmed
	Selection      string   `json:"selection"` // the selected text, "" when none
	Line           string   `json:"line"`      // the text cursor's row of Text: "$" at an idle sh prompt
	// Settled: the pane's last frame was drawn at its current size and
	// font, no frame or reflow is pending, and the grid fits the frame.
	Settled bool         `json:"settled"`
	Renders int          `json:"renders"` // frames the pane's view has drawn
	Busy    string       `json:"busy"`    // the foreground process when not an idle shell (quit asks)
	Cursor  string       `json:"cursor"`  // pointer cursor over the view: text or pointer
	Hover   string       `json:"hover"`   // link underlined under the pointer (Ctrl held)
	Images  imageReport  `json:"images"`
	Writer  writerReport `json:"writer"`
	Links   linkReport   `json:"links"`
	Job     *jobReport   `json:"job,omitempty"` // set for a job pane (jobpane.go)
}

// jobReport is what a job pane shows of its job.
type jobReport struct {
	Owner int    `json:"owner"` // the agent pane's id
	Title string `json:"title"`
	State string `json:"state"` // running, done or failed
	Exit  int    `json:"exit"`  // the command's status once it ended
	// Pending, Ghost and Waiting are the pane's jobPane fields: it waits
	// to show, it is a badge on its agent's pane, its command waits for
	// input.
	Pending bool   `json:"pending"`
	Ghost   bool   `json:"ghost"`
	Waiting bool   `json:"waiting"`
	Dir     string `json:"dir"`
}

// badgeReport is one label of a pane's badge row.
type badgeReport struct {
	Text string      `json:"text"`
	Role string      `json:"role"`          // badges.Role, e.g. "scroll" or "agent-needs"
	Job  int         `json:"job,omitempty"` // a job badge's badges.Badge.Job
	Rect *rectReport `json:"rect,omitempty"`
}

// jobPeekReport is the open peek at a job: its job pane's id, its head
// and body as shown, and whether it offers Show pane and Close.
type jobPeekReport struct {
	Job   int    `json:"job"` // the job pane's id; 0 for the list
	Head  string `json:"head"`
	Text  string `json:"text"`
	Show  bool   `json:"show"`
	Close bool   `json:"close"`
	// List is the list's rows, from the tray; CloseFinished its button.
	List          []jobRowReport `json:"list,omitempty"`
	CloseFinished bool           `json:"close_finished"`
}

// jobRowReport is a row of the job list.
type jobRowReport struct {
	Job   int    `json:"job"`
	Text  string `json:"text"` // its summary
	Last  string `json:"last"` // the last line of its screen
	Show  bool   `json:"show"`
	Close bool   `json:"close"`
}

// badgeInputReport is a badges.Input.
type badgeInputReport struct {
	Passthrough   bool   `json:"passthrough"`
	Scroll        int    `json:"scroll"`
	Agent         string `json:"agent"`
	State         string `json:"state"`
	Notice        string `json:"notice"`
	Process       string `json:"process"`
	ContainerType string `json:"container_type"`
	ContainerID   string `json:"container_id"`
	SSHHost       string `json:"ssh_host"`
	Zoomed        bool   `json:"zoomed"`
	Flash         string `json:"flash"`
	Width         int    `json:"width"`
	CommandState  string `json:"command_state"`
	Command       string `json:"command"`
	Where         string `json:"where"`
	AltScreen     bool   `json:"alt_screen"`
	Shared        string `json:"shared"`
}

// writerReport is what the session's PTY writer holds for a child that
// has not read it yet, and what it dropped or refused (session.WriteStats).
type writerReport struct {
	PendingReplies int    `json:"pending_replies"`
	PendingInput   int    `json:"pending_input"`
	DroppedReplies uint64 `json:"dropped_replies"`
	RefusedInput   uint64 `json:"refused_input"`
}

// linkReport is the session's hyperlink table (vt10x.LinkStats).
type linkReport struct {
	URLs   int `json:"urls"`   // URLs held
	IDs    int `json:"ids"`    // highest ID in use
	Sweeps int `json:"sweeps"` // link sweeps so far
	Freed  int `json:"freed"`  // IDs the sweeps freed
}

// imageReport is a pane's image memory: the session's store and the
// view's textures.
type imageReport struct {
	Stored       int `json:"stored"` // placements whose bitmap the store keeps
	StoredBytes  int `json:"stored_bytes"`
	Evicted      int `json:"evicted"` // dropped for room
	Swept        int `json:"swept"`   // dropped once no cell referred to them
	Textures     int `json:"textures"`
	TextureBytes int `json:"texture_bytes"`
	Uploads      int `json:"uploads"`
	Freed        int `json:"freed"`       // textures freed
	Cells        int `json:"cells"`       // image cells drawn from bitmaps in the last frame
	HalfBlocks   int `json:"half_blocks"` // image cells drawn as half blocks
}

type treeReport struct {
	Pane     *int        `json:"pane,omitempty"`
	Split    string      `json:"split,omitempty"` // "h": side by side, "v": stacked
	Position int         `json:"position,omitempty"`
	Divider  *rectReport `json:"divider,omitempty"`
	A        *treeReport `json:"a,omitempty"`
	B        *treeReport `json:"b,omitempty"`
}

type uiSnapshot struct {
	Label         string              `json:"label"`
	TMs           int64               `json:"t_ms"`
	Layout        string              `json:"layout"`
	RailOpen      bool                `json:"rail_open"`
	RailStyle     string              `json:"rail_style"` // in force: "ring" or "map"
	Window        windowReport        `json:"window"`
	Chrome        *rectReport         `json:"chrome"`
	NewTab        *rectReport         `json:"new_tab,omitempty"`
	Options       *rectReport         `json:"options,omitempty"`
	CloseWindow   *rectReport         `json:"close_window,omitempty"`
	Tabs          []tabReport         `json:"tabs"`
	SelectedTab   int                 `json:"selected_tab"`
	Panes         []paneReport        `json:"panes"`
	Tree          *treeReport         `json:"tree"`
	FocusedPane   int                 `json:"focused_pane"`
	ZoomedPane    int                 `json:"zoomed_pane"`
	Font          string              `json:"font"`
	FontSize      float64             `json:"font_size"`
	TextPercent   int                 `json:"text_percent"`
	Switcher      switchReport        `json:"switcher"`
	RailPeek      []railPeekReport    `json:"rail_peek"`       // labels beside the collapsed rail while Alt is held; null when hidden
	RailPeekScrim *rectReport         `json:"rail_peek_scrim"` // what the scrim under the rail peek dims; null when hidden
	SplitRatio    *ratioReport        `json:"split_ratio"`     // the label on a held divider; null when none
	TabDrag       *tabDragReport      `json:"tab_drag"`        // a tab being dragged; null when none
	MenuOpen      bool                `json:"menu_open"`
	OpenDialog    bool                `json:"open_dialog"` // the file dialog of open_in_panel is open
	AboutOpen     bool                `json:"about_open"`
	AboutVersion  string              `json:"about_version"` // as the About dialog shows it
	LastToast     string              `json:"last_toast"`
	ToastButton   string              `json:"toast_button"` // the last toast's button, "" without one
	Clipboard     *string             `json:"clipboard"`
	Primary       *string             `json:"primary"`
	Pointer       [2]float64          `json:"pointer"` // last position seen by the window, logical
	KeyboardFocus string              `json:"keyboard_focus"`
	Keys          map[string][]string `json:"keys"` // action → bindings in force
	ConfigError   string              `json:"config_error"`
	Shortcuts     *shortcutsReport    `json:"shortcuts,omitempty"`
	Quit          *quitReport         `json:"quit_dialog,omitempty"`
	Rename        *renameReport       `json:"rename"`        // the rename dialog; null when closed
	CtxMenu       *ctxMenuReport      `json:"ctx_menu"`      // the open context menu (ctxmenu.go); null when none
	JobPeek       *jobPeekReport      `json:"job_peek"`      // the open peek at a job (jobpeek.go); null when none
	CloseConfirm  []string            `json:"close_confirm"` // what the open close dialog lists as running; null when none
	MenuPassCheck bool                `json:"menu_pass_check"`
	Find          *findReport         `json:"find,omitempty"`
	TextZoom      float64             `json:"text_zoom"` // the default, from the config
	Agents        []session.AgentSpec `json:"agents"`    // extra agents in force
	Theme         string              `json:"theme"`     // the theme shown
	Prefs         *prefsReport        `json:"prefs,omitempty"`
	Settings      map[string]any      `json:"settings"` // the settings in force (settingsInForce)
	Restore       restoreReport       `json:"restore"`  // session restore (restore.go)
	Hooks         hookOfferReport     `json:"hooks"`    // the banner offering agent hooks
	TabAsk        tabAskReport        `json:"tab_ask"`  // agents' requests for tabs
	PeerAsk       peerAskReport       `json:"peer_ask"` // agents' messages to each other
}

type prefsReport struct {
	Message  string `json:"message"`
	Tabs     string `json:"tabs"`
	RailOpen bool   `json:"rail_open"`
	RailRing bool   `json:"rail_ring"` // the ring is chosen over the map
	// PeekDelay is rail_peek_delay in ms; NewDir is "~", "current", or
	// the folder typed in when that choice is made.
	PeekDelay         int                    `json:"peek_delay"`
	NewDir            string                 `json:"new_dir"`
	Restore           bool                   `json:"restore"`
	RestoreScrollback bool                   `json:"restore_scrollback"`
	Font              string                 `json:"font"`
	FontDialog        bool                   `json:"font_dialog"`    // the font dialog is open
	RailSensitive     bool                   `json:"rail_sensitive"` // the rail's rows can be used
	Animating         bool                   `json:"animating"`      // a row is expanding or collapsing
	FontSize          float64                `json:"font_size"`
	TextZoom          float64                `json:"text_zoom"`
	Theme             string                 `json:"theme"`  // the theme chosen
	Themes            []string               `json:"themes"` // the themes offered, in order
	Agents            [][3]string            `json:"agents"` // name, processes, scripts as the rows show them
	Controls          map[string]*rectReport `json:"controls"`
	// Notifications as the switch, check buttons and spin button show them.
	Notify             bool     `json:"notify"`
	NotifyStates       []string `json:"notify_states"`
	NotifyCommandAfter int      `json:"notify_command_after"` // seconds
	// The Agents page: each agent's hooks and skill as its row shows them,
	// the setup's last note and the two switches.
	Hooks       []hooksReport `json:"hooks"`
	Skills      []hooksReport `json:"skills"`
	SetupNote   string        `json:"setup_note"`
	HooksHint   bool          `json:"hooks_hint"`
	PresentAuto bool          `json:"present_auto"`
	Jobs        string        `json:"jobs"` // the jobs choice: panes or badges
	// Cut lists the labels on the page shown that end in an ellipsis
	// because their row is too narrow for them.
	Cut []string `json:"cut"`
}

type findReport struct {
	Pane    int         `json:"pane"`
	Query   string      `json:"query"`
	Count   string      `json:"count"` // as the bar shows it, e.g. "3/17"
	Index   int         `json:"index"` // current match, -1 if none
	Total   int         `json:"total"`
	Focused bool        `json:"focused"` // the bar has the keyboard
	Busy    bool        `json:"busy"`    // a scan is running
	Bar     *rectReport `json:"bar,omitempty"`
	// Visible matches: virtual row, column and length, and the row on
	// screen.
	Current *matchReport  `json:"current,omitempty"`
	Visible []matchReport `json:"visible"`
}

type matchReport struct {
	VRow, Col, Length, Row int
}

type shortcutsReport struct {
	Capturing string               `json:"capturing"`
	Message   string               `json:"message"`
	Indicator float64              `json:"indicator"` // opacity of the list's overlay scroll indicator
	Rows      []shortcutsRowReport `json:"rows"`
}

type shortcutsRowReport struct {
	Action   string      `json:"action"`
	Keys     string      `json:"keys"` // as the row shows them
	Enabled  bool        `json:"enabled"`
	Collides bool        `json:"collides"`
	KeysBtn  *rectReport `json:"keys_button,omitempty"` // the first key's chip
	AddBtn   *rectReport `json:"add_button,omitempty"`
	Switch   *rectReport `json:"switch,omitempty"`
}

type quitReport struct {
	Body []string `json:"body"`
}

type renameReport struct {
	Tab         int    `json:"tab"` // 1-based index of the tab it renames
	Text        string `json:"text"`
	Placeholder string `json:"placeholder"`
	// Ready: the entry is mapped. The dialog's sheet maps its content a
	// frame after it opens, and keys sent before that are lost, although
	// the entry already has the focus.
	Ready bool `json:"ready"`
}

type windowReport struct {
	W          int     `json:"w"` // logical
	H          int     `json:"h"`
	Scale      float64 `json:"scale"`
	Maximized  bool    `json:"maximized"`
	Fullscreen bool    `json:"fullscreen"`
	Active     bool    `json:"active"`
	Title      string  `json:"title"`
}

type tabDragReport struct {
	Tab  int `json:"tab"`  // the dragged tab's index (1-based)
	Slot int `json:"slot"` // it goes before the tab with this index (1-based); tabs+1: last
}

type ratioReport struct {
	Text string      `json:"text"` // "60/40": the start child's share, then the end child's
	Rect *rectReport `json:"rect"`
}

// railPeekReport is one label of the rail peek (railpeek.go): its tab,
// its key and lines joined by spaces, its place, its branch's place and
// the rail item's place.
type railPeekReport struct {
	Tab    int         `json:"tab"` // 1-based index
	Text   string      `json:"text"`
	Cut    bool        `json:"cut"` // a text is ellipsized
	Rect   *rectReport `json:"rect"`
	Branch *rectReport `json:"branch"` // null without a branch
	Item   *rectReport `json:"item"`
}

type switchReport struct {
	Open   bool   `json:"open"`
	Filter string `json:"filter"`
	Rows   []int  `json:"rows"` // tab indexes in the order shown
	// Current is the tab index of the row marked as the selected tab; 0
	// when the filter hides it.
	Current int `json:"current"`
	Cursor  int `json:"cursor"` // tab index of the row Enter picks; 0 with no rows
	// Rects are the rows' places, in the order shown, and Close their ×
	// buttons'.
	Rects []*rectReport `json:"rects"`
	Close []*rectReport `json:"close"`
}

var stateName = map[session.AgentState]string{
	session.AgentNone: "none", session.AgentWorking: "working", session.AgentIdle: "idle",
	session.AgentNeedsYou: "needs", session.AgentFailed: "failed", session.AgentDone: "done",
}

func statusOf(st session.Status) statusReport {
	return statusReport{
		Reported: st.Reported, Agent: st.Agent, State: stateName[st.State], Process: st.Process, Notice: st.Notice,
		Repo: st.Repo, Branch: st.Branch, Cwd: st.Cwd, Container: st.Container, SSHHost: st.SSHHost, Host: st.Host,
		Session: st.AgentSession, Command: st.Command.Name, Running: runningText(st.Running),
	}
}

// runningText names the command in Status.Running: its line, else its
// name, else "command" while one runs.
func runningText(c session.Command) string {
	switch {
	case c.Started.IsZero():
		return ""
	case c.Line != "":
		return c.Line
	case c.Name != "":
		return c.Name
	}
	return "command"
}

func (a *App) reportOn() bool { return a.cfg.report != "" }

func (a *App) reportError(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	fmt.Println("do: error:", msg)
	a.rep.Errors = append(a.rep.Errors, msg)
}

// winGeom converts logical window coordinates to device pixels of a window
// shot (see bg_shot): x*scale plus the fractional part of the surface
// offset.
type winGeom struct{ scale, fx, fy float64 }

func (a *App) geom() winGeom {
	sx, sy := a.win.SurfaceTransform()
	scale := a.monScale
	if p := a.activePane(); p != nil {
		if g := viewGeomC(p.view); g.scale > 0 {
			scale = g.scale
		}
	}
	return winGeom{scale, sx*scale - math.Floor(sx*scale), sy*scale - math.Floor(sy*scale)}
}

func (g winGeom) rect(x, y, w, h float64) *rectReport {
	x0, y0 := int(math.Round(x*g.scale+g.fx)), int(math.Round(y*g.scale+g.fy))
	x1, y1 := int(math.Round((x+w)*g.scale+g.fx)), int(math.Round((y+h)*g.scale+g.fy))
	return &rectReport{X: x, Y: y, W: w, H: h, DX: x0, DY: y0, DW: x1 - x0, DH: y1 - y0}
}

// boundsIn returns w's bounds in window coordinates.
func (a *App) boundsIn(w gtk.Widgetter) (x, y, wd, ht float64, ok bool) {
	if w == nil {
		return 0, 0, 0, 0, false
	}
	b, ok := gtk.BaseWidget(w).ComputeBounds(a.win)
	if !ok {
		return 0, 0, 0, 0, false
	}
	return float64(b.X()), float64(b.Y()), float64(b.Width()), float64(b.Height()), true
}

func (a *App) widgetRect(g winGeom, w gtk.Widgetter) *rectReport {
	x, y, wd, ht, ok := a.boundsIn(w)
	if !ok || !gtk.BaseWidget(w).IsDrawable() {
		return nil
	}
	return g.rect(x, y, wd, ht)
}

// snapshot records the UI state now; clipboard texts arrive asynchronously.
func (a *App) snapshot(label string) *uiSnapshot {
	g := a.geom()
	s := &uiSnapshot{
		Label: label, TMs: time.Since(a.started).Milliseconds(),
		Layout: a.layout, RailOpen: a.railOpen, RailStyle: a.settings.RailStyle,
		Window: windowReport{W: a.win.Width(), H: a.win.Height(), Scale: g.scale,
			Maximized: a.win.IsMaximized(), Fullscreen: a.win.IsFullscreen(), Active: a.win.IsActive(), Title: a.win.Title()},
		Chrome: a.widgetRect(g, a.chrome), NewTab: a.widgetRect(g, a.newTabBtn),
		CloseWindow: a.widgetRect(g, a.closeWinBtn),
		FocusedPane: -1, ZoomedPane: -1,
		Font: a.fontDesc, FontSize: a.fontSize, TextPercent: int(a.fontSize/a.settings.FontSize*100 + 0.5),
		LastToast: a.lastToast, ToastButton: a.toastButton, Pointer: [2]float64{a.ptrX, a.ptrY},
	}
	if a.optionsBtn != nil {
		s.Options = a.widgetRect(g, a.optionsBtn)
		s.MenuOpen = a.optionsBtn.Active()
		s.OpenDialog = a.openDialog
	}
	s.AboutOpen = a.about != nil
	if a.about != nil {
		s.AboutVersion = a.about.Version()
	}
	infos := a.tabInfos()
	for i, in := range infos {
		t := in.t
		tr := tabReport{
			Index: in.index + 1, Agent: in.agent, Name: in.name, More: in.more, State: stateName[in.state], Label: in.look.label,
			Dot: in.look.dot, Map: in.paneMap, Repo: in.repo, Branch: in.st.Branch, Loc: in.loc, Notice: in.notice, Jobs: in.jobs, Tooltip: in.tooltip,
			Selected: in.active, Needs: in.needs, Focus: -1, Zoomed: -1, Status: statusOf(in.st), Pass: in.pass,
			ID: t.id, Progress: progressName(in.progress), Muted: t.muted, JobsHidden: t.jobsHidden,
		}
		if a.ringShown(in) {
			tr.Ring = ringDots(in.arcs)
		}
		if t.focus != nil {
			tr.Focus, tr.Title = t.focus.id, t.focus.title
		}
		if t.zoom != nil {
			tr.Zoomed = t.zoom.id
		}
		tr.Panel = a.panelReport(g, t)
		for _, p := range t.panes() {
			tr.Panes = append(tr.Panes, p.id)
			tr.Notified = tr.Notified || a.alerts.tracker.Shown(p.id)
		}
		if i < len(a.tabItems) {
			tr.Item = a.widgetRect(g, a.tabItems[i].item)
			_, tr.NaturalW, _, _ = gtk.BaseWidget(a.tabItems[i].item).Measure(gtk.OrientationHorizontal, -1)
			tr.Close = a.widgetRect(g, a.tabItems[i].close)
		}
		s.Tabs = append(s.Tabs, tr)
		if in.active {
			s.SelectedTab = in.index + 1
		}
	}
	ox, oy := a.surfaceOrigin(g)
	for _, t := range a.tabs {
		for _, p := range t.panes() {
			s.Panes = append(s.Panes, a.paneReport(g, ox, oy, p))
		}
	}
	if t := a.active; t != nil {
		s.Tree = a.treeReport(g, t.root)
		if t.focus != nil {
			s.FocusedPane = t.focus.id
		}
		if t.zoom != nil {
			s.ZoomedPane = t.zoom.id
		}
	}
	if d := a.tabDrag; d != nil && d.active {
		s.TabDrag = &tabDragReport{Tab: a.tabIndex(d.t) + 1, Slot: d.slot + 1}
	}
	if r := a.ratio; r != nil && r.paned != nil {
		s.SplitRatio = &ratioReport{
			Text: strings.TrimSuffix(r.a.Text(), "%") + "/" + strings.TrimSuffix(r.b.Text(), "%"),
			Rect: a.widgetRect(g, r.box),
		}
	}
	if sw := a.switcher; sw != nil {
		s.Switcher.Open, s.Switcher.Filter = true, sw.entry.Text()
		for i, t := range sw.shown {
			s.Switcher.Rows = append(s.Switcher.Rows, a.tabIndex(t)+1)
			s.Switcher.Rects = append(s.Switcher.Rects, a.widgetRect(g, sw.rows[i]))
			s.Switcher.Close = append(s.Switcher.Close, a.widgetRect(g, sw.closes[i]))
			if i == sw.cur {
				s.Switcher.Cursor = a.tabIndex(t) + 1
			}
			if t == a.active && sw.rows[i].HasCSSClass("active") {
				s.Switcher.Current = a.tabIndex(t) + 1
			}
		}
	}
	if a.peek.layer != nil {
		s.RailPeek = []railPeekReport{}
		for _, r := range a.peek.rows {
			cut := false
			for _, l := range r.labels {
				cut = cut || l.Layout().IsEllipsized()
			}
			rep := railPeekReport{Tab: a.tabIndex(r.t) + 1, Text: r.text, Cut: cut,
				Rect: a.widgetRect(g, r.box), Item: a.widgetRect(g, r.item)}
			if r.branch != nil {
				rep.Branch = a.widgetRect(g, r.branch)
			}
			s.RailPeek = append(s.RailPeek, rep)
		}
		s.RailPeekScrim = a.widgetRect(g, a.peek.scrim)
	}
	s.KeyboardFocus = a.keyboardFocus()
	s.CtxMenu = a.ctxMenuReport()
	if pk := a.jobPeek; pk != nil {
		s.JobPeek = a.jobPeekReport(pk)
	}
	if a.closeDialog != nil {
		s.CloseConfirm = a.closeBusy
	}
	s.Keys = map[string][]string{}
	for name, cs := range a.keys().bind {
		s.Keys[name] = []string{}
		for _, c := range cs {
			s.Keys[name] = append(s.Keys[name], c.String())
		}
	}
	if a.configErr != nil {
		s.ConfigError = a.configErr.Error()
	}
	if a.passCheck != nil {
		s.MenuPassCheck = a.passCheck.Active()
	}
	if w := a.shortcutsWin; w != nil {
		sr := &shortcutsReport{Capturing: w.capturing, Message: w.message.Text(),
			Indicator: gtk.BaseWidget(w.scroll.VScrollbar()).Opacity()}
		for _, act := range keyActions {
			r := w.rows[act.name]
			row := shortcutsRowReport{
				Action: act.name, Keys: r.shown, Enabled: r.sw.Active(), Collides: r.warn.Opacity() > 0,
				AddBtn: a.widgetRect(g, r.add), Switch: a.widgetRect(g, r.sw),
			}
			if len(r.keys) > 0 {
				row.KeysBtn = a.widgetRect(g, r.keys[0])
			}
			sr.Rows = append(sr.Rows, row)
		}
		s.Shortcuts = sr
	}
	if a.quitDialog != nil {
		s.Quit = &quitReport{Body: a.quitBody}
	}
	if r := a.rename; r != nil {
		s.Rename = &renameReport{Tab: a.tabIndex(r.t) + 1, Text: r.entry.Text(), Placeholder: r.entry.PlaceholderText(),
			Ready: r.entry.Mapped()}
	}
	s.TextZoom, s.Agents, s.Theme = a.settings.TextZoom, a.settings.Agents, a.theme.Name
	s.Settings = a.settingsInForce()
	if w := a.prefsWin; w != nil {
		pr := &prefsReport{Message: w.message, Tabs: w.position.ActiveName(), RailOpen: w.railOpen.Active(),
			RailRing: w.railStyle.ActiveName() != "map", Font: w.fontFamily(), FontDialog: fontDialogOpen(),
			FontSize: w.fontSize.Value(), TextZoom: w.zoom.Value(),
			Theme: w.chosenTheme(), Themes: []string{}, Agents: [][3]string{}, Controls: map[string]*rectReport{}}
		pr.PeekDelay = int(w.peekDelay.Value())
		pr.RailSensitive, pr.Animating = w.railOpen.Sensitive(), w.animating()
		switch {
		case w.dirHome.Active():
			pr.NewDir = "~"
		case w.dirCur.Active():
			pr.NewDir = "current"
		default:
			pr.NewDir = w.dir.Text()
		}
		pr.Restore, pr.RestoreScrollback = w.restore.Active(), w.restoreSB.Active()
		for _, c := range w.themes {
			pr.Themes = append(pr.Themes, c.name)
		}
		for _, r := range w.rows {
			pr.Agents = append(pr.Agents, [3]string{r.name.Text(), r.processes.Text(), r.scripts.Text()})
		}
		for k, c := range w.controls {
			pr.Controls[k] = a.widgetRect(g, c)
		}
		pr.Notify, pr.NotifyStates = w.notifyShown()
		pr.NotifyCommandAfter = int(w.notify.commandAfter.Value())
		pr.Hooks, pr.Skills, pr.SetupNote = w.hooksShown(), w.skillsShown(), w.setup.note.Text()
		pr.HooksHint, pr.PresentAuto = w.hooksHint.Active(), w.presentAuto.Active()
		pr.Jobs = w.jobs.ActiveName()
		pr.Cut = []string{}
		walkWidgets(w.dlg, func(c *gtk.Widget) {
			if l, ok := c.Cast().(*gtk.Label); ok && l.Mapped() && l.Layout().IsEllipsized() {
				pr.Cut = append(pr.Cut, l.Label())
			}
		})
		s.Prefs = pr
	}
	s.Restore = a.restoreReport()
	s.Hooks = a.hookOfferReport()
	s.TabAsk = a.tabAskReport()
	s.PeerAsk = a.peerAskReport()
	if f := a.find; f != nil {
		fr := &findReport{Pane: f.p.id, Query: f.query, Count: f.count.Text(), Index: f.idx, Total: len(f.matches),
			Focused: a.findFocused(), Busy: f.busy, Bar: a.widgetRect(g, f.bar), Visible: []matchReport{}}
		f.p.s.Lock()
		_, rows := f.p.s.Term.Size()
		top := f.p.s.Scrollback.Count - f.p.s.ScrollOffset
		f.p.s.Unlock()
		for i, m := range f.matches {
			mr := matchReport{m.VRow, m.Col, m.Length, -1}
			if m.VRow >= top && m.VRow < top+rows {
				mr.Row = m.VRow - top
				fr.Visible = append(fr.Visible, mr)
			}
			if i == f.idx {
				fr.Current = &mr
			}
		}
		s.Find = fr
	}
	return s
}

// surfaceOrigin is the window shot's origin in surface device pixels.
func (a *App) surfaceOrigin(g winGeom) (int, int) {
	sx, sy := a.win.SurfaceTransform()
	return int(math.Floor(sx * g.scale)), int(math.Floor(sy * g.scale))
}

func (a *App) keyboardFocus() string {
	fw := a.win.Focus()
	if fw == nil {
		return "none"
	}
	w := gtk.BaseWidget(fw)
	if a.switcher != nil && w.IsAncestor(a.switcher.entry) {
		return "switcher"
	}
	if r := a.rename; r != nil && (w == gtk.BaseWidget(r.entry) || w.IsAncestor(r.entry)) {
		return "rename"
	}
	if m := a.ctxMenu; m != nil && w.IsAncestor(m.pop) {
		return "context menu"
	}
	if r := a.rename; r != nil && w.IsAncestor(r.dlg) {
		return "rename dialog"
	}
	for _, p := range a.panes {
		if p != nil && !p.removeOnce && p.widget.HasFocus() {
			return fmt.Sprintf("pane %d", p.id)
		}
	}
	if pn := a.focusedPanel(); pn != nil {
		if pn.findFocused() {
			return "panel find"
		}
		return "panel"
	}
	return "other"
}

func (a *App) paneReport(g winGeom, ox, oy int, p *Pane) paneReport {
	t := p.tab
	r := paneReport{
		ID: p.id, Tab: a.tabIndex(t) + 1, Cols: p.cols, Rows: p.rows,
		Focused: t.focus == p, HasFocus: p.widget.HasFocus(), Dimmed: t.dimmed(p), Zoomed: t.zoom == p,
		Visible:  p.widget.IsDrawable(),
		Override: p.statusOverride != nil, Status: statusOf(p.status()), Title: p.title,
		Pass: p.passthrough, Notified: a.alerts.tracker.Shown(p.id),
	}
	if j := p.job; j != nil {
		r.Job = &jobReport{Owner: j.owner.id, Title: j.title, State: "running", Exit: j.exit, Dir: j.dir,
			Pending: j.pending, Ghost: j.ghost, Waiting: j.waiting}
		if j.ended {
			r.Job.State = map[bool]string{true: "done", false: "failed"}[j.exit == 0]
		}
	}
	in := p.badgeKey.in
	r.BadgeInput = badgeInputReport{Passthrough: in.Passthrough, Scroll: in.ScrollOffset, Agent: in.Agent,
		State: stateName[in.State], Notice: in.Notice, Process: in.Process, ContainerType: in.ContainerType,
		ContainerID: in.ContainerID, SSHHost: in.SSHHost, Zoomed: in.Zoomed, Flash: in.Flash, Width: in.Width,
		CommandState: stateName[in.CommandState], Command: in.Command, Where: in.Where, AltScreen: in.AltScreen,
		Shared: in.Shared}
	r.CommandMark = commandMarkReport{State: stateName[p.mark.State], Name: p.mark.Name, Summary: p.mark.Summary}
	r.Badges = []badgeReport{}
	for _, b := range p.badgeLabels {
		if !b.l.IsVisible() || !p.badgeRow.IsVisible() {
			continue
		}
		// The role as the label's CSS classes give it: a stale class shows
		// as a second role.
		var roles []string
		for _, role := range badges.Roles {
			if b.l.HasCSSClass(badgeClass(role)) {
				roles = append(roles, role.String())
			}
		}
		text := b.l.Text()
		r.Badges = append(r.Badges, badgeReport{Text: text, Role: strings.Join(roles, " "), Job: b.job, Rect: a.widgetRect(g, b.l)})
		r.BadgeRow = text + r.BadgeRow
	}
	if p.atlas != nil {
		r.Cell = [2]int{p.atlas.CellW, p.atlas.CellH}
	}
	r.Cursor, r.Hover = p.cursorName, p.tv.links.url
	if r.Cursor == "" {
		r.Cursor = "text"
	}
	if q := p.r; q != nil {
		l := &q.img
		r.Images = imageReport{Textures: l.textures, TextureBytes: l.texBytes, Uploads: l.uploads, Freed: l.freed, Cells: len(l.flat)}
		for _, in := range q.inst {
			if in.Glyph&flagHalf != 0 {
				r.Images.HalfBlocks++
			}
		}
	}
	if r.Visible {
		r.Rect = a.widgetRect(g, p.widget)
		vg := viewGeomC(p.view)
		r.Texture = [4]int{vg.x0 - ox, vg.y0 - oy, vg.dw, vg.dh}
		r.Renders = vg.renders
		r.Settled = p.atlas != nil && p.r != nil && vg.dw > 0 && p.atlas.Font == a.fontDesc &&
			math.Abs(p.atlas.Scale-vg.scale) < 1e-6 && !p.renderQueued.Load() && !p.resizing.Load() &&
			p.cols == max(2, vg.dw/p.atlas.CellW) && p.rows == max(1, vg.dh/p.atlas.CellH)
	}
	if name, busy := p.busy(); busy {
		r.Busy = name
	}
	if p.s != nil {
		ws := p.s.WriteStats()
		r.Writer = writerReport{PendingReplies: ws.PendingReplies, PendingInput: ws.PendingInput,
			DroppedReplies: ws.DroppedReplies, RefusedInput: ws.RefusedInput}
		p.s.Lock()
		cols, rows := p.s.Term.Size()
		r.Settled = r.Settled && cols == p.cols && rows == p.rows
		r.Scroll, r.ScrollbackRows = p.s.ScrollOffset, p.s.Scrollback.Count
		if st := p.s.Images(); st != nil {
			r.Images.Stored, r.Images.StoredBytes, r.Images.Evicted, r.Images.Swept = st.Len(), st.Bytes(), st.Evicted, st.Swept
		}
		ls := p.s.Term.LinkStats()
		r.Links = linkReport{URLs: ls.URLs, IDs: ls.IDs, Sweeps: ls.Sweeps, Freed: ls.Freed}
		r.Text = screenRows(p.s)
		if cy := p.s.Term.Cursor().Y; cy >= 0 && cy < len(r.Text) {
			r.Line = r.Text[cy]
		}
		r.Selection = p.s.SelText()
		p.s.Unlock()
	}
	return r
}

func (a *App) treeReport(g winGeom, n *node) *treeReport {
	if n == nil {
		return nil
	}
	if n.pane != nil {
		id := n.pane.id
		return &treeReport{Pane: &id}
	}
	tr := &treeReport{Split: "h", Position: n.paned.Position(), A: a.treeReport(g, n.a), B: a.treeReport(g, n.b)}
	if n.vertical {
		tr.Split = "v"
	}
	if x, y, w, h, ok := a.dividerRect(n); ok {
		tr.Divider = g.rect(x, y, w, h)
	}
	return tr
}

// dividerRect is the gap between a split's two children, in window
// coordinates: GtkPaned draws its 1 px handle there.
func (a *App) dividerRect(n *node) (x, y, w, h float64, ok bool) {
	ax, ay, aw, ah, ok1 := a.boundsIn(n.a.widget())
	bx, by, _, _, ok2 := a.boundsIn(n.b.widget())
	px, py, pw, ph, ok3 := a.boundsIn(n.paned)
	if !ok1 || !ok2 || !ok3 {
		return 0, 0, 0, 0, false
	}
	if n.vertical {
		return px, ay + ah, pw, by - (ay + ah), true
	}
	return ax + aw, py, bx - (ax + aw), ph, true
}

// snap records a snapshot in the report after the next frame and fills in
// the clipboard and primary selection texts when GTK has read them; then
// done runs (after two seconds at most).
func (a *App) snap(label string, done func()) {
	// After a frame, so widgets changed by earlier steps have their size
	// and position.
	a.win.QueueDraw()
	a.onNextPaint(func() {
		switch {
		case a.finished:
			if done != nil {
				done()
			}
		case a.chromeGen != a.paintedGen:
			// A status change rebuilt the tab items after the frame,
			// before this idle callback: they get their size next frame.
			a.snap(label, done)
		default:
			a.snapNow(label, done)
		}
	})
}

func (a *App) snapNow(label string, done func()) {
	s := a.snapshot(label)
	a.rep.Snapshots = append(a.rep.Snapshots, s)
	pending := 2
	finish := func() {
		if done != nil {
			d := done
			done = nil
			d()
		}
	}
	for _, primary := range []bool{false, true} {
		cb := clipboard(primary)
		cb.ReadTextAsync(context.Background(), func(res gio.AsyncResulter) {
			text, err := cb.ReadTextFinish(res)
			if err != nil {
				text = ""
			}
			if primary {
				s.Primary = &text
			} else {
				s.Clipboard = &text
			}
			if pending--; pending == 0 {
				finish()
			}
		})
	}
	coreglib.TimeoutAdd(2000, func() bool {
		finish()
		return false
	})
}

// renderMallocs counts objects allocated under (*Pane).render so far. It
// needs runtime.MemProfileRate = 1 (--alloc-probe).
func renderMallocs() int64 { return mallocsUnder("(*Pane).render") }

// pkgPrefix starts this package's function names: "main." in bunk-gui,
// the import path in its test binary.
var pkgPrefix = strings.TrimSuffix(runtime.FuncForPC(reflect.ValueOf(pkgAnchor).Pointer()).Name(), "pkgAnchor")

func pkgAnchor() {}

// mallocsUnder counts the objects allocated so far by calls with one of
// funcs (names in this package, e.g. "(*Pane).render") on the stack. Other
// goroutines do not count, unlike runtime.MemStats.Mallocs. It needs
// runtime.MemProfileRate = 1, and runs two collections so the profile
// includes the latest allocations.
func mallocsUnder(funcs ...string) int64 {
	full := make([]string, len(funcs))
	for i, f := range funcs {
		full[i] = pkgPrefix + f
	}
	runtime.GC()
	runtime.GC()
	n, _ := runtime.MemProfile(nil, true)
	recs := make([]runtime.MemProfileRecord, n+256)
	n, ok := runtime.MemProfile(recs, true)
	if !ok {
		return -1
	}
	var total int64
	for i := range recs[:n] {
		r := &recs[i]
		frames := runtime.CallersFrames(r.Stack())
		for {
			f, more := frames.Next()
			if slices.Contains(full, f.Function) {
				total += r.AllocObjects
				break
			}
			if !more {
				break
			}
		}
	}
	return total
}

func (a *App) addMark(name string) markReport {
	m := markReport{Name: name, TMs: time.Since(a.started).Milliseconds(), Frames: a.st.frames,
		ClockFrames: a.st.clockFrames, RenderMallocs: -1, BadgeMallocs: -1, KeyRenders: len(a.st.keyRender)}
	if a.cfg.allocProbe {
		m.RenderMallocs = renderMallocs()
		m.BadgeMallocs = mallocsUnder("(*App).syncBadges", "(*Pane).syncBadges")
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	m.Mallocs = ms.Mallocs
	r := a.resources()
	m.FDs, m.Goroutines, m.Children, m.Zombies = r.FDs, r.Goroutines, r.Children, r.Zombies
	m.Panes, m.Textures, m.HiddenFrames, m.WebProcesses = r.Panes, r.Textures, r.HiddenFrames, r.WebProcesses
	a.rep.Marks = append(a.rep.Marks, m)
	return m
}

func latOf(s series) latReport {
	m := summarize(s)
	return latReport{N: m.n, P50: m.p50, P99: m.p99, Max: m.max, Mean: m.mean}
}

// settingsInForce are the settings the window runs with, for --report and
// its snapshots.
func (a *App) settingsInForce() map[string]any {
	st := &a.settings
	return map[string]any{
		"tabs": st.Tabs, "rail_open": st.RailOpen, "rail_style": st.RailStyle, "rail_peek_delay": st.RailPeekDelay,
		"font": st.Font, "font_size": st.FontSize, "agents": st.Agents, "theme": st.Theme,
		"notifications": map[string]any{"enabled": st.alerts.Enabled, "states": alert.Names(st.alerts.States),
			"command_after": st.alerts.CommandAfter.Seconds()},
		"hooks_hint": st.hooksHint, "new_dir": st.NewDir, "restore": st.restore, "restore_scrollback": st.restoreSB,
		"jobs": st.Jobs,
	}
}

func (a *App) writeReport(reason string) {
	r := a.rep
	r.Reason = reason
	r.Race = raceEnabled
	r.GLRenderer, r.GLVersion, r.GSKRenderer = a.glRenderer, a.glVersion, a.gskRenderer
	r.Frames, r.ClockFrames = a.st.frames, a.st.clockFrames
	r.AllocProbe = a.cfg.allocProbe
	r.Toasts = a.toastLog
	r.Settings = a.settingsInForce()
	if a.configErr != nil {
		r.ConfigError = a.configErr.Error()
	}
	r.Latency = map[string]latReport{
		"key_render": latOf(a.st.keyRender), "key_present": latOf(a.st.keyPresent),
		"output_render": latOf(a.st.outOldest), "frame": latOf(a.st.total),
		"inject_write": latOf(a.st.injectWrite),
	}
	a.addMark("end")
	r.Final = a.snapshot("final")
	data, err := json.MarshalIndent(r, "", "  ")
	if err == nil {
		err = os.WriteFile(a.cfg.report, data, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bunk-gui: --report:", err)
	}
}
