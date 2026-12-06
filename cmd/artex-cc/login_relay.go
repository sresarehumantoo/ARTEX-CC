package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// loginCallbackRelay lets a browser outside a container finish claude auth
// login through its localhost callback. claude listens on 127.0.0.1 only, on a
// port the kernel picks, so the relay learns the port from the authorize URL
// claude hands to BROWSER and forwards connections to the container's own
// addresses on that port to claude's listener. It copies bytes without reading
// them, so the authorization code goes from the browser to claude unseen.
type loginCallbackRelay struct {
	dir     string
	browser string
	done    chan struct{}

	mu        sync.Mutex
	listeners []net.Listener
}

func newLoginCallbackRelay() (*loginCallbackRelay, error) {
	dir, err := os.MkdirTemp("", "artex-login-")
	if err != nil {
		return nil, err
	}
	browser := filepath.Join(dir, "browser")
	script := "#!/bin/sh\nprintf '%s\\n' \"$1\" > '" + filepath.Join(dir, "url") + "'\n"
	if err := os.WriteFile(browser, []byte(script), 0o700); err != nil {
		os.RemoveAll(dir) //nolint:errcheck
		return nil, err
	}
	return &loginCallbackRelay{dir: dir, browser: browser, done: make(chan struct{})}, nil
}

// watch waits for claude to open the authorize URL, prints it and starts
// relaying its callback port, until close.
func (r *loginCallbackRelay) watch(stderr io.Writer) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-r.done:
			return
		case <-tick.C:
		}
		raw, err := os.ReadFile(filepath.Join(r.dir, "url"))
		if err != nil || !strings.HasSuffix(string(raw), "\n") {
			continue
		}
		authorize := strings.TrimSpace(string(raw))
		port, err := callbackPort(authorize)
		if err != nil {
			fmt.Fprintf(stderr, "\ncallback relay: %v; paste the code instead\n", err)
			return
		}
		if err := r.listen(port); err != nil {
			fmt.Fprintf(stderr, "\ncallback relay: %v; paste the code instead\n", err)
			return
		}
		fmt.Fprintf(stderr, "\nOpen this address in a browser on the Docker host (or through ssh -L %d:127.0.0.1:%d to it); the sign-in returns to claude by itself:\n%s\n\n", port, port, authorize)
		return
	}
}

func callbackPort(authorize string) (int, error) {
	u, err := url.Parse(authorize)
	if err != nil {
		return 0, fmt.Errorf("unreadable sign-in address: %w", err)
	}
	redirect, err := url.Parse(u.Query().Get("redirect_uri"))
	if err != nil || (redirect.Hostname() != "localhost" && redirect.Hostname() != "127.0.0.1") {
		return 0, errors.New("the sign-in address has no localhost callback")
	}
	port, err := strconv.Atoi(redirect.Port())
	if err != nil || port <= 0 || port > 65535 {
		return 0, errors.New("the sign-in address has no callback port")
	}
	return port, nil
}

func (r *loginCallbackRelay) listen(port int) error {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() || ipnet.IP.IsLinkLocalUnicast() {
			continue
		}
		ln, err := net.Listen("tcp", net.JoinHostPort(ipnet.IP.String(), strconv.Itoa(port)))
		if err != nil {
			continue
		}
		r.listeners = append(r.listeners, ln)
		go relayAccept(ln, port)
	}
	if len(r.listeners) == 0 {
		return fmt.Errorf("could not listen on port %d of any address but loopback", port)
	}
	return nil
}

func relayAccept(ln net.Listener, port int) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			up, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 5*time.Second)
			if err != nil {
				return
			}
			defer up.Close()
			go func() {
				io.Copy(up, c)                 //nolint:errcheck
				up.(*net.TCPConn).CloseWrite() //nolint:errcheck
			}()
			io.Copy(c, up) //nolint:errcheck
		}()
	}
}

func (r *loginCallbackRelay) close() {
	close(r.done)
	r.mu.Lock()
	for _, ln := range r.listeners {
		ln.Close() //nolint:errcheck
	}
	r.listeners = nil
	r.mu.Unlock()
	os.RemoveAll(r.dir) //nolint:errcheck
}
