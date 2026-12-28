package fssrunner

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestHandshake(t *testing.T) {
	h, err := stubRunner(t).Handshake(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := Handshake{FormatVersion: 1, BuildInfo: BuildInfo{Version: "v9.9.9", Commit: "abc1234", Date: "2026-01-02", Channel: "test", OS: "linux", Arch: "amd64"}}
	if h != want {
		t.Fatalf("got %+v", h)
	}
	if !h.Supported(1, 1) || h.Supported(2, 3) || h.Supported(0, 0) {
		t.Fatal("Supported range check is wrong")
	}
}

func TestCallErrorEnvelope(t *testing.T) {
	_, err := stubRunner(t).Check(context.Background(), "stub://fail")
	var ce *CommandError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v", err)
	}
	if ce.Code != CodeConfig || ce.Message != "boom" || ce.HTTPStatus != 403 || ce.ExitCode != 1 || !strings.Contains(ce.Stderr, "Error: boom") {
		t.Fatalf("got %+v", ce)
	}
}

func TestDoctorFailureKeepsResult(t *testing.T) {
	res, err := stubRunner(t).Doctor(context.Background())
	var ce *CommandError
	if !errors.As(err, &ce) || res.AllOK || len(res.Checks) != 1 || res.Checks[0].Detail != "broken" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestTailBuffer(t *testing.T) {
	buf := newTailBuffer(16)
	_, _ = buf.Write([]byte(strings.Repeat("x", 40)))
	_, _ = buf.Write([]byte("Error: end"))
	if got := buf.String(); got != "xxxxxxError: end" || !buf.Truncated() {
		t.Fatalf("tail = %q", got)
	}
}

func TestStderrIsBounded(t *testing.T) {
	r := stubRunner(t)
	r.StderrLimit = 4096
	if _, err := Call[CheckResult](context.Background(), r, "check", "--", "stub://bigstderr"); err != nil {
		t.Fatal(err)
	}
	cmd, stderr := r.command([]string{"check", "--", "stub://bigstderr"})
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	got := stderr.String()
	if len(got) != 4096 || !strings.HasSuffix(got, "Error: tail-marker\n") || !stderr.Truncated() {
		t.Fatalf("len %d, suffix %q", len(got), got[len(got)-30:])
	}
}

func TestCallNotJSON(t *testing.T) {
	_, err := stubRunner(t).Check(context.Background(), "stub://garbage")
	var pe *ProcessError
	if !errors.As(err, &pe) || pe.ExitCode != 1 {
		t.Fatalf("err = %v", err)
	}
}

func TestCallContextCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := stubRunner(t).Check(ctx, "stub://slow")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("cancel did not kill the child")
	}
}

func TestCallArgs(t *testing.T) {
	res, err := stubRunner(t).Check(context.Background(), "stub://args")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"check", "--format=json", "--", "stub://args"}
	if !reflect.DeepEqual(res.Patterns, want) {
		t.Fatalf("args = %q", res.Patterns)
	}
}

func TestQueryArgs(t *testing.T) {
	if got := withFormat([]string{"list-studios", "--db"}); !reflect.DeepEqual(got, []string{"list-studios", "--db", "--format=json"}) {
		t.Errorf("withFormat = %q", got)
	}
	if got := appendList(nil, "tag", []string{"a", "b,c", `d"e`}); !reflect.DeepEqual(got, []string{"--tag=a", `--tag="b,c"`, `--tag="d""e"`}) {
		t.Errorf("appendList = %q", got)
	}
	if got := appendStr(nil, "filter", "-x"); !reflect.DeepEqual(got, []string{"--filter=-x"}) {
		t.Errorf("appendStr = %q", got)
	}
	if dbFlag("") != "--db" || dbFlag("/a b.db") != "--db=/a b.db" {
		t.Error("dbFlag")
	}
}

func TestConfigPath(t *testing.T) {
	res, err := stubRunner(t).ConfigPath(context.Background())
	if err != nil || res.Exists || len(res.Searched) != 2 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestOutcomeOf(t *testing.T) {
	for code, want := range map[int]Outcome{0: OutcomeSuccess, 1: OutcomeFailure, 2: OutcomeRefused, 3: OutcomeInterrupted, 4: OutcomeUnknown, -1: OutcomeUnknown} {
		if got := OutcomeOf(code); got != want {
			t.Errorf("OutcomeOf(%d) = %s", code, got)
		}
	}
}
