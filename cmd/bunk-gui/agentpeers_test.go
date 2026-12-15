package main

import (
	"strings"
	"testing"

	"bunk/internal/jobs"
)

// TestReadMessage: tell takes its text from standard input alone and
// passes it on unchanged but for CRLF line ends.
func TestReadMessage(t *testing.T) {
	t.Parallel()
	m, err := readMessage([]string{"codex"}, strings.NewReader("run `x`\r\nand $(y)\n"), false)
	if err != nil || m.To != "codex" || m.Text != "run `x`\nand $(y)\n" {
		t.Errorf("%+v, %v", m, err)
	}
	for name, tc := range map[string]struct {
		args     []string
		text     string
		terminal bool
		want     string
	}{
		"no agent":     {text: "x", want: "name an agent"},
		"an argument":  {args: []string{"codex", "hello"}, want: "on standard input"},
		"a terminal":   {args: []string{"codex"}, terminal: true, want: "on standard input"},
		"nothing":      {args: []string{"codex"}, want: "empty"},
		"a long text":  {args: []string{"codex"}, text: strings.Repeat("x", jobs.MessageMax+10), want: "larger than"},
		"an escape":    {args: []string{"codex"}, text: "\x1b[A", want: "control"},
		"empty target": {args: []string{""}, text: "x", want: "no agent"},
	} {
		if _, err := readMessage(tc.args, strings.NewReader(tc.text), tc.terminal); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error with %q", name, err, tc.want)
		}
	}
}

// TestPreview: the banner quotes a message, shows the start of a long one
// and says that there is more.
func TestPreview(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ text, want string }{
		{"one\ntwo\n", "> one\n> two"},
		{"1\n2\n3\n4\n5\n6\n7", "> 1\n> 2\n> 3\n> 4\n> 5\n> 6… (hover to read on)"},
		{strings.Repeat("é", 500), "> " + strings.Repeat("é", previewRunes-1) + "… (hover to read on)"},
	} {
		if got := preview(tc.text); got != tc.want {
			t.Errorf("%.20q: %q, want %q", tc.text, got, tc.want)
		}
	}
}
