package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/api"
)

// claudeLoginOption chooses where web UI sign-ins run: the claude-login
// sidecar ARTEX_CLAUDE_LOGIN_URL names, or a runner in this process. In a
// container without the sidecar no browser can reach claude's loopback
// callback, so sign-in is unavailable there. stop ends a local sign-in.
func claudeLoginOption(dataDir, claudeBin string, accounts *api.ClaudeAccounts, getenv func(string) string) (opt api.Option, stop func(), err error) {
	stop = func() {}
	if raw := getenv("ARTEX_CLAUDE_LOGIN_URL"); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, stop, fmt.Errorf("ARTEX_CLAUDE_LOGIN_URL %q is not an http(s) URL", raw)
		}
		token, err := api.ClaudeLoginToken(dataDir)
		if err != nil {
			return nil, stop, err
		}
		return api.WithClaudeLogins(api.NewClaudeLoginClient(raw, token), api.ClaudeLoginSidecar), stop, nil
	}
	switch {
	case runtime.GOOS == "windows":
		return api.WithClaudeLoginUnavailable(api.ClaudeLoginUnsupported), stop, nil
	case getenv("ARTEX_CONTAINER") == "1":
		return api.WithClaudeLoginUnavailable(api.ClaudeLoginInContainer), stop, nil
	}
	if claudeBin == "" {
		claudeBin = "claude"
	}
	r := api.NewClaudeLoginRunner(accounts, claudeBin, false)
	return api.WithClaudeLogins(r, api.ClaudeLoginLocal), r.Close, nil
}

func cmdClaudeLoginServer(args []string) {
	os.Exit(runClaudeLoginServer(args, os.Getenv, os.Stderr))
}

// runClaudeLoginServer is the claude-login sidecar: it runs web UI sign-ins
// for a serve in another container, which reaches it over the compose
// network with the token in the shared data directory, and relays the
// browser's callback to claude.
func runClaudeLoginServer(args []string, getenv func(string) string, stderr io.Writer) int {
	fs := flag.NewFlagSet("claude-login-server", flag.ContinueOnError)
	f := addClaudeAccountFlags(fs, true)
	listen := fs.String("listen", ":9411", "address to serve the sign-in API on, for serve's ARTEX_CLAUDE_LOGIN_URL")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument: %s\n", fs.Arg(0))
		return 2
	}
	accounts, err := f.open(getenv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	token, err := api.ClaudeLoginToken(*f.dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	runner := api.NewClaudeLoginRunner(accounts, f.bin(getenv), true)
	srv := &http.Server{Addr: *listen, Handler: api.ClaudeLoginHandler(runner, token), ReadHeaderTimeout: 10 * time.Second}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	slog.Info("claude-login serving", "addr", *listen)
	code := 0
	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(stderr, err)
			code = 1
		}
	case <-ctx.Done():
	}
	runner.Close()
	sdCtx, sdCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer sdCancel()
	srv.Shutdown(sdCtx) //nolint:errcheck
	return code
}
