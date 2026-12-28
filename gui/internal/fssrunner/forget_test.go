package fssrunner

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestForgetArgs(t *testing.T) {
	r := stubRunner(t)
	ctx := context.Background()
	cases := []struct {
		o    ForgetOptions
		want string
	}{
		{ForgetOptions{URLs: []string{"stub://args"}}, "forget --db --format=json -- stub://args"},
		{ForgetOptions{URLs: []string{"stub://args", "-x"}, Apply: true, Files: true}, "forget --db --apply --files --format=json -- stub://args -x"},
		{ForgetOptions{DB: "/l/f.db", URLs: []string{"stub://args"}, Apply: true}, "forget --db=/l/f.db --apply --format=json -- stub://args"},
	}
	for _, c := range cases {
		res, err := r.Forget(ctx, c.o)
		if err != nil || len(res.Studios) != 1 || res.Studios[0].URL != c.want {
			t.Errorf("%+v: %+v %v", c.o, res.Studios, err)
		}
	}
}

func TestForgetDryRun(t *testing.T) {
	res, err := stubRunner(t).Forget(context.Background(), ForgetOptions{URLs: []string{"https://target.example.com/zzforget", "https://absent.example.com"}})
	if err != nil || res.Applied || res.Totals.Studios != 1 || res.Studios[1].Status != ForgetNotFound {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestForgetApply(t *testing.T) {
	res, err := stubRunner(t).Forget(context.Background(), ForgetOptions{URLs: []string{"https://target.example.com/zzforget"}, Apply: true})
	if err != nil || !res.Applied || res.Studios[0].Status != ForgetRemoved || res.TrashName() != "20260102T030405Z" {
		t.Fatalf("%+v %v", res, err)
	}
}

// A failed forget still returns what fss filled in.
func TestForgetFailureKeepsResult(t *testing.T) {
	r := stubRunner(t)
	res, err := r.Forget(context.Background(), ForgetOptions{URLs: []string{"https://absent.example.com"}})
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != CodeInvalidArgs || ce.ExitCode != 1 || res.Totals.NotFound != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	res, err = r.Forget(context.Background(), ForgetOptions{All: true, Apply: true})
	if !errors.As(err, &ce) || ce.Code != CodeRefused || ce.Reason != ReasonNotConfirmed || ce.ExitCode != 2 || len(res.Studios) != 2 || res.Database == nil {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestForgetTooLong(t *testing.T) {
	r := stubRunner(t)
	r.CommandLineLimit = 200
	urls := make([]string, 20)
	for i := range urls {
		urls[i] = "https://example.com/studio/" + strings.Repeat("x", 10)
	}
	if _, err := r.Forget(context.Background(), ForgetOptions{URLs: urls}); !errors.Is(err, ErrCommandLineTooLong) {
		t.Fatal(err)
	}
}

func TestRestore(t *testing.T) {
	r := stubRunner(t)
	ctx := context.Background()
	if _, err := r.Restore(ctx, "", "", true); !errors.Is(err, ErrNoTrashName) {
		t.Fatalf("an apply without a name: %v", err)
	}
	res, err := r.Restore(ctx, "", "20260102T030405Z", true)
	if err != nil || res.Restore == nil || res.Restore.Chosen != "20260102T030405Z" || res.Restore.Studios[0].Status != ForgetRestored {
		t.Fatalf("%+v %v", res, err)
	}
	res, err = r.Restore(ctx, "", "skipped", true)
	if err != nil || res.Restore.Studios[0].Status != ForgetSkipped || res.Restore.Studios[0].Reason == "" {
		t.Fatalf("a skip is not a failure: %+v %v", res, err)
	}
}

func TestTrashName(t *testing.T) {
	for in, want := range map[string]string{
		"": "",
		"/home/me/.local/share/fss/forgotten/20261206T101500Z":       "20261206T101500Z",
		`C:\Users\me\AppData\Local\fss\forgotten\20261206T101500Z-2`: "20261206T101500Z-2",
	} {
		if got := (ForgetResult{Trash: in}).TrashName(); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
