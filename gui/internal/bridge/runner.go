package bridge

import (
	"context"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

// Runner is the part of fssrunner.Runner the bridge uses, so tests can
// inject a fake.
type Runner interface {
	Handshake(ctx context.Context) (fssrunner.Handshake, error)
	Version(ctx context.Context) (fssrunner.VersionResult, error)
	Check(ctx context.Context, url string) (fssrunner.CheckResult, error)
	ListStudios(ctx context.Context, q fssrunner.StudiosQuery) (fssrunner.StudiosResult, error)
	Scenes(ctx context.Context, q fssrunner.ScenesQuery) (fssrunner.ScenesResult, error)
	Creators(ctx context.Context, dir string) (fssrunner.CreatorsResult, error)
	ConfigPath(ctx context.Context) (fssrunner.ConfigPathResult, error)
	Doctor(ctx context.Context) (fssrunner.DoctorResult, error)
	ConfigGet(ctx context.Context) (fssrunner.ConfigGetResult, error)
	Capabilities(ctx context.Context) (fssrunner.Capabilities, error)
	StartScrape(ctx context.Context, o fssrunner.ScrapeOptions) (ScrapeRun, error)
}

// ScrapeRun is a running scrape; see fssrunner.Scrape for the contract.
type ScrapeRun interface {
	Events() <-chan fssrunner.Event
	Wait() (fssrunner.ScrapeResult, error)
	Stop()
}

type realRunner struct{ *fssrunner.Runner }

func (r realRunner) StartScrape(ctx context.Context, o fssrunner.ScrapeOptions) (ScrapeRun, error) {
	s, err := r.Runner.StartScrape(ctx, o)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// NewRealRunner runs the fss at path. It starts in the user's home folder, so
// no path fss reads relative to its working folder follows the folder the app
// was launched from: "/" for a macOS app, the shortcut's "Start in" on Windows.
// Home always exists, unlike fss's own config folder on a first run.
func NewRealRunner(path string) Runner {
	r := fssrunner.New(path)
	r.Dir = fixedWorkDir()
	return realRunner{r}
}

func fixedWorkDir() string {
	if h, err := os.UserHomeDir(); err == nil && filepath.IsAbs(h) {
		if fi, err := os.Stat(h); err == nil && fi.IsDir() {
			return h
		}
	}
	return ""
}

// Lookup steps reported in Status.Source.
const (
	SourceSetting = "setting" // the path chosen in the app
	SourceBundled = "bundled" // shipped beside the app
	SourcePath    = "path"    // installed on this computer
)

// Locator finds fss. An explicit path is the saved setting.
type Locator func(explicit string) (path, source string, err error)

// DefaultLocator is: the setting, else the bundled fss, else an installed one.
func DefaultLocator(logf func(string, ...any)) Locator {
	return func(explicit string) (string, string, error) {
		if explicit != "" {
			p, err := fssrunner.Locate(explicit)
			return p, SourceSetting, err
		}
		if exe, err := os.Executable(); err == nil {
			support, _ := os.UserConfigDir()
			p, found, rerr := ResolveBundled(runtime.GOOS, exe, support)
			if rerr != nil {
				logf("bundled fss: %v", rerr)
			}
			if found {
				return filepath.Clean(p), SourceBundled, nil
			}
		}
		p, err := fssrunner.Locate("")
		return p, SourcePath, err
	}
}
