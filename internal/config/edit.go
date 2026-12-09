package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// EditableKeys are the top-level keys `fss config set` may change.
var EditableKeys = []string{"db", "delay", "out_dir", "output"}

// MaxDelayMS is the largest delay `config set` accepts: one hour.
const MaxDelayMS = 3_600_000

// Reasons an edit is refused; see EditError.
const (
	EditUnknownKey   = "unknown_key"
	EditInvalidValue = "invalid_value"
	EditDuplicateKey = "duplicate_key"
	EditUnsupported  = "unsupported_form"
	EditUnreadable   = "unreadable"
)

// EditError is a refused edit; the file is left untouched.
type EditError struct {
	Reason string
	Msg    string
}

func (e *EditError) Error() string { return e.Msg }

func refuse(reason, format string, args ...any) error {
	return &EditError{Reason: reason, Msg: fmt.Sprintf(format, args...)}
}

const bom = "\xef\xbb\xbf"

// SetKey returns raw with one top-level key's value replaced, removed (unset),
// or appended when absent. Every other byte is kept. It refuses any form it
// cannot rewrite on one line: duplicates, anchors, tags, block or flow values,
// multi-line scalars, merge keys, several documents.
func SetKey(raw []byte, key, value string, unset bool) ([]byte, error) {
	if !slices.Contains(EditableKeys, key) {
		return nil, refuse(EditUnknownKey, "%q cannot be set this way (allowed: %s)", key, strings.Join(EditableKeys, ", "))
	}
	return setKey(raw, key, value, unset)
}

// SetOutDir adds out_dir to a new config, under the same rules as `config set`.
func SetOutDir(raw []byte, dir string) ([]byte, error) {
	return setKey(raw, "out_dir", dir, false)
}

func setKey(raw []byte, key, value string, unset bool) ([]byte, error) {
	token, err := valueToken(key, value, unset)
	if err != nil {
		return nil, err
	}
	hasBOM := bytes.HasPrefix(raw, []byte(bom))
	body := string(bytes.TrimPrefix(raw, []byte(bom)))

	root, err := topMapping(body)
	if err != nil {
		return nil, err
	}
	var hits [][2]*yaml.Node
	if root != nil {
		for i := 0; i+1 < len(root.Content); i += 2 {
			k, v := root.Content[i], root.Content[i+1]
			if k.Kind == yaml.ScalarNode && k.Value == "<<" {
				return nil, refuse(EditUnsupported, "the settings file uses a merge key (<<), so %s cannot be changed safely", key)
			}
			if k.Kind == yaml.ScalarNode && k.Value == key {
				hits = append(hits, [2]*yaml.Node{k, v})
			}
		}
	}
	var out string
	switch len(hits) {
	case 0:
		if unset {
			return raw, nil
		}
		out = appendKey(body, key+": "+token)
	case 1:
		out, err = replaceLine(body, key, hits[0][0], hits[0][1], token, unset)
		if err != nil {
			return nil, err
		}
	default:
		return nil, refuse(EditDuplicateKey, "%s appears %d times in the settings file; fix that by hand first", key, len(hits))
	}
	if hasBOM {
		out = bom + out
	}
	return []byte(out), nil
}

// valueToken is the YAML text written for a value: single-quoted strings,
// since only drive-letter paths survive double quotes.
func valueToken(key, value string, unset bool) (string, error) {
	switch key {
	case "db", "output", "out_dir":
	case "delay":
		if unset {
			return "", nil
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || strings.TrimSpace(value) != value || strings.HasPrefix(value, "+") {
			return "", refuse(EditInvalidValue, "delay must be a whole number of milliseconds, 0 or more, not %q", value)
		}
		if n > MaxDelayMS {
			return "", refuse(EditInvalidValue, "delay must be at most %d milliseconds (one hour), not %d", MaxDelayMS, n)
		}
		return strconv.Itoa(n), nil
	default:
		return "", refuse(EditUnknownKey, "%q cannot be set this way (allowed: %s)", key, strings.Join(EditableKeys, ", "))
	}
	if unset {
		if key == "out_dir" {
			return "", refuse(EditInvalidValue, "out_dir cannot be removed this way; set it to a folder instead")
		}
		return "", nil
	}
	if key == "out_dir" {
		if value == "" {
			return "", refuse(EditInvalidValue, "out_dir cannot be empty; give an absolute folder path")
		}
		if !filepath.IsAbs(value) {
			return "", refuse(EditInvalidValue, "out_dir must be an absolute path, not %q", value)
		}
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f || r == 0x85 || r == 0x2028 || r == 0x2029 {
			return "", refuse(EditInvalidValue, "%s must not contain control characters or line breaks", key)
		}
	}
	if key == "output" {
		for _, f := range strings.Split(value, ",") {
			if f = strings.TrimSpace(f); f != "" && f != "json" && f != "csv" {
				return "", refuse(EditInvalidValue, "unknown output format %q (valid: json, csv)", f)
			}
		}
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'", nil
}

func topMapping(body string) (*yaml.Node, error) {
	// sanitizeWindowsPaths keeps lengths, so line numbers still match body.
	dec := yaml.NewDecoder(bytes.NewReader(sanitizeWindowsPaths([]byte(body))))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, refuse(EditUnreadable, "the settings file is not valid YAML: %v", err)
	}
	var second yaml.Node
	if err := dec.Decode(&second); !errors.Is(err, io.EOF) {
		return nil, refuse(EditUnsupported, "the settings file holds more than one YAML document")
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	switch {
	case root.Kind == yaml.ScalarNode && root.Tag == "!!null":
		return nil, nil
	case root.Kind != yaml.MappingNode:
		return nil, refuse(EditUnreadable, "the settings file is not a list of settings")
	case root.Style&yaml.FlowStyle != 0 || root.Anchor != "" || root.Style&yaml.TaggedStyle != 0:
		return nil, refuse(EditUnsupported, "the settings file is written in a form that cannot be edited safely")
	}
	return root, nil
}

func newlineOf(body string) string {
	if strings.Contains(body, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func appendKey(body, line string) string {
	nl := newlineOf(body)
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += nl
	}
	return body + line + nl
}

// replaceLine rewrites the value on the key's own line, keeping any comment.
func replaceLine(body, key string, k, v *yaml.Node, token string, unset bool) (string, error) {
	cannot := func() error {
		return refuse(EditUnsupported, "%s is written in a form that cannot be changed safely; edit the file by hand", key)
	}
	if k.Column != 1 || k.Style != 0 || v.Kind != yaml.ScalarNode || v.Anchor != "" ||
		v.Style&(yaml.TaggedStyle|yaml.LiteralStyle|yaml.FoldedStyle|yaml.FlowStyle) != 0 || v.Line != k.Line {
		return "", cannot()
	}
	start := lineStart(body, k.Line)
	if start < 0 {
		return "", cannot()
	}
	end := strings.IndexByte(body[start:], '\n')
	if end < 0 {
		end = len(body)
	} else {
		end += start
	}
	line := strings.TrimSuffix(body[start:end], "\r")
	if !strings.HasPrefix(line, key) {
		return "", cannot()
	}
	colon := len(key) + len(line[len(key):]) - len(strings.TrimLeft(line[len(key):], " \t"))
	if colon >= len(line) || line[colon] != ':' {
		return "", cannot()
	}
	rest := line[colon+1:]
	vs := len(rest) - len(strings.TrimLeft(rest, " \t"))
	ve, ok := valueEnd(rest, vs)
	if !ok {
		return "", cannot()
	}
	old := rest[vs:ve]
	if !sameScalar(old, v) || continues(body, end) {
		return "", cannot()
	}
	if unset {
		next := end
		if next < len(body) {
			next++
		}
		return body[:start] + body[next:], nil
	}
	tail := rest[ve:]
	if old == "" && strings.HasPrefix(strings.TrimLeft(tail, " \t"), "#") {
		tail = " " + strings.TrimLeft(tail, " \t")
	}
	prefix := rest[:vs]
	if prefix == "" {
		prefix = " "
	}
	newLine := line[:colon+1] + prefix + token + tail
	return body[:start] + newLine + body[start+len(line):], nil
}

func lineStart(body string, line int) int {
	pos := 0
	for i := 1; i < line; i++ {
		n := strings.IndexByte(body[pos:], '\n')
		if n < 0 {
			return -1
		}
		pos += n + 1
	}
	return pos
}

// valueEnd finds where the scalar starting at rest[vs] ends on this line. A
// quoted value must close on the line; a plain one ends at " #" or the end.
func valueEnd(rest string, vs int) (int, bool) {
	if vs >= len(rest) || rest[vs] == '#' {
		return vs, true
	}
	switch q := rest[vs]; q {
	case '\'', '"':
		for i := vs + 1; i < len(rest); i++ {
			switch {
			case q == '"' && rest[i] == '\\':
				i++
			case q == '\'' && rest[i] == '\'' && i+1 < len(rest) && rest[i+1] == '\'':
				i++
			case rest[i] == q:
				after := strings.TrimLeft(rest[i+1:], " \t")
				return i + 1, after == "" || (strings.HasPrefix(after, "#") && len(after) < len(rest[i+1:]))
			}
		}
		return 0, false
	}
	e := len(rest)
	for i := vs; i < len(rest); i++ {
		if rest[i] == '#' && (rest[i-1] == ' ' || rest[i-1] == '\t') {
			e = i
			break
		}
	}
	return len(strings.TrimRight(rest[:e], " \t")), true
}

// sameScalar checks that the text found on the line is what YAML read, so a
// value continuing on the next line is never cut in half.
func sameScalar(text string, v *yaml.Node) bool {
	if text == "" {
		return v.Tag == "!!null" && v.Value == ""
	}
	var m map[string]any
	probe := sanitizeWindowsPaths([]byte("v: " + text))
	if err := yaml.Unmarshal(probe, &m); err != nil {
		return false
	}
	var n yaml.Node
	if err := yaml.Unmarshal(probe, &n); err != nil || len(n.Content) == 0 || len(n.Content[0].Content) < 2 {
		return false
	}
	return n.Content[0].Content[1].Value == v.Value
}

// continues reports an indented, non-comment line right after the key's line,
// which YAML would read as part of the value.
func continues(body string, end int) bool {
	for end < len(body) {
		next := end + 1
		e := strings.IndexByte(body[next:], '\n')
		var l string
		if e < 0 {
			l, end = body[next:], len(body)
		} else {
			l, end = body[next:next+e], next+e
		}
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		return (l[0] == ' ' || l[0] == '\t') && !strings.HasPrefix(t, "#")
	}
	return false
}

// VerifyEdit loads the edited file the way fss will and checks that the key
// now reads as asked and that no other top-level value moved.
func VerifyEdit(before, after []byte, path, key, value string, unset bool) (*Config, error) {
	c, err := Parse(after, path)
	if err != nil {
		if unset {
			return nil, refuse(EditInvalidValue, "removing %s would leave a settings file fss cannot read (%v), so nothing was written", key, err)
		}
		return nil, refuse(EditInvalidValue, "%s cannot be set to %q: the file would no longer load (%v), so nothing was written", key, value, err)
	}
	ok := false
	switch key {
	case "db":
		v, set := c.DBSetting()
		ok = set != unset && (unset || v == value)
	case "delay":
		want := defaults().Delay
		if !unset {
			want, _ = strconv.Atoi(value)
		}
		ok = c.Delay == want
	case "out_dir":
		ok = !unset && filepath.ToSlash(c.OutDir) == filepath.ToSlash(value)
	case "output":
		want := defaults().Output
		if !unset {
			want = value
		}
		ok = c.Output == want
	}
	if !ok {
		return nil, refuse(EditUnsupported, "after the change %s would not read as asked, so nothing was written", key)
	}
	a, aerr := topValues(before)
	b, berr := topValues(after)
	if aerr != nil || berr != nil {
		return nil, refuse(EditUnsupported, "the settings file could not be compared before writing, so nothing was written")
	}
	delete(a, key)
	delete(b, key)
	if !reflect.DeepEqual(a, b) {
		return nil, refuse(EditUnsupported, "the change would have touched other settings, so nothing was written")
	}
	return c, nil
}

func topValues(raw []byte) (map[string]any, error) {
	m := map[string]any{}
	err := yaml.Unmarshal(sanitizeWindowsPaths(bytes.TrimPrefix(raw, []byte(bom))), &m)
	return m, err
}

// TopKeys lists the top-level keys a config file gives a value, read the way
// the loader reads it. A key with no value (`db:`) decodes as absent, so it is
// not listed.
func TopKeys(raw []byte) map[string]bool {
	out := map[string]bool{}
	var doc yaml.Node
	if yaml.Unmarshal(sanitizeWindowsPaths(bytes.TrimPrefix(raw, []byte(bom))), &doc) != nil || len(doc.Content) == 0 {
		return out
	}
	m := doc.Content[0]
	if m.Kind != yaml.MappingNode {
		return out
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if v.Kind != yaml.ScalarNode || v.Tag != "!!null" {
			out[k.Value] = true
		}
	}
	return out
}
