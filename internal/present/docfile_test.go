package present

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDocFile: a document's page reads its own directory, and nothing
// hidden, nothing outside it and nothing beside a document in the home
// directory, whichever path leads there.
func TestDocFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	dir := filepath.Join(root, "proj", "docs")
	outside := filepath.Join(root, "secret.txt")
	homeDoc := filepath.Join(root, "home", "notes.html")
	for _, f := range []string{filepath.Join(dir, "plan.md"), filepath.Join(dir, "img", "a.png"), filepath.Join(dir, ".env"),
		filepath.Join(dir, ".git", "config"), outside, homeDoc, filepath.Join(root, "home", "id_rsa")} {
		must(t, os.MkdirAll(filepath.Dir(f), 0o755))
		must(t, os.WriteFile(f, []byte("x"), 0o600))
	}
	must(t, os.Symlink(outside, filepath.Join(dir, "link.txt")))
	must(t, os.Symlink(filepath.Join(dir, "img"), filepath.Join(dir, "pics")))
	// Another path to the home directory, as /home is on Fedora Atomic.
	must(t, os.Symlink(filepath.Join(root, "home"), filepath.Join(root, "alias")))
	aliasDoc := filepath.Join(root, "alias", "notes.html")
	doc := filepath.Join(dir, "plan.md")
	cases := []struct {
		doc, rel string
		err      error
	}{
		{doc, "", nil},
		{doc, "plan.md", nil},
		{doc, "img/a.png", nil},
		{doc, "pics/a.png", nil}, // a link that stays inside
		{doc, ".env", ErrRefused},
		{doc, ".git/config", ErrRefused},
		{doc, "link.txt", ErrRefused},
		{doc, "../../secret.txt", ErrRefused},
		{doc, "missing.png", ErrNotFound},
		{homeDoc, "", nil},
		{homeDoc, "notes.html", nil},
		{homeDoc, "id_rsa", ErrRefused},
		{aliasDoc, "", nil},
		{aliasDoc, "id_rsa", ErrRefused},
	}
	for _, c := range cases {
		got, err := DocFile(c.doc, c.rel)
		if !errors.Is(err, c.err) {
			t.Errorf("DocFile(%s, %q) = %q, %v; want %v", filepath.Base(c.doc), c.rel, got, err, c.err)
		}
		if err == nil && !strings.HasPrefix(got, filepath.Dir(c.doc)+"/") {
			t.Errorf("DocFile(%s, %q) = %q, outside the document's directory", filepath.Base(c.doc), c.rel, got)
		}
	}
}
