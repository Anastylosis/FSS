package bridge

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

type cfgRunner struct {
	*fakeRunner
	cp   fssrunner.ConfigPathResult
	text func(args ...string) (TextResult, error)
	ran  [][]string
	// onText runs after a command, e.g. to create the file.
	onText func()
	// deadlines records whether each RunText context had one.
	deadlines []bool
}

func (c *cfgRunner) ConfigPath(context.Context) (fssrunner.ConfigPathResult, error) {
	return c.cp, nil
}

func (c *cfgRunner) RunText(ctx context.Context, args ...string) (TextResult, error) {
	_, has := ctx.Deadline()
	c.deadlines = append(c.deadlines, has)
	c.ran = append(c.ran, args)
	res, err := c.text(args...)
	if c.onText != nil {
		c.onText()
	}
	return res, err
}

func TestCreateConfigFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "fss", "config.yaml")
	h := newHarness(t, nil)
	cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: file}}
	cr.text = func(...string) (TextResult, error) { return TextResult{Output: "Created " + file + "\n"}, nil }
	cr.onText = func() { cr.cp.Exists = true }
	h.svc.newRunner = func(string) Runner { return cr }

	got, err := h.svc.CreateConfigFile(context.Background())
	if err != nil || got.Path != file {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(cr.ran) != 1 || !reflect.DeepEqual(cr.ran[0], []string{"config", "init"}) {
		t.Fatalf("ran %v", cr.ran)
	}
	if len(cr.deadlines) != 1 || !cr.deadlines[0] {
		t.Fatalf("config init ran without a timeout: %v", cr.deadlines)
	}
	// A second click must not run anything: the file now exists.
	if _, err := h.svc.CreateConfigFile(context.Background()); MapError(err) == nil || MapError(err).Code != "config_exists" {
		t.Fatalf("err = %v", err)
	}
	if len(cr.ran) != 1 {
		t.Fatalf("ran again: %v", cr.ran)
	}
}

func TestCreateConfigFileFailure(t *testing.T) {
	h := newHarness(t, nil)
	cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: "/x/config.yaml"}}
	cr.text = func(...string) (TextResult, error) {
		return TextResult{Output: "Error: creating config directory: denied", ExitCode: 1}, nil
	}
	h.svc.newRunner = func(string) Runner { return cr }
	_, err := h.svc.CreateConfigFile(context.Background())
	be := MapError(err)
	if be == nil || be.Code != "config_init_failed" || be.Detail == "" {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenConfigFile(t *testing.T) {
	var gotPath string
	var gotReveal bool
	h := newHarness(t, nil)
	h.svc.openFile = func(p string) error { gotPath, gotReveal = p, false; return nil }
	h.svc.revealFile = func(p string) error { gotPath, gotReveal = p, true; return nil }
	cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: "/x/config.yaml", Exists: true}}
	h.svc.newRunner = func(string) Runner { return cr }
	if err := h.svc.OpenConfigFile(context.Background()); err != nil || gotPath != "/x/config.yaml" || gotReveal {
		t.Fatalf("open: %q %v %v", gotPath, gotReveal, err)
	}
	if err := h.svc.RevealConfigFile(context.Background()); err != nil || !gotReveal {
		t.Fatalf("reveal: %v %v", gotReveal, err)
	}
	cr.cp.Exists = false
	gotPath = ""
	if err := h.svc.OpenConfigFile(context.Background()); MapError(err) == nil || gotPath != "" {
		t.Fatalf("opened a missing file: %v", err)
	}
}
