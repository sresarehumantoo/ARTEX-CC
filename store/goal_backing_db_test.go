package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func addTestLead(t *testing.T, s *Store, taskID, expID int64) (int64, int64) {
	t.Helper()
	id, node, err := s.AddFinding(context.Background(), tools.FindingInput{
		TaskID: taskID, ExplorationID: expID, VulnClass: "sqli", Severity: "high", Summary: "nuclei: sqli",
		Worker: "scanner:nuclei", Status: tools.FindingStatusLead,
	})
	if err != nil {
		t.Fatalf("AddFinding: %v", err)
	}
	return id, node
}

func openGoal(t *testing.T, s *Store, expID int64, text string) int64 {
	t.Helper()
	res, err := s.AddGoals(context.Background(), expID, []tools.GoalInput{{Text: text}}, true)
	if err != nil || len(res.Created) != 1 {
		t.Fatalf("AddGoals = %+v, %v", res, err)
	}
	return res.Created[0].ID
}

func proveGoal(t *testing.T, s *Store, expID, goal, node int64) {
	t.Helper()
	if err := s.ProveGoal(context.Background(), expID, goal, node); err != nil {
		t.Fatalf("ProveGoal(%d, %d): %v", goal, node, err)
	}
}

func bindCapture(t *testing.T, s *Store, taskID, finding int64) {
	t.Helper()
	if err := s.BindFindingEvidence(context.Background(), taskID, finding, fmt.Sprintf("ev-backing-%d", finding), "proof", 0); err != nil {
		t.Fatalf("BindFindingEvidence: %v", err)
	}
}

func TestWeakerRebindRefusedWhileMetGoalRestsOnIt(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name    string
		from    string
		to      string
		finding func(*testing.T, *Store, int64, int64) (int64, int64)
		prepare func(t *testing.T, taskID, expID, finding, goal int64)
		refused bool
	}{
		{name: "proof to supporting", from: "proof", to: "supporting", refused: true},
		{name: "verification to baseline", from: "verification", to: "baseline", refused: true},
		{name: "proof to verification", from: "proof", to: "verification"},
		{name: "another exchange backs it", from: "proof", to: "supporting",
			prepare: func(t *testing.T, taskID, _, finding, _ int64) {
				bindAll(t, s, taskID, finding, boundTraffic{snapshot: "ex-2", role: "verification", position: 1})
			}},
		{name: "only supporting traffic beside it", from: "proof", to: "supporting", refused: true,
			prepare: func(t *testing.T, taskID, _, finding, _ int64) {
				bindAll(t, s, taskID, finding, boundTraffic{snapshot: "ex-2", role: "supporting", position: 1})
			}},
		{name: "a capture backs it", from: "proof", to: "supporting",
			prepare: func(t *testing.T, taskID, _, finding, _ int64) { bindCapture(t, s, taskID, finding) }},
		{name: "another finding proves the goal", from: "proof", to: "supporting",
			prepare: func(t *testing.T, taskID, expID, _, goal int64) {
				_, node := addTestFinding(t, s, taskID, expID)
				proveGoal(t, s, expID, goal, node)
			}},
		{name: "an unbacked lead also linked to the goal", from: "proof", to: "supporting", refused: true,
			prepare: func(t *testing.T, taskID, expID, _, goal int64) {
				_, node := addTestLead(t, s, taskID, expID)
				if err := s.AddEdge(ctx, node, RelProves, goal); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "goal reopened", from: "proof", to: "supporting",
			prepare: func(t *testing.T, _, expID, _, goal int64) {
				if _, err := s.ReopenNode(ctx, expID, goal, "web-ui", "redo"); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "reported finding", from: "proof", to: "supporting", finding: addTestFinding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskID, expID := testEngagement(t, s, "weaken")
			add := tc.finding
			if add == nil {
				add = addTestLead
			}
			finding, node := add(t, s, taskID, expID)
			bindAll(t, s, taskID, finding, boundTraffic{snapshot: "ex-1", role: tc.from, note: "shows it"})
			goal := openGoal(t, s, expID, "own the box")
			proveGoal(t, s, expID, goal, node)
			if tc.prepare != nil {
				tc.prepare(t, taskID, expID, finding, goal)
			}
			state := goalState(t, s, goal)

			err := s.BindFindingTraffic(ctx, taskID, finding, "ex-1", tc.to, "changed", 5)
			got := findingBindings(t, s, finding)
			if tc.refused {
				if err == nil {
					t.Fatal("the rebind was taken, want it refused")
				}
				for _, want := range []string{fmt.Sprintf(`#%d "own the box"`, goal), "proof or verification first", "dismiss_finding"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %q, want it to contain %q", err, want)
					}
				}
				if want := (boundTraffic{snapshot: "ex-1", role: tc.from, note: "shows it"}); got[0] != want {
					t.Errorf("binding = %+v, want %+v unchanged", got[0], want)
				}
			} else {
				if err != nil {
					t.Fatalf("BindFindingTraffic: %v", err)
				}
				if got[len(got)-1].role != tc.to {
					t.Errorf("bindings = %+v, want ex-1 as %s", got, tc.to)
				}
			}
			if after := goalState(t, s, goal); after != state {
				t.Errorf("goal state = %q, want %q", after, state)
			}
		})
	}
}

func TestWeakerRebindLeavesUnbackedLeadsAlone(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	taskID, expID := testEngagement(t, s, "weaken-legacy")
	lead, node := addTestLead(t, s, taskID, expID)
	provedGoal(t, s, expID, node)
	bindAll(t, s, taskID, lead,
		boundTraffic{snapshot: "ex-1", role: "supporting"},
		boundTraffic{snapshot: "ex-1", role: "baseline"})
}

func TestProveGoalRefusesUnbackedLead(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, expID := testEngagement(t, s, "prove-unbacked")
	lead, node := addTestLead(t, s, taskID, expID)
	bindAll(t, s, taskID, lead, boundTraffic{snapshot: "ex-1", role: "supporting"})
	goal := openGoal(t, s, expID, "own the box")

	if err := s.ProveGoal(ctx, expID, goal, node); !errors.Is(err, tools.ErrUnbackedLead) {
		t.Fatalf("ProveGoal = %v, want ErrUnbackedLead", err)
	}
	if got := goalState(t, s, goal); got != "open" {
		t.Errorf("goal state = %q, want open", got)
	}
	bindCapture(t, s, taskID, lead)
	proveGoal(t, s, expID, goal, node)
}

// waitBlockedBy returns once a backend waits on a lock pid holds.
func waitBlockedBy(t *testing.T, s *Store, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting bool
		if err := s.QueryRowContext(context.Background(),
			`SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, pid,
		).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing waited on the open transaction")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWeakerRebindWaitsForProveGoal(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, expID := testEngagement(t, s, "weaken-waits")
	lead, node := addTestLead(t, s, taskID, expID)
	bindAll(t, s, taskID, lead, boundTraffic{snapshot: "ex-1", role: "proof"})
	goal := openGoal(t, s, expID, "own the box")

	// The locks and writes of a ProveGoal that has checked the backing and not
	// committed yet.
	tx, pid := txPID(t, s)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`SELECT id FROM exploration_nodes WHERE id = $1 FOR SHARE`, []any{node}},
		{`SELECT id FROM exploration_nodes WHERE id = $1 FOR NO KEY UPDATE`, []any{goal}},
		{`INSERT INTO exploration_edges(exploration_id, src_id, rel, dst_id) VALUES ($1, $2, 'proves', $3)`, []any{expID, node, goal}},
		{`UPDATE exploration_nodes SET state = 'met' WHERE id = $1`, []any{goal}},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}

	bound := make(chan error, 1)
	go func() { bound <- s.BindFindingTraffic(ctx, taskID, lead, "ex-1", "supporting", "", 0) }()
	waitBlockedBy(t, s, pid)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-bound; err == nil || !strings.Contains(err.Error(), "own the box") {
		t.Errorf("BindFindingTraffic = %v, want it refused for the goal proved meanwhile", err)
	}
	if got := findingBindings(t, s, lead); got[0].role != "proof" {
		t.Errorf("role = %q, want proof", got[0].role)
	}
}

func TestWeakerRebindRacesProveGoal(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, expID := testEngagement(t, s, "weaken-race")

	for round := range 60 {
		lead, node := addTestLead(t, s, taskID, expID)
		bindAll(t, s, taskID, lead, boundTraffic{snapshot: "ex-1", role: "proof"})
		goal := openGoal(t, s, expID, fmt.Sprintf("goal %d", round))

		start := make(chan struct{})
		var wg sync.WaitGroup
		var bindErr, proveErr error
		wg.Go(func() {
			<-start
			bindErr = s.BindFindingTraffic(ctx, taskID, lead, "ex-1", "supporting", "", 0)
		})
		wg.Go(func() {
			<-start
			proveErr = s.ProveGoal(ctx, expID, goal, node)
		})
		close(start)
		wg.Wait()

		role, state := findingBindings(t, s, lead)[0].role, goalState(t, s, goal)
		switch {
		case bindErr == nil && errors.Is(proveErr, tools.ErrUnbackedLead) && role == "supporting" && state == "open":
		case proveErr == nil && bindErr != nil && strings.Contains(bindErr.Error(), "met goal") && role == "proof" && state == "met":
		default:
			t.Fatalf("round %d: bind %v, prove %v, role %s, goal %s; want exactly one to win", round, bindErr, proveErr, role, state)
		}
	}
}

func TestWeakerRebindDoesNotDeadlock(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()

	for round := range 40 {
		taskID, expID := testEngagement(t, s, "weaken-deadlock")
		f1, n1 := addTestLead(t, s, taskID, expID)
		f2, n2 := addTestLead(t, s, taskID, expID)
		f3, _ := addTestFinding(t, s, taskID, expID)
		for _, f := range []int64{f1, f2} {
			bindAll(t, s, taskID, f, boundTraffic{snapshot: "ex-1", role: "proof"})
		}
		intent := doneIntent(t, s, expID, "found it")
		if err := s.AddEdge(ctx, intent, RelYields, n1); err != nil {
			t.Fatal(err)
		}
		goal, other := openGoal(t, s, expID, "first"), openGoal(t, s, expID, "second")
		proveGoal(t, s, expID, goal, n1)
		proveGoal(t, s, expID, goal, n2)

		ops := map[string]func() error{
			"weaken 1": func() error { return s.BindFindingTraffic(ctx, taskID, f1, "ex-1", "supporting", "", 0) },
			"weaken 2": func() error { return s.BindFindingTraffic(ctx, taskID, f2, "ex-1", "supporting", "", 0) },
			"prove":    func() error { return s.ProveGoal(ctx, expID, other, n2) },
			"merge":    func() error { _, err := s.MergeFindings(ctx, taskID, f3, []int64{f2}); return err },
			"dismiss":  func() error { return s.DismissFinding(ctx, taskID, f1, "false positive") },
			"reopen":   func() error { _, err := s.ReopenNode(ctx, expID, intent, "web-ui", "redo"); return err },
			"goals": func() error {
				_, err := s.AddGoals(ctx, expID, []tools.GoalInput{{Text: "third"}}, true)
				return err
			},
			"complete": func() error { return s.CompleteEngagement(ctx, taskID, "") },
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for name, op := range ops {
			wg.Go(func() {
				<-start
				if err := op(); err != nil && strings.Contains(err.Error(), "deadlock") {
					t.Errorf("round %d: %s: %v", round, name, err)
				}
			})
		}
		close(start)
		wg.Wait()
	}
}

func TestMergeIntoUnbackedLeadRefusedWhileGoalRestsOnIt(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	setup := func(t *testing.T) (taskID, expID, lead, reported, goal int64) {
		taskID, expID = testEngagement(t, s, "merge-unbacked")
		lead, _ = addTestLead(t, s, taskID, expID)
		reported, node := addTestFinding(t, s, taskID, expID)
		goal = openGoal(t, s, expID, "own the box")
		proveGoal(t, s, expID, goal, node)
		return
	}
	merge := func(t *testing.T, taskID, primary int64, secondaries ...int64) {
		t.Helper()
		if _, err := s.MergeFindings(ctx, taskID, primary, secondaries); err != nil {
			t.Fatalf("MergeFindings: %v", err)
		}
	}
	met := func(t *testing.T, goal int64) {
		t.Helper()
		if got := goalState(t, s, goal); got != "met" {
			t.Errorf("goal state = %q, want met", got)
		}
	}

	t.Run("refused", func(t *testing.T) {
		taskID, _, lead, reported, goal := setup(t)
		bindAll(t, s, taskID, reported, boundTraffic{snapshot: "ex-1", role: "supporting"})
		_, err := s.MergeFindings(ctx, taskID, lead, []int64{reported})
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf(`#%d "own the box"`, goal)) || !strings.Contains(err.Error(), "as primary_id instead") {
			t.Fatalf("MergeFindings = %v, want it refused naming the goal and the other merge", err)
		}
		if into, _ := findingState(t, s, reported); into != nil {
			t.Errorf("the refused merge marked finding %d merged into %d", reported, *into)
		}
		if got := findingBindings(t, s, lead); len(got) != 0 {
			t.Errorf("the refused merge left bindings %+v", got)
		}
		met(t, goal)
		merge(t, taskID, reported, lead)
		met(t, goal)
	})
	t.Run("lead backed first", func(t *testing.T) {
		taskID, _, lead, reported, goal := setup(t)
		bindAll(t, s, taskID, lead, boundTraffic{snapshot: "ex-1", role: "proof"})
		merge(t, taskID, lead, reported)
		met(t, goal)
	})
	t.Run("another merged finding brings the traffic", func(t *testing.T) {
		taskID, expID, lead, reported, goal := setup(t)
		backed, _ := addTestFinding(t, s, taskID, expID)
		bindAll(t, s, taskID, backed, boundTraffic{snapshot: "ex-1", role: "verification"})
		merge(t, taskID, lead, reported, backed)
		met(t, goal)
	})
	t.Run("another merged finding brings the capture", func(t *testing.T) {
		taskID, expID, lead, reported, goal := setup(t)
		backed, _ := addTestFinding(t, s, taskID, expID)
		bindCapture(t, s, taskID, backed)
		merge(t, taskID, lead, reported, backed)
		met(t, goal)
	})
	t.Run("another finding proves the goal", func(t *testing.T) {
		taskID, expID, lead, reported, goal := setup(t)
		_, node := addTestFinding(t, s, taskID, expID)
		proveGoal(t, s, expID, goal, node)
		merge(t, taskID, lead, reported)
		met(t, goal)
	})
}

func TestUnbackedLeadDoesNotKeepGoalMet(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	setup := func(t *testing.T) (taskID, expID, finding, node, goal int64) {
		taskID, expID = testEngagement(t, s, "unbacked-proof")
		lead, leadNode := addTestLead(t, s, taskID, expID)
		bindAll(t, s, taskID, lead, boundTraffic{snapshot: "ex-1", role: "proof"})
		finding, node = addTestFinding(t, s, taskID, expID)
		goal = openGoal(t, s, expID, "own the box")
		proveGoal(t, s, expID, goal, leadNode)
		proveGoal(t, s, expID, goal, node)
		bindAll(t, s, taskID, lead, boundTraffic{snapshot: "ex-1", role: "supporting"})
		if err := s.CompleteEngagement(ctx, taskID, ""); err != nil {
			t.Fatal(err)
		}
		return
	}
	reopened := func(t *testing.T, taskID, goal int64) {
		t.Helper()
		if got := goalState(t, s, goal); got != "open" {
			t.Errorf("goal state = %q, want open", got)
		}
		if task, exp := engagementStatus(t, s, taskID); task != "running" || exp != "open" {
			t.Errorf("engagement status = %s/%s, want running/open", task, exp)
		}
	}

	t.Run("dismiss the other proof", func(t *testing.T) {
		taskID, _, finding, _, goal := setup(t)
		if err := s.DismissFinding(ctx, taskID, finding, "false positive"); err != nil {
			t.Fatal(err)
		}
		reopened(t, taskID, goal)
	})
	t.Run("reopen the intent behind the other proof", func(t *testing.T) {
		taskID, expID, _, node, goal := setup(t)
		intent := doneIntent(t, s, expID, "found it")
		if err := s.AddEdge(ctx, intent, RelYields, node); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReopenNode(ctx, expID, intent, "web-ui", "redo"); err != nil {
			t.Fatal(err)
		}
		reopened(t, taskID, goal)
	})
}

func TestAddGoalsReopensAchievedEngagement(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	setGoals := func(t *testing.T, expID int64, text string, appendGoals bool) {
		t.Helper()
		if _, err := s.AddGoals(ctx, expID, []tools.GoalInput{{Text: text}}, appendGoals); err != nil {
			t.Fatalf("AddGoals: %v", err)
		}
	}

	for _, tc := range []struct {
		name     string
		existing bool
		text     string
		append   bool
		failed   bool
		want     string
	}{
		{name: "append", existing: true, text: "new", append: true, want: "running/open"},
		{name: "append a duplicate", existing: true, text: " OWN the box", append: true, want: "done/achieved"},
		{name: "goals already set", existing: true, text: "new", want: "done/achieved"},
		{name: "first goals", text: "new", want: "running/open"},
		{name: "failed engagement", existing: true, text: "new", append: true, failed: true, want: "failed/failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskID, expID := testEngagement(t, s, "add-goals-reopen")
			if tc.existing {
				_, node := addTestFinding(t, s, taskID, expID)
				setGoals(t, expID, "own the box", false)
				goals, err := s.ListNodes(ctx, expID, KindGoal, 10)
				if err != nil || len(goals) != 1 {
					t.Fatalf("goals = %v, %v", goals, err)
				}
				proveGoal(t, s, expID, goals[0].ID, node)
			}
			if err := s.CompleteEngagement(ctx, taskID, ""); err != nil {
				t.Fatal(err)
			}
			if tc.failed {
				if _, err := s.ExecContext(ctx, `UPDATE explorations SET status = 'failed' WHERE id = $1`, expID); err != nil {
					t.Fatal(err)
				}
				if err := s.SetTaskStatus(taskID, "failed"); err != nil {
					t.Fatal(err)
				}
			}
			setGoals(t, expID, tc.text, tc.append)
			if task, exp := engagementStatus(t, s, taskID); task+"/"+exp != tc.want {
				t.Errorf("engagement status = %s/%s, want %s", task, exp, tc.want)
			}
		})
	}
}

func TestParallelWeakerRebindsKeepOneProof(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()
	taskID, expID := testEngagement(t, s, "weaken-both")

	for round := range 40 {
		goal := openGoal(t, s, expID, fmt.Sprintf("goal %d", round))
		var leads [2]int64
		for i := range leads {
			lead, node := addTestLead(t, s, taskID, expID)
			bindAll(t, s, taskID, lead, boundTraffic{snapshot: "ex-1", role: "proof"})
			proveGoal(t, s, expID, goal, node)
			leads[i] = lead
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		var errs [2]error
		for i, lead := range leads {
			wg.Go(func() {
				<-start
				errs[i] = s.BindFindingTraffic(ctx, taskID, lead, "ex-1", "supporting", "", 0)
			})
		}
		close(start)
		wg.Wait()

		refused, backed := 0, 0
		for i, lead := range leads {
			if errs[i] != nil {
				if !strings.Contains(errs[i].Error(), "met goal") {
					t.Fatalf("round %d: %v", round, errs[i])
				}
				refused++
			}
			if findingBindings(t, s, lead)[0].role == "proof" {
				backed++
			}
		}
		if state := goalState(t, s, goal); refused != 1 || backed != 1 || state != "met" {
			t.Fatalf("round %d: %d refused, %d leads backed, goal %s; want 1, 1 and met", round, refused, backed, state)
		}
	}
}

// txPID begins a transaction that holds locks other calls will wait on, and
// returns it with its backend's pid.
func txPID(t *testing.T, s *Store) (*sql.Tx, int) {
	t.Helper()
	tx, err := s.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	var pid int
	if err := tx.QueryRowContext(context.Background(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	return tx, pid
}

func TestWeakerBindSeesProofBoundMeanwhile(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()

	for _, before := range []string{"", "supporting"} {
		t.Run("bound before as "+before, func(t *testing.T) {
			taskID, expID := testEngagement(t, s, "weaken-unseen")
			lead, node := addTestLead(t, s, taskID, expID)
			if before != "" {
				bindAll(t, s, taskID, lead, boundTraffic{snapshot: "ex-1", role: before})
			}
			goal := openGoal(t, s, expID, "own the box")

			// A proof bind, and a proof of the goal with it, that commit while
			// the weaker bind is under way.
			tx, pid := txPID(t, s)
			if _, err := tx.ExecContext(ctx, bindTrafficSQL, lead, "ex-1", "proof", "", 0, taskID); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO exploration_edges(exploration_id, src_id, rel, dst_id) VALUES ($1, $2, 'proves', $3)`, expID, node, goal); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE exploration_nodes SET state = 'met' WHERE id = $1`, goal); err != nil {
				t.Fatal(err)
			}
			bound := make(chan error, 1)
			go func() { bound <- s.BindFindingTraffic(ctx, taskID, lead, "ex-1", "supporting", "", 0) }()
			waitBlockedBy(t, s, pid)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-bound; err == nil || !strings.Contains(err.Error(), "own the box") {
				t.Errorf("BindFindingTraffic = %v, want it refused for the proof bound meanwhile", err)
			}
			if role, state := findingBindings(t, s, lead)[0].role, goalState(t, s, goal); role != "proof" || state != "met" {
				t.Errorf("role %s, goal %s; want proof and met", role, state)
			}
		})
	}
}

func TestProofBindDoesNotWaitForTheEngagement(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	taskID, expID := testEngagement(t, s, "proof-bind-lock")
	lead, _ := addTestLead(t, s, taskID, expID)
	tx, _ := txPID(t, s)
	if err := lockTaskExploration(context.Background(), tx, taskID); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"proof", "verification"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := s.BindFindingTraffic(ctx, taskID, lead, "ex-1", role, "", 0); err != nil {
			t.Errorf("bind as %s while the engagement is locked: %v", role, err)
		}
		cancel()
	}
}

func TestBindsRaceGoalChanges(t *testing.T) {
	t.Parallel()
	s := testDB(t)
	ctx := context.Background()

	for round := range 60 {
		taskID, expID := testEngagement(t, s, "bind-race")
		l1, n1 := addTestLead(t, s, taskID, expID)
		l2, n2 := addTestLead(t, s, taskID, expID)
		reported, n3 := addTestFinding(t, s, taskID, expID)
		bindAll(t, s, taskID, l1, boundTraffic{snapshot: "ex-1", role: "supporting"})
		bindAll(t, s, taskID, l2, boundTraffic{snapshot: "ex-1", role: "proof"})
		goal := openGoal(t, s, expID, "own the box")
		proveGoal(t, s, expID, goal, n2)
		if round%2 == 0 {
			proveGoal(t, s, expID, goal, n3)
		}

		bind := func(lead int64, role string) func() error {
			return func() error { return s.BindFindingTraffic(ctx, taskID, lead, "ex-1", role, "", 0) }
		}
		ops := []func() error{
			bind(l1, "proof"), bind(l1, "supporting"), bind(l1, "baseline"),
			bind(l2, "supporting"), bind(l2, "verification"), bind(l2, "supporting"),
			func() error { return s.ProveGoal(ctx, expID, goal, n1) },
			func() error { return s.ProveGoal(ctx, expID, goal, n2) },
			func() error { return s.DismissFinding(ctx, taskID, reported, "false positive") },
		}
		if round%3 == 0 {
			ops = append(ops, func() error { _, err := s.MergeFindings(ctx, taskID, l1, []int64{l2}); return err })
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, op := range ops {
			wg.Go(func() {
				<-start
				if err := op(); err != nil && strings.Contains(err.Error(), "deadlock") {
					t.Errorf("round %d: %v", round, err)
				}
			})
		}
		close(start)
		wg.Wait()

		if goalState(t, s, goal) != "met" {
			continue
		}
		var live bool
		if err := s.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM exploration_edges pe JOIN exploration_nodes src ON src.id = pe.src_id
			WHERE pe.dst_id = $1 AND pe.rel = 'proves' AND `+liveProofSource+`)`, goal).Scan(&live); err != nil {
			t.Fatal(err)
		}
		if !live {
			t.Fatalf("round %d: the goal is met without a live proof", round)
		}
	}
}
