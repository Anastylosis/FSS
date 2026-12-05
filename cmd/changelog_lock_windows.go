//go:build windows

package cmd

import (
	"context"
	"fmt"

	"github.com/Anastylosis/FSS/internal/store"
)

func lockChangelog(path string) (func(), error) {
	l, err := store.LockFile(context.Background(), path, "")
	if err != nil {
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	return func() { _ = l.Close() }, nil
}
