// Command costfluent-mcp serves Costfluent cost data to an AI assistant over the Model Context
// Protocol on stdin and stdout, with the read tools its API token's capabilities allow.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/costfluent/costfluent-mcp/internal/config"
	"github.com/costfluent/costfluent-mcp/internal/costfluent"
	"github.com/costfluent/costfluent-mcp/internal/login"
	"github.com/costfluent/costfluent-mcp/internal/server"
)

// version is set at release by -ldflags "-X main.version=...".
var version = "dev"

// apiAttemptTimeout bounds each attempt at an API call; a variable only so tests can shorten it.
var apiAttemptTimeout = server.APIAttemptTimeout

// maxRetryAfter is the longest wait the API asks for that a call waits out before sending again. It
// sits under the 30 seconds the API asks for with every 503 and 504, so those go straight back to the
// assistant: the 503 that ends a read the API gave up on after 90 seconds returns after one attempt,
// with the API's advice to narrow the read. That holds only while the Retry-After the API sends when
// a request times out stays above this cap; at or under it, the read the API gave up on would be
// sent again. Rate limits are waited out for up to 29 seconds in all, and the one whose wait would
// pass that goes back with its wait; only a failure that names no wait, such as a bare 5xx from a
// proxy in front of the API, still gets the SDK's backoff. A bound on the whole call, as the hosted
// server has, cannot tell those waits from the 503's and would end an honest read after a
// rate-limit wait with the advice to narrow it.
const maxRetryAfter = 29 * time.Second

// newSession is the sign-in the server uses when COSTFLUENT_API_TOKEN is unset: the one costfluent
// login keeps. A variable so the tests keep the developer's own sign-in out.
var newSession = login.NewSession

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// stdout carries the protocol, so everything the server says for itself goes to stderr, which
	// MCP clients keep as the server's log.
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(ctx, os.Getenv, logger, &mcp.StdioTransport{}); err != nil {
		logger.Error("costfluent-mcp stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, getenv func(string) string, logger *slog.Logger, transport mcp.Transport) error {
	auth, baseURL, credential, err := credentials(ctx, getenv)
	if err != nil {
		return err
	}
	client := costfluent.NewClient(
		auth,
		costfluent.WithBaseURL(baseURL),
		costfluent.WithUserAgent("costfluent-mcp/"+version),
		costfluent.WithTimeout(apiAttemptTimeout),
		costfluent.WithMaxRetryAfter(maxRetryAfter),
	)
	srv, me, err := server.New(ctx, client, version)
	if err != nil {
		return err
	}
	workspace := ""
	if me.WorkspaceID != nil {
		workspace = *me.WorkspaceID
	}
	logger.Info("serving",
		"version", version, "api", baseURL, "credential", credential, "token_name", me.TokenName, "token_type", me.TokenType,
		"workspace", workspace, "tools", strings.Join(server.ToolNames(me), ","))
	// A client closing stdin and a signal both end the session; neither is a failure.
	if err := srv.Run(ctx, transport); err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// credentials is how the server's requests authenticate, the API they go to, and which credential
// that is for the log: COSTFLUENT_API_TOKEN when set, else the sign-in costfluent login kept for the
// API, whose access token each request reads as it is then, since the server outlives it. A missing
// or refused sign-in stops the start, as a missing token does, rather than the assistant's first call.
func credentials(ctx context.Context, getenv func(string) string) (costfluent.Option, string, string, error) {
	if token := strings.TrimSpace(getenv(config.EnvAPIToken)); token != "" && !unexpanded(token) {
		cfg, err := config.Load(getenv)
		return costfluent.WithAPIKey(cfg.APIToken), cfg.BaseURL, "token", err
	}
	baseURL, err := config.BaseURL(getenv)
	if err != nil {
		return nil, "", "", err
	}
	session := newSession(getenv)
	if _, err := session.AccessToken(ctx, baseURL); err != nil {
		return nil, "", "", login.SignInError(err, baseURL)
	}
	return costfluent.WithHTTPClient(login.SessionClient(session, baseURL)), baseURL, "sign-in", nil
}

// unexpanded reports whether token is a reference a client passed on as written, such as
// ${COSTFLUENT_API_TOKEN} from an entry costfluent mcp install wrote, which a client started without
// the variable leaves unexpanded. No API token has that form, so it counts as no token.
func unexpanded(token string) bool {
	return strings.HasPrefix(token, "${") && strings.HasSuffix(token, "}")
}
