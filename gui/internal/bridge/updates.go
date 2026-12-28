package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

// version is the app's own version; the release build sets it with
// -ldflags "-X github.com/Anastylosis/FSS/gui/internal/bridge.version=1.2.3".
var version = "dev"

const (
	releasesPage     = "https://github.com/Anastylosis/FSS/releases"
	checkTimeout     = 15 * time.Second
	guiTimeout       = 5 * time.Second
	updateTimeout    = 5 * time.Minute
	maxReleasesBody  = 8 << 20
	maxCapturedBytes = 128 << 10
)

// Package-level so tests can point the check at a local server.
var (
	guiReleasesURL = "https://api.github.com/repos/Anastylosis/FSS/releases?per_page=100"
	guiHTTPClient  = &http.Client{Timeout: guiTimeout}
)

// AppVersion is the version of this app, "dev" when not stamped.
func (s *Service) AppVersion() string { return version }

// FssUpdate is the answer about the fss program.
type FssUpdate struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	NotesURL  string `json:"notesUrl"`
	// Error is plain words; Detail is for a Details area.
	Error  string `json:"error"`
	Detail string `json:"detail"`
}

// AppUpdate is the answer about this app.
type AppUpdate struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	NotesURL  string `json:"notesUrl"`
	Error     string `json:"error"`
	Detail    string `json:"detail"`
}

// UpdateCheck is what the Settings screen and the startup banner show.
// Checked is false when nothing was asked, for example the toggle is off.
type UpdateCheck struct {
	Checked bool      `json:"checked"`
	Fss     FssUpdate `json:"fss"`
	App     AppUpdate `json:"app"`
}

// CheckForUpdates asks GitHub about both fss and this app. Call it only on a
// user click; each half fails on its own, in Error.
func (s *Service) CheckForUpdates(ctx context.Context) (UpdateCheck, error) {
	return s.checkUpdates(ctx), nil
}

// CheckForUpdatesOnStartup is the same check, once, after the window is up. It
// does nothing when the user turned it off and never returns an error.
func (s *Service) CheckForUpdatesOnStartup(ctx context.Context) (UpdateCheck, error) {
	if !s.GetSettings().CheckForUpdates {
		return UpdateCheck{}, nil
	}
	return s.checkUpdates(ctx), nil
}

// DismissUpdates remembers the versions the startup banner was closed for, in
// the app's own settings file, so the banner stays away until a newer one.
func (s *Service) DismissUpdates(app, fss string) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.settings
	if app != "" {
		next.DismissedApp = app
	}
	if fss != "" {
		next.DismissedFss = fss
	}
	if err := s.store.save(next); err != nil {
		return s.settings, &BridgeError{Kind: KindSettings, Message: "Could not save the setting.", Detail: err.Error()}
	}
	s.settings = next
	return next, nil
}

func (s *Service) checkUpdates(ctx context.Context) UpdateCheck {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	out := UpdateCheck{Checked: true}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		out.Fss = s.checkFss(ctx)
	}()
	go func() {
		defer wg.Done()
		out.App = checkApp(ctx)
	}()
	wg.Wait()
	return out
}

func (s *Service) checkFss(ctx context.Context) FssUpdate {
	v, err := s.Version(ctx)
	if err != nil {
		be := MapError(err)
		msg := "Could not check for a newer fss."
		if be.Kind == KindNotFound {
			msg = "The fss program was not found, so its version could not be checked."
		}
		return FssUpdate{Error: msg, Detail: be.Error()}
	}
	u := FssUpdate{Current: v.Version}
	if v.Latest != nil {
		u.Latest = *v.Latest
		u.Available = v.UpdateAvailable
		if validFssTag.MatchString(u.Latest) {
			u.NotesURL = releasesPage + "/tag/" + u.Latest
		}
	}
	if v.UpdateCheckError != "" || v.Latest == nil {
		u.Error = "Could not check for a newer fss. Check your internet connection and try again."
		u.Detail = v.UpdateCheckError
	}
	return u
}

func checkApp(ctx context.Context) AppUpdate {
	u := AppUpdate{Current: version}
	rel, err := latestGUIRelease(ctx, guiHTTPClient, guiReleasesURL)
	if err != nil {
		u.Error = "Could not check for a newer version of the app. Check your internet connection and try again."
		u.Detail = err.Error()
		return u
	}
	if rel.Tag == "" {
		return u
	}
	u.Latest = strings.TrimPrefix(rel.Tag, "gui/")
	u.NotesURL = releasesPage + "/tag/" + rel.Tag
	if cur, ok := parseSemver(version); ok {
		u.Available = rel.ver.greater(cur)
	}
	return u
}

var validFssTag = regexp.MustCompile(`^v\d+(\.\d+)*[0-9A-Za-z.+-]*$`)

type semver [3]int

func (a semver) greater(b semver) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

var plainSemver = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// parseSemver reads plain X.Y.Z with an optional "v"; anything else, such as
// "dev" or a pre-release suffix, is not comparable.
func parseSemver(s string) (semver, bool) {
	m := plainSemver.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return semver{}, false
	}
	var v semver
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return semver{}, false
		}
		v[i] = n
	}
	return v, true
}

type guiRelease struct {
	Tag string
	ver semver
}

var guiTag = regexp.MustCompile(`^gui/(v\d+\.\d+\.\d+)$`)

type listedRelease struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// pickGUIRelease returns the highest published, non-pre-release gui/vX.Y.Z.
// GUI releases are never "Latest", and the list shares space with fss's own
// v* tags, so the winner is chosen by version. No match yields the zero value.
func pickGUIRelease(list []listedRelease) guiRelease {
	var best guiRelease
	for _, r := range list {
		tag := strings.TrimSpace(r.TagName)
		m := guiTag.FindStringSubmatch(tag)
		if r.Draft || r.Prerelease || m == nil {
			continue
		}
		v, ok := parseSemver(m[1])
		if !ok {
			continue
		}
		if best.Tag == "" || v.greater(best.ver) {
			best = guiRelease{Tag: tag, ver: v}
		}
	}
	return best
}

// latestGUIRelease makes one unauthenticated GET and sends nothing about the user.
func latestGUIRelease(ctx context.Context, client *http.Client, url string) (guiRelease, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return guiRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "fss-gui")
	resp, err := client.Do(req)
	if err != nil {
		return guiRelease{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return guiRelease{}, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var list []listedRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReleasesBody)).Decode(&list); err != nil {
		return guiRelease{}, fmt.Errorf("reading the release list: %w", err)
	}
	return pickGUIRelease(list), nil
}

// Outcomes of UpdateFss.
const (
	UpdateReplaced = "replaced" // the binary was swapped for the new release
	UpdateCurrent  = "current"  // already the latest
	UpdatePackage  = "package"  // something else owns this copy; Command updates it
)

// FssUpdateResult is the outcome of running `fss version --update`.
type FssUpdateResult struct {
	Outcome string `json:"outcome"`
	// Before and After are the fss version before and after the run.
	Before string `json:"before"`
	After  string `json:"after"`
	// Command is what the user runs themselves; Method names the owner
	// ("homebrew", "deb", ...). Both are empty unless Outcome is "package".
	Command string `json:"command"`
	Method  string `json:"method"`
	// Output is everything fss printed, for a Details area.
	Output string `json:"output"`
	// Status is a fresh handshake, so the screen can show the new version.
	Status Status `json:"status"`
}

// TextResult is a finished fss run whose output is plain text.
type TextResult struct {
	Output   string
	ExitCode int
}

// textRunner is implemented by the real runner; tests provide a fake.
// `version --update` and `config init` print text and refuse --format.
type textRunner interface {
	RunText(ctx context.Context, args ...string) (TextResult, error)
}

func (r realRunner) RunText(ctx context.Context, args ...string) (TextResult, error) {
	cmd := exec.CommandContext(ctx, r.Path, args...)
	cmd.Dir = r.Dir
	if len(r.Env) > 0 {
		cmd.Env = append(os.Environ(), r.Env...)
	}
	hideWindow(cmd)
	cmd.WaitDelay = 2 * time.Second
	out := &cappedBuffer{limit: maxCapturedBytes}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if ctx.Err() != nil {
		return TextResult{}, ctx.Err()
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
		return TextResult{Output: out.String()}, nil
	case errors.As(err, &ee):
		return TextResult{Output: out.String(), ExitCode: ee.ExitCode()}, nil
	}
	return TextResult{}, &fssrunner.ProcessError{Args: args, ExitCode: -1, Stderr: out.String(), Err: err}
}

// cappedBuffer keeps the first limit bytes and drops the rest.
type cappedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.limit - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func busyError(msg string) error {
	return &BridgeError{Kind: KindBusy, Code: "busy", Message: msg}
}

// UpdateFss runs `fss version --update`. It refuses while a scrape runs, and
// it never runs a package manager or sudo: when something else owns fss, the
// result carries the command for the user to run.
func (s *Service) UpdateFss(ctx context.Context) (FssUpdateResult, error) {
	// One critical section with StartScrape's check, so neither can slip in.
	s.mu.Lock()
	switch {
	case s.run != nil:
		s.mu.Unlock()
		return FssUpdateResult{}, busyError("A scrape is running. Wait for it to finish, or stop it, then update fss.")
	case s.updating:
		s.mu.Unlock()
		return FssUpdateResult{}, busyError("An update is already running.")
	case s.importing:
		s.mu.Unlock()
		return FssUpdateResult{}, busyError("Your studio files are being imported. Update fss when that has finished.")
	case s.forgetting:
		s.mu.Unlock()
		return FssUpdateResult{}, busyError("Studios are being removed or brought back. Update fss when that has finished.")
	}
	s.updating = true
	explicit := s.settings.FssPath
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.updating = false
		s.mu.Unlock()
	}()

	r, err := s.current()
	if err != nil {
		return FssUpdateResult{}, errOrNil(err)
	}
	tr, ok := r.(textRunner)
	if !ok {
		return FssUpdateResult{}, &BridgeError{Kind: KindInternal, Message: "This build cannot run the update."}
	}
	before := s.probe(ctx, explicit)
	uctx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()
	res, err := tr.RunText(uctx, "version", "--update")
	if err != nil {
		return FssUpdateResult{}, errOrNil(err)
	}
	out := strings.ReplaceAll(res.Output, "\r\n", "\n")
	facts := parseUpdateOutput(out)
	after := s.probe(ctx, explicit)
	result := FssUpdateResult{Before: versionOf(before), After: versionOf(after), Output: out, Status: after}
	switch {
	case facts.command != "":
		result.Outcome, result.Command, result.Method = UpdatePackage, facts.command, facts.method
	case res.ExitCode == 0 && (facts.installed || (result.After != "" && result.After != result.Before)):
		result.Outcome = UpdateReplaced
	case res.ExitCode == 0 && facts.latest:
		result.Outcome = UpdateCurrent
	default:
		return FssUpdateResult{}, updateFailure(out, res.ExitCode)
	}
	s.logf("update: outcome=%s before=%s after=%s", result.Outcome, result.Before, result.After)
	return result, nil
}

func versionOf(st Status) string {
	if st.Fss == nil {
		return ""
	}
	return st.Fss.Version
}

type updateFacts struct {
	installed bool
	latest    bool
	command   string
	method    string
}

var (
	installedLine = regexp.MustCompile(`(?m)^\s*installed v?\d`)
	ownedBy       = regexp.MustCompile(`installed by (\S+) \(`)
)

// parseUpdateOutput reads what `fss version --update` prints; the formats are
// in cmd/update.go. A package-owned copy arrives two ways: "Install it with:"
// (a .deb or .rpm, already downloaded) on stdout, and "... update it with:"
// as the error text on stderr. In both, the command is the next non-empty line.
func parseUpdateOutput(out string) updateFacts {
	f := updateFacts{
		installed: installedLine.MatchString(out),
		latest:    strings.Contains(out, "You are running the latest version."),
	}
	if m := ownedBy.FindStringSubmatch(out); m != nil {
		f.method = m[1]
	}
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if !strings.HasSuffix(t, "Install it with:") && !strings.HasSuffix(t, "update it with:") {
			continue
		}
		for _, next := range lines[i+1:] {
			if c := strings.TrimSpace(next); c != "" {
				f.command = c
				return f
			}
		}
	}
	return f
}

func updateFailure(out string, code int) error {
	msg := "The update did not finish. Nothing was changed."
	switch {
	case strings.Contains(out, "development build"):
		msg = "This copy of fss is a development build, so it cannot update itself."
	case strings.Contains(out, "is newer than the latest release"):
		msg = "This copy of fss is newer than the latest release, so there is nothing to update."
	case strings.Contains(out, "checking for updates"):
		msg = "Could not reach GitHub to look for a new fss. Check your internet connection and try again."
	case strings.Contains(out, "cannot write to"), strings.Contains(strings.ToLower(out), "permission denied"):
		msg = "fss is in a folder this app cannot write to, so it cannot replace itself there."
	case code == 0:
		msg = "fss finished but did not say whether it updated."
	}
	return &BridgeError{Kind: KindCommand, Code: "update_failed", Message: msg, Detail: strings.TrimSpace(out)}
}
