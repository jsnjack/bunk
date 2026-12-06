package jobs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeWindow answers the first complete request in root: it checks it,
// marks it seen and sends reply.
func fakeWindow(t *testing.T, root string, reply Reply) <-chan Request {
	got := make(chan Request, 1)
	go func() {
		defer close(got)
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			entries, _ := os.ReadDir(root)
			for _, e := range entries {
				if !IsRequestName(e.Name()) {
					continue
				}
				dir := filepath.Join(root, e.Name())
				req, err := OpenRequest(root, dir)
				if err != nil {
					t.Errorf("OpenRequest: %v", err)
					return
				}
				if err := MarkSeen(dir); err != nil {
					t.Errorf("MarkSeen: %v", err)
				}
				if !Pending(dir) {
					t.Error("a request without a reply is not pending")
				}
				if err := SendReply(root, dir, reply); err != nil {
					t.Errorf("SendReply: %v", err)
				}
				if Pending(dir) {
					t.Error("an answered request is still pending")
				}
				got <- req
				return
			}
		}
	}()
	return got
}

// TestAsk: a window takes the request, the reply comes back to Ask, and
// Ask takes the request directory away.
func TestAsk(t *testing.T) {
	t.Parallel()
	root := testRoot(t)
	dir := t.TempDir()
	tabs := []TabSpec{{Name: "e", Dir: dir, Argv: []string{"claude", "/y-upgrade-app"}}}
	got := fakeWindow(t, root, Reply{Answer: AnswerOpened, Opened: 1})
	r, err := Ask(root, Request{Token: "tok", Tabs: tabs}, nil)
	if err != nil || r.Answer != AnswerOpened || r.Opened != 1 {
		t.Fatalf("Ask = %+v, %v", r, err)
	}
	req := <-got
	if req.Token != "tok" || len(req.Tabs) != 1 || req.Tabs[0].Argv[1] != "/y-upgrade-app" {
		t.Errorf("the window got %+v", req)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("Ask left %d entries in the root", len(entries))
	}
}

// TestAskNoWindow: a request no window takes ends with ErrNoWindow, and
// nothing stays behind.
func TestAskNoWindow(t *testing.T) {
	t.Parallel()
	root := testRoot(t)
	start := time.Now()
	_, err := Ask(root, Request{Token: "tok", Wait: true}, nil)
	if !errors.Is(err, ErrNoWindow) || time.Since(start) < seenWithin {
		t.Errorf("Ask = %v after %v", err, time.Since(start))
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("Ask left %d entries in the root", len(entries))
	}
}

// TestAskWithdrawn: closing stop withdraws a request the window holds.
func TestAskWithdrawn(t *testing.T) {
	t.Parallel()
	root := testRoot(t)
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := Ask(root, Request{Token: "tok", Wait: true}, stop)
		done <- err
	}()
	var dir string
	for deadline := time.Now().Add(5 * time.Second); dir == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if IsRequestName(e.Name()) {
				dir = filepath.Join(root, e.Name())
			}
		}
	}
	if dir == "" {
		t.Fatal("no request")
	}
	if err := MarkSeen(dir); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * askPoll)
	close(stop)
	if err := <-done; err == nil {
		t.Error("a withdrawn request returned no error")
	}
	if Pending(dir) {
		t.Error("the withdrawn request is still pending")
	}
}

// TestRequestCheck: requests the window must not show are refused before
// they are filed.
func TestRequestCheck(t *testing.T) {
	dir := t.TempDir()
	ok := TabSpec{Name: "e", Dir: dir, Argv: []string{"claude"}}
	many := make([]TabSpec, MaxTabs+1)
	for i := range many {
		many[i] = ok
	}
	for _, c := range []struct {
		name string
		req  Request
		want string
	}{
		{"no token", Request{Tabs: []TabSpec{ok}}, "token"},
		{"nothing", Request{Token: "t"}, "no tabs"},
		{"wait and tabs", Request{Token: "t", Wait: true, Tabs: []TabSpec{ok}}, "wait"},
		{"too many", Request{Token: "t", Tabs: many}, "at most"},
		{"no command", Request{Token: "t", Tabs: []TabSpec{{Dir: dir}}}, "no command"},
		{"relative dir", Request{Token: "t", Tabs: []TabSpec{{Dir: "src", Argv: []string{"x"}}}}, "absolute"},
		{"unclean dir", Request{Token: "t", Tabs: []TabSpec{{Dir: dir + "/../x", Argv: []string{"x"}}}}, "absolute"},
		{"newline", Request{Token: "t", Tabs: []TabSpec{{Dir: dir, Argv: []string{"sh", "-c", "a\nb"}}}}, "control"},
		{"bidi", Request{Token: "t", Tabs: []TabSpec{{Name: "e\u202ex", Dir: dir, Argv: []string{"x"}}}}, "bidi"},
		{"path command", Request{Token: "t", Tabs: []TabSpec{{Dir: dir, Argv: []string{"bin/x"}}}}, "relative path"},
	} {
		err := c.req.Check()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	if err := (Request{Token: "t", Tabs: []TabSpec{ok, {Dir: dir, Argv: []string{"/usr/bin/env", "make", "test"}}}}).Check(); err != nil {
		t.Errorf("a good request: %v", err)
	}
	if err := (Request{Token: "t", Wait: true}).Check(); err != nil {
		t.Errorf("a wait: %v", err)
	}
}

// TestParseTabs: a batch is one JSON object per line; directories start
// from home or the working directory and must exist.
func TestParseTabs(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"src/e", "work"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cwd := filepath.Join(home, "work")
	in := `{"name":"e","dir":"~/src/e","argv":["claude","/y-upgrade-app"]}

{"dir":"../src/e/","argv":["make"]}
{"argv":["true"]}
`
	tabs, err := ParseTabs(strings.NewReader(in), cwd, home)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(home, "src/e"), filepath.Join(home, "src/e"), cwd}
	if len(tabs) != 3 || tabs[0].Name != "e" || tabs[1].Argv[0] != "make" {
		t.Fatalf("tabs %+v", tabs)
	}
	for i, w := range want {
		if tabs[i].Dir != w {
			t.Errorf("tab %d dir %q, want %q", i+1, tabs[i].Dir, w)
		}
	}
	for _, bad := range []string{
		`{"dir":"~/missing","argv":["x"]}`,
		`{"dir":"~","argv":["x"],"cmd":"x"}`,
		`not json`,
	} {
		if _, err := ParseTabs(strings.NewReader(bad), cwd, home); err == nil || !strings.Contains(err.Error(), "line 1") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	file := filepath.Join(home, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveDir(file, cwd, home); err == nil {
		t.Error("a file passed as a directory")
	}
}

// TestOpenRequestRefuses: the window reads only the user's own private
// request directories in the root, with a request that passes Check.
func TestOpenRequestRefuses(t *testing.T) {
	root := testRoot(t)
	if err := Prepare(root); err != nil {
		t.Fatal(err)
	}
	good, err := fileRequestDir(root, Request{Token: "t", Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRequest(root, good); err != nil {
		t.Fatalf("a good request: %v", err)
	}
	if _, err := OpenRequest(root, filepath.Join(t.TempDir(), filepath.Base(good))); err == nil {
		t.Error("a request outside the root")
	}
	bad, err := fileRequestDir(root, Request{Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRequest(root, bad); err == nil || !strings.Contains(err.Error(), "no tabs") {
		t.Errorf("a request that fails Check: %v", err)
	}
	if err := os.Chmod(filepath.Join(good, fileRequest), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRequest(root, good); err == nil {
		t.Error("a request others may read")
	}
	if err := SendReply(root, filepath.Join(root, "job-x"), Reply{}); err == nil {
		t.Error("a reply to a job directory")
	}
}
