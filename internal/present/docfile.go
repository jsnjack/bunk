package present

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// The errors of DocFile.
var (
	ErrNotFound = errors.New("not found")
	ErrRefused  = errors.New("refused")
)

// DocFile is the file rel names in the directory of the document at doc;
// rel is a clean slash path, "" for the document itself. It refuses hidden
// files and directories (ErrRefused), anything outside the directory
// (symbolic links included), and every file but the document itself when
// the document lies in the home directory or the root, where its
// neighbours would be the user's private files. bunk-gui's panel serves
// only what DocFile allows, and Export bundles only that.
func DocFile(doc, rel string) (string, error) {
	dir := filepath.Dir(doc)
	if rel == "" {
		rel = filepath.Base(doc)
	}
	file := filepath.Join(dir, filepath.FromSlash(rel))
	if file == doc {
		return file, nil
	}
	for _, part := range strings.Split(rel, "/") {
		if strings.HasPrefix(part, ".") {
			return "", ErrRefused
		}
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", ErrNotFound
	}
	// Resolved, so that another path to the home directory, through a
	// symbolic link such as Fedora Atomic's /home, counts as well.
	if realDir == "/" || realDir == realHome() {
		return "", ErrRefused
	}
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		return "", ErrNotFound
	}
	if !strings.HasPrefix(real, realDir+string(filepath.Separator)) {
		return "", ErrRefused
	}
	return file, nil
}

// realHome is the home directory with symbolic links resolved, or "".
func realHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		return ""
	}
	return real
}
