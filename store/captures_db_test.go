package store

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func TestCommandCaptureDB(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, _ := testEngagement(t, s, "command-capture")
	otherID, _ := testEngagement(t, s, "command-capture-other")

	record := func(task int64, c tools.CommandCapture) {
		t.Helper()
		if err := s.RecordCommandCapture(ctx, task, c); err != nil {
			t.Fatal(err)
		}
	}
	first := tools.CommandCapture{EvidenceID: fmt.Sprintf("evcap-%d-1", taskID), Command: "printf x > /tmp/f", Description: "write", SHA256: "aa", OutputOffset: 40}
	other := tools.CommandCapture{EvidenceID: fmt.Sprintf("evcap-%d-other", taskID), Command: "echo other engagement", SHA256: "bb", OutputOffset: 30}
	second := tools.CommandCapture{EvidenceID: fmt.Sprintf("evcap-%d-2", taskID), Command: "cat /tmp/f", Description: "read", SHA256: "cc", OutputOffset: 35}
	third := tools.CommandCapture{EvidenceID: fmt.Sprintf("evcap-%d-3", taskID), Command: "echo later", SHA256: "dd", OutputOffset: 20}
	record(taskID, first)
	record(otherID, other)
	record(taskID, second)
	record(taskID, third)

	got, inputs, err := s.CommandCapture(ctx, taskID, second.EvidenceID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != second {
		t.Fatalf("capture = %+v, want %+v", got, second)
	}
	if want := []string{"cat /tmp/f", "read", "printf x > /tmp/f", "write"}; !reflect.DeepEqual(inputs, want) {
		t.Errorf("inputs = %q, want %q", inputs, want)
	}

	if got, _, err := s.CommandCapture(ctx, taskID, other.EvidenceID); err != nil || got != nil {
		t.Errorf("another engagement's capture = %+v, %v; want nil", got, err)
	}
	if err := s.RecordCommandCapture(ctx, taskID, first); err == nil {
		t.Error("recording the same evidence id twice succeeded")
	}

	if err := s.DeleteEngagement(ctx, otherID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.QueryRowContext(ctx, `SELECT count(*) FROM command_captures WHERE task_id = $1`, otherID).Scan(&n); err != nil || n != 0 {
		t.Errorf("captures left after deleting the engagement: %d, %v", n, err)
	}
}
