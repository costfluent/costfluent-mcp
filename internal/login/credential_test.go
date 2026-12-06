package login

import (
	"context"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fileSession is a session over a credentials file alone, as on a machine without a credential
// store, which two processes signed in to the same API share.
func (s *authServer) fileSession(path string, now func() time.Time) *Session {
	k := newFakeKeyring()
	k.err = errNoSecretService
	return &Session{
		Stores: &Stores{Keyring: KeyringStore{Keyring: k}, File: FileStore{Path: path}},
		HTTP:   NewHTTPClient(),
		Now:    now,
	}
}

// Two sessions on one store, as the MCP server and a costfluent command run beside each other,
// whose access token has expired: one refreshes, and the other waits for it and takes the token it
// kept, rather than spending the refresh token a second time, which the server answers by ending
// the sign-in once its grace has passed.
func TestTwoSessionsOnOneStoreRefreshOnce(t *testing.T) {
	s := newAuthServer(t)
	// Each token answer waits, so both sessions read the expired token before either keeps a new one.
	s.tokenEdit = func(map[string]any) { time.Sleep(200 * time.Millisecond) }
	path := filepath.Join(t.TempDir(), "credentials.json")
	signIn := s.fileSession(path, func() time.Time { return clock })
	cred, err := s.flow(io.Discard).Login(context.Background(), s.api.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := signIn.Stores.File.Save(context.Background(), cred); err != nil {
		t.Fatal(err)
	}

	later := func() time.Time { return clock.Add(2 * time.Hour) }
	sessions := []*Session{s.fileSession(path, later), s.fileSession(path, later)}
	tokens := make([]string, len(sessions))
	errs := make([]error, len(sessions))
	var wg sync.WaitGroup
	for i, session := range sessions {
		wg.Go(func() { tokens[i], errs[i] = session.AccessToken(context.Background(), s.api.URL) })
	}
	wg.Wait()

	for i := range sessions {
		if errs[i] != nil || tokens[i] != "cf_oat_2" {
			t.Errorf("session %d: %q, %v; want the one refreshed token", i, tokens[i], errs[i])
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if refreshes := len(s.tokenForms) - 1; refreshes != 1 {
		t.Errorf("%d refreshes, want 1", refreshes)
	}
}

// A session that waited for the lock judges the token another process kept by the time it took
// the lock, not the time it started waiting, so it does not hand out a token that has since expired.
func TestSessionJudgesTheTokenByTheTimeItTookTheLock(t *testing.T) {
	s := newAuthServer(t)
	path := filepath.Join(t.TempDir(), "credentials.json")
	cred, err := s.flow(io.Discard).Login(context.Background(), s.api.URL)
	if err != nil {
		t.Fatal(err)
	}
	cred.ExpiresAt = clock.Add(-time.Minute)
	if err := s.fileSession(path, nil).Stores.File.Save(context.Background(), cred); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockFile(context.Background(), path+lockSuffix)
	if err != nil {
		t.Fatal(err)
	}

	// While this session waits, another keeps a token that lives ten minutes past the wait's start,
	// and the clock moves past that before the lock is released.
	var mu sync.Mutex
	now := clock
	session := s.fileSession(path, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	done := make(chan string, 1)
	go func() {
		token, err := session.AccessToken(context.Background(), s.api.URL)
		if err != nil {
			token = err.Error()
		}
		done <- token
	}()
	time.Sleep(3 * lockPoll)
	kept := *cred
	kept.AccessToken, kept.ExpiresAt = "cf_oat_kept", clock.Add(10*time.Minute)
	if err := session.Stores.File.Save(context.Background(), &kept); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	now = clock.Add(20 * time.Minute)
	mu.Unlock()
	unlock()

	if token := <-done; token != "cf_oat_2" {
		t.Fatalf("token %q; want a refresh, since the kept token expired while the session waited", token)
	}
}

// A session whose store's file has no directory yet, as before the first sign-in kept one, still
// refreshes: the lock beside the file creates the directory it needs.
func TestSessionLocksBesideAFileWhoseDirectoryIsMissing(t *testing.T) {
	s := newAuthServer(t)
	now := clock
	session, _ := s.session(t, &now)
	session.Stores.File = FileStore{Path: filepath.Join(t.TempDir(), "missing", "credentials.json")}
	cred, err := s.flow(io.Discard).Login(context.Background(), s.api.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Stores.Save(context.Background(), cred, false); err != nil {
		t.Fatal(err)
	}
	now = clock.Add(2 * time.Hour)
	if token, err := session.AccessToken(context.Background(), s.api.URL); err != nil || token != "cf_oat_2" {
		t.Fatalf("token %q, %v", token, err)
	}
}

// A session waiting for another's lock stops with its context, so a server told to stop does not
// hang behind a command that holds the lock.
func TestSessionWaitingForTheLockStopsWithItsContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	unlock, err := lockFile(context.Background(), path+lockSuffix)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := lockFile(ctx, path+lockSuffix); err == nil {
		t.Fatal("took a lock another holds")
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Errorf("waited %s for a cancelled context", waited)
	}
}
