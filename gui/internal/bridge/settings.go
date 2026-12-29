package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const settingsVersion = 1

// Settings is the GUI's own file, never fss's config. Theme lives in the
// frontend. Add fields rather than reshaping.
type Settings struct {
	Version         int    `json:"version"`
	FssPath         string `json:"fssPath"`
	CheckForUpdates bool   `json:"checkForUpdates"`
	// DismissedApp and DismissedFss are the newest versions whose startup
	// banner was closed; a newer release shows it again.
	DismissedApp string `json:"dismissedApp"`
	DismissedFss string `json:"dismissedFss"`
	// DatabaseNotNow is the "Not now" answer to turning the database on.
	DatabaseNotNow bool `json:"databaseNotNow"`
	// KeepBundledFss is the "Keep the app's copy" answer to InstalledFss.
	KeepBundledFss bool `json:"keepBundledFss"`
}

func defaultSettings() Settings {
	return Settings{Version: settingsVersion, CheckForUpdates: true}
}

// DefaultSettingsPath is <user config dir>/fss-gui/settings.json.
func DefaultSettingsPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "fss-gui", "settings.json"), nil
}

// WebviewDataPath is where WebView2 keeps its data on Windows. It is set
// explicitly so the uninstaller's path (build/windows/nsis/project.nsi) is known
// by construction; it sits beside settings.json, never in the fss config.
func WebviewDataPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "fss-gui", "webview")
}

type settingsStore struct{ path string }

// load returns defaults for a missing file; a corrupt file also yields
// defaults, with the error so the caller can log it.
func (s settingsStore) load() (Settings, error) {
	st := defaultSettings()
	if s.path == "" {
		return st, nil
	}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return defaultSettings(), fmt.Errorf("reading %s: %w", s.path, err)
	}
	st.Version = settingsVersion
	return st, nil
}

// save writes a temp file beside the target and renames it over, so a crash
// never leaves a half-written file.
func (s settingsStore) save(st Settings) error {
	if s.path == "" {
		return errors.New("no settings location available")
	}
	st.Version = settingsVersion
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(append(b, '\n'))
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return werr
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
