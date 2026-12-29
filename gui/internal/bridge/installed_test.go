package bridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

type versionRunner struct {
	fakeRunner
	hs  fssrunner.Handshake
	err error
}

func (r *versionRunner) Handshake(context.Context) (fssrunner.Handshake, error) { return r.hs, r.err }

// twoCopies is a service whose bundled and installed fss report these versions;
// an empty version means that fss does not answer.
func twoCopies(t *testing.T, bundledV, installedV string) (s *Service, bundled, installed string) {
	t.Helper()
	dir := t.TempDir()
	bundled, installed = filepath.Join(dir, "app", "fss"), filepath.Join(dir, "bin", "fss")
	writeFile(t, bundled, "a", 0o755)
	writeFile(t, installed, "b", 0o755)
	versions := map[string]string{bundled: bundledV, installed: installedV}
	s = New(Config{
		SettingsPath: filepath.Join(dir, "settings.json"),
		NewRunner: func(p string) Runner {
			r := &versionRunner{hs: fssrunner.Handshake{BuildInfo: fssrunner.BuildInfo{Version: versions[p]}, FormatVersion: 1}}
			if versions[p] == "" {
				r.err = errors.New("does not run")
			}
			return r
		},
		Locate: func(explicit string) (string, string, error) {
			if explicit != "" {
				return explicit, SourceSetting, nil
			}
			return bundled, SourceBundled, nil
		},
		LocateInstalled: func() (string, error) { return installed, nil },
		Logf:            func(string, ...any) {},
	})
	return s, bundled, installed
}

func TestInstalledFssOfferedOnlyWhenSafe(t *testing.T) {
	for _, tc := range []struct {
		name, bundled, installed string
		want                     bool
	}{
		{"same version", "v1.38.0", "v1.38.0", true},
		{"newer", "v1.38.0", "v1.39.0", true},
		{"older than the bundled one", "v1.38.0", "v1.37.0", false},
		{"below the minimum", "v1.30.0", "v1.36.0", false},
		{"development build", "v1.38.0", "dev", false},
		{"does not run", "v1.38.0", "", false},
		{"bundled version unknown", "dev", "v1.38.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, bundled, installed := twoCopies(t, tc.bundled, tc.installed)
			got := s.InstalledFss(context.Background())
			want := InstalledFss{}
			if tc.want {
				want = InstalledFss{Path: installed, Version: tc.installed, BundledPath: bundled, BundledVersion: tc.bundled}
			}
			if got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestInstalledFssNotOffered(t *testing.T) {
	ctx := context.Background()
	t.Run("nothing installed", func(t *testing.T) {
		s, _, _ := twoCopies(t, "v1.38.0", "v1.38.0")
		s.installed = func() (string, error) { return "", &fssrunner.NotFoundError{} }
		if got := s.InstalledFss(ctx); got.Path != "" {
			t.Errorf("got %+v", got)
		}
	})
	t.Run("the same file through a link", func(t *testing.T) {
		s, bundled, _ := twoCopies(t, "v1.38.0", "v1.38.0")
		link := filepath.Join(t.TempDir(), "fss")
		if err := os.Symlink(bundled, link); err != nil {
			t.Skip(err)
		}
		s.installed = func() (string, error) { return link, nil }
		if got := s.InstalledFss(ctx); got.Path != "" {
			t.Errorf("got %+v", got)
		}
	})
	t.Run("no bundled copy in use", func(t *testing.T) {
		s, _, installed := twoCopies(t, "v1.38.0", "v1.38.0")
		s.locate = func(string) (string, string, error) { return installed, SourcePath, nil }
		if got := s.InstalledFss(ctx); got.Path != "" {
			t.Errorf("got %+v", got)
		}
	})
	t.Run("a copy was chosen", func(t *testing.T) {
		s, _, _ := twoCopies(t, "v1.38.0", "v1.38.0")
		s.settings.FssPath = "/opt/fss"
		if got := s.InstalledFss(ctx); got.Path != "" {
			t.Errorf("got %+v", got)
		}
	})
	t.Run("the user kept the bundled one", func(t *testing.T) {
		s, _, _ := twoCopies(t, "v1.38.0", "v1.38.0")
		if _, err := s.KeepBundledFss(); err != nil {
			t.Fatal(err)
		}
		if got := s.InstalledFss(ctx); got.Path != "" {
			t.Errorf("got %+v", got)
		}
		if st, err := s.store.load(); err != nil || !st.KeepBundledFss {
			t.Errorf("not saved: %+v %v", st, err)
		}
	})
}
