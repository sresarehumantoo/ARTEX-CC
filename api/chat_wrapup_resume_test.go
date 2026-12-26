package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// newResumeHarness is a wrap-up harness with automatic resume on, a store on
// the fake clock and conversations that end their turns when told to.
func newResumeHarness(t *testing.T) *wrapupHarness {
	t.Helper()
	h := newWrapupHarness(t)
	h.store.wrapupClock = h.clock.Now
	h.set(func(s *WrapupSettings) { s.Resume = true })
	return h
}

func (h *wrapupHarness) feed(id string, lines ...string) {
	h.r.mu.Lock()
	rc := h.r.processes[id]
	h.r.mu.Unlock()
	for _, l := range lines {
		h.r.handleLine(id, rc, []byte(l))
	}
}

// tick lets time pass and runs the runner's periodic check.
func (h *wrapupHarness) tick(d time.Duration) {
	h.clock.Advance(d)
	h.r.checkWrapup(context.Background())
}

func (h *wrapupHarness) resumes() int { return h.linesContaining("The usage limit has reset") }

func (h *wrapupHarness) notices(t *testing.T, id, text string) int {
	t.Helper()
	evs, err := h.chat.Events(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Kind == ChatKindNotice && strings.Contains(e.Text, text) {
			n++
		}
	}
	return n
}

func (h *wrapupHarness) signal(t *testing.T, sig tools.WrapupSignal) {
	t.Helper()
	if _, err := tools.SignalWrapup(context.Background(), h.store, 1, sig); err != nil {
		t.Fatal(err)
	}
}

// windDown starts a conversation, has the five-hour window tell it to wrap up
// and lets it end its turn. The window resets in an hour.
func (h *wrapupHarness) windDown(t *testing.T) string {
	t.Helper()
	id := h.startBusy(t)
	h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(time.Hour)))
	waitFor(t, func() bool { return h.linesContaining("wrapping up") > 0 })
	h.feed(id, cleanLine)
	return id
}

func TestAWindDownIsResumedAfterTheReset(t *testing.T) {
	h := newResumeHarness(t)
	id := h.windDown(t)
	if s := h.status(t, id); s != ChatStatusLimited {
		t.Fatalf("status after the wind-down = %s", s)
	}
	if n := h.notices(t, id, "ARTEX resumes this conversation once the limit has reset"); n != 1 {
		t.Errorf("%d notices of the resume, want 1", n)
	}
	h.tick(59 * time.Minute)
	h.tick(90 * time.Second)
	settle()
	if h.resumes() != 0 {
		t.Fatal("resumed before a minute after the reset")
	}
	h.tick(time.Minute)
	waitFor(t, func() bool { return h.resumes() == 1 })
	h.tick(time.Minute)
	h.tick(24 * time.Hour)
	settle()
	if n := h.resumes(); n != 1 {
		t.Errorf("resumed %d times", n)
	}
	if n := h.linesContaining(`"go"`); n != 1 {
		t.Errorf("the first message was sent %d times", n)
	}
	h.feed(id, cleanLine)
	if s := h.status(t, id); s != ChatStatusIdle {
		t.Errorf("status after the resumed turn = %s, want idle for good", s)
	}
}

func TestAWindDownInItsOwnTurnIsResumedOnce(t *testing.T) {
	h := newResumeHarness(t)
	id := h.windDown(t)
	// The wrap-up message was queued, so claude answers it in a second turn.
	h.feed(id, initLine)
	if s := h.status(t, id); s != ChatStatusRunning {
		t.Fatalf("status during the second turn = %s", s)
	}
	h.tick(62 * time.Minute)
	settle()
	if h.resumes() != 0 {
		t.Fatal("resumed during a turn")
	}
	h.feed(id, cleanLine)
	if s := h.status(t, id); s != ChatStatusLimited {
		t.Fatalf("a wind-down that ended just after the reset left it %s", s)
	}
	h.tick(time.Second)
	waitFor(t, func() bool { return h.resumes() == 1 })
}

func TestNoResumeAfterAWindDown(t *testing.T) {
	stop := func(level string) tools.WrapupSignal {
		return tools.WrapupSignal{Level: level, Reason: "enough", Window: tools.WindowManual, Source: "web-ui"}
	}
	for name, tc := range map[string]struct {
		before func(t *testing.T, h *wrapupHarness)
		// after runs once the conversation has ended its turn.
		after func(t *testing.T, h *wrapupHarness, id string)
	}{
		"resume off when it ends": {before: func(_ *testing.T, h *wrapupHarness) {
			h.set(func(s *WrapupSettings) { s.Resume = false })
		}, after: func(_ *testing.T, h *wrapupHarness, _ string) {
			h.set(func(s *WrapupSettings) { s.Resume = true })
		}},
		"resume turned off later": {after: func(_ *testing.T, h *wrapupHarness, _ string) {
			h.set(func(s *WrapupSettings) { s.Resume = false })
		}},
		"operator stop": {after: func(t *testing.T, h *wrapupHarness, id string) {
			if err := h.r.Stop(id); err != nil {
				t.Fatal(err)
			}
		}},
		"operator wrap-up before": {before: func(t *testing.T, h *wrapupHarness) { h.signal(t, stop(tools.WrapupSoft)) }},
		"operator wrap-up after": {after: func(t *testing.T, h *wrapupHarness, _ string) {
			h.signal(t, stop(tools.WrapupSoft))
		}},
		"operator wrap-up after, then cleared": {after: func(t *testing.T, h *wrapupHarness, _ string) {
			h.signal(t, stop(tools.WrapupSoft))
			h.tick(time.Second)
			h.signal(t, stop(tools.WrapupNone))
		}},
		"agent wrap-up": {after: func(t *testing.T, h *wrapupHarness, _ string) {
			h.signal(t, tools.WrapupSignal{Level: tools.WrapupSoft, Reason: "done", Window: tools.WindowManual, Source: "agent", ByAgent: true})
		}},
		"operator chose to wrap up": {after: func(t *testing.T, h *wrapupHarness, _ string) {
			if _, err := h.r.DecideWrapup(context.Background(), WrapupDecisionWrapup); err != nil {
				t.Fatal(err)
			}
		}},
		"budget used up": {after: func(_ *testing.T, h *wrapupHarness, _ string) {
			h.set(func(s *WrapupSettings) { s.BudgetUSD = 1 })
			h.r.wrapup.mu.Lock()
			h.r.wrapup.spend, h.r.wrapup.spendRead, h.r.wrapup.spendAt = 2, true, h.clock.Now()
			h.r.wrapup.mu.Unlock()
			h.tick(time.Second)
			h.set(func(s *WrapupSettings) { s.BudgetUSD = 0 })
			h.tick(time.Second)
		}},
		"weekly window over its threshold": {after: func(_ *testing.T, h *wrapupHarness, _ string) {
			h.r.wrapupRateLimit("", weekly(0.97, h.clock.Now().Add(72*time.Hour)))
		}},
		"the reset moved": {after: func(_ *testing.T, h *wrapupHarness, _ string) {
			h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(5*time.Hour)))
		}},
		"restart of serve": {after: func(_ *testing.T, h *wrapupHarness, _ string) {
			h.r.SetWrapup(h.store, 1, func(string) {})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newResumeHarness(t)
			if tc.before != nil {
				tc.before(t, h)
			}
			id := h.windDown(t)
			if tc.after != nil {
				tc.after(t, h, id)
			}
			h.tick(time.Second)
			h.tick(62 * time.Minute)
			h.tick(time.Minute)
			settle()
			if n := h.resumes(); n != 0 {
				t.Errorf("resumed %d times", n)
			}
		})
	}
}

func TestNoResumeWhenTheTurnEndsOtherwise(t *testing.T) {
	for name, lines := range map[string][]string{
		"refused":                    {refusalLine, refusedLine},
		"wound down, then refused":   {cleanLine, initLine, refusalLine, refusedLine},
		"refused, then a clean turn": {refusalLine, refusedLine, initLine, cleanLine},
		"max turns":                  {maxTurnsLine},
	} {
		t.Run(name, func(t *testing.T) {
			h := newResumeHarness(t)
			id := h.startBusy(t)
			h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(time.Hour)))
			h.feed(id, lines...)
			if s := h.status(t, id); s != ChatStatusIdle {
				t.Errorf("status = %s", s)
			}
			h.tick(62 * time.Minute)
			settle()
			if n := h.resumes(); n != 0 {
				t.Errorf("resumed %d times", n)
			}
		})
	}
	t.Run("long after the reset", func(t *testing.T) {
		h := newResumeHarness(t)
		id := h.startBusy(t)
		h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(time.Hour)))
		h.tick(2 * time.Hour)
		h.feed(id, cleanLine)
		if s := h.status(t, id); s != ChatStatusIdle {
			t.Errorf("status = %s", s)
		}
	})
	t.Run("the operator cleared the wrap-up", func(t *testing.T) {
		h := newResumeHarness(t)
		id := h.startBusy(t)
		h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(time.Hour)))
		h.signal(t, tools.WrapupSignal{Level: tools.WrapupNone, Window: tools.WindowManual, Source: "web-ui"})
		h.feed(id, cleanLine)
		h.tick(62 * time.Minute)
		settle()
		if s := h.status(t, id); s != ChatStatusIdle || h.resumes() != 0 {
			t.Errorf("status = %s, resumed %d times", s, h.resumes())
		}
	})
	t.Run("the operator cleared it, and the turn ends after the reset", func(t *testing.T) {
		h := newResumeHarness(t)
		id := h.startBusy(t)
		h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(time.Hour)))
		h.signal(t, tools.WrapupSignal{Level: tools.WrapupNone, Window: tools.WindowManual, Source: "web-ui"})
		h.tick(61 * time.Minute)
		h.feed(id, cleanLine)
		if s := h.status(t, id); s != ChatStatusIdle {
			t.Errorf("status = %s", s)
		}
	})
	t.Run("the operator asked for a wrap-up just before", func(t *testing.T) {
		h := newResumeHarness(t)
		id := h.startBusy(t)
		h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(time.Hour)))
		until := h.clock.Now().Add(2 * time.Hour)
		h.signal(t, tools.WrapupSignal{Level: tools.WrapupSoft, Reason: "enough", Window: tools.WindowManual, Source: "web-ui", ResetsAt: &until})
		h.feed(id, cleanLine)
		if s := h.status(t, id); s != ChatStatusIdle {
			t.Errorf("status = %s", s)
		}
	})
	t.Run("the wrap-up state cannot be read", func(t *testing.T) {
		h := newResumeHarness(t)
		id := h.startBusy(t)
		h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(time.Hour)))
		h.store.wrapupMu.Lock()
		h.store.wrapupErr = errors.New("db down")
		h.store.wrapupMu.Unlock()
		h.feed(id, cleanLine)
		if s := h.status(t, id); s != ChatStatusIdle {
			t.Errorf("status = %s", s)
		}
	})
	t.Run("the operator wrote during the turn", func(t *testing.T) {
		h := newResumeHarness(t)
		id := h.startBusy(t)
		h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(time.Hour)))
		h.r.CancelResume(id)
		h.feed(id, cleanLine)
		if s := h.status(t, id); s != ChatStatusIdle {
			t.Errorf("status = %s", s)
		}
	})
}

func TestAMovedResetMovesTheResume(t *testing.T) {
	h := newResumeHarness(t)
	id := h.windDown(t)
	later := h.clock.Now().Add(3 * time.Hour)
	h.r.wrapupRateLimit("", fiveHour(0.9, later))
	h.tick(time.Second)
	h.r.wrapup.mu.Lock()
	at := h.r.wrapup.resumeAt[id]
	h.r.wrapup.mu.Unlock()
	if at.Unix() != later.Unix() {
		t.Fatalf("resume at %v, want %v", at, later)
	}
	h.tick(3 * time.Hour)
	settle()
	if h.resumes() != 0 {
		t.Error("resumed within a minute of the moved reset")
	}
	h.tick(time.Minute)
	waitFor(t, func() bool { return h.resumes() == 1 })
}

func TestSeveralWindDownsResumeWithinTheLimit(t *testing.T) {
	h := newResumeHarness(t)
	ids := []string{h.startBusy(t), h.startBusy(t), h.startBusy(t)}
	h.r.wrapupRateLimit("", fiveHour(0.9, h.clock.Now().Add(time.Hour)))
	for _, id := range ids {
		h.feed(id, cleanLine)
		h.r.stopProcess(id)
	}
	h.r.SetSettings(func() LLMSettings {
		s := defaultLLMSettings()
		s.MaxConversations = 2
		s.WrapupSettings.Resume = true
		return s
	})
	h.tick(61*time.Minute + time.Second)
	waitFor(t, func() bool { return h.resumes() == 2 })
	settle()
	running, limited := 0, ""
	for _, id := range ids {
		if h.status(t, id) == ChatStatusLimited {
			limited = id
		} else {
			running++
			h.r.stopProcess(id)
		}
	}
	if running != 2 || limited == "" {
		t.Fatalf("%d resumed, limited %q; want two resumed and one waiting for a place", running, limited)
	}
	h.tick(2 * time.Minute)
	waitFor(t, func() bool { return h.resumes() == 3 })
}
