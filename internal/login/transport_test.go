package login

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder answers every request itself with 204 and records its URL and Authorization header,
// standing in for the network below the session's transport.
type recorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.seen = append(r.seen, req.URL.String()+" "+req.Header.Get("Authorization"))
	r.mu.Unlock()
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Request: req}, nil
}

// recordedClient is SessionClient over a recorder.
func recordedClient(session *Session, resource string) (*http.Client, *recorder) {
	hc := SessionClient(session, resource)
	rec := &recorder{}
	hc.Transport.(*sessionTransport).base = rec
	return hc, rec
}

func get(t *testing.T, hc *http.Client, url string) error {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := hc.Do(req)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// The stdio server outlives an access token, so each request carries the session's token as it is
// then: the stored one while it lives, a refreshed one after it expired.
func TestSessionClientSetsTheCurrentAccessTokenOnEachRequest(t *testing.T) {
	s := newAuthServer(t)
	now := clock
	session, _ := s.session(t, &now)
	cred, err := s.flow(io.Discard).Login(context.Background(), s.api.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Stores.Save(context.Background(), cred, false); err != nil {
		t.Fatal(err)
	}
	hc, rec := recordedClient(session, s.api.URL)

	if err := get(t, hc, s.api.URL+"/v1/me"); err != nil {
		t.Fatal(err)
	}
	now = clock.Add(2 * time.Hour)
	if err := get(t, hc, s.api.URL+"/v1/workspaces"); err != nil {
		t.Fatal(err)
	}

	want := []string{s.api.URL + "/v1/me Bearer cf_oat_1", s.api.URL + "/v1/workspaces Bearer cf_oat_2"}
	if strings.Join(rec.seen, "|") != strings.Join(want, "|") {
		t.Fatalf("requests %q; want %q, the stored token, then the refreshed one", rec.seen, want)
	}
}

// A request to another origin, such as a redirect to another host, goes without the token, and so
// does one to the API's host under another scheme.
func TestSessionClientSendsTheTokenOnlyToTheAPI(t *testing.T) {
	now := clock
	session, _ := (&authServer{}).session(t, &now)
	const api = "https://api.costfluent.com"
	if _, err := session.Stores.Save(context.Background(), credentialFor(api), false); err != nil {
		t.Fatal(err)
	}
	hc, rec := recordedClient(session, api)

	for _, url := range []string{"https://elsewhere.example/v1/me", "http://api.costfluent.com/v1/me", "https://api.costfluent.com:8443/v1/me", api + "/v1/me"} {
		if err := get(t, hc, url); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"https://elsewhere.example/v1/me ", "http://api.costfluent.com/v1/me ", "https://api.costfluent.com:8443/v1/me ", api + "/v1/me Bearer cf_oat_a"}
	if strings.Join(rec.seen, "|") != strings.Join(want, "|") {
		t.Fatalf("requests %q; want %q", rec.seen, want)
	}
}

// Without a sign-in, or with one the server refused, the request fails before it is sent, and the
// error names costfluent login, so an assistant's log says how to recover.
func TestSessionClientFailsARequestItHasNoTokenFor(t *testing.T) {
	s := newAuthServer(t)
	now := clock
	session, _ := s.session(t, &now)
	hc, rec := recordedClient(session, s.api.URL)

	err := get(t, hc, s.api.URL+"/v1/me")
	if !errors.Is(err, ErrNotSignedIn) || !strings.Contains(err.Error(), "not signed in to "+s.api.URL) || !strings.Contains(err.Error(), "run costfluent login") {
		t.Fatalf("no sign-in: %v", err)
	}

	cred := credentialFor(s.api.URL)
	cred.TokenEndpoint = s.as.URL + "/api/oauth/token"
	cred.ExpiresAt = clock.Add(-time.Minute)
	if _, err := session.Stores.Save(context.Background(), cred, false); err != nil {
		t.Fatal(err)
	}
	err = get(t, hc, s.api.URL+"/v1/me")
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "run costfluent login to sign in again") {
		t.Fatalf("a refused sign-in: %v", err)
	}
	if len(rec.seen) != 0 {
		t.Errorf("sent %q without a token", rec.seen)
	}
}

func TestSignInErrorKeepsOtherErrors(t *testing.T) {
	other := errors.New("connection refused")
	if got := SignInError(other, "https://api.costfluent.com"); !errors.Is(got, other) || got.Error() != other.Error() {
		t.Errorf("SignInError(other) = %v", got)
	}
	detailed := SignInError(fmt.Errorf("%w (%w)", ErrNotSignedIn, errNoSecretService), "https://api.costfluent.com")
	if !strings.Contains(detailed.Error(), "run costfluent login") || !strings.HasSuffix(detailed.Error(), errNoSecretService.Error()+")") {
		t.Errorf("a credential store that could not be read: %v", detailed)
	}
}
