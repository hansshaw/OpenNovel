package desktopui

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

// Both the incoming archive and extracted project live here until publication.
// Per-operation OS leases let another process recover a crashed transfer without
// touching a live download/upload. The catalogue lock closes the mkdir/lease gap.
type transferStage struct {
	dir   string
	lease *flock.Flock
}

func (t *transferStage) close() {
	guard, err := transferLease(filepath.Join(filepath.Dir(t.dir), "catalogue.lock"))
	if err != nil {
		t.lease.Close()
		return
	}
	defer guard.Close()
	if err := guard.Lock(); err != nil {
		t.lease.Close()
		return
	}
	t.lease.Close()
	os.RemoveAll(t.dir)
}

func transferSessionsDir(books string) string {
	return filepath.Join(filepath.Dir(books), ".ainovel-transfer-staging")
}

func openTransferStage(ctx context.Context, books string, create bool) (*transferStage, error) {
	private := transferSessionsDir(books)
	if create {
		if err := os.MkdirAll(private, 0700); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(private)
	if !create && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errCopyUnsafeFile
	}
	guard, err := transferLease(filepath.Join(private, "catalogue.lock"))
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	ok, err := guard.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ctx.Err()
	}
	entries, err := os.ReadDir(private)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || len(entry.Name()) != 32 {
			continue
		}
		if _, err := hex.DecodeString(entry.Name()); err != nil {
			continue
		}
		dir := filepath.Join(private, entry.Name())
		stale, err := transferLease(filepath.Join(dir, "active.lock"))
		if err != nil {
			return nil, err
		}
		acquired, err := stale.TryLock()
		stale.Close()
		if err != nil {
			return nil, err
		}
		if acquired {
			if err = os.RemoveAll(dir); err != nil {
				return nil, err
			}
		}
	}
	if !create {
		return nil, nil
	}
	dir := filepath.Join(private, transferID())
	if err = os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	lease, err := transferLease(filepath.Join(dir, "active.lock"))
	if err == nil {
		ok, err = lease.TryLock()
	}
	if err != nil || !ok {
		if lease != nil {
			lease.Close()
		}
		os.RemoveAll(dir)
		if err != nil {
			return nil, err
		}
		return nil, errors.New("迁移暂存目录正被占用")
	}
	return &transferStage{dir, lease}, nil
}

func transferLease(name string) (*flock.Flock, error) {
	if info, err := os.Lstat(name); err == nil && !info.Mode().IsRegular() {
		return nil, errCopyUnsafeFile
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return flock.New(name, flock.SetPermissions(0600)), nil
}
