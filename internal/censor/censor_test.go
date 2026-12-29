package censor

import "testing"

func TestMasked(t *testing.T) {
	for s, want := range map[string]bool{
		"****** Party": true, "Garden P****": true, "step-***den": true, "Ga**en Party": true,
		"Garden Party": false, "**Garden** Party": false, "Garden * Party": false, "": false,
	} {
		if Masked(s) != want {
			t.Errorf("Masked(%q) = %v, want %v", s, !want, want)
		}
	}
}
