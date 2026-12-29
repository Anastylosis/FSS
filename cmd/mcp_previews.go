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
}

// lookPreview returns a preview and keeps it, to show more of it.
func lookPreview[T any](s *previewStore, kind, id string) (T, error) {
	return findPreview[T](s, kind, id, false)
}

// takePreview returns a preview and forgets it: each can be acted on once.
func takePreview[T any](s *previewStore, kind, id string) (T, error) {
	return findPreview[T](s, kind, id, true)
}

// claimPreview is takePreview for work that may not begin. back undoes it.
func claimPreview[T any](s *previewStore, kind, id string) (v T, back func(), err error) {
	s.mu.Lock()
	i := slices.IndexFunc(s.kept, func(p keptPreview) bool { return p.id == id })
	var p keptPreview
	if i >= 0 {
		p = s.kept[i]
	}
	s.mu.Unlock()
	if v, err = takePreview[T](s, kind, id); err != nil {
		return v, nil, err
	}
	return v, sync.OnceFunc(func() { s.giveBack(p) }), nil
}

// giveBack keeps p again, as old as it was.
func (s *previewStore) giveBack(p keptPreview) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := slices.IndexFunc(s.kept, func(k keptPreview) bool { return k.made.After(p.made) })
	if at < 0 {
		at = len(s.kept)
	}
	s.kept = slices.Insert(s.kept, at, p)
	s.expireLocked()
	if len(s.kept) > maxPreviews {
		s.kept = slices.Delete(s.kept, 0, 1)
	}
}

func findPreview[T any](s *previewStore, kind, id string, take bool) (T, error) {
	var zero T
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked()
	i := slices.IndexFunc(s.kept, func(p keptPreview) bool { return p.id == id })
	if i < 0 {
		if id == "" {
			return zero, withCode(codeInvalidArgs, errors.New("the id of a preview is required"))
		}
		return zero, withCode(codeInvalidArgs, fmt.Errorf(
			"no preview %.64q: a preview works once, for an hour, and only until the server ends; make a new one", id))
	}
	v, ok := s.kept[i].value.(T)
	if !ok || s.kept[i].kind != kind {
		return zero, withCode(codeInvalidArgs, fmt.Errorf("preview %s is one of %s, not of %s", id, s.kept[i].kind, kind))
	}
	if take {
		s.kept = slices.Delete(s.kept, i, i+1)
	}
	return v, nil
}
