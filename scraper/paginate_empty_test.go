package scraper

import (
	"context"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/models"
)

func runPaginate(t *testing.T, opts ListOpts, fetch func(context.Context, int) (PageResult, error)) []SceneResult {
	t.Helper()
	out := make(chan SceneResult, 100)
	Paginate(context.Background(), opts, "test", out, fetch)
	close(out)
	return collectResults(out)
}

func errorsIn(results []SceneResult) []error {
	var errs []error
	for _, r := range results {
		if r.Kind == KindError {
			errs = append(errs, r.Err)
		}
	}
	return errs
}

func TestPaginate_expectScenesEmptyFirstPageIsParseError(t *testing.T) {
	calls := 0
	results := runPaginate(t, ListOpts{}, func(_ context.Context, page int) (PageResult, error) {
		calls++
		return PageResult{ExpectScenes: true}, nil
	})
	if calls != 1 {
		t.Errorf("fetched %d pages, want 1", calls)
	}
	errs := errorsIn(results)
	if len(errs) != 1 {
		t.Fatalf("got %d errors, want 1: %v", len(errs), results)
	}
	if k := Classify(errs[0]); k != FailureParse {
		t.Errorf("classified %v, want parse", k)
	}
	if !strings.HasPrefix(errs[0].Error(), "page 1: ") {
		t.Errorf("error %q does not name page 1", errs[0])
	}
	for _, r := range results {
		if r.Kind == KindStoppedEarly {
			t.Error("sent StoppedEarly")
		}
	}
}

// "Yields nothing" means the callback returned no scenes, not no new ones.
func TestPaginate_expectScenesAllKnownFirstPageIsNoError(t *testing.T) {
	opts := ListOpts{KnownIDs: map[string]bool{"a": true, "b": true}}
	results := runPaginate(t, opts, func(_ context.Context, page int) (PageResult, error) {
		return PageResult{Scenes: []models.Scene{scene("a"), scene("b")}, ExpectScenes: true}, nil
	})
	if errs := errorsIn(results); len(errs) != 0 {
		t.Errorf("unexpected errors: %v", errs)
	}
}

// ExpectScenes wins over Done, which callbacks derive from the item count;
// only Continue suppresses it.
func TestPaginate_expectScenesWithDoneOrContinue(t *testing.T) {
	for name, tc := range map[string]struct {
		res     PageResult
		wantErr bool
	}{
		"done":     {PageResult{ExpectScenes: true, Done: true}, true},
		"continue": {PageResult{ExpectScenes: true, Continue: true}, false},
	} {
		t.Run(name, func(t *testing.T) {
			results := runPaginate(t, ListOpts{}, func(_ context.Context, page int) (PageResult, error) {
				if page > 1 {
					return PageResult{Done: true}, nil
				}
				return tc.res, nil
			})
			errs := errorsIn(results)
			if (len(errs) == 1) != tc.wantErr || len(errs) > 1 {
				t.Errorf("errors %v, want error %v", errs, tc.wantErr)
			}
			if tc.wantErr && Classify(errs[0]) != FailureParse {
				t.Errorf("classified %v, want parse", Classify(errs[0]))
			}
		})
	}
}

func TestPaginate_expectScenesOnlyReadOnPageOne(t *testing.T) {
	results := runPaginate(t, ListOpts{}, func(_ context.Context, page int) (PageResult, error) {
		if page == 1 {
			return PageResult{Scenes: []models.Scene{scene("a")}, ExpectScenes: true}, nil
		}
		return PageResult{ExpectScenes: true}, nil
	})
	if errs := errorsIn(results); len(errs) != 0 {
		t.Errorf("unexpected errors: %v", errs)
	}
}

func TestPaginate_emptyFirstPageWithoutExpectScenesStaysQuiet(t *testing.T) {
	results := runPaginate(t, ListOpts{}, func(_ context.Context, page int) (PageResult, error) {
		return PageResult{}, nil
	})
	if len(results) != 0 {
		t.Errorf("got %v, want no results", results)
	}
}
