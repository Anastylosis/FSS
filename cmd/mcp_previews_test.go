package cmd

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMCPPreviewStore(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := newPreviewStore()
	s.now = func() time.Time { return now }

	id := s.add("import", 7)
	for range 2 {
		if v, err := lookPreview[int](s, "import", id); err != nil || v != 7 {
			t.Fatalf("look = %v, %v", v, err)
		}
	}
	wrong := func(name string, err error) {
		t.Helper()
		if err == nil || toJSONError(err).Code != codeInvalidArgs {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := takePreview[int](s, "forget", id)
	wrong("other kind", err)
	_, err = takePreview[string](s, "import", id)
	wrong("other type", err)
	if v, err := takePreview[int](s, "import", id); err != nil || v != 7 {
		t.Fatalf("take = %v, %v", v, err)
	}
	_, err = takePreview[int](s, "import", id)
	wrong("second use", err)
	_, err = takePreview[int](s, "import", "")
	wrong("no id", err)

	id = s.add("import", 1)
	now = now.Add(previewLife)
	_, err = takePreview[int](s, "import", id)
	wrong("expired", err)

	first := s.add("import", 0)
	for i := range maxPreviews {
		s.add("import", i)
	}
	_, err = lookPreview[int](s, "import", first)
	wrong("pushed out", err)
	if len(s.kept) != maxPreviews {
		t.Errorf("%d kept", len(s.kept))
	}
}

func TestMCPPreviewIsTakenOnce(t *testing.T) {
	s := newPreviewStore()
	id := s.add("import", 1)
	var taken atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := takePreview[int](s, "import", id); err == nil {
				taken.Add(1)
			}
		})
	}
	wg.Wait()
	if taken.Load() != 1 {
		t.Errorf("taken %d times", taken.Load())
	}
}
