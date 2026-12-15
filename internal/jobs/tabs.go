package jobs

// Tab requests (docs/gui.md, Agent tabs): an agent asks its bunk-gui
// window for tabs with "bunk-gui tab", or waits for the tabs it opened.
// Ask files a request directory under Root, beside the job directories:
//
//	request.json  the pane's notify token and the tabs, or a wait (Request)
//	seen          the window that issued the token has the request
//	reply         the window's answer, written all at once (Reply)
//
// The tabs run outside the agent's sandbox with the user's full rights,
// so the window opens them only when the user approves the request in a
// banner. Ask removes the directory once it has the reply, or when it
// gives up. Agent messages (peers.go) use the same requests.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"bunk/internal/session"
)

// TabSpec is one tab a request asks for: its name, the directory its shell
// starts in, and the command the shell runs there.
type TabSpec struct {
	Name string   `json:"name,omitempty"`
	Dir  string   `json:"dir"`
	Argv []string `json:"argv"`
}

// Request is a request.json: tabs to open; with Wait, the states of the
// tabs the pane's requests opened once they finish; with Peers, the
// window's agents; or with Tell, a message to one of them.
type Request struct {
	// Token is the notify token of the pane the agent runs in
	// (BUNK_NOTIFY_SESSION): it picks the window, and the banner names
	// that pane's tab.
	Token string    `json:"token"`
	Tabs  []TabSpec `json:"tabs,omitempty"`
	Wait  bool      `json:"wait,omitempty"`
	// Timeout bounds a wait: the window answers with the tabs' states
	// once it passes. Zero waits until every tab has finished.
	Timeout time.Duration `json:"timeout,omitempty"`
	Peers   bool          `json:"peers,omitempty"`
	Tell    *Message      `json:"tell,omitempty"`
	PID     int           `json:"pid"` // Ask's process, for the log
	Created time.Time     `json:"created"`
}

// Answer is what the window made of a request.
type Answer string

// The answers.
const (
	AnswerOpened   Answer = "opened"   // the user approved; Opened tabs opened
	AnswerDenied   Answer = "denied"   // the user declined
	AnswerExpired  Answer = "expired"  // no answer within AnswerWithin
	AnswerReplaced Answer = "replaced" // a newer request from the same pane took its place
	AnswerRefused  Answer = "refused"  // the window cannot open the tabs; Reason says why
	AnswerFinished Answer = "finished" // wait: every tab has finished
	AnswerTimeout  Answer = "timeout"  // wait: the timeout passed first
	AnswerNoTabs   Answer = "no-tabs"  // wait: the pane's requests opened no tabs
	AnswerPeers    Answer = "peers"    // peers: Peers lists the window's agents
	AnswerSent     Answer = "sent"     // tell: the agent's CLI has the message
	AnswerPasted   Answer = "pasted"   // tell: it is in the agent's prompt, for the user to send
)

// Reply is the window's reply.
type Reply struct {
	Answer Answer     `json:"answer"`
	Opened int        `json:"opened,omitempty"`
	Reason string     `json:"reason,omitempty"`
	Tabs   []TabState `json:"tabs,omitempty"` // a wait's tabs, in the order they opened
	// Peers lists the window's agents, or holds the one agent a message
	// went to.
	Peers []Peer `json:"peers,omitempty"`
}

// TabState is the state of a tab a request opened, for a wait's reply:
// "starting", "working", "needs you", "idle", "done", "failed", "exited"
// (its command or agent ended) or "closed".
type TabState struct {
	Name  string `json:"name"`
	Dir   string `json:"dir"`
	State string `json:"state"`
}

// The files of a request directory.
const (
	fileRequest = "request.json"
	fileSeen    = "seen"
	fileReply   = "reply"
	// requestPrefix names request directories; as with jobs, a directory
	// Ask is still filling has a "." before it.
	requestPrefix = "req-"
	// requestMax caps request.json, which a window reads.
	requestMax = 256 << 10
)

// MaxTabs is how many tabs one request may open.
const MaxTabs = 32

// AnswerWithin is how long a request waits for the user: the window
// withdraws its banner then and answers AnswerExpired.
const AnswerWithin = 10 * time.Minute

// ErrNoWindow means that no bunk-gui window took the request: Ask runs
// outside bunk-gui, or in bunk's terminal UI.
var ErrNoWindow = errors.New("no bunk-gui window here")

const (
	// seenWithin is how long Ask waits for a window to take its request.
	seenWithin = 3 * time.Second
	// askGrace is how much longer than the window Ask waits for a reply,
	// for a window that closed meanwhile.
	askGrace = 5 * time.Second
	askPoll  = 100 * time.Millisecond
)

// IsRequestName reports whether name is a complete request directory's
// name.
func IsRequestName(name string) bool {
	return strings.HasPrefix(name, requestPrefix) && len(name) > len(requestPrefix) && !strings.ContainsAny(name, "/\x00")
}

// Check reports what is wrong with r, if anything: it needs a token, and
// either a wait, a list of agents, a message (Message), or between one and
// MaxTabs tabs, each with an absolute
// directory and a command that session restore's launch files can run
// (session.ValidResume). Names, directories and arguments may not hold
// control or bidi formatting characters, so that the banner shows exactly
// what runs.
func (r Request) Check() error {
	switch {
	case r.Token == "":
		return errors.New("no notify token")
	case r.Wait && len(r.Tabs) > 0:
		return errors.New("a wait opens no tabs")
	case (r.Peers || r.Tell != nil) && (r.Wait || len(r.Tabs) > 0) || r.Peers && r.Tell != nil:
		return errors.New("more than one request at once")
	case r.Tell != nil:
		return r.Tell.check()
	case r.Wait, r.Peers:
		return nil
	case len(r.Tabs) == 0:
		return errors.New("no tabs")
	case len(r.Tabs) > MaxTabs:
		return fmt.Errorf("%d tabs; at most %d at once", len(r.Tabs), MaxTabs)
	}
	for i, t := range r.Tabs {
		if err := t.check(); err != nil {
			return fmt.Errorf("tab %d: %w", i+1, err)
		}
	}
	return nil
}

func (t TabSpec) check() error {
	switch {
	case len(t.Argv) == 0:
		return errors.New("no command")
	case !filepath.IsAbs(t.Dir) || filepath.Clean(t.Dir) != t.Dir:
		return fmt.Errorf("%q: not a clean absolute directory", t.Dir)
	}
	for _, s := range append([]string{t.Name, t.Dir}, t.Argv...) {
		if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) >= 0 {
			return fmt.Errorf("%q: holds a control or bidi formatting character", s)
		}
	}
	if !session.ValidResume(session.Resume{Argv: t.Argv, Cwd: t.Dir, CwdReported: true}) {
		return fmt.Errorf("%q: not a command bunk-gui can start: give its name or absolute path (not a relative path), with at most 256 arguments", t.Argv[0])
	}
	return nil
}

// ResolveDir makes dir absolute and clean: a leading "~/" (or "~" alone)
// stands for home, and a relative dir is taken from cwd. It returns an
// error when the result is not a directory.
func ResolveDir(dir, cwd, home string) (string, error) {
	switch {
	case dir == "":
		dir = cwd
	case dir == "~":
		dir = home
	case strings.HasPrefix(dir, "~/"):
		dir = filepath.Join(home, dir[2:])
	case !filepath.IsAbs(dir):
		dir = filepath.Join(cwd, dir)
	}
	dir = filepath.Clean(dir)
	fi, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s: not a directory", dir)
	}
	return dir, nil
}

// ParseTabs reads a batch of tabs, one JSON object per line, as in
// {"name":"e","dir":"~/src/e","argv":["claude","/y-upgrade-app"]}, and
// resolves each directory (ResolveDir). Blank lines are skipped.
func ParseTabs(r io.Reader, cwd, home string) ([]TabSpec, error) {
	var tabs []TabSpec
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), requestMax)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		var t TabSpec
		if err := dec.Decode(&t); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		dir, err := ResolveDir(t.Dir, cwd, home)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		t.Dir = dir
		tabs = append(tabs, t)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return tabs, nil
}

// Ask files req under root and returns the window's reply. It returns
// ErrNoWindow when no window takes the request within seenWithin, and an
// AnswerExpired reply when the window does not answer in time. Closing
// stop withdraws the request.
func Ask(root string, req Request, stop <-chan struct{}) (Reply, error) {
	if err := req.Check(); err != nil {
		return Reply{}, err
	}
	if err := Prepare(root); err != nil {
		return Reply{}, fmt.Errorf("%w: %v", ErrNoWindow, err)
	}
	dir, err := fileRequestDir(root, req)
	if err != nil {
		return Reply{}, fmt.Errorf("%w: %v", ErrNoWindow, err)
	}
	defer os.RemoveAll(dir) //nolint:errcheck // best effort; RemoveStale gets it later

	exists := func(name string) bool {
		_, err := os.Lstat(filepath.Join(dir, name))
		return err == nil
	}
	tick := time.NewTicker(askPoll)
	defer tick.Stop()
	start := time.Now()
	var seen time.Time
	for {
		if exists(fileReply) {
			return readReply(dir)
		}
		now := time.Now()
		if seen.IsZero() {
			if exists(fileSeen) {
				seen = now
			} else if now.Sub(start) > seenWithin {
				return Reply{}, ErrNoWindow
			}
		}
		if !seen.IsZero() {
			switch {
			case req.Wait && req.Timeout > 0 && now.Sub(seen) > req.Timeout+askGrace,
				!req.Wait && now.Sub(seen) > AnswerWithin+askGrace:
				return Reply{Answer: AnswerExpired}, nil
			}
		}
		select {
		case <-stop:
			return Reply{}, errors.New("withdrawn")
		case <-tick.C:
		}
	}
}

// fileRequestDir makes a complete request directory for req in root.
func fileRequestDir(root string, req Request) (string, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	if len(data) > requestMax {
		return "", fmt.Errorf("the request is larger than %d KiB", requestMax>>10)
	}
	tmp, err := os.MkdirTemp(root, "."+requestPrefix+"*") // mode 0700
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmp, fileRequest), data, 0o600); err != nil {
		os.RemoveAll(tmp) //nolint:errcheck // best effort
		return "", err
	}
	dir := filepath.Join(root, strings.TrimPrefix(filepath.Base(tmp), "."))
	if err := os.Rename(tmp, dir); err != nil {
		os.RemoveAll(tmp) //nolint:errcheck // best effort
		return "", err
	}
	return dir, nil
}

func readReply(dir string) (Reply, error) {
	path := filepath.Join(dir, fileReply)
	if err := ownedPrivate(path, false); err != nil {
		return Reply{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Reply{}, err
	}
	var r Reply
	if err := json.Unmarshal(data, &r); err != nil {
		return Reply{}, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// OpenRequest reads the request in dir, which must be a request directory
// directly in root that is the user's own and private, and checks it.
func OpenRequest(root, dir string) (Request, error) {
	if err := checkRequestDir(root, dir); err != nil {
		return Request{}, err
	}
	path := filepath.Join(dir, fileRequest)
	if err := ownedPrivate(path, false); err != nil {
		return Request{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Request{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, requestMax+1))
	if err != nil {
		return Request{}, err
	}
	if len(data) > requestMax {
		return Request{}, fmt.Errorf("%s: larger than %d KiB", path, requestMax>>10)
	}
	var r Request
	if err := json.Unmarshal(data, &r); err != nil {
		return Request{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := r.Check(); err != nil {
		return Request{}, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// MarkSeen tells the request's Ask that a window has it.
func MarkSeen(dir string) error {
	return os.WriteFile(filepath.Join(dir, fileSeen), nil, 0o600)
}

// Pending reports whether the request in dir still waits for its reply:
// its Ask has not given up and removed it.
func Pending(dir string) bool {
	if _, err := os.Lstat(filepath.Join(dir, fileRequest)); err != nil {
		return false
	}
	_, err := os.Lstat(filepath.Join(dir, fileReply))
	return err != nil
}

// SendReply answers the request in dir, all at once.
func SendReply(root, dir string, r Reply) error {
	if err := checkRequestDir(root, dir); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+fileReply)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, fileReply))
}

// checkRequestDir checks that dir is a request directory of root's.
func checkRequestDir(root, dir string) error {
	if root == "" || filepath.Dir(filepath.Clean(dir)) != filepath.Clean(root) || !IsRequestName(filepath.Base(dir)) {
		return fmt.Errorf("%s: not a request directory", dir)
	}
	if err := ownedPrivate(root, true); err != nil {
		return err
	}
	return ownedPrivate(dir, true)
}
