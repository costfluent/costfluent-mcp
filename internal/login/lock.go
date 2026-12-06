package login

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// lockSuffix names the lock file beside a sign-in file: credentials.json.lock.
const lockSuffix = ".lock"

// lockPoll is how often a lock another process holds is tried again.
const lockPoll = 50 * time.Millisecond

// lockFile takes an exclusive lock on the file at path, creating it and its directory, and waits
// while another process holds it until ctx ends. The lock ends with the returned unlock, or with
// the process, as a killed one's does, so none outlives its holder.
func lockFile(ctx context.Context, path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("creating the folder of the sign-in lock %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // the lock beside the sign-in file, whose path the user's configuration directory gives
	if err != nil {
		return nil, fmt.Errorf("opening the sign-in lock %s: %w", path, err)
	}
	for {
		locked, err := tryLock(f)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("locking the sign-in lock %s: %w", path, err)
		}
		if locked {
			return func() {
				_ = unlock(f)
				_ = f.Close()
			}, nil
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("waiting for the sign-in lock %s, which another costfluent process holds: %w", path, ctx.Err())
		case <-time.After(lockPoll):
		}
	}
}
