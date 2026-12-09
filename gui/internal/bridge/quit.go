package bridge

// EventCloseRequested tells the frontend the user tried to close the window
// while something was running; the window stays open until ConfirmQuit.
const EventCloseRequested = "app:close-requested"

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
