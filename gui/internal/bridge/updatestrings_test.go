package bridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// UpdateFss reads fss's English output. These tests pin the wording against
// the fss in this tree, so changing it fails here instead of in the app.

func TestUpdateFssReadsARealFailedCheck(t *testing.T) {
	// The test environment has no network, so a real fss fails its release
	// check the way it does for an offline user.
	e := newRealEnv(t)
	_, err := e.svc.UpdateFss(context.Background())
	be := MapError(err)
	if be == nil || be.Code != "update_failed" || !strings.Contains(be.Message, "Could not reach GitHub") {
		t.Fatalf("a failed release check was not recognised: %+v", be)
	}
	if !strings.Contains(be.Detail, "checking for updates") {
		t.Fatalf("fss no longer says \"checking for updates\": %q", be.Detail)
	}
}

func TestUpdateFssStringsExistInTheFssSource(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var src strings.Builder
	files, _ := filepath.Glob(filepath.Join(root, "cmd", "*.go"))
	files = append(files, filepath.Join(root, "internal", "selfupdate", "update.go"))
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Skipf("fss tree not present: %v", err)
		}
		src.Write(b)
	}
	// One entry per phrase parseUpdateOutput or updateFailure matches on.
	for _, want := range []string{
		"You are running the latest version.",
		"Install it with:",
		"update it with:",
		"installed by %s (",
		"  installed %s",
		"development build",
		"is newer than the latest release",
		"checking for updates",
		"cannot write to",
	} {
		if !strings.Contains(src.String(), want) {
			t.Errorf("fss no longer contains %q, which UpdateFss reads", want)
		}
	}
}
