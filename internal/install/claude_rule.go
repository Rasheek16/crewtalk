package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/plugin"
)

// ClaudeReplyRule is the Claude Code permission rule for PeerChirp's reply
// tool. With auto mode on, Claude Code's permission check can refuse that
// call as communication the user did not ask for, so a session could not
// answer a message it was sent. The rule allows only that one tool; every
// other action stays under the user's permission settings.
const ClaudeReplyRule = "mcp__plugin_" + plugin.Name + "_" + plugin.Name + "__reply"

// allowClaudeReply adds ClaudeReplyRule to permissions.allow in Claude Code's
// settings file; removeClaudeReply takes it out again.
func allowClaudeReply(path string) error  { return setClaudeReplyRule(path, true) }
func removeClaudeReply(path string) error { return setClaudeReplyRule(path, false) }

// ClaudeReplyAllowed reports whether the rule is in Claude Code's settings.
func ClaudeReplyAllowed() bool {
	b, err := os.ReadFile(ClaudeSettingsPath())
	if err != nil {
		return false
	}
	rules, _, err := allowRules(b)
	if err != nil {
		return false
	}
	for _, r := range rules {
		if ruleIs(r, ClaudeReplyRule) {
			return true
		}
	}
	return false
}

// setClaudeReplyRule changes only that one entry. Every other setting keeps
// its value and its place in the file; the user's own settings file is
// never reordered.
func setClaudeReplyRule(path string, allow bool) error {
	return setEntries(path, []string{"permissions", "allow"}, []string{ClaudeReplyRule}, allow)
}

// setEntries adds (allow) or removes entries in the list of strings at keys
// in a JSON settings file, creating the objects on the way when adding and
// removing a list or object left empty when removing. Every other setting
// keeps its value and its place; the file keeps its indentation. A file that
// is not valid JSON is left untouched.
func setEntries(path string, keys, entries []string, allow bool) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if !allow {
			return nil
		}
		b = nil
	} else if err != nil {
		return err
	}
	orig := b
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("{}")
	}
	top, err := readObject(b)
	if err != nil {
		return fmt.Errorf("%s is not a JSON object; leaving it untouched: %w", path, err)
	}
	top, changed, err := editList(top, keys, entries, allow)
	if err != nil {
		return fmt.Errorf("%s: %w; leaving it untouched", path, err)
	}
	if !changed {
		return nil // already as wanted
	}
	out, err := writeObject(top)
	if err != nil {
		return err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, out, "", indentOf(orig)); err != nil {
		return err
	}
	if len(orig) == 0 || bytes.HasSuffix(orig, []byte{'\n'}) {
		pretty.WriteByte('\n')
	}
	if err := backup(path); err != nil {
		return err
	}
	return config.WriteFileAtomic(path, pretty.Bytes(), 0o600)
}

// editList applies setEntries' change to an object; changed is false when
// the list was already as wanted.
func editList(obj []pair, keys, entries []string, allow bool) ([]pair, bool, error) {
	i := find(obj, keys[0])
	if len(keys) > 1 {
		var child []pair
		if i >= 0 {
			var err error
			if child, err = readObject(obj[i].Val); err != nil {
				return obj, false, fmt.Errorf("%s is not a JSON object", keys[0])
			}
		}
		child, changed, err := editList(child, keys[1:], entries, allow)
		if err != nil || !changed {
			return obj, false, err
		}
		if len(child) == 0 {
			return append(obj[:i], obj[i+1:]...), true, nil
		}
		v, err := writeObject(child)
		if err != nil {
			return obj, false, err
		}
		return put(obj, i, keys[0], v), true, nil
	}
	var list []json.RawMessage
	if i >= 0 {
		if err := json.Unmarshal(obj[i].Val, &list); err != nil {
			return obj, false, fmt.Errorf("%s is not a list", keys[0])
		}
	}
	changed := false
	if allow {
		for _, e := range entries {
			if !hasRule(list, e) {
				q, _ := marshal(e)
				list, changed = append(list, q), true
			}
		}
	} else {
		kept := list[:0:0]
		for _, r := range list {
			if isAny(r, entries) {
				changed = true
				continue
			}
			kept = append(kept, r)
		}
		list = kept
	}
	if !changed {
		return obj, false, nil
	}
	if len(list) == 0 {
		if i >= 0 {
			obj = append(obj[:i], obj[i+1:]...)
		}
		return obj, true, nil
	}
	v, err := marshal(list)
	if err != nil {
		return obj, false, err
	}
	return put(obj, i, keys[0], v), true, nil
}

func hasRule(list []json.RawMessage, rule string) bool {
	for _, r := range list {
		if ruleIs(r, rule) {
			return true
		}
	}
	return false
}

func isAny(r json.RawMessage, rules []string) bool {
	for _, rule := range rules {
		if ruleIs(r, rule) {
			return true
		}
	}
	return false
}

// indentOf is the indentation unit of a JSON file: the leading whitespace of
// its first indented line, or two spaces.
func indentOf(b []byte) string {
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		line = bytes.TrimRight(line, "\r")
		if n := len(line) - len(bytes.TrimLeft(line, " \t")); n > 0 && n < len(line) {
			return string(line[:n])
		}
	}
	return "  "
}

// allowRules returns permissions.allow from a settings file.
func allowRules(b []byte) ([]json.RawMessage, bool, error) {
	top, err := readObject(b)
	if err != nil {
		return nil, false, err
	}
	pi := find(top, "permissions")
	if pi < 0 {
		return nil, false, nil
	}
	perms, err := readObject(top[pi].Val)
	if err != nil {
		return nil, false, err
	}
	ai := find(perms, "allow")
	if ai < 0 {
		return nil, false, nil
	}
	var rules []json.RawMessage
	err = json.Unmarshal(perms[ai].Val, &rules)
	return rules, true, err
}

func ruleIs(r json.RawMessage, rule string) bool {
	var s string
	return json.Unmarshal(r, &s) == nil && s == rule
}

// pair is one member of a JSON object, its value kept as written.
type pair struct {
	Key string
	Val json.RawMessage
}

// readObject reads a JSON object's members in the order they appear.
func readObject(b []byte) ([]pair, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object")
	}
	var out []pair
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errors.New("object key is not a string")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, pair{key, v})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err == nil {
		return nil, errors.New("data after the JSON object")
	}
	return out, nil
}

// writeObject writes members in order, values exactly as they were read.
func writeObject(ps []pair) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, p := range ps {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, err := marshal(p.Key)
		if err != nil {
			return nil, err
		}
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(p.Val)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func find(ps []pair, key string) int {
	for i, p := range ps {
		if p.Key == key {
			return i
		}
	}
	return -1
}

// put sets a member's value in place, or appends it when i < 0.
func put(ps []pair, i int, key string, v json.RawMessage) []pair {
	if i >= 0 {
		ps[i].Val = v
		return ps
	}
	return append(ps, pair{key, v})
}

// marshal is json.Marshal without escaping <, > and &, which the user's other
// settings may hold as written.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}
