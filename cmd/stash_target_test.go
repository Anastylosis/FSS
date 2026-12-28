package cmd

import stash "github.com/Anastylosis/stash-go"

// ts converts a stash.Scene the way the Stash target does.
func ts(s stash.Scene) targetScene { return fromStashScene(&s) }

func tgt(c *stash.Client) pushTarget { return newStashTarget(c, "") }
