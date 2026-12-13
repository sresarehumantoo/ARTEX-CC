package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCommandCaptureDB(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, _ := testEngagement(t, s, "command-capture")
	scratchID, _ := testEngagement(t, s, "command-capture-scratch")
	tag := func(name string) string { return fmt.Sprintf("cap%dx%s", taskID, name) }

	start := func(task int64, name string) int64 {
		t.Helper()
		id, err := s.StartCommandCapture(ctx, task, "cmd "+name, "desc "+name, []byte(tag(name)))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	finish := func(id int64, name string) {
		t.Helper()
		if err := s.FinishCommandCapture(ctx, id, tag(name), "sha-"+name, 42); err != nil {
			t.Fatal(err)
		}
	}
	inputs := func(until time.Time) []string {
		t.Helper()
		var got []string
		err := s.EachCaptureInput(ctx, until, func(windows []byte) {
			if strings.HasPrefix(string(windows), tag("")) {
				got = append(got, string(windows))
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		return got
	}

	writer := start(scratchID, "writer")
	if err := s.RecordAgentInput(ctx, taskID, []byte(tag("saved"))); err != nil {
		t.Fatal(err)
	}
	reader := start(taskID, "reader")
	late := start(taskID, "late")
	unfinished := start(taskID, "unfinished")
	finish(reader, "reader")
	finish(writer, "writer")

	c, err := s.CommandCapture(ctx, taskID, tag("reader"))
	if err != nil || c == nil {
		t.Fatalf("CommandCapture = %+v, %v", c, err)
	}
	if c.ID != reader || c.Command != "cmd reader" || c.Description != "desc reader" || c.SHA256 != "sha-reader" || c.OutputOffset != 42 || c.FinishedAt.IsZero() {
		t.Errorf("capture = %+v", c)
	}
	want := []string{tag("late"), tag("reader"), tag("saved"), tag("unfinished"), tag("writer")}
	if got := inputs(c.FinishedAt); !slices.Equal(got, want) {
		t.Errorf("inputs until the reader finished = %q, want %q", got, want)
	}
	if got := inputs(c.FinishedAt.Add(-time.Hour)); len(got) != 0 {
		t.Errorf("inputs before any capture started = %q", got)
	}

	for _, ev := range []string{tag("writer"), tag("unfinished"), "missing"} {
		if c, err := s.CommandCapture(ctx, taskID, ev); err != nil || c != nil {
			t.Errorf("CommandCapture(%s) = %+v, %v; want nil", ev, c, err)
		}
	}
	if err := s.FinishCommandCapture(ctx, reader, tag("again"), "x", 1); err == nil {
		t.Error("finishing a capture twice succeeded")
	}
	finish(late, "late")
	if err := s.FinishCommandCapture(ctx, unfinished, tag("late"), "x", 1); err == nil {
		t.Error("two captures saved the same evidence id")
	}

	if err := s.DeleteEngagement(ctx, scratchID); err != nil {
		t.Fatal(err)
	}
	if got := inputs(c.FinishedAt); !slices.Contains(got, tag("writer")) {
		t.Errorf("a deleted engagement's command no longer counts as input: %q", got)
	}
}
