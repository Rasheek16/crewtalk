package sysx

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
)

// FindExe is ResolveExe, then the places outside PATH where an agent may be
// installed: the copy an editor extension or a desktop app bundles, or a
// native installer's folder. places lists candidate files in the order to
// try; the first that exists wins. A configured override is never second-
// guessed.
func FindExe(name, override string, places func() []string, shimTargets ...string) (string, error) {
	p, err := ResolveExe(name, override, shimTargets...)
	if err == nil || override != "" || places == nil {
		return p, err
	}
	for _, c := range places() {
		if Runnable(c) {
			return absolute(c), nil
		}
	}
	return p, err
}

// Runnable reports whether p is a file this user can run.
func Runnable(p string) bool {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	return runtime.GOOS == "windows" || st.Mode()&0o111 != 0
}

// Newest returns the files matching any of the glob patterns, the highest
// version first. Versions are read from the numbers in the paths, so
// extension folders such as publisher.name-2.1.340-win32-x64 sort by their
// version.
func Newest(patterns ...string) []string {
	var out []string
	for _, pat := range patterns {
		m, _ := filepath.Glob(pat)
		out = append(out, m...)
	}
	sort.SliceStable(out, func(i, j int) bool { return versionLess(numbers(out[j]), numbers(out[i])) })
	return out
}

var digits = regexp.MustCompile(`\d+`)

func numbers(s string) []int {
	var n []int
	for _, d := range digits.FindAllString(s, -1) {
		v, _ := strconv.Atoi(d)
		n = append(n, v)
	}
	return n
}

func versionLess(a, b []int) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

// EditorExtensionDirs are the extension folders of VS Code and the editors
// built on it, local and remote (the servers VS Code installs over SSH and
// into WSL).
func EditorExtensionDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range []string{
		".vscode", ".vscode-insiders", ".vscode-oss", ".cursor", ".windsurf",
		".antigravity", ".kiro", ".trae", ".positron", ".void",
		".vscode-server", ".vscode-server-insiders", ".cursor-server", ".windsurf-server",
	} {
		out = append(out, filepath.Join(home, d, "extensions"))
	}
	return out
}

// HomeFile joins names onto the user's home folder.
func HomeFile(name ...string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(append([]string{home}, name...)...)
}
