package bridge

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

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
	ictx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := tr.RunText(ictx, "config", "init")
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
