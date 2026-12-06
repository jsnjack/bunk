// resume.go - the Program Resume Protocol (OSC 7577), through which a
// program tells the terminal how to bring it back after a restart.
//
// The protocol is Rex's (www.superlogical.com/rex/docs/build/program-resume,
// revision 0.6). A session started with Options.ResumeReports exports a
// random token as OSC7577_TOKEN to its child. A report carries the owning
// pid, the time and the command, and ends with a mac: the SHA-256 of the
// rest of the body, a ':' and the token. Output that does not know the
// token, such as a file shown with cat or anything printed over ssh, cannot
// make a record.
//
// A report that fails the mac or is more than resumeWindow from the clock
// is ignored. Any other fault rejects it, which also forgets what its
// owner reported before: its command has changed. An accepted report is
// kept while its owner runs, a process of the user's below the session's
// child; Resume picks the record to save, preferring an ancestor's.
// trackFgProcess drops a record ResumeGrace after its owner exits, so a
// program that ends just before the window does still resumes.
//
// The front end runs the command (internal/restore), never as shell text.
package session

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// programResumeOSC is the OSC number of the Program Resume Protocol.
const programResumeOSC = 7577

// EnvResumeToken names the variable that gives the child its token.
const EnvResumeToken = "OSC7577_TOKEN"

const (
	// resumeWindow is how far a report's time may be from the clock.
	resumeWindow = 60 * time.Second
	// ResumeGrace is how long after its owner exits a record still
	// resumes: at logout a program can end just before the terminal.
	ResumeGrace = 2 * time.Second
	// resumeMaxBytes and resumeMaxArgs cap what one report may hold. The
	// protocol asks for at least 2048 bytes and 64 arguments.
	resumeMaxBytes = 16 << 10
	resumeMaxArgs  = 256
	// resumeRecordsMax caps the records per session; the oldest goes.
	resumeRecordsMax = 16
	// resumeTimesMax caps the report times kept for ordering.
	resumeTimesMax = 256
	// resumeDepthMax bounds the walk from an owner up to the child.
	resumeDepthMax = 64
)

// Resume is the command that brings back the program a session ran.
type Resume struct {
	Argv []string // argv[0] is a bare command name, looked up on PATH, or an absolute path
	Cwd  string   // absolute working directory; "" when unknown
	// CwdReported marks a Cwd the program reported: the program said the
	// directory matters, so it does not resume when the directory is gone.
	CwdReported bool
}

// resumeRecord is an accepted report.
type resumeRecord struct {
	Resume
	pid    int
	start  uint64    // the owner's start time, so a reused pid counts as gone
	chain  []int     // the owner's ancestors up to the session's child
	seq    uint64    // acceptance order
	exited time.Time // when a poll found the owner gone; zero while it runs
}

// resumeVerdict is what a report gets.
type resumeVerdict uint8

const (
	resumeIgnore resumeVerdict = iota // no effect at all
	resumeReject                      // forget the owner's records
	resumeAccept
)

// resumeReport is a parsed report.
type resumeReport struct {
	Resume
	pid   int // 0 when it has none usable: no owner
	time  int64
	clear bool
}

// newResumeToken returns a token of 43 characters of [A-Za-z0-9_-] from
// 256 random bits.
func newResumeToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "" // no token: no reports
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// resumeKeys are the keys bunk implements, which "need" may name.
var resumeKeys = map[string]bool{"pid": true, "time": true, "mac": true, "argv": true, "cwd": true, "clear": true, "need": true}

// parseResume checks a report from the payload of OSC 7577 (after "7577;",
// without the terminator) against token and the clock now. lastTime gives
// the time of the last report accepted for a pid, 0 for none.
func parseResume(payload []byte, token string, now time.Time, lastTime func(pid int) int64) (resumeReport, resumeVerdict) {
	body := string(payload)
	i := strings.LastIndex(body, ":mac=")
	if token == "" || i < 0 {
		return resumeReport{}, resumeIgnore
	}
	mac, signed := body[i+len(":mac="):], body[:i]
	sum := sha256.Sum256([]byte(signed + ":" + token))
	want := hex.EncodeToString(sum[:])
	if len(mac) != len(want) || subtle.ConstantTimeCompare([]byte(mac), []byte(want)) != 1 {
		return resumeReport{}, resumeIgnore
	}
	vals := map[string]string{}
	strict := true
	for _, pair := range strings.Split(signed, ":") {
		k, v, found := strings.Cut(pair, "=")
		if _, dup := vals[k]; !found || !isLowerWord(k) || !isProgramValue(v) || dup || k == "mac" {
			strict = false
			continue
		}
		vals[k] = v
	}
	t, ok := positive(vals["time"])
	if !ok {
		return resumeReport{}, resumeIgnore
	}
	if d := now.Sub(time.Unix(t, 0)); d > resumeWindow || d < -resumeWindow {
		return resumeReport{}, resumeIgnore
	}
	r := resumeReport{time: t}
	if pid, ok := positive(vals["pid"]); ok && pid <= 1<<30 {
		r.pid = int(pid)
	}
	if r.pid > 0 && t < lastTime(r.pid) {
		return resumeReport{}, resumeIgnore // an earlier report must not replace a later one
	}
	argv, hasArgv := vals["argv"]
	clearing, hasClear := vals["clear"]
	switch {
	case !strict, r.pid == 0, hasArgv == hasClear, hasClear && clearing != "1", len(payload) > resumeMaxBytes:
		return r, resumeReject
	}
	if need, has := vals["need"]; has {
		for _, k := range strings.Split(need, ",") {
			if !resumeKeys[k] {
				return r, resumeReject
			}
		}
	}
	if hasClear {
		r.clear = true
		return r, resumeAccept
	}
	elems := strings.Split(argv, ",")
	if len(elems) > resumeMaxArgs {
		return r, resumeReject
	}
	for _, e := range elems {
		a, ok := decodeResumeText(e)
		if !ok {
			return r, resumeReject
		}
		r.Argv = append(r.Argv, a)
	}
	if !validResumeCommand(r.Argv[0]) {
		return r, resumeReject
	}
	if c, has := vals["cwd"]; has {
		dir, ok := decodeResumeText(c)
		if !ok || !filepath.IsAbs(dir) {
			return r, resumeReject
		}
		r.Cwd, r.CwdReported = dir, true
	}
	return r, resumeAccept
}

// positive parses [1-9][0-9]*.
func positive(s string) (int64, bool) {
	if s == "" || s[0] == '0' || !isDigits(s) {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// decodeResumeText decodes one argument or the cwd: standard base64 of
// UTF-8 without control characters, padding optional but whole.
func decodeResumeText(v string) (string, bool) {
	enc := base64.RawStdEncoding
	if strings.HasSuffix(v, "=") {
		enc = base64.StdEncoding
	}
	b, err := enc.DecodeString(v)
	if err != nil || !utf8.Valid(b) {
		return "", false
	}
	for _, r := range string(b) {
		if r < 0x20 || r >= 0x7f && r <= 0x9f {
			return "", false
		}
	}
	return string(b), true
}

// validResumeCommand reports whether name may start a resumed program: an
// absolute path, or a bare command name, which holds no '/' or '\' and
// does not start with '-'.
func validResumeCommand(name string) bool {
	if filepath.IsAbs(name) {
		return true
	}
	return name != "" && !strings.ContainsAny(name, `/\`) && !strings.HasPrefix(name, "-")
}

// ValidResume reports whether r is a command a front end may run: what
// parseResume accepts.
func ValidResume(r Resume) bool {
	if len(r.Argv) == 0 || len(r.Argv) > resumeMaxArgs || !validResumeCommand(r.Argv[0]) {
		return false
	}
	if r.Cwd != "" && (!filepath.IsAbs(r.Cwd) || !plainResumeText(r.Cwd)) {
		return false
	}
	for _, a := range r.Argv {
		if !plainResumeText(a) {
			return false
		}
	}
	return true
}

// plainResumeText reports whether s is UTF-8 without control characters.
func plainResumeText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r >= 0x7f && r <= 0x9f {
			return false
		}
	}
	return true
}

// procOwner is what /proc says of a report's owner.
type procOwner struct {
	start uint64
	chain []int
	cwd   string
}

// resumeOwner checks that pid runs as this user below the session's child,
// or is the child, and returns its start time, its ancestors and its
// working directory. It reads /proc, so call it without the session lock.
func (s *Session) resumeOwner(pid int) (procOwner, bool) {
	if s.Cmd == nil || s.Cmd.Process == nil {
		return procOwner{}, false
	}
	fi, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	if err != nil {
		return procOwner{}, false
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return procOwner{}, false
	}
	_, start, ok := procParent(pid)
	if !ok {
		return procOwner{}, false
	}
	child := s.Cmd.Process.Pid
	var chain []int
	for p := pid; p != child; {
		parent, _, ok := procParent(p)
		if !ok || parent <= 1 || len(chain) >= resumeDepthMax {
			return procOwner{}, false
		}
		chain = append(chain, parent)
		p = parent
	}
	cwd, _ := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	if !filepath.IsAbs(cwd) || !plainResumeText(cwd) {
		cwd = ""
	}
	return procOwner{start: start, chain: chain, cwd: cwd}, true
}

// procParent returns pid's parent and its start time from /proc/<pid>/stat.
// ok is false for a process that has exited, a zombie included.
func procParent(pid int) (ppid int, start uint64, ok bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0, false
	}
	rp := strings.LastIndexByte(string(data), ')')
	if rp < 0 {
		return 0, 0, false
	}
	// After the comm field: state ppid pgrp ... starttime is field 22.
	fields := strings.Fields(string(data[rp+1:]))
	if len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" {
		return 0, 0, false
	}
	ppid, err1 := strconv.Atoi(fields[1])
	start, err2 := strconv.ParseUint(fields[19], 10, 64)
	return ppid, start, err1 == nil && err2 == nil
}

// onResume handles an OSC 7577 report. It runs on the reader goroutine,
// without the session lock.
func (s *Session) onResume(payload []byte) {
	if s.resumeToken == "" {
		return
	}
	s.Lock()
	r, verdict := parseResume(payload, s.resumeToken, time.Now(), func(pid int) int64 { return s.resumeTimes[pid] })
	s.Unlock()
	var owner procOwner
	if verdict == resumeAccept && !r.clear {
		var ok bool
		if owner, ok = s.resumeOwner(r.pid); !ok {
			verdict = resumeReject
		}
	}
	s.Lock()
	defer s.Unlock()
	switch {
	case verdict == resumeIgnore:
		L().Debug("session: ignored a resume report", "id", s.ID)
	case verdict == resumeReject || r.clear:
		L().Debug("session: resume report removes its owner's records", "id", s.ID, "pid", r.pid, "rejected", verdict == resumeReject)
		s.dropResumes(func(rec resumeRecord) bool { return rec.pid == r.pid })
	default:
		if !r.CwdReported {
			r.Cwd = owner.cwd
		}
		s.resumeSeq++
		rec := resumeRecord{Resume: r.Resume, pid: r.pid, start: owner.start, chain: owner.chain, seq: s.resumeSeq}
		s.dropResumes(func(old resumeRecord) bool { return old.pid == r.pid })
		if len(s.resumes) >= resumeRecordsMax {
			s.resumes = s.resumes[1:]
		}
		s.resumes = append(s.resumes, rec)
		L().Debug("session: resume report accepted", "id", s.ID, "pid", r.pid, "args", len(r.Argv))
	}
	if verdict != resumeIgnore && r.pid > 0 {
		s.noteResumeTime(r.pid, r.time)
	}
}

// noteResumeTime records the time of an accepted report from pid, keeping
// the map small: a time outside resumeWindow orders nothing, because
// every report that old is ignored anyway. It requires the session lock.
func (s *Session) noteResumeTime(pid int, t int64) {
	if s.resumeTimes == nil {
		s.resumeTimes = map[int]int64{}
	}
	s.resumeTimes[pid] = t
	if len(s.resumeTimes) <= resumeTimesMax {
		return
	}
	stale := time.Now().Add(-resumeWindow).Unix()
	for p, at := range s.resumeTimes {
		if at < stale {
			delete(s.resumeTimes, p)
		}
	}
	for p := range s.resumeTimes {
		if len(s.resumeTimes) <= resumeTimesMax {
			break
		}
		delete(s.resumeTimes, p)
	}
}

// dropResumes removes the records drop selects. It requires the session
// lock.
func (s *Session) dropResumes(drop func(resumeRecord) bool) {
	kept := s.resumes[:0]
	for _, r := range s.resumes {
		if !drop(r) {
			kept = append(kept, r)
		}
	}
	clear(s.resumes[len(kept):])
	s.resumes = kept
}

// sweepResumes notes the owners that have exited, and drops their records
// ResumeGrace later. trackFgProcess runs it on every poll.
func (s *Session) sweepResumes(now time.Time) {
	s.Lock()
	if len(s.resumes) == 0 {
		s.Unlock()
		return
	}
	type owner struct {
		pid   int
		start uint64
	}
	var owners []owner
	for _, r := range s.resumes {
		if r.exited.IsZero() {
			owners = append(owners, owner{r.pid, r.start})
		}
	}
	s.Unlock()
	gone := map[int]bool{}
	for _, o := range owners {
		if _, start, ok := procParent(o.pid); !ok || start != o.start {
			gone[o.pid] = true
		}
	}
	s.Lock()
	defer s.Unlock()
	for i := range s.resumes {
		if r := &s.resumes[i]; r.exited.IsZero() && gone[r.pid] {
			r.exited = now
		}
	}
	s.dropResumes(func(r resumeRecord) bool { return !r.exited.IsZero() && now.Sub(r.exited) > ResumeGrace })
}

// Resume returns the command that brings back the session's program, from
// the reports its programs made through OSC 7577: the record of a running
// owner, or of one that exited less than ResumeGrace ago. Of an owner and
// its descendants the owner's record wins, and of unrelated owners the
// latest. ok is false when no record applies.
func (s *Session) Resume(now time.Time) (Resume, bool) {
	s.Lock()
	defer s.Unlock()
	var best *resumeRecord
	for i := range s.resumes {
		r := &s.resumes[i]
		if !r.exited.IsZero() && now.Sub(r.exited) > ResumeGrace {
			continue
		}
		if s.hasResumeAncestor(r, now) {
			continue
		}
		if best == nil || r.seq > best.seq {
			best = r
		}
	}
	if best == nil {
		return Resume{}, false
	}
	out := best.Resume
	out.Argv = append([]string(nil), best.Argv...)
	return out, true
}

// hasResumeAncestor reports whether another live record's owner is an
// ancestor of r's. It requires the session lock.
func (s *Session) hasResumeAncestor(r *resumeRecord, now time.Time) bool {
	for _, o := range s.resumes {
		if o.pid == r.pid || !o.exited.IsZero() && now.Sub(o.exited) > ResumeGrace {
			continue
		}
		for _, p := range r.chain {
			if p == o.pid {
				return true
			}
		}
	}
	return false
}
