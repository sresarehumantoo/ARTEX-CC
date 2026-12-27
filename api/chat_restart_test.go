package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// restartClaude logs its arguments and every message it reads, and answers
// each with a turn. A message with "slow" in it waits for the file go before
// its turn ends, and one with "gap" pauses before its turn starts. With a file
// slowexit it takes a while to exit on an interrupt.
const restartClaude = `echo "$@" >> "$dir/args"
echo $$ >> "$dir/pids"
if [ -f "$dir/slowexit" ]; then trap 'sleep 0.5; exit 0' INT; fi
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
	r.SetSettings(func() LLMSettings {
		s := defaultLLMSettings()
		s.MaxConversations = 2
		return s
	})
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
	if code := h.send(h.create("claude-opus-5-5"), "over the limit"); code != http.StatusTooManyRequests {
		t.Fatalf("a third conversation = %d", code)
	}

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
	texts := []string{"slow", "gap", "three"}
	if h.starts() == "claude-opus-5-5" {
		// The message came while that turn ran and joined it, so the next one
		// restarts.
		h.send(id, "four")
		h.waitIdle(id, 4)
		texts = append(texts, "four")
	}
	if got := h.starts(); got != "claude-opus-5-5,claude-opus-4-8+resume" {
		t.Fatalf("starts = %s", got)
	}
	for _, text := range texts {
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

func (h *restartHarness) touch(name string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, name), nil, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *restartHarness) restarting(id string) bool {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	return h.r.restarting[id]
}

// received lists the messages claude read, in order.
func (h *restartHarness) received() string {
	var out []string
	for _, l := range strings.Split(h.file("received"), "\n") {
		if _, rest, ok := strings.Cut(l, `"text":"`); ok {
			text, _, _ := strings.Cut(rest, `"`)
			out = append(out, text)
		}
	}
	return strings.Join(out, ",")
}

// restartWindows bring a conversation to where its next send has to wait
// before it can start the process on the picked model.
var restartWindows = map[string]func(h *restartHarness) (id string, waiting func() bool){
	"while the old process exits": func(h *restartHarness) (string, func() bool) {
		h.touch("slowexit")
		id := h.create("claude-opus-5-5")
		h.send(id, "one")
		h.waitIdle(id, 1)
		h.pick(id, "claude-opus-4-8")
		return id, func() bool { return h.restarting(id) }
	},
	"while a queued turn may start": func(h *restartHarness) (string, func() bool) {
		id := h.create("claude-opus-5-5")
		h.send(id, "slow")
		waitFor(h.t, func() bool { return h.received() == "slow" })
		h.pick(id, "claude-opus-4-8")
		h.send(id, "during")
		h.touch("go")
		h.waitIdle(id, 2)
		return id, func() bool {
			g, _ := h.r.sendGate(id)
			if g.TryLock() {
				g.Unlock()
				return false
			}
			return true
		}
	},
}

// interruptRestart acts while one send restarts the process and another waits
// behind it, and checks that neither message ran and nothing is left running.
func interruptRestart(t *testing.T, h *restartHarness, id string, waiting func() bool, act func()) {
	t.Helper()
	before := h.received()
	codes := make(chan int, 2)
	go func() { codes <- h.send(id, "called off") }()
	waitFor(t, waiting)
	go func() { codes <- h.send(id, "called off too") }()
	time.Sleep(50 * time.Millisecond)
	act()
	for range 2 {
		if code := <-codes; code != http.StatusConflict && code != http.StatusNotFound {
			t.Errorf("a called off send = %d", code)
		}
	}
	if got := h.received(); got != before {
		t.Errorf("claude got %s, want only %s", got, before)
	}
	h.r.mu.Lock()
	processes, restarting := len(h.r.processes), len(h.r.restarting)
	h.r.mu.Unlock()
	if processes != 0 || restarting != 0 {
		t.Errorf("%d processes and %d restarts left", processes, restarting)
	}
	for _, f := range strings.Fields(h.file("pids")) {
		pid, _ := strconv.Atoi(f)
		if p, err := os.FindProcess(pid); err == nil && p.Signal(syscall.Signal(0)) == nil {
			t.Errorf("process %d still runs", pid)
		}
	}
	if n := h.rel.count(); n == 0 {
		t.Error("the claims are still held")
	}
}

func TestStopCallsOffARestart(t *testing.T) {
	for name, window := range restartWindows {
		t.Run(name, func(t *testing.T) {
			h := newRestartHarness(t)
			id, waiting := window(h)
			results, texts := h.results(id), h.userTexts(id)
			interruptRestart(t, h, id, waiting, func() {
				if resp, _ := doJSON(t, "POST", h.srv.URL+"/api/conversations/"+id+"/stop", nil); resp.StatusCode != http.StatusNoContent {
					t.Errorf("stop = %s", resp.Status)
				}
			})
			if got := h.userTexts(id); got != texts {
				t.Errorf("transcript has the messages %s, want %s", got, texts)
			}
			if c, _ := h.store.Get(id); c.Status != ChatStatusIdle {
				t.Errorf("status = %s", c.Status)
			}
			if code := h.send(id, "after the stop"); code != http.StatusAccepted {
				t.Fatalf("a send after the stop = %d", code)
			}
			h.waitIdle(id, results+1)
			if got := h.starts(); got != "claude-opus-5-5,claude-opus-4-8+resume" {
				t.Errorf("starts = %s", got)
			}
		})
	}
}

func TestDeleteCallsOffARestart(t *testing.T) {
	for name, window := range restartWindows {
		t.Run(name, func(t *testing.T) {
			h := newRestartHarness(t)
			id, waiting := window(h)
			interruptRestart(t, h, id, waiting, func() {
				if resp, _ := doJSON(t, "DELETE", h.srv.URL+"/api/conversations/"+id, nil); resp.StatusCode != http.StatusNoContent {
					t.Errorf("delete = %s", resp.Status)
				}
			})
			if _, err := os.Stat(filepath.Join(h.store.files.root, "conversations", id)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the conversation's directory: %v", err)
			}
			if left, _ := filepath.Glob(filepath.Join(h.r.dataDir, "chat-mcp", id+"*")); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

func TestStopBetweenStartAndSend(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	stopped, unlock := h.r.lockSend(id)
	defer unlock()
	if err := h.r.Start(stopped, id, "claude-opus-5-5", "", ""); err != nil {
		t.Fatal(err)
	}
	h.r.mu.Lock()
	rc := h.r.processes[id]
	h.r.mu.Unlock()
	rc.stopping.Store(true)
	if err := h.r.Send(id, "one"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("send to a process being stopped = %v", err)
	}
	if err := h.r.Stop(id); err != nil {
		t.Fatal(err)
	}
	if err := h.r.Send(id, "one"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("send = %v", err)
	}
	if err := h.r.Start(stopped, id, "claude-opus-5-5", "", ""); !errors.Is(err, errSendStopped) || h.r.Running(id) {
		t.Errorf("start after the stop = %v, running %v", err, h.r.Running(id))
	}
	if c, _ := h.store.Get(id); c.Status != ChatStatusIdle {
		t.Errorf("status = %s", c.Status)
	}
}

func TestFailedDeliveryIsInTheTranscript(t *testing.T) {
	h := newRestartHarness(t)
	h.r.claudeBin = writeFakeClaude(t, "exec <&-\ntouch '"+h.dir+"/closed'\nsleep 30\n")
	id := h.create("claude-opus-5-5")
	if err := h.r.Start(context.Background(), id, "claude-opus-5-5", "", ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(h.dir, "closed")); return err == nil })
	if code := h.send(id, "one"); code != http.StatusInternalServerError {
		t.Fatalf("send = %d", code)
	}
	evs, _ := h.store.Events(id, 0)
	if last := evs[len(evs)-1]; last.Kind != ChatKindError || !strings.Contains(last.Text, "Claude did not get the message above") {
		t.Errorf("last event = %+v", last)
	}

	if _, err := h.store.Update(id, func(c *Conversation) { c.Status, c.HeldMessage = ChatStatusHeld, "held one" }); err != nil {
		t.Fatal(err)
	}
	h.send(id, "two")
	evs, _ = h.store.Events(id, 0)
	if last := evs[len(evs)-1]; !strings.HasSuffix(last.Text, "\n\nheld one") {
		t.Errorf("last event = %+v, want one about the held message", last)
	}
	if c, _ := h.store.Get(id); c.HeldMessage != "" {
		t.Errorf("still holds %q", c.HeldMessage)
	}
}

func TestForgetStopsAProcessStartedDuringTheDelete(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	h.send(id, "one")
	h.waitIdle(id, 1)
	if err := h.store.Delete(id); err != nil {
		t.Fatal(err)
	}
	h.r.Forget(id)
	if h.r.Running(id) {
		t.Error("the deleted conversation still has a process")
	}
	if _, err := h.store.AppendEvent(id, ChatEvent{Kind: ChatKindNotice}); !errors.Is(err, ErrConversationNotFound) {
		t.Errorf("appending to a deleted conversation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.store.files.root, "conversations", id)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the conversation's directory: %v", err)
	}
}

// Without the send lock, claude gets messages in another order than the
// transcript shows, or not at all.
func TestConcurrentSendsKeepTheirOrder(t *testing.T) {
	h := newRestartHarness(t)
	id := h.create("claude-opus-5-5")
	h.send(id, "first")
	h.waitIdle(id, 1)
	const n = 24
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%4 == 0 {
				h.pick(id, []string{"claude-opus-4-8", "claude-opus-5-5"}[i/4%2])
			}
			if code := h.send(id, fmt.Sprintf("m%02d", i)); code != http.StatusAccepted {
				t.Errorf("send %d = %d", i, code)
			}
		}()
	}
	wg.Wait()
	h.waitIdle(id, n+1)
	if got, want := h.received(), h.userTexts(id); got != want {
		t.Errorf("claude got    %s\ntranscript has %s", got, want)
	}
}

func TestARestartKeepsItsPlaceUnderTheLimit(t *testing.T) {
	h := newRestartHarness(t)
	h.send(h.create("claude-opus-5-5"), "one")
	restarting, third := h.create("claude-opus-5-5"), h.create("claude-opus-5-5")
	mark := func(on bool) {
		h.r.mu.Lock()
		defer h.r.mu.Unlock()
		if on {
			h.r.restarting[restarting] = true
		} else {
			delete(h.r.restarting, restarting)
		}
	}
	// The old process is gone and the next one not started yet.
	mark(true)
	if err := h.r.Start(context.Background(), third, "", "", ""); !errors.Is(err, ErrRunnerAtCapacity) {
		t.Errorf("a start took the place of a restarting conversation: %v", err)
	}
	mark(false)
	if err := h.r.Start(context.Background(), third, "", "", ""); err != nil {
		t.Errorf("a start below the limit = %v", err)
	}
}
