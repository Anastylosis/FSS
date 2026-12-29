// Package censor recognises text a store has masked with asterisks.
package censor

import "regexp"

var maskedRe = regexp.MustCompile(`\*{3,}|\pL\*\*\pL`)

// Masked reports whether s looks censored, such as "****** Party" or "Ga**en".
func Masked(s string) bool { return maskedRe.MatchString(s) }
