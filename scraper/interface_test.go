package scraper

import (
	"errors"
	"testing"

	"github.com/Anastylosis/FSS/models"
)

func TestSceneWithoutDetail(t *testing.T) {
	detailErr := errors.New("detail 404")
	r := SceneWithoutDetail(models.Scene{ID: "1"}, detailErr)
	if r.Kind != KindScene || r.Scene.ID != "1" {
		t.Fatalf("got kind %v id %q, want a KindScene for 1", r.Kind, r.Scene.ID)
	}
	if !r.Scene.DetailMissing {
		t.Error("DetailMissing not set")
	}
	if !errors.Is(r.Err, detailErr) {
		t.Errorf("Err = %v, want %v", r.Err, detailErr)
	}

	// A nil error still leaves something to report.
	if r := SceneWithoutDetail(models.Scene{ID: "2"}, nil); r.Err == nil || !r.Scene.DetailMissing {
		t.Errorf("nil err: got err %v, detailMissing %v", r.Err, r.Scene.DetailMissing)
	}
	if Scene(models.Scene{ID: "3"}).Scene.DetailMissing {
		t.Error("Scene must not set DetailMissing")
	}
}

func TestWorkerCount(t *testing.T) {
	tests := []struct {
		name string
		opts ListOpts
		def  int
		want int
	}{
		{"operator wins", ListOpts{Workers: 16}, 4, 16},
		{"operator can shrink the pool", ListOpts{Workers: 1}, 8, 1},
		{"unset falls back to the scraper's default", ListOpts{}, 4, 4},
		{"a negative request is not a request", ListOpts{Workers: -3}, 4, 4},
		{"never zero", ListOpts{}, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := WorkerCount(tt.opts, tt.def); got != tt.want {
				t.Errorf("WorkerCount = %d, want %d", got, tt.want)
			}
		})
	}
}
