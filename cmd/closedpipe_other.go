//go:build !windows

package cmd

func isClosedPipeOS(error) bool { return false }
