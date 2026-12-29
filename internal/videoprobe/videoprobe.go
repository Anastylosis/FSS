// Package videoprobe asks ffprobe about video files.
package videoprobe

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Timeout is how long a probe may take: a hung network share must not stall a run.
const Timeout = 30 * time.Second

// Duration returns the file's duration in seconds via ffprobe, or 0 if
// ffprobe is not installed or fails. Best-effort: matching still works without
// duration, it just can't disambiguate same-title scenes. The timeout keeps a
// hung network share from stalling the run.
func Duration(ctx context.Context, path string) float64 {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		"--", path,
	).Output()
	if err != nil {
		return 0
	}
	dur, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0
	}
	return dur
}
