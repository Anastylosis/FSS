package bridge

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// States of one value read from fss's config file.
const (
	CfgAbsent     = "absent"     // the key is not in the file: fss uses its default
	CfgSet        = "set"        // read and understood
	CfgUnreadable = "unreadable" // present, but not safely readable here
)

// Database states; CfgAbsent and CfgUnreadable apply too.
const (
	DBOff     = "off"     // db: "" on purpose, flat files only
	DBDefault = "default" // the standard location
	DBCustom  = "custom"  // a path
)

const maxConfigBytes = 1 << 20

// IntSetting is a number read from the config.
type IntSetting struct {
	State string `json:"state"`
	Value int    `json:"value"`
}

// ListSetting is a comma-separated list read from the config.
type ListSetting struct {
	State  string   `json:"state"`
	Values []string `json:"values"`
}

// TextSetting is a string read from the config.
type TextSetting struct {
	State string `json:"state"`
	Value string `json:"value"`
}

// DatabaseSetting is the `db:` key. Absent and DBOff differ in fss, so they
// differ here.
type DatabaseSetting struct {
	State string `json:"state"`
	Path  string `json:"path"`
}

// LibrarySettings is what fss's config file says, read-only. The file belongs
// to the user and the command line; the app never writes it.
type LibrarySettings struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	// Unreadable is true when the file exists but could not be opened or is
	// not a plain settings file; every value is then unreadable.
	Unreadable bool            `json:"unreadable"`
	Delay      IntSetting      `json:"delay"`
	Output     ListSetting     `json:"output"`
	Database   DatabaseSetting `json:"database"`
	OutDir     TextSetting     `json:"outDir"`
}

// LibrarySettings reads the values the Library section shows, from the file
// `fss config path` reports. It makes no network request and changes nothing.
func (s *Service) LibrarySettings(ctx context.Context) (LibrarySettings, error) {
	cp, err := s.ConfigPath(ctx)
	if err != nil {
		return LibrarySettings{}, err
	}
	out := LibrarySettings{Path: cp.Path, Exists: cp.Exists}
	if !cp.Exists {
		out.applyValues(parseFssConfig(""))
		return out, nil
	}
	b, err := readLimited(cp.Path, maxConfigBytes)
	if err != nil {
		out.Unreadable = true
		out.applyValues(unreadableConfig())
		return out, nil
	}
	out.applyValues(parseFssConfig(string(b)))
	return out, nil
}

func (l *LibrarySettings) applyValues(v configValues) {
	l.Delay, l.Output, l.Database, l.OutDir = v.delay, v.output, v.db, v.outDir
}

func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("file too large")
	}
	return b, nil
}

// ConfigCreated is the result of CreateConfigFile.
type ConfigCreated struct {
	Path   string `json:"path"`
	Output string `json:"output"`
}

// CreateConfigFile runs `fss config init` when no settings file exists.
// fss itself refuses to overwrite one; this also declines up front.
func (s *Service) CreateConfigFile(ctx context.Context) (ConfigCreated, error) {
	cp, err := s.ConfigPath(ctx)
	if err != nil {
		return ConfigCreated{}, err
	}
	if cp.Exists {
		return ConfigCreated{Path: cp.Path}, &BridgeError{Kind: KindCommand, Code: "config_exists", Message: "A settings file already exists, so nothing was created."}
	}
	r, err := s.current()
	if err != nil {
		return ConfigCreated{}, errOrNil(err)
	}
	tr, ok := r.(textRunner)
	if !ok {
		return ConfigCreated{}, &BridgeError{Kind: KindInternal, Message: "This build cannot create the file."}
	}
	res, err := tr.RunText(ctx, "config", "init")
	if err != nil {
		return ConfigCreated{}, errOrNil(err)
	}
	if res.ExitCode != 0 {
		return ConfigCreated{}, &BridgeError{Kind: KindCommand, Code: "config_init_failed", Message: "The settings file could not be created.", Detail: strings.TrimSpace(res.Output)}
	}
	after, err := s.ConfigPath(ctx)
	if err != nil {
		return ConfigCreated{}, err
	}
	if !after.Exists {
		return ConfigCreated{}, &BridgeError{Kind: KindCommand, Code: "config_init_failed", Message: "The settings file could not be created.", Detail: strings.TrimSpace(res.Output)}
	}
	return ConfigCreated{Path: after.Path, Output: strings.TrimSpace(res.Output)}, nil
}

// OpenConfigFile opens fss's settings file in the system's default editor.
// It takes no path: only the file `fss config path` reports can be opened.
func (s *Service) OpenConfigFile(ctx context.Context) error {
	cp, err := s.existingConfig(ctx)
	if err != nil {
		return err
	}
	return openerError(s.openFile(cp.Path))
}

// RevealConfigFile shows the settings file in the system's file manager.
func (s *Service) RevealConfigFile(ctx context.Context) error {
	cp, err := s.existingConfig(ctx)
	if err != nil {
		return err
	}
	return openerError(s.revealFile(cp.Path))
}

type configLocation struct{ Path string }

func (s *Service) existingConfig(ctx context.Context) (configLocation, error) {
	cp, err := s.ConfigPath(ctx)
	if err != nil {
		return configLocation{}, err
	}
	if !cp.Exists {
		return configLocation{}, &BridgeError{Kind: KindCommand, Code: "config_missing", Message: "There is no settings file yet."}
	}
	return configLocation{Path: cp.Path}, nil
}

func openerError(err error) error {
	if err == nil {
		return nil
	}
	return &BridgeError{Kind: KindProcess, Message: "Could not open the file. Open it yourself from the folder shown.", Detail: err.Error()}
}

// systemOpen hands path to the OS without waiting. With reveal it shows the
// file in the file manager instead of opening it. Reveal does not use Wails'
// Env.OpenFileManager: that runs the file manager on the UI thread and, on
// Linux, kills one that has not detached within 10 seconds.
func systemOpen(path string, reveal bool) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		if reveal {
			cmd = exec.Command("explorer.exe", "/select,"+filepath.Clean(path))
		} else {
			cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", filepath.Clean(path))
		}
	case "darwin":
		if reveal {
			cmd = exec.Command("open", "-R", path)
		} else {
			cmd = exec.Command("open", path)
		}
	default:
		target := path
		if reveal {
			target = filepath.Dir(path)
		}
		cmd = exec.Command("xdg-open", target)
	}
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

type configValues struct {
	delay  IntSetting
	output ListSetting
	db     DatabaseSetting
	outDir TextSetting
}

func unreadableConfig() configValues {
	return configValues{
		delay:  IntSetting{State: CfgUnreadable},
		output: ListSetting{State: CfgUnreadable},
		db:     DatabaseSetting{State: CfgUnreadable},
		outDir: TextSetting{State: CfgUnreadable},
	}
}

// scalar is one top-level value as written in the file.
type scalar struct {
	null   bool
	quoted bool
	text   string
	bad    bool // present but not safely readable
}

var (
	windowsPath = regexp.MustCompile(`^"([A-Za-z]:\\[^"]*)"`)
	plainInt    = regexp.MustCompile(`^[+-]?(0|[1-9][0-9]*)$`)
)

// parseFssConfig reads the four keys the app shows from a config file. It is
// not a YAML parser: it looks only at top-level `key: value` lines, and any
// shape it is not sure about (anchors, block scalars, flow collections,
// duplicate keys, merge keys) makes that value unreadable instead of guessed.
func parseFssConfig(text string) configValues {
	text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	found := map[string]scalar{}
	dup := map[string]bool{}
	merge := false
	started := false
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
			continue
		}
		if line[0] == '%' && !started {
			continue
		}
		if isDocMarker(line, "---") {
			if started {
				break
			}
			started = true
			continue
		}
		if isDocMarker(line, "...") {
			break
		}
		started = true
		if len(found) > 0 && (line == "-" || strings.HasPrefix(line, "- ")) {
			continue // an item of the previous key's list
		}
		key, rest, ok := splitKey(line)
		if !ok {
			return unreadableConfig()
		}
		if key == "<<" {
			merge = true
			continue
		}
		if _, seen := found[key]; seen {
			dup[key] = true
		}
		found[key] = readScalar(rest, nextIsNested(lines, i+1))
	}
	get := func(k string) (scalar, bool) {
		if dup[k] {
			return scalar{bad: true}, true
		}
		v, ok := found[k]
		return v, ok
	}
	absent := CfgAbsent
	if merge {
		absent = CfgUnreadable
	}

	var out configValues
	out.delay = IntSetting{State: absent}
	out.output = ListSetting{State: absent}
	out.db = DatabaseSetting{State: absent}
	out.outDir = TextSetting{State: absent}

	if v, ok := get("delay"); ok {
		out.delay = delayOf(v)
	}
	if v, ok := get("output"); ok {
		out.output = outputOf(v, absent)
	}
	if v, ok := get("db"); ok {
		out.db = dbOf(v, absent)
	}
	if v, ok := get("out_dir"); ok {
		out.outDir = textOf(v, absent)
	}
	return out
}

func isDocMarker(line, m string) bool {
	return line == m || strings.HasPrefix(line, m+" ") || strings.HasPrefix(line, m+"\t")
}

// splitKey splits a column-0 line at its mapping colon.
func splitKey(line string) (key, rest string, ok bool) {
	switch line[0] {
	case '"', '\'':
		end := closingQuote(line, 0)
		if end < 0 {
			return "", "", false
		}
		after := strings.TrimLeft(line[end+1:], " ")
		if !strings.HasPrefix(after, ":") {
			return "", "", false
		}
		k, kok := unquote(line[:end+1])
		return k, strings.TrimPrefix(after, ":"), kok
	case '-', '?', '[', '{', '&', '*', '!', '|', '>', '@', '`':
		return "", "", false
	}
	for i := 0; i < len(line); i++ {
		if line[i] != ':' {
			continue
		}
		if i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t' {
			return strings.TrimSpace(line[:i]), line[i+1:], true
		}
	}
	return "", "", false
}

// closingQuote returns the index of the quote that closes the one at start, or -1.
func closingQuote(s string, start int) int {
	q := s[start]
	for i := start + 1; i < len(s); i++ {
		switch {
		case q == '"' && s[i] == '\\':
			i++
		case s[i] == q && q == '\'' && i+1 < len(s) && s[i+1] == '\'':
			i++
		case s[i] == q:
			return i
		}
	}
	return -1
}

func unquote(q string) (string, bool) {
	if len(q) < 2 {
		return "", false
	}
	if q[0] == '\'' {
		return strings.ReplaceAll(q[1:len(q)-1], "''", "'"), true
	}
	if m := windowsPath.FindStringSubmatch(q); m != nil {
		return m[1], true
	}
	s, err := strconv.Unquote(q)
	if err != nil {
		return "", false
	}
	return s, true
}

// nextIsNested reports whether the next meaningful line belongs under the key
// above it, which a plain scalar reader cannot follow.
func nextIsNested(lines []string, from int) bool {
	for _, l := range lines[from:] {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		return l[0] == ' ' || l[0] == '\t' || strings.HasPrefix(l, "- ") || l == "-"
	}
	return false
}

func readScalar(rest string, nested bool) scalar {
	v := strings.TrimLeft(rest, " \t")
	if v == "" || v[0] == '#' {
		if nested {
			return scalar{bad: true}
		}
		return scalar{null: true}
	}
	switch v[0] {
	case '|', '>', '[', '{', '&', '*', '!', '@', '`', '%':
		return scalar{bad: true}
	case '"', '\'':
		end := closingQuote(v, 0)
		if end < 0 {
			return scalar{bad: true}
		}
		tail := strings.TrimSpace(v[end+1:])
		if tail != "" && (!strings.HasPrefix(tail, "#") || !strings.HasPrefix(v[end+1:], " ")) {
			return scalar{bad: true}
		}
		s, ok := unquote(v[:end+1])
		if !ok {
			return scalar{bad: true}
		}
		return scalar{quoted: true, text: s}
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = v[:i]
	}
	v = strings.TrimSpace(v)
	if strings.Contains(v, ": ") || strings.HasSuffix(v, ":") || strings.Contains(v, "\t#") {
		return scalar{bad: true}
	}
	switch v {
	case "~", "null", "Null", "NULL":
		return scalar{null: true}
	}
	return scalar{text: v}
}

func delayOf(v scalar) IntSetting {
	if v.null {
		return IntSetting{State: CfgAbsent}
	}
	if v.bad || v.quoted || !plainInt.MatchString(v.text) {
		return IntSetting{State: CfgUnreadable}
	}
	n, err := strconv.Atoi(v.text)
	if err != nil {
		return IntSetting{State: CfgUnreadable}
	}
	return IntSetting{State: CfgSet, Value: n}
}

func outputOf(v scalar, absent string) ListSetting {
	if v.null {
		return ListSetting{State: absent}
	}
	if v.bad {
		return ListSetting{State: CfgUnreadable}
	}
	vals := []string{}
	for _, f := range strings.Split(v.text, ",") {
		f = strings.TrimSpace(f)
		switch f {
		case "":
		case "json", "csv":
			vals = append(vals, f)
		default:
			return ListSetting{State: CfgUnreadable}
		}
	}
	return ListSetting{State: CfgSet, Values: vals}
}

func dbOf(v scalar, absent string) DatabaseSetting {
	switch {
	case v.null:
		return DatabaseSetting{State: absent}
	case v.bad:
		return DatabaseSetting{State: CfgUnreadable}
	case v.text == "":
		return DatabaseSetting{State: DBOff}
	case v.text == "default" || v.text == "true":
		return DatabaseSetting{State: DBDefault}
	}
	return DatabaseSetting{State: DBCustom, Path: v.text}
}

func textOf(v scalar, absent string) TextSetting {
	switch {
	case v.null:
		return TextSetting{State: absent}
	case v.bad:
		return TextSetting{State: CfgUnreadable}
	}
	return TextSetting{State: CfgSet, Value: v.text}
}
