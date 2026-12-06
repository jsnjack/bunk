// progstatus.go - the Program Status Protocol (OSC 7501), through which a
// program tells the terminal what it is doing: idle, working, blocked on
// the user, done or failed, and why.
//
// The protocol is Rex's (www.superlogical.com/rex/docs/build/program-status,
// revision 0.4). A report is "OSC 7501 ; key=value:key=value ST". The
// session keeps one record per id, each the keys of the last report for
// that id, and its agent view shows the most urgent record: blocked as
// needs you, done, error as failed, working, then idle. Hook reports
// (Notify) still take priority, and inference applies when no record is
// left.
//
// Records follow the events the session already sees. Working, blocked and
// idle records end at the shell's next prompt (OSC 133;A) and when the
// process group that reported leaves the foreground; done and error records
// last until the user meets the session (AcknowledgeAs). A full reset (RIS)
// removes them all. Any program may report, including one on the other end
// of ssh: reports are untrusted, so texts are checked and cleaned like
// every notice.
//
// "OSC 7501 ; ?" asks whether the terminal supports the protocol;
// CaptureAndWrite answers it in stream order with the other query replies.
package session

import (
	"encoding/base64"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// programStatusOSC is the OSC number of the Program Status Protocol.
const programStatusOSC = 7501

// The protocol's limits. A report that breaks one is discarded whole.
const (
	programSeqMax      = 4096 // whole sequence, OSC through ST
	programKeyMax      = 16   // bytes in a key
	programMsgMax      = 2732 // msg, encoded
	programMsgText     = 2048 // msg, decoded
	programTitleMax    = 256  // title, encoded
	programTitleText   = 192  // title, decoded
	programAppMax      = 32   // app
	programIDMax       = 128  // id, in all
	programSegmentMax  = 32   // one segment of an id
	programDepthMax    = 8    // segments in an id
	programRecordsMax  = 64   // records per session; the least recently updated goes first
	programPrefixBytes = len("\x1b]7501;") + len("\x1b\\")
)

// programState is the state of a record.
type programState uint8

const (
	programIdle programState = iota + 1
	programWorking
	programDone
	programBlocked
	programError
	programClear // not a state: removes records
)

var programStates = map[string]programState{
	"idle": programIdle, "working": programWorking, "done": programDone,
	"blocked": programBlocked, "error": programError, "clear": programClear,
}

// programRecord is what the session keeps of the last report for one id.
type programRecord struct {
	id       string // "" for the root record
	state    programState
	kind     string // with blocked: "permission", "question" or "auth"; else ""
	progress int    // with working or blocked: 0-100; -1 when absent
	app      string // the program's identifier, such as "cargo"; "" when absent
	title    string // decoded label, for programs that report several records
	msg      string // decoded line: what the record does, waits for or finished
	pgid     int    // foreground process group when the report arrived; 0 if unknown
	seq      uint64 // when it was last updated, for eviction and ties
}

// parseProgramStatus reads a report from the payload of OSC 7501 (after
// "7501;", without the terminator). ok is false for a report to ignore:
// one without a known state, with a malformed id, over a limit, or with
// text that is not base64 of a single line of UTF-8. The feature query
// ("?") is not a report.
func parseProgramStatus(payload []byte) (rec programRecord, ok bool) {
	if len(payload)+programPrefixBytes > programSeqMax {
		return programRecord{}, false
	}
	vals := map[string]string{}
	for _, pair := range strings.Split(string(payload), ":") {
		k, v, found := strings.Cut(pair, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(k) > programKeyMax {
			return programRecord{}, false
		}
		if !found || k == "" || !isLowerWord(k) || !isProgramValue(v) {
			continue // a malformed pair is skipped
		}
		vals[k] = v // the last value wins
	}
	state, known := programStates[vals["state"]]
	if !known {
		return programRecord{}, false
	}
	rec = programRecord{state: state, progress: -1}
	if id, has := vals["id"]; has {
		if !validProgramID(id) {
			return programRecord{}, false
		}
		rec.id = id
	}
	if state == programClear {
		return rec, true
	}
	if state == programBlocked {
		switch k := vals["kind"]; k {
		case "permission", "question", "auth":
			rec.kind = k
		}
	}
	if state == programWorking || state == programBlocked {
		if p, err := strconv.Atoi(vals["progress"]); err == nil && p >= 0 && p <= 100 && isDigits(vals["progress"]) {
			rec.progress = p
		}
	}
	if app, has := vals["app"]; has {
		if len(app) > programAppMax {
			return programRecord{}, false
		}
		if app != "" && isProgramName(app) {
			rec.app = app
		}
	}
	var good bool
	if rec.msg, good = programText(vals["msg"], programMsgMax, programMsgText); !good {
		return programRecord{}, false
	}
	if rec.title, good = programText(vals["title"], programTitleMax, programTitleText); !good {
		return programRecord{}, false
	}
	return rec, true
}

// programText decodes a free-text value: standard base64 of UTF-8, padding
// optional, at most encMax bytes encoded and textMax decoded, without
// control characters. ok is false when the report must be discarded.
func programText(v string, encMax, textMax int) (text string, ok bool) {
	if v == "" {
		return "", true
	}
	if len(v) > encMax {
		return "", false
	}
	// Padding is optional, but when present it must be right.
	enc := base64.RawStdEncoding
	if strings.HasSuffix(v, "=") {
		enc = base64.StdEncoding
	}
	b, err := enc.DecodeString(v)
	if err != nil || len(b) > textMax || !utf8.Valid(b) {
		return "", false
	}
	for _, r := range string(b) {
		if r < 0x20 || r >= 0x7f && r <= 0x9f {
			return "", false
		}
	}
	return string(b), true
}

// validProgramID reports whether id is "segment(/segment)*" within the
// limits, each segment 1-32 of [A-Za-z0-9_.+-].
func validProgramID(id string) bool {
	if id == "" || len(id) > programIDMax {
		return false
	}
	segs := strings.Split(id, "/")
	if len(segs) > programDepthMax {
		return false
	}
	for _, seg := range segs {
		if seg == "" || len(seg) > programSegmentMax || !isProgramName(seg) {
			return false
		}
	}
	return true
}

// isProgramName reports whether s is made of [A-Za-z0-9_.+-], the set of
// app values and id segments.
func isProgramName(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isAlnum(c) && c != '_' && c != '.' && c != '+' && c != '-' {
			return false
		}
	}
	return true
}

// isProgramValue reports whether s is made of [A-Za-z0-9_.,+/=-], the set
// every value is drawn from.
func isProgramValue(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isAlnum(c) && !strings.ContainsRune("_.,+/=-", rune(c)) {
			return false
		}
	}
	return true
}

func isLowerWord(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return s != ""
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// onReset is the OSC scanner's callback for a full reset (RIS), which
// removes every record. It runs on the reader goroutine, without the
// session lock; ReadLoop announces the change after the chunk.
func (s *Session) onReset() {
	s.Lock()
	s.clearPrograms("")
	s.Unlock()
}

// onProgramStatus applies a report that arrived in the output while
// process group pgid held the foreground. It requires the session lock.
func (s *Session) onProgramStatus(rec programRecord, pgid int) {
	if rec.state == programClear {
		s.clearPrograms(rec.id)
		return
	}
	s.programSeq++
	rec.seq, rec.pgid = s.programSeq, pgid
	for i := range s.programs {
		if s.programs[i].id == rec.id {
			s.programs[i] = rec
			s.programAlerts()
			return
		}
	}
	if len(s.programs) >= programRecordsMax {
		oldest := 0
		for i, r := range s.programs {
			if r.seq < s.programs[oldest].seq {
				oldest = i
			}
		}
		s.programs = append(s.programs[:oldest], s.programs[oldest+1:]...)
	}
	s.programs = append(s.programs, rec)
	s.programAlerts()
}

// programAlerts marks the running command as one that alerts about itself,
// as an agent's does, so its end does not notify a second time. It
// requires the session lock.
func (s *Session) programAlerts() {
	if !s.cmd.start.IsZero() {
		s.cmd.agent = true
	}
}

// clearPrograms removes the record id and every record beneath it, or
// every record for "". It requires the session lock.
func (s *Session) clearPrograms(id string) {
	s.dropPrograms(func(r programRecord) bool {
		return id == "" || r.id == id || strings.HasPrefix(r.id, id+"/")
	})
}

// dropPrograms removes the records drop selects. It requires the session
// lock.
func (s *Session) dropPrograms(drop func(programRecord) bool) {
	kept := s.programs[:0]
	for _, r := range s.programs {
		if !drop(r) {
			kept = append(kept, r)
		}
	}
	clear(s.programs[len(kept):])
	s.programs = kept
}

// endProgramRuns drops the working, blocked and idle records that ended
// selects, those of programs that no longer run: the shell's prompt (OSC
// 133;A) ends them all, and a group leaving the foreground its own. Done
// and error records stay for the user to find. It requires the session
// lock.
func (s *Session) endProgramRuns(ended func(programRecord) bool) {
	s.dropPrograms(func(r programRecord) bool {
		return r.state != programDone && r.state != programError && ended(r)
	})
}

// seenPrograms drops the done and error records once the user met the
// session. It requires the session lock.
func (s *Session) seenPrograms() {
	s.dropPrograms(func(r programRecord) bool { return r.state == programDone || r.state == programError })
}

// programUrgency ranks records the way the front ends rank agent states:
// blocked (needs you), done, error, working, idle.
var programUrgency = map[programState]int{
	programBlocked: 5, programDone: 4, programError: 3, programWorking: 2, programIdle: 1,
}

// topProgram returns the record the agent view shows: the most urgent, and
// of those the most recently updated. It requires the session lock.
func (s *Session) topProgram() (programRecord, bool) {
	best := -1
	for i, r := range s.programs {
		if best < 0 || programUrgency[r.state] > programUrgency[s.programs[best].state] ||
			programUrgency[r.state] == programUrgency[s.programs[best].state] && r.seq > s.programs[best].seq {
			best = i
		}
	}
	if best < 0 {
		return programRecord{}, false
	}
	return s.programs[best], true
}

// programApp returns r's app, or that of its nearest ancestor that has
// one. It requires the session lock.
func (s *Session) programApp(r programRecord) string {
	if r.app != "" {
		return r.app
	}
	for id := r.id; id != ""; {
		i := strings.LastIndexByte(id, '/')
		parent := ""
		if i >= 0 {
			parent = id[:i]
		}
		for _, p := range s.programs {
			if p.id == parent && p.app != "" {
				return p.app
			}
		}
		id = parent
	}
	return ""
}

// agentState maps a record's state onto the agent states.
func (r programRecord) agentState() AgentState {
	switch r.state {
	case programWorking:
		return AgentWorking
	case programBlocked:
		return AgentNeedsYou
	case programDone:
		return AgentDone
	case programError:
		return AgentFailed
	}
	return AgentIdle
}

// blockedNotices are the notices of a blocked record without msg.
var blockedNotices = map[string]string{
	"permission": "Waiting for your approval",
	"question":   "Waiting for your answer",
	"auth":       "Waiting for you to sign in",
}

// notice is the line the view shows for r: its message, after its title
// when it is a child record that has one.
func (r programRecord) notice() string {
	msg := r.msg
	if msg == "" && r.state == programBlocked {
		msg = blockedNotices[r.kind]
		if msg == "" {
			msg = defaultNotice
		}
	}
	if r.id != "" && r.title != "" {
		if msg == "" {
			msg = r.title
		} else {
			msg = r.title + ": " + msg
		}
	}
	return cleanNotice(msg, "")
}

// viewProgress is the progress r carries: a percentage while it works,
// paused at it while it is blocked.
func (r programRecord) viewProgress() Progress {
	switch {
	case r.progress < 0:
		return Progress{}
	case r.state == programBlocked:
		return Progress{State: ProgressPaused, Percent: r.progress}
	}
	return Progress{State: ProgressNormal, Percent: r.progress}
}

// isFormatControl reports whether r changes the direction of text, which
// could disguise a notice shown outside the terminal grid: the
// bidirectional marks, embeddings, overrides and isolates.
func isFormatControl(r rune) bool { return unicode.Is(unicode.Bidi_Control, r) }
