package present

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// exportFiles writes files under a new directory and exports doc there.
func exportFiles(t *testing.T, files map[string]string, doc string) (string, Exported) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "proj")
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, os.WriteFile(p, []byte(content), 0o600))
	}
	out := filepath.Join(dir, "out.html")
	res, err := Export(filepath.Join(dir, doc), out, DefaultTheme())
	if err != nil {
		t.Fatalf("Export(%s): %v", doc, err)
	}
	page, err := os.ReadFile(out)
	must(t, err)
	if res.Size != len(page) {
		t.Errorf("Size = %d, the file has %d bytes", res.Size, len(page))
	}
	return string(page), res
}

var (
	heldAsset   = regexp.MustCompile(`<(?:script|style)\b[^>]*\bdata-bunk-asset="([^"]+)"`)
	heldContent = regexp.MustCompile(`(?s)<(?:script|style)\b[^>]*\bdata-bunk-asset="[^"]*"[^>]*>.*?</(?:script|style)>`)
	packedAsset = regexp.MustCompile(`<script type="` + packedType + `" data-bunk-asset="([^"]+)">([^<]*)</script>`)
)

// held lists the assets an exported page holds, packed or inline.
func held(page string) []string {
	var names []string
	for _, m := range heldAsset.FindAllStringSubmatch(page, -1) {
		if !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	slices.Sort(names)
	return names
}

// checkSelfContained fails when the page could load anything from bunk,
// or resolves its links elsewhere. The assets it holds are not its
// markup.
func checkSelfContained(t *testing.T, page string) {
	t.Helper()
	page = heldContent.ReplaceAllString(page, "")
	if !strings.HasPrefix(page[strings.Index(page, "<head>")+len("<head>"):], "\n"+exportCSPMeta) &&
		!strings.HasPrefix(page[strings.Index(page, "<head>")+len("<head>"):], exportCSPMeta) {
		t.Errorf("the policy is not first in the head:\n%.300s", page)
	}
	for _, s := range []string{AssetsURL, "<base"} {
		if strings.Contains(page, s) {
			t.Errorf("the page still has %q", s)
		}
	}
}

// TestExportMarkdown: a Markdown report holds its runtime, the libraries
// its diagram, chart and math use (and no other), KaTeX's fonts and its
// image; links to other files, hidden files and missing ones are
// reported.
func TestExportMarkdown(t *testing.T) {
	t.Parallel()
	png := "\x89PNG\r\n\x1a\nfake"
	page, res := exportFiles(t, map[string]string{
		"docs/report.md": "# Quarterly report\n\nMath $x^2$.\n\n```mermaid\nflowchart TD\n  A --> B\n```\n\n" +
			"```chart\n{\"series\":[{\"type\":\"bar\",\"data\":[1]}]}\n```\n\n" +
			"![a](img/a.png) ![again](img/a.png) ![b](missing.png) ![c](.secret.png) [spec](spec.md) [top](#quarterly-report) " +
			"[self](report.md#quarterly-report) [web](https://example.com/x.png)\n",
		"docs/img/a.png":    png,
		"docs/.secret.png":  png,
		"docs/spec.md":      "# Spec\n",
		"docs/unrelated.js": "mermaid",
	}, "docs/report.md")
	checkSelfContained(t, page)

	want := []string{"bunk-doc.css", "bunk-doc.js", "echarts.min.js", "katex/katex.min.css", "katex/katex.min.js", "mermaid.min.js"}
	if got := held(page); !slices.Equal(got, want) {
		t.Errorf("held = %q, want %q", got, want)
	}
	if !strings.Contains(page, "<title>Quarterly report</title>") {
		t.Error("the title is not the first heading")
	}
	if strings.Contains(page, "url(fonts/") || !strings.Contains(page, "url(data:font/woff2;base64,") {
		t.Error("KaTeX's fonts are not data: URLs")
	}
	if n := strings.Count(page, `src="data:image/png;base64,`+base64.StdEncoding.EncodeToString([]byte(png))+`"`); n != 2 {
		t.Errorf("the page shows the image %d times as a data: URL, want 2", n)
	}
	if !slices.Equal(res.Files, []string{"img/a.png"}) {
		t.Errorf("Files = %q", res.Files)
	}
	wantLeft := []string{
		"missing.png (not found)",
		".secret.png (the panel does not serve it: hidden, or outside the document's directory)",
		"spec.md (a link to another file)",
	}
	if !slices.Equal(res.Left, wantLeft) {
		t.Errorf("Left = %q\nwant %q", res.Left, wantLeft)
	}
	// The packed libraries are the assets, gzipped.
	for _, m := range packedAsset.FindAllStringSubmatch(page, -1) {
		z, err := base64.StdEncoding.DecodeString(m[2])
		must(t, err)
		r, err := gzip.NewReader(bytes.NewReader(z))
		must(t, err)
		got, err := io.ReadAll(r)
		must(t, err)
		asset, err := fs.ReadFile(Assets(), m[1])
		must(t, err)
		if !bytes.Equal(got, asset) {
			t.Errorf("packed %s differs from the asset", m[1])
		}
	}
}

// TestExportHTML: an agent's HTML page keeps its own scripts' attributes,
// gets its stylesheet and images inline, and holds the libraries that its
// markup and its own scripts use: highlight.js with both styles, D3 that
// app.js asks for, Graphviz. Script text is not markup.
func TestExportHTML(t *testing.T) {
	t.Parallel()
	page, res := exportFiles(t, map[string]string{
		"page.html": `<!doctype html><html><head><title>Page</title>
<link rel="stylesheet" href="bunk-present://assets/bunk-doc.css">
<link rel="stylesheet" href="style.css" media="screen">
<link rel="icon" href="icon.svg">
<script src="bunk-present://assets/bunk-doc.js" defer></script>
<script src="app.js" defer integrity="sha256-x"></script>
<script src="end.js" async></script>
<script src="mod.js" type="module"></script>
</head><body><article id="bunk-doc">
<pre class="bunk-graphviz">digraph { a -> b }</pre>
<pre><code class="language-go">package main</code></pre>
<img src="pic.svg" alt="pic"><video src="clip.mp4"></video><a href="other.html">other</a>
<img src="file:///etc/hosts">
<script>var s = '<img src="nope.png">';</script>
<!-- <img src="commented.png"> -->
</article></body></html>`,
		"style.css": "h1 { color: red }",
		"app.js":    "bunkDoc.use('d3')",
		"end.js":    `var end = "</script>";`,
		"mod.js":    "import('x')",
		"pic.svg":   "<svg xmlns='http://www.w3.org/2000/svg'/>",
		"icon.svg":  "<svg xmlns='http://www.w3.org/2000/svg'/>",
		"clip.mp4":  "x",
	}, "page.html")
	checkSelfContained(t, page)

	want := []string{"bunk-doc.css", "bunk-doc.js", "d3.min.js", "highlight/github-dark.min.css", "highlight/github.min.css",
		"highlight/highlight.min.js", "viz-global.js"}
	if got := held(page); !slices.Equal(got, want) {
		t.Errorf("held = %q, want %q", got, want)
	}
	for _, s := range []string{
		`<style media="screen">h1 { color: red }</style>`,
		"</article><script>bunkDoc.use('d3')</script></body>",   // deferred: last
		"<script type=\"module\">import('x')</script>\n</head>", // a module waits by itself
		`<script src="data:text/javascript;base64,` + base64.StdEncoding.EncodeToString([]byte(`var end = "</script>";`)) + `" async>`,
		`<img src="data:image/svg+xml;base64,`,
		`<link rel="icon" href="data:image/svg+xml;base64,`,
		`var s = '<img src="nope.png">';`,
		`<!-- <img src="commented.png"> -->`,
		`<video src="clip.mp4">`,
		`<style data-bunk-asset="highlight/github-dark.min.css" media="screen and (prefers-color-scheme: dark)">`,
		"--bunk-bg:", // the theme's colours, for both schemes
		darkScheme,
	} {
		if !strings.Contains(page, s) {
			t.Errorf("the page lacks %q", s)
		}
	}
	if strings.Contains(page, "integrity=") {
		t.Error("a script inlined as data: keeps its integrity hash, which no longer matches")
	}
	if !slices.Equal(res.Files, []string{"style.css", "icon.svg", "app.js", "end.js", "mod.js", "pic.svg"}) {
		t.Errorf("Files = %q", res.Files)
	}
	wantLeft := []string{"clip.mp4 (video and audio stay out)", "other.html (a link to another file)",
		"file:///etc/hosts (a file outside the document's directory)"}
	if !slices.Equal(res.Left, wantLeft) {
		t.Errorf("Left = %q\nwant %q", res.Left, wantLeft)
	}
}

// TestExportWithoutRuntime: a page that does not load bunk-doc.js gets no
// library, whatever it mentions, and a text file becomes its highlighted
// preview page.
func TestExportWithoutRuntime(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, doc, src, want string }{
		{"plain HTML", "notes.html", "<p>A mermaid diagram and d3 next time.</p>", "<p>A mermaid diagram"},
		{"text", "main.go", "package main // mermaid d3 katex\n", `<pre class="chroma">`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			page, _ := exportFiles(t, map[string]string{c.doc: c.src}, c.doc)
			checkSelfContained(t, page)
			if got := held(page); len(got) > 1 || (len(got) == 1 && got[0] != assetStyle) {
				t.Errorf("held = %q, want at most the stylesheet", got)
			}
			if !strings.Contains(page, c.want) {
				t.Errorf("the page lacks %q", c.want)
			}
		})
	}
}

func TestExportRefuses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	doc := filepath.Join(dir, "plan.md")
	img := filepath.Join(dir, "shot.png")
	must(t, os.WriteFile(doc, []byte("# Plan\n"), 0o600))
	must(t, os.WriteFile(img, []byte("\x89PNG\r\n\x1a\n"), 0o600))
	must(t, os.Symlink(doc, filepath.Join(dir, "alias.md")))
	cases := []struct{ name, path, out string }{
		{"image", img, filepath.Join(dir, "shot.html")},
		{"the document itself", doc, doc},
		{"the document by another path", doc, filepath.Join(dir, "alias.md")},
		{"missing", filepath.Join(dir, "gone.md"), filepath.Join(dir, "gone.html")},
		{"no directory", doc, filepath.Join(dir, "nowhere", "plan.html")},
	}
	for _, c := range cases {
		if _, err := Export(c.path, c.out, DefaultTheme()); err == nil {
			t.Errorf("%s: Export succeeded", c.name)
		}
	}
	if got, err := os.ReadFile(doc); err != nil || string(got) != "# Plan\n" {
		t.Errorf("the document changed: %q, %v", got, err)
	}
}

// TestExportInlineSafe: the assets an exported page holds as text end
// only where they should. A library update that breaks this makes the
// page load it as a data: URL, which the panel's policy refuses.
func TestExportInlineSafe(t *testing.T) {
	t.Parallel()
	for _, name := range []string{assetScript, assetStyle, "highlight/github.min.css", "highlight/github-dark.min.css",
		"d3.min.js", "echarts.min.js", "viz-global.js", "katex/katex.min.js"} {
		data, err := fs.ReadFile(Assets(), name)
		must(t, err)
		elem := "script"
		if strings.HasSuffix(name, ".css") {
			elem = "style"
		}
		if !inlineSafe(data, elem) {
			t.Errorf("%s cannot be inline", name)
		}
	}
	css, err := katexCSS()
	must(t, err)
	if !inlineSafe(css, "style") {
		t.Error("KaTeX's stylesheet cannot be inline")
	}
}

// TestLibraryUseCoversRuntime: every script that bunk-doc.js loads has a
// way for Export to find that a page uses it.
func TestLibraryUseCoversRuntime(t *testing.T) {
	t.Parallel()
	script, err := fs.ReadFile(Assets(), assetScript)
	must(t, err)
	var known []string
	for _, lib := range libraryUse {
		known = append(known, lib.file)
	}
	for _, m := range runtimeFile.FindAllStringSubmatch(string(script), -1) {
		if strings.HasSuffix(m[1], ".js") && !slices.Contains(known, m[1]) {
			t.Errorf("bunk-doc.js loads %s, which libraryUse does not list", m[1])
		}
	}
}

func TestExportName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"/p/docs/plan.md":     "/p/docs/plan.share.html",
		"/p/report.html":      "/p/report.share.html",
		"/p/notes":            "/p/notes.share.html",
		"/p/v1.2/main.go":     "/p/v1.2/main.share.html",
		"/p/archive.tar.text": "/p/archive.tar.share.html",
	} {
		if got := ExportName(in); got != want {
			t.Errorf("ExportName(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestExportedSizeText(t *testing.T) {
	t.Parallel()
	for size, want := range map[int]string{0: "0 KB", 1: "1 KB", 840_200: "841 KB", 999_999: "1000 KB", 1_000_000: "1.0 MB", 2_149_000: "2.1 MB"} {
		if got := (Exported{Size: size}).SizeText(); got != want {
			t.Errorf("SizeText(%d) = %q, want %q", size, got, want)
		}
	}
}
