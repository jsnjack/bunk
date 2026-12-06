package session

import (
	"encoding/base64"
	"io"
	"os"
	"strings"
	"testing"

	"bunk/internal/vt10x"
)

// b64 encodes text as OSC 7501 and 7577 values carry it.
func b64(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }

// programReport feeds an OSC 7501 report with body to s, as its output.
func programReport(s *Session, body string) { s.onStatusOSC(programStatusOSC, []byte(body)) }

func TestParseProgramStatus(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	for _, tc := range []struct {
		name string
		body string
		want programRecord
		ok   bool
	}{
		{"working", "state=working", programRecord{state: programWorking, progress: -1}, true},
		{"spec example", "state=blocked:kind=permission:app=terraform:msg=QXBwbHkgMyB0byBhZGQsIDEgdG8gY2hhbmdlLCAwIHRvIGRlc3Ryb3k/",
			programRecord{state: programBlocked, kind: "permission", app: "terraform", progress: -1,
				msg: "Apply 3 to add, 1 to change, 0 to destroy?"}, true},
		{"whitespace and no padding", " state = done : msg = SGk ", programRecord{state: programDone, progress: -1, msg: "Hi"}, true},
		{"malformed pairs skipped", "state=done:bogus:=x:Key=a:x=a;b", programRecord{state: programDone, progress: -1}, true},
		{"last value wins", "state=idle:state=done", programRecord{state: programDone, progress: -1}, true},
		{"unknown key", "state=done:colour=red", programRecord{state: programDone, progress: -1}, true},
		{"no state", "app=cargo", programRecord{}, false},
		{"unknown state", "state=busy", programRecord{}, false},
		{"child id", "state=done:id=build/test", programRecord{id: "build/test", state: programDone, progress: -1}, true},
		{"empty segment", "state=done:id=a//b", programRecord{}, false},
		{"empty id", "state=done:id=", programRecord{}, false},
		{"id too deep", "state=done:id=a/b/c/d/e/f/g/h/i", programRecord{}, false},
		{"segment too long", "state=done:id=" + long(33), programRecord{}, false},
		{"kind outside blocked", "state=working:kind=auth", programRecord{state: programWorking, progress: -1}, true},
		{"unknown kind", "state=blocked:kind=coffee", programRecord{state: programBlocked, progress: -1}, true},
		{"progress", "state=working:progress=40", programRecord{state: programWorking, progress: 40}, true},
		{"progress out of range", "state=working:progress=101", programRecord{state: programWorking, progress: -1}, true},
		{"progress with sign", "state=blocked:progress=+5", programRecord{state: programBlocked, progress: -1}, true},
		{"progress outside working", "state=done:progress=40", programRecord{state: programDone, progress: -1}, true},
		{"app with a slash", "state=done:app=a/b", programRecord{state: programDone, progress: -1}, true},
		{"app too long", "state=done:app=" + long(33), programRecord{}, false},
		{"msg outside the value set", "state=done:msg=@@", programRecord{state: programDone, progress: -1}, true},
		{"msg padding wrong", "state=done:msg=SGk==", programRecord{}, false},
		{"msg with a newline", "state=done:msg=" + b64("a\nb"), programRecord{}, false},
		{"msg with C1", "state=done:msg=" + b64("a\u0085b"), programRecord{}, false},
		{"msg not UTF-8", "state=done:msg=" + base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe}), programRecord{}, false},
		{"msg too long", "state=done:msg=" + b64(long(2049)), programRecord{}, false},
		{"title", "state=done:id=x:title=" + b64("US East"), programRecord{id: "x", state: programDone, progress: -1, title: "US East"}, true},
		{"title too long", "state=done:title=" + b64(long(193)), programRecord{}, false},
		{"key too long", "state=done:" + long(17) + "=1", programRecord{}, false},
		{"sequence too long", "state=done:pad=" + long(4096), programRecord{}, false},
		{"clear", "state=clear", programRecord{state: programClear, progress: -1}, true},
		{"clear one", "state=clear:id=us-east", programRecord{id: "us-east", state: programClear, progress: -1}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseProgramStatus([]byte(tc.body))
			if ok != tc.ok || ok && got != tc.want {
				t.Errorf("parseProgramStatus(%q) = %+v, %v; want %+v, %v", tc.body, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestProgramStatusStates: each state shows as the agent state the front
// ends know, named after the program's app, with its message.
func TestProgramStatusStates(t *testing.T) {
	for _, tc := range []struct {
		body   string
		state  AgentState
		notice string
	}{
		{"state=working:app=brew:msg=" + b64("Installing updates"), AgentWorking, "Installing updates"},
		{"state=blocked:kind=auth:app=brew:msg=" + b64("Password required"), AgentNeedsYou, "Password required"},
		{"state=blocked:kind=question:app=brew", AgentNeedsYou, "Waiting for your answer"},
		{"state=blocked:app=brew", AgentNeedsYou, defaultNotice},
		{"state=done:app=brew:msg=" + b64("Upgraded 12 packages"), AgentDone, "Upgraded 12 packages"},
		{"state=error:app=brew", AgentFailed, ""},
		{"state=idle:app=brew", AgentIdle, ""},
	} {
		s := newTestSession(20, 5)
		programReport(s, tc.body)
		st := s.Status()
		if st.Agent != "brew" || st.State != tc.state || st.Notice != tc.notice || !st.Reported {
			t.Errorf("%q: agent %q, state %v, notice %q, reported %v; want brew, %v, %q, true",
				tc.body, st.Agent, st.State, st.Notice, st.Reported, tc.state, tc.notice)
		}
	}
	s := newTestSession(20, 5)
	programReport(s, "state=working")
	if got := s.Status().Agent; got != reportingAgent {
		t.Errorf("a report without app names the program %q, want %q", got, reportingAgent)
	}
}

// TestProgramStatusAcknowledge: meeting the session clears done and error
// records; a blocked record stays until its program reports again.
func TestProgramStatusAcknowledge(t *testing.T) {
	s := newTestSession(20, 5)
	programReport(s, "state=done:app=cargo")
	s.AcknowledgeAs(AckSeen)
	if st := s.Status(); st.Agent != "" || st.State != AgentNone {
		t.Errorf("after the user looked: %q %v, want no agent", st.Agent, st.State)
	}
	programReport(s, "state=error:app=cargo")
	s.AcknowledgeAs(AckAnswer)
	if st := s.Status(); st.State != AgentNone {
		t.Errorf("an error record outlived the user's answer: %v", st.State)
	}
	programReport(s, "state=blocked:kind=permission:app=cargo")
	s.AcknowledgeAs(AckAnswer)
	if st := s.Status(); st.State != AgentNeedsYou {
		t.Errorf("a blocked record ended with a key: %v", st.State)
	}
	programReport(s, "state=working:app=cargo")
	if st := s.Status(); st.State != AgentWorking {
		t.Errorf("the program's next report: %v, want working", st.State)
	}
}

// TestProgramStatusRecords: the spec's deploy example. The most urgent
// record shows, a child takes its app from the root, and clear removes a
// record with its children or every record.
func TestProgramStatusRecords(t *testing.T) {
	s := newTestSession(20, 5)
	programReport(s, "state=working:app=deploy:msg="+b64("Deploying v2.4.1"))
	programReport(s, "state=working:id=us-east:title="+b64("US East")+":progress=40:msg="+b64("Pushing image"))
	if st := s.Status(); st.Notice != "US East: Pushing image" || st.Progress != (Progress{ProgressNormal, 40}) {
		t.Errorf("the latest working record: %q %+v", st.Notice, st.Progress)
	}
	programReport(s, "state=blocked:kind=permission:id=eu-west:title="+b64("EU West")+":msg="+b64("Approve deploy to eu-west (production)?"))
	st := s.Status()
	if st.Agent != "deploy" || st.State != AgentNeedsYou || st.Notice != "EU West: Approve deploy to eu-west (production)?" {
		t.Errorf("blocked child: %q %v %q", st.Agent, st.State, st.Notice)
	}
	programReport(s, "state=clear:id=eu-west")
	if st := s.Status(); st.State != AgentWorking {
		t.Errorf("after clearing eu-west: %v, want working", st.State)
	}
	programReport(s, "state=done:id=us-east/canary")
	programReport(s, "state=clear:id=us-east")
	if st := s.Status(); st.State != AgentWorking || st.Notice != "Deploying v2.4.1" {
		t.Errorf("clearing us-east kept its child: %v %q", st.State, st.Notice)
	}
	programReport(s, "state=clear")
	if st := s.Status(); st.State != AgentNone {
		t.Errorf("clear without id kept a record: %v", st.State)
	}
}

// TestProgramStatusLifetime: working, blocked and idle records end at the
// shell's prompt and when their process group leaves the foreground; done
// and error records stay. A full reset removes every record.
func TestProgramStatusLifetime(t *testing.T) {
	const shell, prog, next = 100, 200, 300
	s := newTestSession(20, 5)
	programReport(s, "state=done:id=a")
	programReport(s, "state=blocked:id=b")
	programReport(s, "state=idle:id=c")
	s.onStatusOSC(133, []byte("A"))
	if len(s.programs) != 1 || s.programs[0].id != "a" {
		t.Fatalf("after the prompt: %+v, want only the done record", s.programs)
	}

	const earlier = 150
	s.refreshStatus(shell, prog, "terraform", true)
	s.Lock()
	s.onProgramStatus(programRecord{id: "gone", state: programBlocked, progress: -1}, earlier)
	s.onProgramStatus(programRecord{id: "own", state: programWorking, progress: -1}, prog)
	s.onProgramStatus(programRecord{id: "shell", state: programWorking, progress: -1}, shell)
	s.Unlock()
	s.refreshStatus(shell, prog, "terraform", false)
	if len(s.programs) != 4 {
		t.Fatalf("a poll of the same group dropped records: %+v", s.programs)
	}
	s.refreshStatus(shell, next, "rsync", true)
	var ids []string
	for _, r := range s.programs {
		ids = append(ids, r.id)
	}
	if strings.Join(ids, ",") != "a,shell" {
		t.Errorf("after terraform left: %v, want a,shell (the shell's own report lasts to the prompt)", ids)
	}

	s.oscScan.status, s.oscScan.reset = s.onStatusOSC, s.onReset
	s.oscScan.Scan([]byte("text\x1bcmore"), func([]byte) {})
	if len(s.programs) != 0 {
		t.Errorf("RIS kept %d records", len(s.programs))
	}
}

// TestProgramStatusPriority: a hook report wins over a record, and a
// known agent keeps its name over the record's app.
func TestProgramStatusPriority(t *testing.T) {
	s := newTestSession(20, 5)
	programReport(s, "state=blocked:app=claude-code")
	s.Notify(EventWorking, "")
	if st := s.Status(); st.State != AgentWorking {
		t.Errorf("hook report lost to a record: %v", st.State)
	}
	s.Notify(EventClear, "")
	s.refreshStatus(100, 200, "claude", true)
	if st := s.Status(); st.Agent != "claude" || st.State != AgentNeedsYou {
		t.Errorf("known agent with a record: %q %v, want claude needs you", st.Agent, st.State)
	}
}

// TestProgramStatusEviction: past the cap, the least recently updated
// record goes.
func TestProgramStatusEviction(t *testing.T) {
	s := newTestSession(20, 5)
	for i := range programRecordsMax + 1 {
		programReport(s, "state=working:id=r"+strings.Repeat("x", i%3)+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	if len(s.programs) != programRecordsMax {
		t.Fatalf("%d records, want %d", len(s.programs), programRecordsMax)
	}
	for _, r := range s.programs {
		if r.id == "raa" {
			t.Error("the oldest record survived")
		}
	}
}

// TestProgramStatusCommand: a command whose program reports its own
// state does not notify again as a long command when it ends.
func TestProgramStatusCommand(t *testing.T) {
	s := newTestSession(20, 5)
	s.onStatusOSC(133, []byte("D;0"))
	s.onStatusOSC(133, []byte("C"))
	programReport(s, "state=done:app=terraform")
	s.onStatusOSC(133, []byte("D;0"))
	if st := s.Status(); !st.Command.Ended.IsZero() || st.State != AgentDone {
		t.Errorf("command %+v, state %v; want no ended command and done", st.Command, st.State)
	}
}

// TestProgramStatusQuery: "OSC 7501 ; ?" is answered in stream order.
func TestProgramStatusQuery(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close() //nolint:errcheck // test pipe cleanup
	defer pw.Close() //nolint:errcheck // test pipe cleanup
	s := &Session{Term: vt10x.New(vt10x.WithSize(40, 10)), PTY: pw, ScrollbackLines: 100, Scrollback: Ring{MaxLines: 100}}
	s.Lock()
	s.CaptureAndWrite([]byte("\x1b]7501;?\x1b\\\x1b[c"))
	s.Unlock()
	closeWriter(t, s, pw)
	buf, _ := io.ReadAll(pr)
	if !strings.HasPrefix(string(buf), "\x1b]7501;?\x1b\\\x1b[?") {
		t.Errorf("replies %q, want the OSC 7501 reply before DA1's", buf)
	}
}

// TestCleanNoticeDirection: characters that change the text's direction
// cannot disguise a notice.
func TestCleanNoticeDirection(t *testing.T) {
	if got := cleanNotice("safe \u202etxt.exe\u202c", ""); got != "safe txt.exe" {
		t.Errorf("cleanNotice kept a direction override: %q", got)
	}
}
