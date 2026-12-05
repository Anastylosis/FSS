package store

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLockFileCtxCancelWhileWaitingAnnounces(t *testing.T) {
	var buf strings.Builder
	var mu sync.Mutex
	origOut, origAfter, origPoll := lockNoticeOut, lockNoticeAfter, lockPollInterval
	lockNoticeOut = lockTestWriter(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) })
	lockNoticeAfter, lockPollInterval = 30*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { lockNoticeOut, lockNoticeAfter, lockPollInterval = origOut, origAfter, origPoll })

	path := filepath.Join(t.TempDir(), "x.lock")
	held, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		l, err := lockFileCtx(ctx, path, "studio-x")
		if err == nil {
			_ = l.Close()
		}
		done <- err
	}()
	time.Sleep(150 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("wait error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lock wait ignored cancellation")
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(buf.String(), "waiting for lock on studio-x (held by another fss)") {
		t.Errorf("no wait notice, got %q", buf.String())
	}
}

func TestLockFileStaleCloseKeepsNewerHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	first, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	if err := first.Close(); err != nil {
		t.Fatalf("second Close = %v, want nil", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if l, err := lockFileCtx(ctx, path, ""); err == nil {
		_ = l.Close()
		t.Fatal("a stale second Close released the newer holder's lock")
	}
}

const lockHelperEnv = "FSS_LOCK_HELPER_PATH"

func TestLockReleasedWhenHolderProcessDies(t *testing.T) {
	if path := os.Getenv(lockHelperEnv); path != "" {
		if _, err := lockFile(path); err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		fmt.Println("locked")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}

	path := filepath.Join(t.TempDir(), "x.lock")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockReleasedWhenHolderProcessDies$")
	cmd.Env = append(os.Environ(), lockHelperEnv+"="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	killed := false
	defer func() {
		if !killed {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("helper said %q, %v", line, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if l, err := lockFileCtx(ctx, path, ""); err == nil {
		_ = l.Close()
		t.Fatal("acquired a lock another process holds")
	}

	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	killed = true

	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	l, err := lockFileCtx(ctx2, path, "")
	if err != nil {
		t.Fatalf("lock not released when its holder died: %v", err)
	}
	_ = l.Close()
}

type lockTestWriter func([]byte) (int, error)

func (w lockTestWriter) Write(p []byte) (int, error) { return w(p) }
