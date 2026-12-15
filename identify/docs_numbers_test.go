package identify

import (
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// TestIdentifyDocProbeTimeout fails when docs/identify.md quotes an ffprobe
// timeout that differs from probeTimeout.
func TestIdentifyDocProbeTimeout(t *testing.T) {
	b, err := os.ReadFile("../docs/identify.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`giving up after (\d+) seconds`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal(`docs/identify.md no longer contains "giving up after <N> seconds"; update this test with the doc`)
	}
	if n, _ := strconv.Atoi(m[1]); time.Duration(n)*time.Second != probeTimeout {
		t.Errorf("docs/identify.md says ffprobe gives up after %d seconds; probeTimeout is %v. Update the number in docs/identify.md", n, probeTimeout)
	}
}
