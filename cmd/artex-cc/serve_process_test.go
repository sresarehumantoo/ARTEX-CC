package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type serveProcess struct {
	cmd    *exec.Cmd
	stderr *lockedBuffer
	done   chan struct{}
}

// TestServeProcess is serve in a process of its own for the tests below.
func TestServeProcess(t *testing.T) {
	args := strings.Fields(os.Getenv("ARTEX_TEST_SERVE_ARGS"))
	if len(args) == 0 {
		t.Skip("run by other tests")
	}
	if args[0] == "init" {
		cmdInit(args[1:])
	} else {
		cmdServe(args[1:])
	}
	os.Exit(0)
}

func serveCommand(pg, args string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestServeProcess$")
	cmd.Env = append(os.Environ(), "ARTEX_PG="+pg, "ARTEX_TEST_SERVE_ARGS="+args)
	return cmd
}

func startServe(t *testing.T, pg, args string) *serveProcess {
	t.Helper()
	p := &serveProcess{cmd: serveCommand(pg, args), stderr: &lockedBuffer{}, done: make(chan struct{})}
	p.cmd.Stderr = p.stderr
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = p.cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		<-p.done
		if t.Failed() {
			t.Log(p.stderr.String())
		}
	})
	return p
}

// logged waits for a line in the server's log and returns its first group.
func (p *serveProcess) logged(t *testing.T, pattern string) string {
	t.Helper()
	re := regexp.MustCompile(pattern)
	for begin := time.Now(); time.Since(begin) < 30*time.Second; time.Sleep(20 * time.Millisecond) {
		if m := re.FindStringSubmatch(p.stderr.String()); m != nil {
			return m[len(m)-1]
		}
	}
	t.Fatalf("serve did not log %q", pattern)
	return ""
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func request(t *testing.T, method, url, body string, header map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("%s %s: %d %s", method, url, res.StatusCode, b)
	}
	return res
}

func TestServeStopsWithOpenStreams(t *testing.T) {
	t.Setenv("ARTEX_MCP_TOKEN", "") // so that serve writes the token file read below
	pg, dir, addr := testPGDSN(t), t.TempDir(), freeAddr(t)
	if out, err := serveCommand(pg, "init --goal streams --data "+dir).CombinedOutput(); err != nil {
		t.Fatalf("init: %v: %s", err, out)
	}
	p := startServe(t, pg, "serve --web --auth --no-plugins --listen "+addr+" --data "+dir)
	setup := p.logged(t, `Setup token: +(\S+)`)
	p.logged(t, "msg=serving|serving addr")
	base := "http://" + addr

	res := request(t, "POST", base+"/api/auth/init", `{"password":"correct horse battery","setup_token":"`+setup+`"}`, nil)
	cookie := map[string]string{"Cookie": res.Cookies()[0].Name + "=" + res.Cookies()[0].Value}
	var conv struct{ ID string }
	if err := json.NewDecoder(request(t, "POST", base+"/api/conversations", `{}`, cookie).Body).Decode(&conv); err != nil {
		t.Fatal(err)
	}
	token, err := os.ReadFile(filepath.Join(dir, mcpTokenFile))
	if err != nil {
		t.Fatal(err)
	}
	mcp := map[string]string{
		"Authorization": "Bearer " + strings.TrimSpace(string(token)),
		"Content-Type":  "application/json",
		"Accept":        "application/json, text/event-stream",
	}
	res = request(t, "POST", base+"/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`, mcp)
	mcp["Mcp-Session-Id"] = res.Header.Get("Mcp-Session-Id")

	for path, header := range map[string]map[string]string{
		"/api/events":      cookie,
		"/api/logs/stream": cookie,
		"/api/conversations/" + conv.ID + "/stream": cookie,
		"/mcp": mcp,
	} {
		defer request(t, "GET", base+path, "", header).Body.Close()
	}

	// A second conversation, larger than the socket buffers, whose reader stalls.
	if err := json.NewDecoder(request(t, "POST", base+"/api/conversations", `{}`, cookie).Body).Decode(&conv); err != nil {
		t.Fatal(err)
	}
	var events strings.Builder
	for i := range 400 {
		b, _ := json.Marshal(map[string]any{"seq": i + 1, "kind": "text", "text": strings.Repeat("x", 60<<10)})
		events.Write(append(b, '\n'))
	}
	files, err := filepath.Glob(filepath.Join(dir, "*", conv.ID))
	if err != nil || len(files) != 1 {
		t.Fatalf("conversation directory: %v %v", files, err)
	}
	if err := os.WriteFile(filepath.Join(files[0], "events.jsonl"), []byte(events.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	stalled := map[string]string{"Cookie": cookie["Cookie"], "Last-Event-ID": "0"}
	defer request(t, "GET", base+"/api/conversations/"+conv.ID+"/stream", "", stalled).Body.Close()

	reply := make(chan string, 1)
	go func() {
		req, _ := http.NewRequest("POST", base+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"capture_command_output","arguments":{"command":"sleep 2; echo finished-$((40+2))"}}}`))
		for k, v := range mcp {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			reply <- err.Error()
			return
		}
		b, _ := io.ReadAll(res.Body)
		reply <- string(b)
	}()
	time.Sleep(time.Second)

	begin := time.Now()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	case <-time.After(40 * time.Second):
		t.Fatal("serve did not stop")
	}
	t.Logf("stopped after %s", time.Since(begin))
	if d := time.Since(begin); d > 10*time.Second {
		t.Errorf("serve stopped after %s", d)
	}
	if code := p.cmd.ProcessState.ExitCode(); code != 0 {
		t.Errorf("exit code %d", code)
	}
	if got := <-reply; !strings.Contains(got, "finished-42") {
		t.Errorf("the tool call that was running got %s", got)
	}
}
