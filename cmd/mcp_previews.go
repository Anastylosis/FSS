package cmd

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// What a client may change it has to preview first. The preview is kept here
// under an id, and the tool that acts takes that id and nothing that could
// widen it.

const (
	maxPreviews = 10
	previewLife = time.Hour
)

type keptPreview struct {
	id, kind string
	value    any
	made     time.Time
}

// previewStore holds the previews of one server, in memory only.
type previewStore struct {
	now func() time.Time

	mu   sync.Mutex
	kept []keptPreview // oldest first
	// drops are the calls of dropPreviews of the last hour, dropped how many
	// there ever were.
	drops   []previewDrop
	dropped int
}

func newPreviewStore() *previewStore { return &previewStore{now: time.Now} }

// add keeps value and returns its id. The oldest goes when there are too many.
func (s *previewStore) add(kind string, value any) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	if len(s.kept) >= maxPreviews {
		s.kept = slices.Delete(s.kept, 0, 1)
	}
	p := keptPreview{id: strings.ToLower(rand.Text()), kind: kind, value: value, made: s.now()}
	s.kept = append(s.kept, p)
	return p.id
}

func (s *previewStore) expireLocked() {
	now := s.now()
	s.kept = slices.DeleteFunc(s.kept, func(p keptPreview) bool { return now.Sub(p.made) >= previewLife })
	// What was taken before such a drop is too old by now, whether it matches or not.
	s.drops = slices.DeleteFunc(s.drops, func(d previewDrop) bool { return now.Sub(d.at) >= previewLife })
}

// lookPreview returns a preview and keeps it, to show more of it.
func lookPreview[T any](s *previewStore, kind, id string) (T, error) {
	return findPreview[T](s, kind, id, false)
}

// takePreview returns a preview and forgets it: each can be acted on once.
func takePreview[T any](s *previewStore, kind, id string) (T, error) {
	return findPreview[T](s, kind, id, true)
}

// previewClaim is a preview taken for work that may not begin. A nil claim is
// that of work without a preview.
type previewClaim struct {
	s       *previewStore
	p       keptPreview
	drops   int // s.dropped when it was taken
	settled bool
}

// claimPreview is takePreview for work that may not begin.
func claimPreview[T any](s *previewStore, kind, id string) (v T, claim *previewClaim, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, v, err := findPreviewLocked[T](s, kind, id, true)
	if err != nil {
		return v, nil, err
	}
	return v, &previewClaim{s: s, p: p, drops: s.dropped}, nil
}

// back keeps the preview again, as old as it was. Calling it again does
// nothing. A preview that dropPreviews would have forgotten meanwhile stays
// forgotten.
func (c *previewClaim) back() {
	if c == nil {
		return
	}
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.settled {
		return
	}
	c.settled = true
	s.expireLocked()
	for _, d := range s.drops {
		if d.n > c.drops && d.match(c.p.value) {
			return
		}
	}
	at := slices.IndexFunc(s.kept, func(k keptPreview) bool { return k.made.After(c.p.made) })
	if at < 0 {
		at = len(s.kept)
	}
	s.kept = slices.Insert(s.kept, at, c.p)
	s.expireLocked()
	if len(s.kept) > maxPreviews {
		s.kept = slices.Delete(s.kept, 0, 1)
	}
}

// expired is an error when the preview got too old before the work on it began:
// a job may have waited in line for days.
func (c *previewClaim) expired() error {
	if c == nil || c.s.now().Sub(c.p.made) < previewLife {
		return nil
	}
	return withCode(codeInvalidArgs, fmt.Errorf(
		"preview %s expired while this waited for its turn, so nothing was done: a preview works for an hour; make a new one", c.p.id))
}

// previewDrop is one call of dropPreviews, for the previews that were taken
// when it ran.
type previewDrop struct {
	n     int
	at    time.Time
	match func(value any) bool
}

// dropPreviews forgets the previews of one type that match.
func dropPreviews[T any](s *previewStore, match func(T) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	matches := func(value any) bool {
		v, ok := value.(T)
		return ok && match(v)
	}
	s.kept = slices.DeleteFunc(s.kept, func(p keptPreview) bool { return matches(p.value) })
	s.dropped++
	s.drops = append(s.drops, previewDrop{s.dropped, s.now(), matches})
}

func findPreview[T any](s *previewStore, kind, id string, take bool) (T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, v, err := findPreviewLocked[T](s, kind, id, take)
	return v, err
}

func findPreviewLocked[T any](s *previewStore, kind, id string, take bool) (keptPreview, T, error) {
	var zero T
	s.expireLocked()
	i := slices.IndexFunc(s.kept, func(p keptPreview) bool { return p.id == id })
	if i < 0 {
		if id == "" {
			return keptPreview{}, zero, withCode(codeInvalidArgs, errors.New("the id of a preview is required"))
		}
		return keptPreview{}, zero, withCode(codeInvalidArgs, fmt.Errorf(
			"no preview %.64q: a preview works once, for an hour, and only until the server ends; make a new one", id))
	}
	p := s.kept[i]
	v, ok := p.value.(T)
	if !ok || p.kind != kind {
		return keptPreview{}, zero, withCode(codeInvalidArgs, fmt.Errorf("preview %s is one of %s, not of %s", id, p.kind, kind))
	}
	if take {
		s.kept = slices.Delete(s.kept, i, i+1)
	}
	return p, v, nil
}
