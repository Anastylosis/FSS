//go:build !windows

package cmd

import (
	"context"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestInterruptContextAnnouncesAbortOnce(t *testing.T) {
	var buf syncBuffer
	ctx, stop := interruptContext(context.Background(), &buf, syscall.SIGUSR2)
	defer stop()
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGUSR2); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("first signal did not cancel")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(buf.String(), "Ctrl+C again") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Count(buf.String(), "Ctrl+C again") != 1 {
		t.Errorf("stderr = %q", buf.String())
	}
}

func TestInterruptContextStaysQuietOnNormalExit(t *testing.T) {
	var buf syncBuffer
	_, stop := interruptContext(context.Background(), &buf, syscall.SIGUSR2)
	stop()
	time.Sleep(50 * time.Millisecond)
	if buf.String() != "" {
		t.Errorf("stderr = %q", buf.String())
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
