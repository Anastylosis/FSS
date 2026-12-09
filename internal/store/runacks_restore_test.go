package store

import (
	"sync"
	"testing"
	"time"
)

func TestFlatRestoreRunAckNeverReplaces(t *testing.T) {
	f := NewFlat(t.TempDir(), nil)
	key := KeyFor("https://a.example.com")
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	old := RunAck{Through: at, At: at, Flags: []string{"old"}}
	newer := RunAck{Through: at.Add(time.Hour), At: at.Add(time.Hour), Flags: []string{"newer"}}

	if wrote, err := f.RestoreRunAck(key, old); err != nil || !wrote {
		t.Fatalf("with none present: wrote=%v err=%v", wrote, err)
	}
	if err := f.AckRuns(key, newer); err != nil {
		t.Fatal(err)
	}
	if wrote, err := f.RestoreRunAck(key, old); err != nil || wrote {
		t.Fatalf("with one present: wrote=%v err=%v", wrote, err)
	}
	if acks, _ := f.RunAcks(); len(acks) != 1 || acks[0].Flags[0] != "newer" {
		t.Errorf("acks = %+v", acks)
	}
}

// An acknowledgement made while a restore is putting the old one back wins,
// whichever of the two gets the lock first.
func TestFlatRestoreRunAckRacingAnAck(t *testing.T) {
	for i := 0; i < 30; i++ {
		f := NewFlat(t.TempDir(), nil)
		key := KeyFor("https://a.example.com")
		at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = f.RestoreRunAck(key, RunAck{Through: at, At: at, Flags: []string{"old"}})
		}()
		go func() { defer wg.Done(); _ = f.AckRuns(key, RunAck{Through: at, At: at, Flags: []string{"newer"}}) }()
		wg.Wait()
		if acks, _ := f.RunAcks(); len(acks) != 1 || acks[0].Flags[0] != "newer" {
			t.Fatalf("round %d: acks = %+v", i, acks)
		}
	}
}
