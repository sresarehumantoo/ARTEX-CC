package api

import (
	"context"
	"strings"
	"testing"
)

const (
	initLine        = `{"type":"system","subtype":"init","model":"claude-opus-5-5","session_id":"s"}`
	leadLine        = `{"type":"assistant","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"working"}]},"parent_tool_use_id":null,"session_id":"s"}`
	refusalLine     = `{"type":"assistant","message":{"model":"<synthetic>","stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber"},"content":[{"type":"text","text":"API Error: declined"}]},"parent_tool_use_id":null,"session_id":"s"}`
	noFallbackLine  = `{"type":"system","subtype":"model_refusal_no_fallback","original_model":"claude-opus-5-5","request_id":"r","api_refusal_category":"cyber","api_refusal_explanation":null,"content":"","uuid":"u","session_id":"s"}`
	refusedLine     = `{"type":"result","subtype":"success","is_error":true,"stop_reason":"refusal","terminal_reason":"api_error","result":"API Error: declined","session_id":"s"}`
	cleanLine       = `{"type":"result","subtype":"success","is_error":false,"stop_reason":"end_turn","terminal_reason":"completed","session_id":"s"}`
	maxTurnsLine    = `{"type":"result","subtype":"error_max_turns","is_error":true,"terminal_reason":"max_turns","session_id":"s"}`
	sessionFallback = `{"type":"system","subtype":"model_refusal_fallback","trigger":"refusal","direction":"retry","scope":"session","original_model":"claude-opus-5-5","fallback_model":"claude-opus-4-8","api_refusal_category":"cyber","content":"Opus 4.8 is answering instead.","session_id":"s"}`
)

type refusalHarness struct {
	t     *testing.T
	r     *Runner
	store *ChatStore
	rel   *releaseRecorder
	id    string
	rc    *runningConv
}

func newRefusalHarness(t *testing.T) *refusalHarness {
	t.Helper()
	r, store, rel := newHealthRunner(t, "exit 0\n")
	c, err := store.Create(CreateConversationRequest{Model: "claude-opus-5-5"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(c.ID, func(c *Conversation) { c.Health = &ChatHealth{RequestedModel: "claude-opus-5-5"} }); err != nil {
		t.Fatal(err)
	}
	return &refusalHarness{t, r, store, rel, c.ID, &runningConv{}}
}

func (h *refusalHarness) feed(lines ...string) *ChatHealth {
	h.t.Helper()
	for _, l := range lines {
		h.r.handleLine(h.id, h.rc, []byte(l))
	}
	c, err := h.store.Get(h.id)
	if err != nil {
		h.t.Fatal(err)
	}
	return c.Health
}

func (h *refusalHarness) events(kind string) []ChatEvent {
	h.t.Helper()
	evs, err := h.store.Events(h.id, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []ChatEvent
	for _, e := range evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func TestRefusalIsReadFromEachSignal(t *testing.T) {
	plain := strings.Replace(refusalLine, `"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber"},`, "", 1)
	for _, tc := range []struct {
		name, want string
		lines      []string
	}{
		{"message", "cyber", []string{refusalLine, maxTurnsLine}},
		{"system event", "cyber", []string{plain, noFallbackLine, maxTurnsLine}},
		{"system event without a category", "unspecified", []string{strings.Replace(noFallbackLine, `"cyber"`, "null", 1), refusedLine}},
		{"result", "unspecified", []string{plain, refusedLine}},
		{"result that is no error", "cyber", []string{refusalLine, strings.Replace(refusedLine, `"is_error":true`, `"is_error":false`, 1)}},
	} {
		h := newRefusalHarness(t)
		if got := h.feed(append([]string{initLine}, tc.lines...)...); got.Refusal != tc.want {
			t.Errorf("%s: refusal = %q, want %q", tc.name, got.Refusal, tc.want)
		}
		if got := h.feed(cleanLine); got.Refusal != "" {
			t.Errorf("%s: refusal after a clean result = %q", tc.name, got.Refusal)
		}
	}
}

func TestRefusalEndsWithItsTurn(t *testing.T) {
	h := newRefusalHarness(t)
	if got := h.feed(initLine, refusalLine, noFallbackLine, refusedLine); got.Refusal != "cyber" {
		t.Fatalf("refusal after the refused turn = %q", got.Refusal)
	}
	if got := h.feed(initLine, leadLine); got.Refusal != "" || got.TerminalReason != "" {
		t.Errorf("health during the next turn = %+v", got)
	}
	if got := h.feed(maxTurnsLine); got.Refusal != "" || got.TerminalReason != "max_turns" {
		t.Errorf("health after a later turn hit max_turns = %+v", got)
	}
}

func TestFallbackAnswersTheRefusal(t *testing.T) {
	h := newRefusalHarness(t)
	if got := h.feed(initLine, refusalLine, sessionFallback, maxTurnsLine); got.Refusal != "" || got.Fallback == nil {
		t.Errorf("health after a fallback = %+v", got)
	}
}

func TestSubagentRefusalIsNotTheConversations(t *testing.T) {
	h := newRefusalHarness(t)
	sub := strings.Replace(refusalLine, `"parent_tool_use_id":null`, `"parent_tool_use_id":"toolu_1"`, 1)
	if got := h.feed(initLine, leadLine, sub); got.Refusal != "" {
		t.Errorf("refusal during the turn = %q", got.Refusal)
	}
	if evs := h.events(ChatKindText); len(evs) != 2 || evs[1].ParentToolUseID != "toolu_1" {
		t.Errorf("the subagent's message is not in the transcript: %+v", evs)
	}
}

func TestTranscriptKeepsWhichMessagesWereReplaced(t *testing.T) {
	h := newRefusalHarness(t)
	h.feed(
		strings.Replace(leadLine, `"session_id":"s"`, `"uuid":"m1","session_id":"s"`, 1),
		strings.Replace(leadLine, `"session_id":"s"`, `"uuid":"m2","supersedes":["m1"],"session_id":"s"`, 1),
		strings.Replace(leadLine, `"session_id":"s"`, `"uuid":7,"supersedes":"m1","session_id":"s"`, 1),
	)
	evs := h.events(ChatKindText)
	if len(evs) != 3 || evs[0].MessageID != "m1" || evs[1].MessageID != "m2" || strings.Join(evs[1].Supersedes, ",") != "m1" {
		t.Fatalf("events = %+v", evs)
	}
	if evs[2].MessageID != "" || evs[2].Supersedes != nil {
		t.Errorf("odd fields = %+v", evs[2])
	}
}

func TestRefusalWithoutAFallbackReachesTheTranscript(t *testing.T) {
	h := newRefusalHarness(t)
	h.feed(initLine, refusalLine, noFallbackLine, refusedLine)
	evs := h.events(ChatKindRefusal)
	if len(evs) != 1 || evs[0].Refusal == nil || *evs[0].Refusal != (ChatRefusal{Model: "claude-opus-5-5", Category: "cyber"}) || evs[0].Text != "" {
		t.Fatalf("refusal events = %+v", evs)
	}
	if res := h.events(ChatKindResult); len(res) != 1 || res[0].StopReason != "refusal" {
		t.Errorf("result events = %+v", res)
	}

	h = newRefusalHarness(t)
	h.feed(strings.Replace(noFallbackLine, `"api_refusal_explanation":null`, `"api_refusal_explanation":"Why it was declined."`, 1),
		`{"type":"system","subtype":"model_refusal_no_fallback","original_model":7,"content":{"x":1}}`)
	evs = h.events(ChatKindRefusal)
	if len(evs) != 2 || evs[0].Text != "Why it was declined." || evs[1].Refusal.Category != "unspecified" || evs[1].Refusal.Model != "" {
		t.Errorf("refusal events = %+v", evs)
	}
}

func TestLocalFallbackIsNotTheConversations(t *testing.T) {
	h := newRefusalHarness(t)
	local := strings.Replace(sessionFallback, `"scope":"session"`, `"scope":"local"`, 1)
	if got := h.feed(initLine, leadLine, local); got.Fallback != nil {
		t.Fatalf("a subagent's fallback set the badge: %+v", got.Fallback)
	}
	if evs := h.events(ChatKindModelFallback); len(evs) != 1 || evs[0].Fallback == nil || evs[0].Fallback.Scope != "local" {
		t.Errorf("fallback events = %+v", evs)
	}
	if got := h.feed(refusalLine, local); got.Refusal != "cyber" {
		t.Errorf("a subagent's fallback cleared the conversation's refusal: %+v", got)
	}
	if got := h.feed(initLine, sessionFallback, local); got.Fallback == nil || got.Fallback.Scope != "session" {
		t.Errorf("a subagent's fallback replaced the session's: %+v", got.Fallback)
	}
	h = newRefusalHarness(t)
	if got := h.feed(initLine, strings.Replace(sessionFallback, `"scope":"session",`, "", 1)); got.Fallback == nil {
		t.Error("a fallback without a scope is not the session's")
	}
}

func TestPickingTheFallbackModelClearsItsBadge(t *testing.T) {
	for model, want := range map[string]bool{"claude-opus-4-8": false, "claude-opus-4-8[1m]": false, "claude-opus-5-5": true, "opus": true} {
		h := newRefusalHarness(t)
		h.feed(initLine, sessionFallback, cleanLine)
		if err := h.r.Start(context.Background(), h.id, model, "", ""); err != nil {
			t.Fatal(err)
		}
		c, _ := h.store.Get(h.id)
		if got := c.Health.Fallback != nil; got != want {
			t.Errorf("badge kept after picking %s = %v, want %v", model, got, want)
		}
	}
}

func TestRefusedTurnReleasesClaims(t *testing.T) {
	h := newRefusalHarness(t)
	sub := strings.Replace(refusalLine, `"parent_tool_use_id":null`, `"parent_tool_use_id":"toolu_1"`, 1)
	h.feed(initLine, sub, cleanLine, initLine, refusalLine, sessionFallback, cleanLine, initLine, maxTurnsLine)
	if n := h.rel.count(); n != 0 {
		t.Fatalf("released claims %d times without a refused turn", n)
	}
	h.feed(initLine, refusalLine, noFallbackLine)
	if n := h.rel.count(); n != 0 {
		t.Fatal("released claims before the turn ended")
	}
	busy := `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a","task_type":"local_agent"}],"session_id":"s"}`
	h.feed(busy, refusedLine)
	if n := h.rel.count(); n != 0 {
		t.Fatal("released claims a background subagent still works under")
	}
	done := strings.Replace(busy, `{"task_id":"a","task_type":"local_agent"}`, "", 1)
	h.feed(done)
	if n := h.rel.count(); n != 1 {
		t.Fatalf("released claims %d times once the background work ended, want 1", n)
	}
	h.feed(done, initLine, busy, done, cleanLine, busy, done)
	if n := h.rel.count(); n != 1 {
		t.Fatalf("released claims %d times, though the last turn was not refused", n)
	}
	h = newRefusalHarness(t)
	h.feed(initLine, refusalLine, refusedLine)
	if got := h.rel.snapshot(); len(got) != 1 || got[0] != "id:chat/"+h.id {
		t.Errorf("released %v, want the conversation's holder once", got)
	}
}
