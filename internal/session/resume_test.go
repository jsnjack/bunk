package session

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// specToken and specTime are the token and time of the protocol's
// examples, whose macs are real.
const specToken = "dummy-token-replace-me"

var specTime = time.Unix(1795543200, 0)

// signResume appends the mac of body under token.
func signResume(body, token string) string {
	sum := sha256.Sum256([]byte(body + ":" + token))
	return body + ":mac=" + hex.EncodeToString(sum[:])
}

func noTimes(int) int64 { return 0 }

// TestParseResumeSpec: the protocol's valid examples, with their own macs.
func TestParseResumeSpec(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want resumeReport
	}{
		{"nvim", "pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b",
			resumeReport{pid: 74877, time: 1795543200, Resume: Resume{Argv: []string{"nvim", "-S", "/home/user/.local/state/nvim/sessions/8f2c1d.vim"}}}},
		{"clear", "pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93",
			resumeReport{pid: 74877, time: 1795543200, clear: true}},
		{"lazygit", "pid=74877:time=1795543200:argv=bGF6eWdpdA==:cwd=L2hvbWUvdXNlci9zcmMvcHJvamVjdA==:mac=35cb909805c380336efd3689a125acc774a9dec8422a1d21492ebec06ca758e1",
			resumeReport{pid: 74877, time: 1795543200, Resume: Resume{Argv: []string{"lazygit"}, Cwd: "/home/user/src/project", CwdReported: true}}},
		{"wrapper", "pid=90412:time=1795543200:argv=cmVzdW1lLXdyYXA=,c3No,ZGV2Ym94:mac=e76149d0ba54a83570ffab0583867dacdfa23928ba9d18604f0badea88b62b65",
			resumeReport{pid: 90412, time: 1795543200, Resume: Resume{Argv: []string{"resume-wrap", "ssh", "devbox"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, v := parseResume([]byte(tc.body), specToken, specTime, noTimes)
			if v != resumeAccept || got.pid != tc.want.pid || got.time != tc.want.time || got.clear != tc.want.clear ||
				strings.Join(got.Argv, "|") != strings.Join(tc.want.Argv, "|") || got.Cwd != tc.want.Cwd || got.CwdReported != tc.want.CwdReported {
				t.Errorf("parseResume = %+v, %v; want %+v, accepted", got, v, tc.want)
			}
		})
	}
}

// TestParseResumeFaults: a report that fails the mac or the time is
// ignored; any other fault rejects it.
func TestParseResumeFaults(t *testing.T) {
	T := strconv.FormatInt(specTime.Unix(), 10)
	signed := func(body string) string { return signResume(body, specToken) }
	for _, tc := range []struct {
		name string
		body string
		want resumeVerdict
	}{
		{"wrong mac", "pid=74877:time=" + T + ":argv=bnZpbQ==:mac=" + strings.Repeat("0", 64), resumeIgnore},
		{"no mac", "pid=74877:time=" + T + ":argv=bnZpbQ==", resumeIgnore},
		{"mac first", "mac=" + strings.Repeat("0", 64) + ":pid=74877:time=" + T + ":argv=bnZpbQ==", resumeIgnore},
		{"uppercase mac", strings.ToUpper(signed("pid=1:time=" + T + ":argv=bnZpbQ==")), resumeIgnore},
		{"other token", signResume("pid=74877:time="+T+":argv=bnZpbQ==", "another-token-of-enough-length"), resumeIgnore},
		{"old time", signed("pid=74877:time=1000000000:argv=bnZpbQ=="), resumeIgnore},
		{"no time", signed("pid=74877:argv=bnZpbQ=="), resumeIgnore},
		{"time 59 s ahead", signed("pid=74877:time=" + strconv.FormatInt(specTime.Unix()+59, 10) + ":argv=bnZpbQ=="), resumeAccept},
		{"time 61 s ahead", signed("pid=74877:time=" + strconv.FormatInt(specTime.Unix()+61, 10) + ":argv=bnZpbQ=="), resumeIgnore},
		{"relative command", signed("pid=74877:time=" + T + ":argv=" + b64("./run.sh")), resumeReject},
		{"command like an option", signed("pid=74877:time=" + T + ":argv=" + b64("-rf")), resumeReject},
		{"empty command", signed("pid=74877:time=" + T + ":argv="), resumeReject},
		{"empty later argument", signed("pid=74877:time=" + T + ":argv=" + b64("echo") + ","), resumeAccept},
		{"absolute command", signed("pid=74877:time=" + T + ":argv=" + b64("/usr/bin/nvim")), resumeAccept},
		{"argv and clear", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:clear=1"), resumeReject},
		{"neither argv nor clear", signed("pid=74877:time=" + T), resumeReject},
		{"clear not 1", signed("pid=74877:time=" + T + ":clear=yes"), resumeReject},
		{"relative cwd", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:cwd=cHJvamVjdA=="), resumeReject},
		{"need unknown key", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:need=later"), resumeReject},
		{"need known key", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:need=cwd"), resumeAccept},
		{"unknown key", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:colour=red"), resumeAccept},
		{"repeated key", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:argv=bnZpbQ=="), resumeReject},
		{"malformed pair", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:junk"), resumeReject},
		{"no pid", signed("time=" + T + ":argv=bnZpbQ=="), resumeReject},
		{"pid 0", signed("pid=0:time=" + T + ":argv=bnZpbQ=="), resumeReject},
		{"padding wrong", signed("pid=74877:time=" + T + ":argv=bnZpbQ="), resumeReject},
		{"newline in an argument", signed("pid=74877:time=" + T + ":argv=" + b64("echo") + "," + b64("a\nb")), resumeReject},
		{"too many arguments", signed("pid=74877:time=" + T + ":argv=" + b64("echo") + strings.Repeat(","+b64("x"), resumeMaxArgs)), resumeReject},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, v := parseResume([]byte(tc.body), specToken, specTime, noTimes); v != tc.want {
				t.Errorf("verdict %v, want %v", v, tc.want)
			}
		})
	}
	body := signed("pid=74877:time=" + T + ":argv=bnZpbQ==")
	if _, v := parseResume([]byte(body), specToken, specTime, func(int) int64 { return specTime.Unix() + 1 }); v != resumeIgnore {
		t.Errorf("a report older than the last accepted one: %v, want ignored", v)
	}
	if _, v := parseResume([]byte(body), "", specTime, noTimes); v != resumeIgnore {
		t.Errorf("a session without a token: %v, want ignored", v)
	}
}

// startResumeSession runs sleep in a session that accepts resume reports.
func startResumeSession(t *testing.T) *Session {
	t.Helper()
	s, err := Start(Options{Cols: 40, Rows: 5, Scrollback: 10, Args: []string{"sleep", "30"}, ResumeReports: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if s.resumeToken == "" {
		t.Fatal("no token")
	}
	return s
}

// report sends s a report for pid signed with its token.
func report(s *Session, pid int, rest string) {
	body := "pid=" + strconv.Itoa(pid) + ":time=" + strconv.FormatInt(time.Now().Unix(), 10) + ":" + rest
	s.onResume([]byte(signResume(body, s.resumeToken)))
}

// TestResumeRecords: a report from the session's child is kept with the
// child's directory, replaced by its next one and removed by clear or a
// rejected report; a process outside the session is refused.
func TestResumeRecords(t *testing.T) {
	s := startResumeSession(t)
	child := s.Cmd.Process.Pid
	report(s, child, "argv="+b64("nvim")+","+b64("-S")+","+b64("$(reboot)"))
	got, ok := s.Resume(time.Now())
	wd, _ := os.Getwd()
	if !ok || strings.Join(got.Argv, "|") != "nvim|-S|$(reboot)" || got.Cwd != wd || got.CwdReported {
		t.Fatalf("Resume = %+v, %v; want nvim -S $(reboot) in %s", got, ok, wd)
	}
	report(s, child, "argv="+b64("lazygit")+":cwd="+b64("/srv/project"))
	if got, _ := s.Resume(time.Now()); strings.Join(got.Argv, "|") != "lazygit" || got.Cwd != "/srv/project" || !got.CwdReported {
		t.Errorf("after the second report: %+v", got)
	}
	report(s, child, "argv="+b64("./relative"))
	if _, ok := s.Resume(time.Now()); ok {
		t.Error("a rejected report kept its owner's earlier record")
	}
	report(s, child, "argv="+b64("htop"))
	report(s, child, "clear=1")
	if _, ok := s.Resume(time.Now()); ok {
		t.Error("clear kept the record")
	}
	report(s, os.Getpid(), "argv="+b64("htop"))
	if _, ok := s.Resume(time.Now()); ok {
		t.Error("a process outside the session made a record")
	}
	s.onResume([]byte(signResume("pid="+strconv.Itoa(child)+":time="+strconv.FormatInt(time.Now().Unix(), 10)+":argv="+b64("htop"), "not-the-token-but-long-enough")))
	if _, ok := s.Resume(time.Now()); ok {
		t.Error("a report with another token made a record")
	}
}

// TestResumeOwnerExit: a record outlives its owner by ResumeGrace.
func TestResumeOwnerExit(t *testing.T) {
	s := startResumeSession(t)
	report(s, s.Cmd.Process.Pid, "argv="+b64("htop"))
	if err := s.Cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		now := time.Now()
		s.sweepResumes(now)
		s.Lock()
		exited := len(s.resumes) == 1 && !s.resumes[0].exited.IsZero()
		s.Unlock()
		if exited {
			if _, ok := s.Resume(now.Add(ResumeGrace / 2)); !ok {
				t.Error("the record ended at once with its owner")
			}
			if _, ok := s.Resume(now.Add(2 * ResumeGrace)); ok {
				t.Error("the record outlived ResumeGrace")
			}
			s.sweepResumes(now.Add(2 * ResumeGrace))
			if len(s.resumes) != 0 {
				t.Error("the sweep kept the record")
			}
			return
		}
		if now.After(deadline) {
			t.Fatal("the sweep never noticed the owner exit")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestResumeAncestor: of an owner and its descendant, the owner's record
// resumes, even when the descendant reported last.
func TestResumeAncestor(t *testing.T) {
	s := newTestSession(20, 5)
	s.resumes = []resumeRecord{
		{Resume: Resume{Argv: []string{"tmux", "attach"}}, pid: 10, chain: []int{5}, seq: 1},
		{Resume: Resume{Argv: []string{"nvim"}}, pid: 20, chain: []int{10, 5}, seq: 2},
		{Resume: Resume{Argv: []string{"old"}}, pid: 30, chain: []int{5}, seq: 0, exited: time.Now().Add(-time.Minute)},
	}
	if got, _ := s.Resume(time.Now()); strings.Join(got.Argv, " ") != "tmux attach" {
		t.Errorf("Resume picked %q, want the ancestor's tmux attach", got.Argv)
	}
}

// TestResumeTokenEnv: the child gets a token of its own, never the one
// bunk inherited, and none without ResumeReports.
func TestResumeTokenEnv(t *testing.T) {
	t.Setenv(EnvResumeToken, "inherited-token-from-the-outer-terminal")
	for _, on := range []bool{true, false} {
		s, err := Start(Options{Cols: 40, Rows: 5, Args: []string{"true"}, ResumeReports: on})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range s.Cmd.Env {
			if strings.HasPrefix(e, EnvResumeToken+"=") {
				got = append(got, e)
			}
		}
		s.Close()
		switch {
		case !on && len(got) != 0:
			t.Errorf("without ResumeReports the child got %q", got)
		case on && (len(got) != 1 || got[0] != EnvResumeToken+"="+s.resumeToken || len(s.resumeToken) < 22):
			t.Errorf("with ResumeReports the child got %q, token %q", got, s.resumeToken)
		}
	}
}

func TestValidResume(t *testing.T) {
	for _, tc := range []struct {
		r    Resume
		want bool
	}{
		{Resume{Argv: []string{"nvim", "-S", "/x"}}, true},
		{Resume{Argv: []string{"/usr/bin/nvim"}, Cwd: "/home/u"}, true},
		{Resume{}, false},
		{Resume{Argv: []string{"bin/nvim"}}, false},
		{Resume{Argv: []string{"nvim"}, Cwd: "relative"}, false},
		{Resume{Argv: []string{"nvim", "a\nb"}}, false},
	} {
		if got := ValidResume(tc.r); got != tc.want {
			t.Errorf("ValidResume(%+v) = %v, want %v", tc.r, got, tc.want)
		}
	}
}
