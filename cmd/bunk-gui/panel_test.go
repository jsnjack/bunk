package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuestionText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name                           string
		path, section, quote, question string
		want                           string
	}{
		{"section", "docs/plan.md", "Session storage", "Sessions live in Redis.", "Why not Postgres?",
			"About docs/plan.md › Session storage:\n> Sessions live in Redis.\nWhy not Postgres?"},
		{"no section, no question", "plan.md", "", "Intro", "",
			"About plan.md:\n> Intro"},
		{"lines trimmed, blank runs collapsed", "a.md", "S", "one  \n\n\n\ntwo\t\n", "  q  ",
			"About a.md › S:\n> one\n>\n> two\nq"},
		{"a reply: no quote", "a.md", "Options", "", "Go with B",
			"About a.md › Options:\nGo with B"},
	}
	for _, c := range cases {
		if got := questionText(c.path, c.section, c.quote, c.question); got != c.want {
			t.Errorf("%s:\n%q\nwant\n%q", c.name, got, c.want)
		}
	}
	long := strings.Repeat("é", maxQuote)
	got := questionText("a.md", "", long, "")
	if len(got) > maxQuote+40 || !strings.HasSuffix(got, "…") {
		t.Errorf("long quote: %d bytes, ends %q", len(got), got[len(got)-8:])
	}
	if !strings.HasPrefix(got, "About a.md:\n> é") || strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("long quote cut inside a character: %q", got[:40])
	}
}

func TestDisplayPath(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	cases := []struct{ path, cwd, want string }{
		{"/repo/docs/plan.md", "/repo", "docs/plan.md"},
		{"/repo/plan.md", "/repo", "plan.md"},
		{"/other/plan.md", "/repo", "/other/plan.md"},
		{"/repo/plan.md", "", "/repo/plan.md"},
		{filepath.Join(home, "x", "plan.md"), "/repo", "~/x/plan.md"},
	}
	for _, c := range cases {
		if got := displayPath(c.path, c.cwd); got != c.want {
			t.Errorf("displayPath(%q, %q) = %q, want %q", c.path, c.cwd, got, c.want)
		}
	}
}

func TestWithCSP(t *testing.T) {
	t.Parallel()
	meta := `<meta http-equiv="Content-Security-Policy" content="P">`
	cases := []struct{ page, want string }{
		{`<!doctype html><html><head><title>t</title></head><body>b</body></html>`,
			`<!doctype html><html><head>` + meta + `<title>t</title></head><body>b</body></html>`},
		{`<HTML lang="en"><HEAD class="x"><script src="a.js"></script></HEAD></HTML>`,
			`<HTML lang="en"><HEAD class="x">` + meta + `<script src="a.js"></script></HEAD></HTML>`},
		{`<!DOCTYPE html><html><body>no head</body></html>`,
			`<!DOCTYPE html><html><head>` + meta + `</head><body>no head</body></html>`},
		{`<!doctype html><p>fragment`, `<!doctype html><head>` + meta + `</head><p>fragment`},
		{`<p>fragment`, `<head>` + meta + `</head><p>fragment`},
		{`<header>not a head</header><head></head>`, `<header>not a head</header><head>` + meta + `</head>`},
	}
	for _, c := range cases {
		if got := string(withCSP([]byte(c.page), "P")); got != c.want {
			t.Errorf("withCSP(%q)\n= %q\nwant %q", c.page, got, c.want)
		}
	}
}

func TestEscapePath(t *testing.T) {
	t.Parallel()
	if got := escapePath("my docs/plan #1?.md"); got != "my%20docs/plan%20%231%3F.md" {
		t.Errorf("escapePath = %q", got)
	}
}

// TestMentions: a Markdown document reloads for the images it names,
// escaped or not, and not for other images saved beside it.
func TestMentions(t *testing.T) {
	t.Parallel()
	doc := filepath.Join(t.TempDir(), "plan.md")
	if err := os.WriteFile(doc, []byte("# Plan\n\n![flow](flow.png) ![two](my%20chart.svg)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"flow.png": true, "my chart.svg": true, "shot.png": false} {
		if got := mentions(doc, name); got != want {
			t.Errorf("mentions(%q) = %v, want %v", name, got, want)
		}
	}
	if mentions(filepath.Join(t.TempDir(), "gone.md"), "flow.png") {
		t.Error("a missing document names files")
	}
}

// TestReviewMessage: a review lists its comments under the document's
// name, each with its section, quote and comment; comments on several
// documents name their document.
func TestReviewMessage(t *testing.T) {
	t.Parallel()
	one := reviewMessage([]reviewText{
		{path: "docs/plan.md", section: "Session storage", quote: "keyed by a random ID", comment: "Why not Postgres?"},
		{path: "docs/plan.md", section: "Rollout", quote: "Roll out\n\nslowly.", comment: ""},
	})
	want := "Review of docs/plan.md:\n\n1. Session storage\n> keyed by a random ID\nWhy not Postgres?\n\n2. Rollout\n> Roll out\n>\n> slowly."
	if one != want {
		t.Errorf("one document:\n%s\nwant:\n%s", one, want)
	}
	two := reviewMessage([]reviewText{
		{path: "plan.md", section: "A", quote: "x", comment: "c1"},
		{path: "spec.md", section: "", quote: "y", comment: "multi\nline"},
	})
	want = "Review of plan.md and spec.md:\n\n1. plan.md › A\n> x\nc1\n\n2. spec.md\n> y\nmulti\nline"
	if two != want {
		t.Errorf("two documents:\n%s\nwant:\n%s", two, want)
	}
	if reviewMessage(nil) != "" {
		t.Error("an empty review has a message")
	}
}
