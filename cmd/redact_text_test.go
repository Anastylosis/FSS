package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
)

func TestWriteRootErrorMasksQuery(t *testing.T) {
	inner := &url.Error{Op: "Get", URL: "https://h.example/api/v1/x?token=SECRET&a=1", Err: io.EOF}
	err := withCode(codeError, fmt.Errorf("fetching: %w", inner))
	var buf bytes.Buffer
	writeRootError(&buf, err)
	got := buf.String()
	if strings.Contains(got, "SECRET") || strings.Contains(got, "a=1") {
		t.Errorf("query leaked: %q", got)
	}
	if !strings.HasPrefix(got, "Error: fetching: Get \"https://h.example/api/v1/x?") || !strings.HasSuffix(got, "EOF\n") {
		t.Errorf("path or shape changed: %q", got)
	}
	if !errors.Is(err, io.EOF) || exitCodeOf(err) != exitCodeOf(withCode(codeError, fmt.Errorf("fetching: %w", inner))) {
		t.Error("original error must be unchanged")
	}
}

func TestWriteRootErrorLeavesPlainErrors(t *testing.T) {
	var buf bytes.Buffer
	writeRootError(&buf, errors.New("no URL here: x?y=z"))
	if buf.String() != "Error: no URL here: x?y=z\n" {
		t.Errorf("got %q", buf.String())
	}
}
