package login

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/costfluent/costfluent-mcp/internal/config"
)

// NewSession is the sign-in costfluent login keeps, as every process reads it: the operating
// system's credential store, the file in the configuration directory, and the system's clock. A
// machine without a configuration directory leaves the file's path empty, and the file store then
// says so.
func NewSession(getenv func(string) string) *Session {
	path, _ := FilePath(getenv, os.UserConfigDir)
	return &Session{
		Stores: &Stores{Keyring: KeyringStore{Keyring: SystemKeyring{}}, File: FileStore{Path: path}},
		HTTP:   NewHTTPClient(),
		Now:    time.Now,
	}
}

// SessionClient is an HTTP client whose every request to resource, the API's base URL, carries the
// session's access token as it is then, refreshed once it expired. The stdio MCP server runs for
// hours and an access token lives for one, so the token is read per request, not once at start. A
// request to any other origin, as a redirect to another host, goes without it.
func SessionClient(session *Session, resource string) *http.Client {
	return &http.Client{Transport: &sessionTransport{session: session, resource: resource, base: http.DefaultTransport}}
}

type sessionTransport struct {
	session  *Session
	resource string
	base     http.RoundTripper
}

func (t *sessionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !sameOrigin(req.URL, t.resource) {
		return t.base.RoundTrip(req)
	}
	token, err := t.session.AccessToken(req.Context(), t.resource)
	if err != nil {
		// A RoundTripper closes the body of a request it does not send.
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, SignInError(err, t.resource)
	}
	signed := req.Clone(req.Context())
	signed.Header.Set("Authorization", "Bearer "+token)
	return t.base.RoundTrip(signed)
}

// sameOrigin reports whether u has the scheme and host of resource.
func sameOrigin(u *url.URL, resource string) bool {
	r, err := url.Parse(resource)
	return err == nil && strings.EqualFold(u.Scheme, r.Scheme) && strings.EqualFold(u.Host, r.Host)
}

// SignInError says what a failed AccessToken for resource needs from the person: a sign-in, or a
// new one after the server refused the stored one. Any other error, such as an unreachable server,
// is returned as it is.
func SignInError(err error, resource string) error {
	switch {
	case errors.Is(err, ErrNotSignedIn):
		msg := fmt.Sprintf("%s is not set and you are not signed in to %s: run costfluent login, or create an API token under "+
			"Settings, API tokens, and set it in the environment the MCP server or the costfluent command runs in", config.EnvAPIToken, resource)
		// A credential store that could not be read says why, after the not signed in it wraps.
		if detail, ok := strings.CutPrefix(err.Error(), ErrNotSignedIn.Error()+" "); ok {
			msg += " " + detail
		}
		return &signInError{msg: msg, err: err}
	case errors.Is(err, ErrRefused):
		return fmt.Errorf("%w; run costfluent login to sign in again", err)
	}
	return err
}

// signInError is a message for the person that still matches the error it explains.
type signInError struct {
	msg string
	err error
}

func (e *signInError) Error() string { return e.msg }
func (e *signInError) Unwrap() error { return e.err }
