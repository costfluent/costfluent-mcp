package login

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A lock that cannot be taken fails at once with an error naming the lock and keeping the file
// system's cause, rather than waiting or signing in without it, so the user sees which file to fix.
func TestLockFileFailsWhenTheLockCannotBeCreated(t *testing.T) {
	for _, tc := range []struct {
		name string
		// path returns the lock's path under dir, after arranging what stops it.
		path   func(t *testing.T, dir string) string
		reason string
	}{
		{
			name: "a file where its folder should be",
			path: func(t *testing.T, dir string) string {
				blocker := filepath.Join(dir, "costfluent")
				if err := os.WriteFile(blocker, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(blocker, "nested", "credentials.json"+lockSuffix)
			},
			reason: "creating the folder of the sign-in lock",
		},
		{
			name: "a folder where the lock file should be",
			path: func(t *testing.T, dir string) string {
				path := filepath.Join(dir, "credentials.json"+lockSuffix)
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
				return path
			},
			reason: "opening the sign-in lock",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := tc.path(t, t.TempDir())
			unlock, err := lockFile(context.Background(), path)
			if err == nil {
				unlock()
				t.Fatal("took a lock that cannot be created")
			}
			if !strings.Contains(err.Error(), tc.reason) || !strings.Contains(err.Error(), path) {
				t.Errorf("error %q does not say %q of %s", err, tc.reason, path)
			}
			var pathErr *fs.PathError
			if !errors.As(err, &pathErr) {
				t.Errorf("error %q lost the file system's cause", err)
			}
		})
	}
}
