package bridge

import (
	"context"
	"os"
)

// InstalledFss is a second fss found while the app uses its bundled copy. Path
// is empty when there is nothing to offer.
type InstalledFss struct {
	Path           string `json:"path"`
	Version        string `json:"version"`
	BundledPath    string `json:"bundledPath"`
	BundledVersion string `json:"bundledVersion"`
}

// InstalledFss looks for an fss the user installed while the bundled copy is in
// use, so they need not keep two. It offers only a plain release at least as
// new as the bundled copy, because an older fss refuses a database a newer one
// has upgraded. Nothing is switched here: SetFssPath does that when the user
// agrees.
func (s *Service) InstalledFss(ctx context.Context) InstalledFss {
	set := s.GetSettings()
	if set.FssPath != "" || set.KeepBundledFss {
		return InstalledFss{}
	}
	bundled, source, err := s.locate("")
	if err != nil || source != SourceBundled {
		return InstalledFss{}
	}
	installed, err := s.installed()
	if err != nil || sameFile(bundled, installed) {
		return InstalledFss{}
	}
	bv, ok := s.releaseVersion(ctx, bundled)
	if !ok {
		return InstalledFss{}
	}
	iv, ok := s.releaseVersion(ctx, installed)
	if !ok || fssBelowMinimum(iv) {
		return InstalledFss{}
	}
	b, _ := parseSemver(bv)
	i, _ := parseSemver(iv)
	if b.greater(i) {
		s.logf("installed fss %s at %s is older than the bundled %s, not offered", iv, installed, bv)
		return InstalledFss{}
	}
	return InstalledFss{Path: installed, Version: iv, BundledPath: bundled, BundledVersion: bv}
}

// KeepBundledFss remembers that the user prefers the app's own copy.
func (s *Service) KeepBundledFss() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.settings
	next.KeepBundledFss = true
	if err := s.store.save(next); err != nil {
		return s.settings, &BridgeError{Kind: KindSettings, Message: "Could not save the setting.", Detail: err.Error()}
	}
	s.settings = next
	return next, nil
}

// releaseVersion is the version of the fss at path, when this app understands
// it and it is a plain release. It uses its own runner, so the one in use stays.
func (s *Service) releaseVersion(ctx context.Context, path string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	hs, err := s.newRunner(path).Handshake(ctx)
	if err != nil || !hs.Supported(MinFormatVersion, MaxFormatVersion) {
		return "", false
	}
	_, ok := parseSemver(hs.Version)
	return hs.Version, ok
}

func sameFile(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return a == b
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}
