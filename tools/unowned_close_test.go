package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestClosingIntentWithUnrestoredChangesWarns(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"complete_intent", "cancel_intent"} {
		ms := newIntentMockStore()
		ms.nodes[10] = &Node{ID: 10, Kind: KindIntent, State: "open"}
		ms.nodes[11] = &Node{ID: 11, Kind: KindIntent, State: "open"}
		change := unownedChange(5, "", 0)
		change.IntentID = 10
		ms.changes = []TargetChange{change}
		reg := NewRegistry()
		RegisterIntentTools(reg, ms, 1)
		finish, _ := reg.Lookup(tool)

		r, _ := finish.Run(testSessionCtx, json.RawMessage(`{"node_id": 10}`))
		if r.IsError {
			t.Fatalf("%s refused: %s", tool, r.Content)
		}
		if ms.nodes[10].State != "done" && ms.nodes[10].State != "stopped" {
			t.Errorf("%s left intent 10 %q", tool, ms.nodes[10].State)
		}
		if !strings.Contains(r.Content, "WARNING: intent 10 closed with 1 unrestored target change(s) (#5)") {
			t.Errorf("%s result = %q, want a warning naming #5", tool, r.Content)
		}
		if r, _ := finish.Run(testSessionCtx, json.RawMessage(`{"node_id": 11}`)); strings.Contains(r.Content, "WARNING") {
			t.Errorf("%s warned for an intent without changes: %q", tool, r.Content)
		}
	}
}

type goalMetChangesStore struct {
	mockStore
	live []TargetChange
}

func (m *goalMetChangesStore) ListTargetChanges(context.Context, int64, bool) ([]TargetChange, error) {
	return m.live, nil
}

func TestGoalMetWarnsAboutUnrestoredChanges(t *testing.T) {
	t.Parallel()
	ms := &goalMetChangesStore{live: []TargetChange{unownedChange(3, "no_intent", time.Minute)}}
	r, _ := makeGoalMet(ms, 1, 1).Run(context.Background(), json.RawMessage(`{}`))
	if r.IsError || !strings.Contains(r.Content, "BLOCKING: 1 unrestored target change(s) (#3) block sign-off") {
		t.Errorf("goal_met = %q, want a blocking warning naming #3", r.Content)
	}
	ms.live = nil
	if r, _ := makeGoalMet(ms, 1, 1).Run(context.Background(), json.RawMessage(`{}`)); strings.Contains(r.Content, "BLOCKING") {
		t.Errorf("goal_met blocked with nothing unrestored: %q", r.Content)
	}
}

type goalMetGoalsStore struct {
	mockStore
	goals []Node
	err   error
}

func (m *goalMetGoalsStore) ListNodes(_ context.Context, _ int64, kind string, _ int) ([]Node, error) {
	if kind != KindGoal {
		return nil, nil
	}
	return m.goals, m.err
}

func TestGoalMetNamesOpenGoals(t *testing.T) {
	t.Parallel()
	goal := func(id int64, state, text string) Node {
		return Node{ID: id, Kind: KindGoal, State: state, Payload: map[string]any{"text": text}}
	}
	ms := &goalMetGoalsStore{goals: []Node{goal(3, "met", "own the box"), goal(4, "open", "read the logs"), goal(5, "open", strings.Repeat("x", 500))}}
	run := func() string {
		t.Helper()
		r, err := makeGoalMet(ms, 1, 1).Run(context.Background(), json.RawMessage(`{}`))
		if err != nil || r.IsError || !strings.HasPrefix(r.Content, "engagement 1 marked complete") {
			t.Fatalf("goal_met = %+v, %v; want it complete", r, err)
		}
		return r.Content
	}

	got := run()
	if !strings.Contains(got, `WARNING: 2 goal(s) still open: #4 "read the logs", #5 "xxx`) || strings.Contains(got, "own the box") {
		t.Errorf("goal_met = %q, want only the two open goals named", got)
	}
	if len(got) > 400 {
		t.Errorf("goal_met is %d bytes, want the long goal shortened", len(got))
	}

	ms.goals = nil
	for id := range int64(14) {
		ms.goals = append(ms.goals, goal(id+1, "open", "g"))
	}
	if got := run(); !strings.Contains(got, `14 goal(s) still open`) || !strings.Contains(got, `#10 "g", and 4 more`) || strings.Contains(got, "#11") {
		t.Errorf("goal_met = %q, want 10 goals and a count of the rest", got)
	}

	ms.goals = []Node{goal(3, "met", "own the box")}
	if got := run(); strings.Contains(got, "WARNING") {
		t.Errorf("goal_met = %q, want no warning with every goal met", got)
	}
	ms.err = errors.New("db down")
	if got := run(); !strings.Contains(got, "could not check for open goals: db down") {
		t.Errorf("goal_met = %q, want it to say the goals were not checked", got)
	}
}

func TestGoalMetIncludesSOWWindow(t *testing.T) {
	past := time.Now().Add(-1 * time.Hour)
	EndTime = &past
	t.Cleanup(func() { EndTime = nil })
	ms := &goalMetChangesStore{}
	r, _ := makeGoalMet(ms, 1, 1).Run(context.Background(), json.RawMessage(`{}`))
	if !strings.Contains(r.Content, "SOW window has ended") {
		t.Errorf("goal_met = %q, want SOW warning", r.Content)
	}

	future := time.Now().Add(2 * time.Hour)
	EndTime = &future
	r, _ = makeGoalMet(ms, 1, 1).Run(context.Background(), json.RawMessage(`{}`))
	if !strings.Contains(r.Content, "SOW window ends in") {
		t.Errorf("goal_met = %q, want SOW remaining", r.Content)
	}
}
