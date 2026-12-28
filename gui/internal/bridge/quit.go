package bridge

import (
	"sync"
	"time"
)

// EventCloseRequested tells the frontend the user tried to close the window
// while something was running; the window stays open until ConfirmQuit.
const EventCloseRequested = "app:close-requested"

// EventCloseSeen is the frontend's answer to EventCloseRequested: its dialog
// is up. Without it the backend falls back to a native dialog.
const EventCloseSeen = "app:close-seen"

// Activity is what is running now, for the quit guard.
type Activity struct {
	// Scraping: an update of studios.
	Scraping    bool `json:"scraping"`
	Removing    bool `json:"removing"`
	Undoing     bool `json:"undoing"`
	Importing   bool `json:"importing"`
	UpdatingFss bool `json:"updatingFss"`
}

// Busy reports whether quitting would interrupt anything.
func (a Activity) Busy() bool {
	return a.Scraping || a.Removing || a.Undoing || a.Importing || a.UpdatingFss
}

// Activity reports what is running now.
func (s *Service) Activity() Activity {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Activity{
		Scraping:    s.run != nil,
		Removing:    s.forgetting && s.forgetWhat == "remove",
		Undoing:     s.forgetting && s.forgetWhat == "undo",
		Importing:   s.importing,
		UpdatingFss: s.updating,
	}
}

// QuitBlocked reports whether closing the window must wait for the user to
// confirm, with what is running. It is false once ConfirmQuit was called.
func (s *Service) QuitBlocked() (Activity, bool) {
	a := s.Activity()
	s.mu.Lock()
	ok := s.quitOK
	s.mu.Unlock()
	return a, a.Busy() && !ok
}

// ConfirmQuit is the user's yes to closing the window while work runs. fss is
// stopped as the app shuts down: a removal leaves each studio removed with its
// backup or still in place, and a stopped import can be run again.
func (s *Service) ConfirmQuit() {
	s.mu.Lock()
	s.quitOK = true
	quit := s.quit
	s.mu.Unlock()
	if quit != nil {
		go quit()
	}
}

// CloseGuard decides what a close attempt does while work runs. The frontend
// normally asks the user; if it does not answer in time (a dead webview), a
// native dialog asks instead, and a yes goes through ConfirmQuit, which stops fss.
type CloseGuard struct {
	Svc *Service
	// Emit sends the close request to the frontend.
	Emit func(Activity)
	// Confirm asks natively and blocks; true means quit anyway.
	Confirm func(Activity) bool
	Timeout time.Duration

	mu   sync.Mutex
	seen chan struct{}
}

// Attempt reports whether the window may close now.
func (g *CloseGuard) Attempt() bool {
	a, blocked := g.Svc.QuitBlocked()
	if !blocked {
		return true
	}
	g.mu.Lock()
	if g.seen == nil {
		seen := make(chan struct{})
		g.seen = seen
		go g.await(a, seen)
	}
	g.mu.Unlock()
	g.Emit(a)
	return false
}

// Seen records the frontend's answer to the close request.
func (g *CloseGuard) Seen() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen != nil {
		close(g.seen)
		g.seen = nil
	}
}

func (g *CloseGuard) await(a Activity, seen chan struct{}) {
	select {
	case <-seen:
		return
	case <-time.After(g.Timeout):
	}
	g.mu.Lock()
	if g.seen != seen {
		g.mu.Unlock()
		return
	}
	g.seen = nil
	g.mu.Unlock()
	if g.Confirm(a) {
		g.Svc.ConfirmQuit()
	}
}
