package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// restartClaude logs its arguments and every message it reads, and answers
// each with a turn. A message with "slow" in it waits for the file go before
// its turn ends, and one with "gap" pauses before its turn starts.
const restartClaude = `echo "$@" >> "$dir/args"
while read -r line; do
  printf '%s\n' "$line" >> "$dir/received"
  case "$line" in *gap*) sleep 1;; esac
  echo '{"type":"system","subtype":"init","model":"claude-opus-5-5","session_id":"sess-1"}'
  case "$line" in *slow*) while [ ! -f "$dir/go" ]; do sleep 0.02; done;; esac
  echo '{"type":"result","subtype":"success","is_error":false,"stop_reason":"end_turn","terminal_reason":"completed","session_id":"sess-1"}'
done
`

type restartHarness struct {
	t     *testing.T
	r     *Runner
	store *ChatStore
	rel   *releaseRecorder
	srv   *httptest.Server
	dir   string
}

func newRestartHarness(t *testing.T) *restartHarness {
	t.Helper()
	dir := t.TempDir()
	r, _, rel := newHealthRunner(t, "dir='"+dir+"'\n"+restartClaude)
	a := New(&mockStore{}, nil, 1, 1, WithDataDir(t.TempDir()), WithRunner(r))
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(r.KillAll)
	return &restartHarness{t, r, a.chat, rel, srv, dir}
}

func (h *restartHarness) create(model string) string {
	h.t.Helper()
	c, err := h.store.Create(CreateConversationRequest{Model: model})
	if err != nil {
		h.t.Fatal(err)
	}
	return c.ID
}

func (h *restartHarness) send(id, text string) int {
	resp, err := http.Post(h.srv.URL+"/api/conversations/"+id+"/messages", "application/json", strings.NewReader(`{"message":"`+text+`"}`))
	if err != nil {
		h.t.Error(err)
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

func (h *restartHarness) pick(id, model string) {
	h.t.Helper()
	if resp, body := doJSON(h.t, "PATCH", h.srv.URL+"/api/conversations/"+id, map[string]string{"model": model}); resp.StatusCode != http.StatusOK {
		h.t.Fatalf("pick: %d %s", resp.StatusCode, body)
	}
}

func (h *restartHarness) file(name string) string {
	b, _ := os.ReadFile(filepath.Join(h.dir, name))
	return string(b)
}

// starts lists the model and, for a resumed session, "+resume" of each start.
func (h *restartHarness) starts() string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(h.file("args")), "\n") {
		// The system prompt puts more lines in the arguments.
		_, rest, ok := strings.Cut(l, "--model ")
		if !ok {
			continue
		}
		s, _, _ := strings.Cut(rest, " ")
		if strings.Contains(l, "--resume sess-1") {
			s += "+resume"
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

func (h *restartHarness) results(id string) int {
	evs, _ := h.store.Events(id, 0)
	n := 0
	for _, e := range evs {
		if e.Kind == ChatKindResult {
			n++
		}
	}
	return n
}

func (h *restartHarness) waitIdle(id string, results int) {
	h.t.Helper()
	waitFor(h.t, func() bool {
		c, _ := h.store.Get(id)
		return c.Status == ChatStatusIdle && h.results(id) == results
	})
}

func (h *restartHarness) userTexts(id string) string {
	evs, _ := h.store.Events(id, 0)
	var out []string
	for _, e := range evs {
		if e.Kind == ChatKindUser {
			out = append(out, e.Text)
		}
	}
	return strings.Join(out, ",")
}

func TestSendRestartsOnAPickedModel(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	h.send(id, "one")
	h.waitIdle(id, 1)
	other := h.create("claude-opus-5-5")
	h.send(other, "fills the last slot")
	h.waitIdle(other, 1)

	h.send(id, "two")
	h.waitIdle(id, 2)
	if got := h.starts(); got != "claude-opus-5-5,claude-opus-5-5" {
		t.Fatalf("an unchanged model started %s", got)
	}

	h.pick(id, "claude-opus-4-8")
	if got := h.starts(); strings.Contains(got, "4-8") {
		t.Fatalf("picking a model alone started %s", got)
	}
	if code := h.send(id, "three"); code != http.StatusAccepted {
		t.Fatalf("send = %d", code)
	}
	h.waitIdle(id, 3)
	if got := h.starts(); got != "claude-opus-5-5,claude-opus-5-5,claude-opus-4-8+resume" {
		t.Fatalf("starts = %s", got)
	}
	if n := strings.Count(h.file("received"), "three"); n != 1 {
		t.Errorf("the message was sent %d times", n)
	}
	if n := h.rel.count(); n != 0 {
		t.Errorf("the restart released claims %d times", n)
	}
	c, _ := h.store.Get(id)
	if c.Health.RequestedModel != "claude-opus-4-8" {
		t.Errorf("requested model = %s", c.Health.RequestedModel)
	}
	evs, _ := h.store.Events(id, 0)
	var kinds []string
	for _, e := range evs {
		kinds = append(kinds, e.Kind)
		if e.Kind == ChatKindNotice && !strings.Contains(e.Text, "restarted on claude-opus-4-8, as you picked. It ran on claude-opus-5-5 before") {
			t.Errorf("notice = %q", e.Text)
		}
	}
	if got := strings.Join(kinds, ","); got != "user,result,user,result,notice,user,result" {
		t.Errorf("events = %s", got)
	}

	if err := h.r.Stop(id); err != nil {
		t.Fatal(err)
	}
	if n := h.rel.count(); n != 1 {
		t.Errorf("a stop released claims %d times, want 1", n)
	}
}

func TestSendRestartsOnAPickedAgent(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	h.send(id, "one")
	h.waitIdle(id, 1)
	if resp, _ := doJSON(t, "PATCH", h.srv.URL+"/api/conversations/"+id, map[string]string{"agent": "recon"}); resp.StatusCode != http.StatusOK {
		t.Fatal(resp.Status)
	}
	h.send(id, "two")
	h.waitIdle(id, 2)
	if got := strings.Count(h.file("args"), "--agent recon"); got != 1 {
		t.Fatalf("starts with the picked agent = %d", got)
	}
}

func TestSendDuringATurnKeepsTheProcess(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	h.send(id, "slow")
	waitFor(t, func() bool { return h.file("received") != "" })
	h.pick(id, "claude-opus-4-8")
	if code := h.send(id, "gap"); code != http.StatusAccepted {
		t.Fatalf("send = %d", code)
	}
	if got := h.starts(); got != "claude-opus-5-5" {
		t.Fatalf("a send during a turn started %s", got)
	}
	if err := os.WriteFile(filepath.Join(h.dir, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { c, _ := h.store.Get(id); return c.Status == ChatStatusIdle })
	// claude has read the message above but not started its turn yet, so the
	// restart has to wait for that turn.
	h.send(id, "three")
	h.waitIdle(id, 3)
	if got := h.starts(); got != "claude-opus-5-5,claude-opus-4-8+resume" {
		t.Fatalf("starts = %s", got)
	}
	for _, text := range []string{"slow", "gap", "three"} {
		if n := strings.Count(h.file("received"), text); n != 1 {
			t.Errorf("%s reached claude %d times", text, n)
		}
	}
}

func TestConcurrentSendsRestartOnce(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	h.send(id, "one")
	h.waitIdle(id, 1)
	h.pick(id, "claude-opus-4-8")
	var wg sync.WaitGroup
	for _, text := range []string{"two", "three", "four"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code := h.send(id, text); code != http.StatusAccepted {
				t.Errorf("send %s = %d", text, code)
			}
		}()
	}
	wg.Wait()
	h.waitIdle(id, 4)
	if got := h.starts(); got != "claude-opus-5-5,claude-opus-4-8+resume" {
		t.Errorf("starts = %s", got)
	}
	for _, text := range []string{"two", "three", "four"} {
		if n := strings.Count(h.file("received"), `"`+text+`"`); n != 1 {
			t.Errorf("%s reached claude %d times", text, n)
		}
	}
}

func TestFailedRestartKeepsTheMessageWithTheOperator(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	h.send(id, "one")
	h.waitIdle(id, 1)
	h.pick(id, "claude-opus-4-8")
	setAccount := func(account string) {
		if _, err := h.store.Update(id, func(c *Conversation) { c.AccountID = account }); err != nil {
			t.Fatal(err)
		}
	}
	setAccount("gone")
	if code := h.send(id, "two"); code != http.StatusConflict {
		t.Fatalf("send = %d", code)
	}
	if got := h.userTexts(id); got != "one" {
		t.Errorf("messages after a failed restart = %s", got)
	}
	if n := h.rel.count(); n != 1 {
		t.Errorf("claims released %d times after a failed restart, want 1", n)
	}
	setAccount("")
	if code := h.send(id, "two"); code != http.StatusAccepted {
		t.Fatalf("second send = %d", code)
	}
	h.waitIdle(id, 2)
	if got := h.starts(); got != "claude-opus-5-5,claude-opus-4-8+resume" {
		t.Errorf("starts = %s", got)
	}
	if n := strings.Count(h.file("received"), "two"); n != 1 {
		t.Errorf("the message reached claude %d times", n)
	}
}

func TestRestartBeforeTheSessionHasAnID(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	if err := h.r.Start(context.Background(), id, "claude-opus-5-5", "", ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return h.file("args") != "" })
	h.pick(id, "claude-opus-4-8")
	h.send(id, "one")
	h.waitIdle(id, 1)
	if got := h.starts(); got != "claude-opus-5-5,claude-opus-4-8" {
		t.Fatalf("starts = %s", got)
	}
}

func TestStartWaitsForAStoppingProcess(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	h.send(id, "one")
	h.waitIdle(id, 1)
	h.r.mu.Lock()
	rc := h.r.processes[id]
	h.r.mu.Unlock()
	rc.stopping.Store(true)
	sent := make(chan int, 1)
	go func() { sent <- h.send(id, "two") }()
	time.Sleep(100 * time.Millisecond)
	if strings.Contains(h.file("received"), "two") {
		t.Fatal("the message went to a process being stopped")
	}
	h.r.stopProcess(id)
	if code := <-sent; code != http.StatusAccepted {
		t.Fatalf("send = %d", code)
	}
	h.waitIdle(id, 2)
	if got := h.starts(); got != "claude-opus-5-5,claude-opus-5-5+resume" {
		t.Fatalf("starts = %s", got)
	}
}

func TestStopEndsAnIdleProcess(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	h.send(id, "one")
	h.waitIdle(id, 1)
	running := func() bool {
		_, one := doJSON(t, "GET", h.srv.URL+"/api/conversations/"+id, nil)
		_, all := doJSON(t, "GET", h.srv.URL+"/api/conversations", nil)
		a, b := strings.Contains(string(one), `"process_running":true`), strings.Contains(string(all), `"process_running":true`)
		if a != b {
			t.Fatalf("process_running: one %v, list %v", a, b)
		}
		return a
	}
	if !running() {
		t.Fatal("an idle conversation with a process does not say so")
	}
	if resp, _ := doJSON(t, "POST", h.srv.URL+"/api/conversations/"+id+"/stop", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatal(resp.Status)
	}
	if running() {
		t.Fatal("still running after a stop")
	}
}

func TestBackgroundTasksAreCounted(t *testing.T) {
	r, store, _ := newHealthRunner(t, "sleep 30\n")
	conv, _ := store.Create(CreateConversationRequest{Model: "claude-opus-5-5"})
	if err := r.Start(context.Background(), conv.ID, "claude-opus-5-5", "", ""); err != nil {
		t.Fatal(err)
	}
	r.handleLine(conv.ID, &runningConv{}, []byte(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a","task_type":"local_bash","description":"nmap"},{"task_id":"b","ambient":true}],"session_id":"s"}`))
	if c, _ := store.Get(conv.ID); c.Health.BackgroundTasks != 1 {
		t.Fatalf("background tasks = %d, want 1", c.Health.BackgroundTasks)
	}
	if err := r.Start(context.Background(), conv.ID, "claude-opus-4-8", "", ""); err != nil {
		t.Fatal(err)
	}
	c, _ := store.Get(conv.ID)
	if c.Health.BackgroundTasks != 0 {
		t.Errorf("background tasks after a restart = %d", c.Health.BackgroundTasks)
	}
	evs, _ := store.Events(conv.ID, 0)
	if len(evs) != 1 || !strings.Contains(evs[0].Text, "Background tasks stopped with the earlier process: 1.") {
		t.Errorf("events = %+v", evs)
	}
}
