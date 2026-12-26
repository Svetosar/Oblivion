// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

// Package filelock provides advisory cross-process read/write file locks
// used to coordinate live backups with media file deletions.
package filelock

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// RLock acquires a shared lock on path, blocking until acquired or ctx is cancelled.
func RLock(ctx context.Context, path string) (func(), error) {
	return lock(ctx, path, syscall.LOCK_SH)
}

// Lock acquires an exclusive lock on path, blocking until acquired or ctx is cancelled.
func Lock(ctx context.Context, path string) (func(), error) {
	return lock(ctx, path, syscall.LOCK_EX)
}

func lock(ctx context.Context, path string, mode int) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}
