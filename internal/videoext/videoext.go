// Package videoext holds the one list of file extensions that fss treats as
// videos.
package videoext

import "strings"

var known = map[string]bool{
	".mp4":  true,
	".mkv":  true,
	".avi":  true,
	".wmv":  true,
	".mov":  true,
	".flv":  true,
	".webm": true,
	".m4v":  true,
	".mpg":  true,
	".mpeg": true,
	".ts":   true,
}

// Is reports whether ext, with its dot and in any case, is a video extension.
func Is(ext string) bool { return known[strings.ToLower(ext)] }
