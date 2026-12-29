package identify

import (
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/videoprobe"
)

// TestIdentifyDocProbeTimeout fails when docs/identify.md quotes an ffprobe
// timeout that differs from videoprobe.Timeout.
func TestIdentifyDocProbeTimeout(t *testing.T) {
	b, err := os.ReadFile("../docs/identify.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`giving up after (\d+) seconds`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal(`docs/identify.md no longer contains "giving up after <N> seconds"; update this test with the doc`)
	}
	if n, _ := strconv.Atoi(m[1]); time.Duration(n)*time.Second != videoprobe.Timeout {
		t.Errorf("docs/identify.md says ffprobe gives up after %d seconds; videoprobe.Timeout is %v. Update the number in docs/identify.md", n, videoprobe.Timeout)
	}
}

// TestIdentifyDocSharedFileMode fails when docs/identify.md quotes a sidecar
// file mode that differs from sharedFileMode.
func TestIdentifyDocSharedFileMode(t *testing.T) {
	b, err := os.ReadFile("../docs/identify.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("written atomically with mode `(0[0-7]+)`").FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal(`docs/identify.md no longer contains "written atomically with mode <octal>"; update this test with the doc`)
	}
	n, err := strconv.ParseUint(m[1], 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	if fs.FileMode(n) != sharedFileMode {
		t.Errorf("docs/identify.md says sidecars are written with mode %s; sharedFileMode is %#o. Update the number in docs/identify.md", m[1], sharedFileMode)
	}
}
