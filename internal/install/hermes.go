package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Rasheek16/peerchirp/internal/adapter/hermes"
	"github.com/Rasheek16/peerchirp/internal/config"
)

// Hermes' `hermes mcp add` is interactive, so PeerChirp edits config.yaml itself:
// it backs the file up, writes one block between marker comments, and
// removes exactly that block on uninstall. A `peerchirp` entry the user wrote
// is never touched.

const (
	hermesBegin = "# peerchirp:begin (added by `peerchirp install hermes`; removed by `peerchirp uninstall hermes`)"
	hermesEnd   = "# peerchirp:end"
)

func hermesEntry(exe, indent string) []string {
	q := yamlDouble
	lines := []string{
		indent + hermesBegin,
		indent + "peerchirp:",
		indent + "  command: " + q(exe),
		indent + `  args: ["mcp"]`,
		indent + "  env:",
		indent + `    PEERCHIRP_LAUNCH_TOKEN: "${PEERCHIRP_LAUNCH_TOKEN}"`,
		indent + `    PEERCHIRP_HERMES_SESSION: "${HERMES_SESSION_ID}"`,
	}
	if h := os.Getenv("PEERCHIRP_HOME"); h != "" {
		lines = append(lines, indent+"    PEERCHIRP_HOME: "+q(h))
	}
	return append(lines, indent+hermesEnd)
}

// yamlDouble writes s as a YAML double-quoted scalar.
func yamlDouble(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(filepath.ToSlash(s)) + `"`
}

// shellWord quotes s for Python's shlex.split (POSIX mode), which Hermes
// uses to split a hook command: inside double quotes only \ and " are
// special.
func shellWord(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(filepath.ToSlash(s)) + `"`
}

// yamlSingle writes s as a YAML single-quoted scalar.
func yamlSingle(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func topLevel(line string) bool {
	return line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, "#")
}

// HermesHookEvents are the Hermes hook events PeerChirp uses.
var HermesHookEvents = []string{"on_session_start", "pre_llm_call", "on_session_end"}

func hermesHooks(exe string) []string {
	lines := []string{hermesBegin, "hooks:"}
	for _, ev := range HermesHookEvents {
		lines = append(lines, "  "+ev+":", "    - command: "+yamlSingle(shellWord(exe)+" hook hermes "+ev))
	}
	return append(lines, hermesEnd)
}

// addHermesHooks adds PeerChirp's hooks when config.yaml has no hooks section
// of its own; YAML would let a second `hooks:` key silently replace the
// user's.
func addHermesHooks(path, exe string) error {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lines := dropHermesHooks(strings.Split(strings.TrimRight(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n"), "\n"))
	for _, l := range lines {
		if topLevel(l) && strings.HasPrefix(l, "hooks:") {
			return fmt.Errorf("%s already has a hooks section; add these entries to it by hand:\n%s", path, strings.Join(hermesHooks(exe)[2:len(hermesHooks(exe))-1], "\n"))
		}
	}
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	if err := backup(path); err != nil {
		return fmt.Errorf("backup failed, %s left unchanged: %w", path, err)
	}
	return config.WriteFileAtomic(path, []byte(strings.Join(append(lines, hermesHooks(exe)...), "\n")+"\n"), 0o600)
}

// dropHermesHooks removes a top-level hooks block PeerChirp wrote.
func dropHermesHooks(lines []string) []string { return dropTop(lines, "hooks:") }

// dropTop removes top-level blocks PeerChirp wrote for key ("" for any key).
func dropTop(lines []string, key string) []string {
	var out []string
	for i := 0; i < len(lines); i++ {
		if lines[i] == hermesBegin && i+1 < len(lines) && strings.HasPrefix(lines[i+1], key) {
			for i < len(lines) && lines[i] != hermesEnd {
				i++
			}
			continue
		}
		out = append(out, lines[i])
	}
	return out
}

// HermesHooksInstalled reports whether PeerChirp's Hermes hooks are configured.
func HermesHooksInstalled() bool {
	b, err := os.ReadFile(HermesConfigPath())
	return err == nil && strings.Contains(string(b), " hook hermes pre_llm_call")
}

// addHermes adds or refreshes PeerChirp's MCP entry in Hermes' config.yaml.
func addHermes(path, exe string) error {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if text == "" {
		lines = nil
	}
	lines = dropTop(dropHermesBlock(lines), "mcp_servers:")
	// A peerchirp entry the user wrote themselves stays as it is.
	if hasUserEntry(lines) {
		return fmt.Errorf("%s already has a peerchirp entry under mcp_servers that PeerChirp did not add; leaving it unchanged", path)
	}
	at := -1
	for i, l := range lines {
		if topLevel(l) && strings.HasPrefix(l, "mcp_servers:") {
			at = i
			rest := strings.TrimSpace(strings.TrimPrefix(l, "mcp_servers:"))
			if rest != "" && !strings.HasPrefix(rest, "#") {
				if rest != "{}" && rest != "null" && rest != "~" {
					return fmt.Errorf("%s defines mcp_servers inline; add PeerChirp's entry by hand:\n%s", path, strings.Join(hermesEntry(exe, "  "), "\n"))
				}
				lines[i] = "mcp_servers:"
			}
			break
		}
	}
	var out []string
	if at < 0 {
		// PeerChirp creates the section, so the whole section is its block.
		entry := hermesEntry(exe, "  ")
		out = append(lines, hermesBegin, "mcp_servers:")
		out = append(out, entry[1:len(entry)-1]...)
		out = append(out, hermesEnd)
	} else {
		indent := "  "
		for _, l := range lines[at+1:] {
			if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "#") {
				continue
			}
			if topLevel(l) {
				break
			}
			indent = l[:len(l)-len(strings.TrimLeft(l, " \t"))]
			break
		}
		out = append(out, lines[:at+1]...)
		out = append(out, hermesEntry(exe, indent)...)
		out = append(out, lines[at+1:]...)
	}
	if err := backup(path); err != nil {
		return fmt.Errorf("backup failed, %s left unchanged: %w", path, err)
	}
	return config.WriteFileAtomic(path, []byte(strings.Join(out, "\n")+"\n"), 0o600)
}

// removeHermes removes the block addHermes wrote.
func removeHermes(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	if !strings.Contains(text, hermesEnd) {
		return nil
	}
	lines := dropTop(dropHermesBlock(strings.Split(strings.TrimRight(text, "\n"), "\n")), "")
	if err := backup(path); err != nil {
		return fmt.Errorf("backup failed, %s left unchanged: %w", path, err)
	}
	return config.WriteFileAtomic(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// dropHermesBlock removes the indented mcp_servers entry PeerChirp wrote.
func dropHermesBlock(lines []string) []string {
	var out []string
	skipping := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "# peerchirp:begin") && t != l:
			skipping = true
		case skipping && t == hermesEnd:
			skipping = false
		case !skipping:
			out = append(out, l)
		}
	}
	return out
}

func hasUserEntry(lines []string) bool {
	in := false
	for _, l := range lines {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		if topLevel(l) {
			in = strings.HasPrefix(l, "mcp_servers:")
			continue
		}
		if in && strings.HasPrefix(strings.TrimSpace(l), "peerchirp:") {
			return true
		}
	}
	return false
}

// HermesConfigPath is Hermes' configuration file.
func HermesConfigPath() string { return hermes.ConfigFile() }
