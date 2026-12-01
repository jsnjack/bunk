package present

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// exportCSP is the policy of an exported page: everything it shows is in
// the file, so it loads nothing, from the network or the disk. Its own
// scripts run inline or from data: URLs, and bunk's libraries run from
// inline text, as the panel's policy for HTML pages allows too.
const exportCSP = "default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' data:; style-src 'unsafe-inline' data:; " +
	"img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'none'; worker-src blob:; " +
	"frame-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'"

// exportCSPMeta starts the head of every exported page; the rest of the
// export's markup goes right after it.
var exportCSPMeta = `<meta http-equiv="Content-Security-Policy" content="` + html.EscapeString(exportCSP) + `">`

// exportMeta tells bunk-doc.js that the page holds its assets.
const exportMeta = `<meta name="bunk-export">`

// packedType is the type of a <script> that holds an asset as gzipped
// base64; bunk-doc.js runs it when the page needs it.
const packedType = "application/x-bunk-asset"

// maxExportFile caps a file that Export reads, as the panel caps a file
// it serves.
const maxExportFile = 32 << 20

// Exported says what Export put into the page and what it left out.
type Exported struct {
	// Size is the size of the file written, in bytes.
	Size int

	// Files are the document's own files the page holds, by the paths
	// the page names them with: images, scripts, stylesheets.
	Files []string

	// Left are what the page refers to and the file does not hold, each
	// as "NAME (why)": links to other files, video, files the panel would
	// not serve either.
	Left []string
}

// SizeText is Size for people: "840 KB", "2.1 MB".
func (e Exported) SizeText() string {
	if e.Size < 1_000_000 {
		return fmt.Sprintf("%d KB", (e.Size+999)/1000)
	}
	return fmt.Sprintf("%.1f MB", float64(e.Size)/1e6)
}

// Exportable reports whether Export makes a page of a file of kind:
// documents and text. Other files are sent as they are.
func Exportable(kind Kind) bool {
	return kind == KindMarkdown || kind == KindHTML || kind == KindText
}

// ExportName is the file Export writes for the document at path when the
// user names none: NAME.share.html beside it.
func ExportName(path string) string {
	base := filepath.Base(path)
	return filepath.Join(filepath.Dir(path), strings.TrimSuffix(base, filepath.Ext(base))+".share.html")
}

// Export writes to out one HTML file of the document at path that shows
// it, with its styles and interactivity, in any browser and with no
// network: bunk's stylesheet and page runtime inline, the libraries the
// page uses (Mermaid, ECharts, Graphviz, KaTeX with its fonts, D3,
// highlight.js) as gzipped base64 that the runtime unpacks when the page
// needs them, and the images, scripts and stylesheets beside the
// document that the page loads. It follows the reader's light or dark
// colour scheme, with theme for its own darkness, as a page in a browser
// does (Options.System), and its Content-Security-Policy lets it load
// nothing. Links to other files, video and audio stay out (Exported.Left).
func Export(path, out string, theme Theme) (Exported, error) {
	kind, err := Preview(path)
	if err != nil {
		return Exported{}, err
	}
	if !Exportable(kind) {
		return Exported{}, fmt.Errorf("only documents and text make a page: send a %s file as it is", kind)
	}
	doc, err := filepath.Abs(path)
	if err != nil {
		return Exported{}, fmt.Errorf("resolve %s: %w", path, err)
	}
	if sameFile(doc, out) {
		return Exported{}, fmt.Errorf("%s is the document itself", out)
	}
	src, err := readFile(doc)
	if err != nil {
		return Exported{}, fmt.Errorf("read document: %w", err)
	}
	opts := Options{AssetBase: AssetsURL, Theme: theme, System: true, policy: exportCSP,
		untitled: strings.TrimSuffix(filepath.Base(doc), filepath.Ext(doc))}
	var page []byte
	switch kind {
	case KindMarkdown:
		page, err = renderPage(src, opts, "")
	case KindText:
		page, err = renderPreview(filepath.Base(doc), kind, src, opts, "")
	default:
		page = InsertHead(src, exportCSPMeta+"<style>"+pageCSS(theme, true, false)+"</style>")
	}
	if err != nil {
		return Exported{}, fmt.Errorf("render %s: %w", path, err)
	}
	b := bundler{doc: doc, markdown: kind == KindMarkdown, inlined: map[string]bool{}}
	page, err = b.bundle(page)
	if err != nil {
		return Exported{}, err
	}
	if err := writeAtomic(out, page); err != nil {
		return Exported{}, fmt.Errorf("write %s: %w", out, err)
	}
	return Exported{Size: len(page), Files: b.files, Left: b.left}, nil
}

// sameFile reports whether out names the document at doc.
func sameFile(doc, out string) bool {
	abs, err := filepath.Abs(out)
	if err != nil || abs == doc {
		return true
	}
	a, err1 := os.Stat(doc)
	b, err2 := os.Stat(abs)
	return err1 == nil && err2 == nil && os.SameFile(a, b)
}

// readFile reads a regular file of at most maxExportFile bytes.
func readFile(file string) ([]byte, error) {
	fi, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if fi.Size() > maxExportFile {
		return nil, fmt.Errorf("larger than %d MiB", maxExportFile>>20)
	}
	return os.ReadFile(file)
}

// bundler rewrites a page so that it holds what it loads.
type bundler struct {
	doc      string // the document's absolute path
	markdown bool   // a rendered Markdown page, whose code comes highlighted

	// scan is the page as it came, with the text of its own scripts,
	// where the libraries the page uses are named (libraryUse).
	scan bytes.Buffer
	// inlined are the assets that ran inline already, which need no
	// packed copy.
	inlined map[string]bool
	// tail are the page's own scripts that deferred: they go last into
	// the body.
	tail bytes.Buffer

	files, left []string
}

var (
	// tagAt matches a start tag at the start of its input.
	tagAt = regexp.MustCompile(`^<([a-zA-Z][a-zA-Z0-9-]*)((?:\s+[^\s/>"'=]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>` + "`" + `]+))?)*)\s*/?>`)
	// attrPart matches one attribute; group 2 is its value as written.
	attrPart = regexp.MustCompile(`\s+([^\s/>"'=]+)(?:\s*=\s*("[^"]*"|'[^']*'|[^\s"'=<>` + "`" + `]+))?`)
)

// rawText are the elements whose content is text, not markup: the
// bundler copies it as it is.
var rawText = map[string]bool{"style": true, "textarea": true, "title": true, "xmp": true}

// bundle returns page with bunk's assets and the document's files it
// loads inline, and the libraries it uses packed into its head.
func (b *bundler) bundle(page []byte) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(len(page))
	b.scan.Write(page)
	for i := 0; i < len(page); {
		j := bytes.IndexByte(page[i:], '<')
		if j < 0 {
			out.Write(page[i:])
			break
		}
		out.Write(page[i : i+j])
		i += j
		if bytes.HasPrefix(page[i:], []byte("<!--")) {
			end := bytes.Index(page[i+4:], []byte("-->"))
			if end < 0 {
				out.Write(page[i:])
				break
			}
			out.Write(page[i : i+4+end+3])
			i += 4 + end + 3
			continue
		}
		m := tagAt.FindSubmatchIndex(page[i:])
		if m == nil {
			out.WriteByte('<')
			i++
			continue
		}
		tag := page[i : i+m[1]]
		name := strings.ToLower(string(page[i+m[2] : i+m[3]]))
		attrs := page[i+m[4] : i+m[5]]
		i += m[1]
		switch {
		case name == "script":
			body, next := rawContent(page, i, "script")
			if err := b.script(&out, tag, attrs, body); err != nil {
				return nil, err
			}
			i = next
		case rawText[name]:
			_, next := rawContent(page, i, name)
			out.Write(tag)
			out.Write(page[i:next])
			i = next
		case name == "link":
			if err := b.link(&out, tag, attrs); err != nil {
				return nil, err
			}
		default:
			out.Write(b.rewrite(name, tag, attrs))
		}
	}
	head, err := b.head()
	if err != nil {
		return nil, err
	}
	page = out.Bytes()
	if b.tail.Len() > 0 {
		at := lastIndexFold(page, "</body")
		if at < 0 {
			at = len(page)
		}
		page = slices.Concat(page[:at], b.tail.Bytes(), page[at:])
	}
	at := bytes.Index(page, []byte(exportCSPMeta))
	if at < 0 {
		return nil, errors.New("the page lost its policy") // Export puts it first in the head
	}
	at += len(exportCSPMeta)
	res := make([]byte, 0, len(page)+len(head))
	res = append(res, page[:at]...)
	res = append(res, head...)
	return append(res, page[at:]...), nil
}

// rawContent returns the content of the raw-text element name whose start
// tag ends at i, and where its end tag ends: the page's end when it has
// none.
func rawContent(page []byte, i int, name string) (body []byte, next int) {
	end := indexFold(page[i:], "</"+name)
	if end < 0 {
		return page[i:], len(page)
	}
	close := bytes.IndexByte(page[i+end:], '>')
	if close < 0 {
		return page[i : i+end], len(page)
	}
	return page[i : i+end], i + end + close + 1
}

// lastIndexFold is bytes.LastIndex of an ASCII needle in any case.
func lastIndexFold(s []byte, needle string) int {
	n, want := len(needle), []byte(needle)
	for i := len(s) - n; i >= 0; i-- {
		if bytes.EqualFold(s[i:i+n], want) {
			return i
		}
	}
	return -1
}

// indexFold is bytes.Index of an ASCII needle in any case.
func indexFold(s []byte, needle string) int {
	n, want := len(needle), []byte(needle)
	for i := 0; i+n <= len(s); i++ {
		if bytes.EqualFold(s[i:i+n], want) {
			return i
		}
	}
	return -1
}

// tagAttr is an attribute of a start tag.
type tagAttr struct {
	name       string
	value      string // unescaped
	start, end int    // of the value as written, in the attributes; -1 without one
}

func parseAttrs(attrs []byte) []tagAttr {
	var list []tagAttr
	for _, m := range attrPart.FindAllSubmatchIndex(attrs, -1) {
		a := tagAttr{name: strings.ToLower(string(attrs[m[2]:m[3]])), start: -1, end: -1}
		if m[4] >= 0 {
			a.start, a.end = m[4], m[5]
			v := string(attrs[m[4]:m[5]])
			if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
				v = v[1 : len(v)-1]
			}
			a.value = html.UnescapeString(v)
		}
		list = append(list, a)
	}
	return list
}

func findAttr(list []tagAttr, name string) (tagAttr, bool) {
	for _, a := range list {
		if a.name == name {
			return a, true
		}
	}
	return tagAttr{}, false
}

// withAttrs returns the start tag "<name attrs>" with the values of some
// attributes replaced (by their index in list) and some left out.
func withAttrs(name string, attrs []byte, list []tagAttr, set map[int]string, drop map[string]bool) []byte {
	var b bytes.Buffer
	b.WriteString("<" + name)
	for _, m := range attrPart.FindAllSubmatchIndex(attrs, -1) {
		n := strings.ToLower(string(attrs[m[2]:m[3]]))
		if drop[n] {
			continue
		}
		idx := slices.IndexFunc(list, func(a tagAttr) bool { return a.name == n })
		if v, ok := set[idx]; ok {
			b.WriteString(" " + n + `="` + html.EscapeString(v) + `"`)
			continue
		}
		b.Write(attrs[m[0]:m[1]])
	}
	b.WriteByte('>')
	return b.Bytes()
}

// ref is what a URL in the page names.
type ref struct {
	asset string // a file of Assets
	rel   string // a file in the document's directory
	other string // a file elsewhere on this computer
}

// refOf returns what the URL v names; zero for a fragment, the network or
// data the page holds already.
func refOf(v string) ref {
	v = strings.TrimSpace(v)
	if name, ok := strings.CutPrefix(v, AssetsURL); ok {
		return ref{asset: name}
	}
	u, err := url.Parse(v)
	if err != nil {
		return ref{}
	}
	if u.Scheme == "file" {
		return ref{other: v}
	}
	if u.Scheme != "" || u.Host != "" || u.Path == "" {
		return ref{} // the network, data:, mailto:, #heading
	}
	return ref{rel: strings.TrimPrefix(path.Clean("/"+u.Path), "/")}
}

// readRel reads the document's file rel, by the panel's rules (DocFile),
// or says why it cannot, for Exported.Left.
func (b *bundler) readRel(rel string) ([]byte, string) {
	file, err := DocFile(b.doc, rel)
	switch {
	case errors.Is(err, ErrRefused):
		return nil, "the panel does not serve it: hidden, or outside the document's directory"
	case err != nil:
		return nil, "not found"
	}
	data, err := readFile(file)
	if err != nil {
		return nil, err.Error()
	}
	if !slices.Contains(b.files, rel) {
		b.files = append(b.files, rel)
	}
	return data, ""
}

func (b *bundler) leave(name, why string) {
	if e := name + " (" + why + ")"; !slices.Contains(b.left, e) {
		b.left = append(b.left, e)
	}
}

// script writes a <script> element: bunk's runtime, a library it names
// and the page's own script file inline, with the attributes that still
// mean something; any other as it is. A script whose text cannot be
// inline becomes a data: URL, which a browser runs and the panel refuses.
func (b *bundler) script(out *bytes.Buffer, tag, attrs, body []byte) error {
	list := parseAttrs(attrs)
	src, ok := findAttr(list, "src")
	if !ok {
		out.Write(tag)
		out.Write(body)
		out.WriteString("</script>")
		return nil
	}
	r := refOf(src.value)
	switch {
	case r.asset == assetLive:
		return nil // a browser copy's reloader: nothing to reload
	case r.asset != "":
		data, err := fs.ReadFile(Assets(), r.asset)
		if err != nil {
			b.leave(r.asset, "not one of bunk's assets")
			break
		}
		b.inlined[r.asset] = true
		if inlineSafe(data, "script") {
			out.WriteString(`<script data-bunk-asset="` + html.EscapeString(r.asset) + `">`)
			out.Write(data)
			out.WriteString("</script>")
			return nil
		}
		out.Write(withAttrs("script", attrs, list, map[int]string{slices.Index(list, src): dataURL("text/javascript", data)}, nil))
		out.WriteString("</script>")
		return nil
	case r.rel != "":
		data, why := b.readRel(r.rel)
		if why != "" {
			b.leave(r.rel, why)
			break
		}
		b.scan.Write(data)
		drop := map[string]bool{"integrity": true, "crossorigin": true}
		if !inlineSafe(data, "script") {
			// The browser runs it as it did; the panel's policy refuses it.
			out.Write(withAttrs("script", attrs, list, map[int]string{slices.Index(list, src): dataURL("text/javascript", data)}, drop))
			out.WriteString("</script>")
			return nil
		}
		drop["src"] = true
		typ, _ := findAttr(list, "type")
		_, deferred := findAttr(list, "defer")
		_, async := findAttr(list, "async")
		target := out
		if (deferred || async) && !strings.EqualFold(strings.TrimSpace(typ.value), "module") {
			// An inline script cannot wait: it runs at the end of the
			// body instead, after the document is parsed, as one that
			// defers does. A module waits by itself.
			drop["defer"], drop["async"] = true, true
			target = &b.tail
		}
		target.Write(withAttrs("script", attrs, list, nil, drop))
		target.Write(data)
		target.WriteString("</script>")
		return nil
	case r.other != "":
		b.leave(r.other, "a file outside the document's directory")
	}
	out.Write(tag)
	out.Write(body)
	out.WriteString("</script>")
	return nil
}

// link writes a <link> element: a stylesheet of bunk's or of the
// document's as a <style>, an icon as a data: URL. A link to KaTeX's
// stylesheet goes, as the export puts it into the head when the page
// has math.
func (b *bundler) link(out *bytes.Buffer, tag, attrs []byte) error {
	list := parseAttrs(attrs)
	href, ok := findAttr(list, "href")
	if !ok {
		out.Write(tag)
		return nil
	}
	relAttr, _ := findAttr(list, "rel")
	rels := strings.Fields(strings.ToLower(relAttr.value))
	r := refOf(href.value)
	switch {
	case r.asset == assetKatexCSS:
		return nil
	case r.asset != "" && slices.Contains(rels, "stylesheet"):
		data, err := fs.ReadFile(Assets(), r.asset)
		if err != nil {
			b.leave(r.asset, "not one of bunk's assets")
			break
		}
		media, _ := findAttr(list, "media")
		out.Write(styleElement(r.asset, media.value, data))
		return nil
	case r.rel != "" && slices.Contains(rels, "stylesheet"):
		data, why := b.readRel(r.rel)
		if why != "" {
			b.leave(r.rel, why)
			break
		}
		if inlineSafe(data, "style") {
			media, _ := findAttr(list, "media")
			out.Write(styleElement("", media.value, data))
			return nil
		}
		out.Write(withAttrs("link", attrs, list, map[int]string{slices.Index(list, href): dataURL("text/css", data)}, nil))
		return nil
	case r.rel != "" && slices.Contains(rels, "icon"):
		if v, ok := b.image(r.rel); ok {
			out.Write(withAttrs("link", attrs, list, map[int]string{slices.Index(list, href): v}, nil))
			return nil
		}
	case r.rel != "":
		b.leave(r.rel, "a "+cmp.Or(relAttr.value, "link")+" link")
	case r.other != "":
		b.leave(r.other, "a file outside the document's directory")
	}
	out.Write(tag)
	return nil
}

// styleElement is a <style> with a stylesheet's text; asset names one of
// bunk's (data-bunk-asset).
func styleElement(asset, media string, css []byte) []byte {
	var b bytes.Buffer
	b.WriteString("<style")
	if asset != "" {
		b.WriteString(` data-bunk-asset="` + html.EscapeString(asset) + `"`)
	}
	if media != "" {
		b.WriteString(` media="` + html.EscapeString(media) + `"`)
	}
	b.WriteByte('>')
	b.Write(css)
	b.WriteString("</style>")
	return b.Bytes()
}

// rewrite returns the start tag of element name with the images it shows
// as data: URLs, noting what else it refers to that stays out.
func (b *bundler) rewrite(name string, tag, attrs []byte) []byte {
	list := parseAttrs(attrs)
	set := map[int]string{}
	for i, a := range list {
		if a.start < 0 {
			continue
		}
		switch a.name {
		case "src", "href", "xlink:href", "poster", "data", "srcset":
		default:
			continue
		}
		r := refOf(a.value)
		if a.name == "srcset" {
			if strings.TrimSpace(a.value) != "" {
				r = refOf(strings.Fields(a.value)[0])
			}
		}
		switch {
		case r.other != "":
			b.leave(r.other, "a file outside the document's directory")
		case r.asset != "":
			b.leave(r.asset, "not one of bunk's scripts or stylesheets")
		case r.rel == "":
		case a.name == "srcset":
			b.leave(r.rel, "an image set: only src is held")
		case name == "a" || name == "area":
			if r.rel != filepath.Base(b.doc) {
				b.leave(r.rel, "a link to another file")
			}
		case a.name == "poster" || name == "img" || name == "input" || name == "image" || (name == "source" && pictureSource(list)):
			if v, ok := b.image(r.rel); ok {
				set[i] = v
			}
		case name == "video" || name == "audio" || name == "source" || name == "track":
			b.leave(r.rel, "video and audio stay out")
		default:
			b.leave(r.rel, "a <"+name+"> the file does not hold")
		}
	}
	if len(set) == 0 {
		return tag
	}
	return withAttrs(name, attrs, list, set, nil)
}

// pictureSource reports whether a <source> is an image's: it has srcset
// rather than src.
func pictureSource(list []tagAttr) bool {
	_, ok := findAttr(list, "src")
	return !ok
}

// imageTypes are the media types of the images a page may show.
var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".bmp": "image/bmp", ".ico": "image/x-icon",
	".svg": "image/svg+xml",
}

// image returns the document's image rel as a data: URL.
func (b *bundler) image(rel string) (string, bool) {
	mediaType, ok := imageTypes[strings.ToLower(path.Ext(rel))]
	if !ok {
		b.leave(rel, "not an image")
		return "", false
	}
	data, why := b.readRel(rel)
	if why != "" {
		b.leave(rel, why)
		return "", false
	}
	return dataURL(mediaType, data), true
}

func dataURL(mediaType string, data []byte) string {
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// inlineSafe reports whether text can be the content of an element name
// of raw text as it is: nothing in it ends the element early, or makes
// the parser skip its end tag.
func inlineSafe(text []byte, name string) bool {
	return indexFold(text, "</"+name) < 0 && !bytes.Contains(text, []byte("<!--"))
}

// libraryUse names the libraries of Assets a page uses, as its markup and
// scripts name them; finding one where it is not needed costs only size.
// highlight.js is for HTML pages: Markdown comes highlighted.
var libraryUse = []struct {
	file string
	use  *regexp.Regexp
	html bool
}{
	{"mermaid.min.js", regexp.MustCompile(`mermaid`), false},
	{"echarts.min.js", regexp.MustCompile(`bunk-chart|echarts`), false},
	{"viz-global.js", regexp.MustCompile(`bunk-graphviz|graphviz`), false},
	{"katex/katex.min.js", regexp.MustCompile(`class\s*=\s*["']?[^"'>]*\bmath\b|katex`), false},
	{"highlight/highlight.min.js", regexp.MustCompile(`\b(?:language|lang)-\w|['"]highlight['"]`), true},
	{"d3.min.js", regexp.MustCompile(`\bd3\b`), false},
}

// assetRef matches a URL of Assets.
var assetRef = regexp.MustCompile(regexp.QuoteMeta(AssetsURL) + `[^"'\s)>]*`)

// head returns the markup that goes first into the page's head after its
// policy: the meta that tells the runtime it is an exported page, the
// stylesheets of the libraries the page uses, and the libraries, packed.
func (b *bundler) head() ([]byte, error) {
	var h bytes.Buffer
	h.WriteString(exportMeta)
	if !b.inlined[assetScript] {
		return h.Bytes(), nil // no runtime to load a library
	}
	// The page's links to bunk's assets name no library it uses: KaTeX's
	// stylesheet is on every Markdown page.
	scan := assetRef.ReplaceAll(b.scan.Bytes(), nil)
	for _, lib := range libraryUse {
		if (lib.html && b.markdown) || !lib.use.Match(scan) {
			continue
		}
		switch lib.file {
		case "katex/katex.min.js":
			css, err := katexCSS()
			if err != nil {
				return nil, err
			}
			h.Write(styleElement(assetKatexCSS, "", css))
		case "highlight/highlight.min.js":
			for _, s := range []struct{ file, media string }{
				{"highlight/github.min.css", lightScheme},
				{"highlight/github-dark.min.css", darkScheme},
			} {
				css, err := fs.ReadFile(Assets(), s.file)
				if err != nil {
					return nil, err
				}
				h.Write(styleElement(s.file, strings.TrimPrefix(s.media, "@media "), css))
			}
		}
		if b.inlined[lib.file] {
			continue
		}
		packed, err := packAsset(lib.file)
		if err != nil {
			return nil, err
		}
		h.WriteString(`<script type="` + packedType + `" data-bunk-asset="` + html.EscapeString(lib.file) + `">`)
		h.WriteString(packed)
		h.WriteString("</script>")
	}
	return h.Bytes(), nil
}

// fontURL matches a font of KaTeX's stylesheet.
var fontURL = regexp.MustCompile(`url\((fonts/[A-Za-z0-9_-]+\.woff2)\)`)

// katexCSS returns KaTeX's stylesheet with its fonts as data: URLs.
var katexCSS = sync.OnceValues(func() ([]byte, error) {
	css, err := fs.ReadFile(Assets(), assetKatexCSS)
	if err != nil {
		return nil, err
	}
	var failed error
	css = fontURL.ReplaceAllFunc(css, func(m []byte) []byte {
		name := string(fontURL.FindSubmatch(m)[1])
		font, err := fs.ReadFile(Assets(), path.Join(path.Dir(assetKatexCSS), name))
		if err != nil {
			failed = err
			return m
		}
		return []byte("url(" + dataURL("font/woff2", font) + ")")
	})
	return css, failed
})

// packed caches packAsset's results: the libraries do not change while
// bunk runs, and compressing Mermaid takes a while.
var packed sync.Map // name → func() (string, error)

// packAsset returns the asset name gzipped and in base64, as an exported
// page holds a library.
func packAsset(name string) (string, error) {
	f, _ := packed.LoadOrStore(name, sync.OnceValues(func() (string, error) {
		data, err := fs.ReadFile(Assets(), name)
		if err != nil {
			return "", err
		}
		var z bytes.Buffer
		w, err := gzip.NewWriterLevel(&z, gzip.BestCompression)
		if err != nil {
			return "", err
		}
		if _, err := w.Write(data); err != nil {
			return "", err
		}
		if err := w.Close(); err != nil {
			return "", err
		}
		return base64.StdEncoding.EncodeToString(z.Bytes()), nil
	}))
	return f.(func() (string, error))()
}
