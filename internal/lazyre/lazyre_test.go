package lazyre

import (
	"sync"
	"testing"
)

func TestCompilesOnceOnFirstUse(t *testing.T) {
	r := New(`a(b+)`)
	if r.re != nil {
		t.Fatal("compiled before first use")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { _ = r.MatchString("abb") })
	}
	wg.Wait()
	if m := r.FindStringSubmatch("xabbb"); len(m) != 2 || m[1] != "bbb" {
		t.Fatalf("got %q", m)
	}
	if r.String() != `a(b+)` {
		t.Fatalf("String() = %q", r.String())
	}
}

func TestBadPatternPanicsOnUse(t *testing.T) {
	r := New(`(`)
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	r.MatchString("x")
}

func TestAllRecordsInstances(t *testing.T) {
	r := New(`x`)
	for _, got := range All() {
		if got == r {
			return
		}
	}
	t.Fatal("instance not recorded")
}
