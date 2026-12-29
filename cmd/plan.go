package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Anastylosis/FSS/internal/mediafetch"
)

// Saved plans, the part that identify, stash import and cove import share. A
// plan file is untrusted input: everything in it is checked before the first
// write. See docs/architecture.md, "Saved Plans".

const (
	planType = "fss-plan"
	// planFormatVersion changes with every change to the layout: an unknown
	// field is refused, so an older fss cannot read a newer plan.
	planFormatVersion = 1
)

// maxPlanBytes bounds what is read into memory.
var maxPlanBytes int64 = 256 << 20

type planHeader struct {
	Type          string    `json:"type"`
	FormatVersion int       `json:"formatVersion"`
	Command       string    `json:"command"`
	FSSVersion    string    `json:"fssVersion"`
	CreatedAt     time.Time `json:"createdAt"`
}

func newPlanHeader(command string) planHeader {
	version := buildVersion
	if version == "" {
		version = "dev"
	}
	return planHeader{planType, planFormatVersion, command, version, time.Now().UTC().Truncate(time.Second)}
}

// planSource says what the saving run read. It is only shown.
type planSource struct {
	JSON           []string `json:"json,omitempty"`
	Dir            string   `json:"dir,omitempty"`
	DB             string   `json:"db,omitempty"`
	FromStudio     []string `json:"fromStudio,omitempty"`
	FromPerformer  []string `json:"fromPerformer,omitempty"`
	FromCreator    []string `json:"fromCreator,omitempty"`
	IncludeDeleted bool     `json:"includeDeleted,omitempty"`
	Torrents       []string `json:"torrents,omitempty"`
}

func newPlanSource(src sourceOpts, torrents []string) planSource {
	out := planSource{
		JSON: src.jsonFiles, Dir: src.dir, FromStudio: src.studios, FromPerformer: src.performers,
		FromCreator: src.creators, IncludeDeleted: src.includeDeleted,
	}
	if src.db != nil {
		out.DB = *src.db
	}
	for _, p := range torrents {
		out.Torrents = append(out.Torrents, hideInfohash(p))
	}
	return out
}

// planInfoJSON is the "plan" of a --format json result.
type planInfoJSON struct {
	Path       string    `json:"path,omitempty"` // none for a plan that is not a file
	Entries    int       `json:"entries"`
	FSSVersion string    `json:"fssVersion"`
	CreatedAt  time.Time `json:"createdAt"`
}

func (h planHeader) info(entries int) *planInfoJSON {
	return &planInfoJSON{Entries: entries, FSSVersion: h.FSSVersion, CreatedAt: h.CreatedAt}
}

// planOpts is the part with files: importCore and identifyCore read and write
// them around a run that only knows plans as values.
type planOpts struct {
	save, apply string // files
	only        []string

	saveSet, applySet, onlySet bool
	refused                    []string // flags given that a plan already decides
}

func addPlanFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.String("save-plan", "", "also save the outcome of this dry run to a file, to be applied with --apply-plan")
	f.String("apply-plan", "", "work from a file written by --save-plan instead of matching again; shows what would be done, and does it with --apply")
	f.StringSlice("only", nil, "with --apply-plan, only these entries: the IDs that the saving run shows, separated by commas")
}

// planOptsFrom reads the plan flags. Every flag that is not in allowed or known
// to all commands is refused beside --apply-plan, so a new one is by default.
func planOptsFrom(cmd *cobra.Command, allowed ...string) planOpts {
	var o planOpts
	f := cmd.Flags()
	o.save, _ = f.GetString("save-plan")
	o.apply, _ = f.GetString("apply-plan")
	if f.Changed("only") {
		o.only, _ = f.GetStringSlice("only")
	}
	o.saveSet, o.applySet, o.onlySet = f.Changed("save-plan"), f.Changed("apply-plan"), f.Changed("only")
	if !o.applySet {
		return o
	}
	allowed = append(allowed, "save-plan", "apply-plan", "only", "apply", "format")
	f.VisitAll(func(fl *pflag.Flag) {
		if fl.Changed && !slices.Contains(allowed, fl.Name) && cmd.Root().PersistentFlags().Lookup(fl.Name) == nil {
			o.refused = append(o.refused, "--"+fl.Name)
		}
	})
	return o
}

func (o planOpts) saving() bool   { return o.saveSet || o.save != "" }
func (o planOpts) applying() bool { return o.applySet || o.apply != "" }

// check refuses combinations that make no sense, before anything is read.
func (o planOpts) check(command string, apply bool) error {
	err := func() error {
		switch {
		case o.saving() && o.applying():
			return errors.New("--save-plan cannot be combined with --apply-plan")
		case o.saving() && apply:
			return errors.New("--save-plan cannot be combined with --apply: save the plan first, then apply it with --apply-plan FILE --apply")
		case o.saving() && o.save == "":
			return errors.New("--save-plan needs a file name")
		case o.applying() && o.apply == "":
			return errors.New("--apply-plan needs a file name")
		case o.onlySet && !o.applying():
			return errors.New("--only needs --apply-plan")
		case o.onlySet && len(o.only) == 0:
			return errors.New("--only needs at least one ID")
		case len(o.refused) > 0:
			return fmt.Errorf("%s cannot be combined with --apply-plan: the plan already says what to write", strings.Join(o.refused, ", "))
		case o.saving():
			return checkPlanTarget(o.save, command)
		}
		return nil
	}()
	return withCode(codeInvalidArgs, err)
}

// checkPlanTarget refuses a file that --save-plan must not replace.
func checkPlanTarget(path, command string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		if dir, derr := os.Stat(filepath.Dir(path)); derr != nil || !dir.IsDir() {
			return fmt.Errorf("--save-plan: the folder of %s does not exist", path)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("--save-plan: %w", err)
	}
	refuse := fmt.Errorf("--save-plan: %s exists and is not a plan of fss %s, so it is not replaced", path, command)
	if !info.Mode().IsRegular() {
		return refuse
	}
	data, err := readPlanBytes(path)
	if err != nil {
		return refuse
	}
	var h planHeader
	if json.Unmarshal(data, &h) != nil || h.Type != planType || h.Command != command {
		return refuse
	}
	return nil
}

func readPlanBytes(path string) ([]byte, error) {
	info, err := os.Stat(path) // opening a pipe would block
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxPlanBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxPlanBytes {
		return nil, fmt.Errorf("%s is larger than %d MiB", path, maxPlanBytes>>20)
	}
	return data, nil
}

// planFile is a plan of one kind. validate must not write anything.
type planFile interface {
	header() planHeader
	validate() error
}

// readPlan reads the plan of command into p. Every failure is invalid_args.
func readPlan(path, command string, p planFile) error {
	data, err := readPlanBytes(path)
	if err == nil {
		err = parsePlan(data, command, p)
	}
	if err != nil {
		return withCode(codeInvalidArgs, fmt.Errorf("--apply-plan: %w", err))
	}
	return nil
}

func parsePlan(data []byte, command string, p planFile) error {
	var h planHeader
	if err := json.Unmarshal(data, &h); err != nil {
		return fmt.Errorf("the plan is damaged, or no plan: %w", err)
	}
	if err := h.check(command); err != nil { // before the strict reading, which a newer plan fails
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(p); err != nil {
		return fmt.Errorf("the plan is damaged: %w", err)
	}
	return checkPlan(p, command)
}

// checkPlan is what every plan has to pass before it is applied, wherever it
// comes from.
func checkPlan(p planFile, command string) error {
	if err := p.header().check(command); err != nil {
		return err
	}
	if err := p.validate(); err != nil {
		return fmt.Errorf("the plan is damaged: %w", err)
	}
	return nil
}

func (h planHeader) header() planHeader { return h }

func (h planHeader) check(command string) error {
	switch {
	case h.Type != planType:
		return errors.New("this is not a plan saved by --save-plan")
	case h.FormatVersion > planFormatVersion:
		return fmt.Errorf("the plan was saved by a newer fss (%q, plan format %d; this one reads up to %d): update fss, or save the plan again", h.FSSVersion, h.FormatVersion, planFormatVersion)
	case h.FormatVersion < 1:
		return fmt.Errorf("the plan is damaged: format version %d", h.FormatVersion)
	case h.Command != command:
		return fmt.Errorf("this is a plan of %q, not of %q", h.Command, command)
	}
	return nil
}

// encodePlan gives the bytes of p, a plan of command. fresh is an empty one of
// the same kind: the bytes are read back into it, so that a plan that could not
// be applied is never handed out.
func encodePlan(command string, p, fresh planFile) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(p)
	if err == nil && int64(buf.Len()) > maxPlanBytes {
		err = fmt.Errorf("it would be larger than %d MiB: narrow the run down", maxPlanBytes>>20)
	}
	if err == nil {
		err = parsePlan(buf.Bytes(), command, fresh)
	}
	return buf.Bytes(), err
}

func writePlan(path, command string, p, fresh planFile) error {
	data, err := encodePlan(command, p, fresh)
	if err == nil {
		err = checkPlanTarget(path, command)
	}
	if err == nil {
		err = writeFileAtomic(path, data, 0o600)
	}
	if err != nil {
		return withCode(codeError, fmt.Errorf("saving the plan: %w", err))
	}
	return nil
}

// pickEntries returns the entries that only names, in the order of the plan. A
// nil list means all of them, an empty one is a mistake.
func pickEntries[T any](only []string, entries []T, id func(T) string) ([]T, error) {
	if only == nil {
		return entries, nil
	}
	if len(only) == 0 {
		return nil, withCode(codeInvalidArgs, errors.New("--only needs at least one ID"))
	}
	want := map[string]bool{}
	for _, s := range only {
		if s = strings.TrimSpace(s); s == "" {
			return nil, withCode(codeInvalidArgs, errors.New("--only holds an empty ID"))
		}
		want[s] = true
	}
	var out []T
	for _, e := range entries {
		if want[id(e)] {
			out = append(out, e)
			delete(want, id(e))
		}
	}
	if len(want) > 0 {
		var unknown []string
		for _, s := range only {
			if s = strings.TrimSpace(s); want[s] {
				unknown = append(unknown, s)
				delete(want, s)
			}
		}
		return nil, withCode(codeInvalidArgs, fmt.Errorf("--only: the plan has no entry %s", strings.Join(unknown, ", ")))
	}
	return out, nil
}

// planServer is a server address without what could be a secret, spelled one way.
func planServer(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "", errors.New("the server address is not a URL")
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	switch scheme {
	case "http":
		host = strings.TrimSuffix(host, ":80")
	case "https":
		host = strings.TrimSuffix(host, ":443")
	}
	return scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/"), nil
}

// planCoverLink is an image link as a plan may hold it. The signature in a
// scraped link has to stay, or the image could not be fetched. One in a torrent
// can be personal, so such a link is not kept: ok is false.
func planCoverLink(link string, fromTorrent bool) (kept string, ok bool) {
	if !fromTorrent {
		return link, true
	}
	link, _, _ = strings.Cut(link, "#")
	u, err := url.Parse(link)
	if err != nil || u.User != nil || mediafetch.ShownURL(link) != link {
		return "", false
	}
	return link, true
}

// samePath compares two cleaned absolute paths as the system does.
func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
