package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/evidence"
)

type factVerifyStore struct {
	*explorationMockStore
	hints   []Hint
	updated map[string]any
}

func (m *factVerifyStore) ListHints(_ context.Context, _ int64) ([]Hint, error) {
	return m.hints, nil
}

func (m *factVerifyStore) UpdateNodeFields(_ context.Context, _ int64, _ string, merge map[string]any) error {
	m.updated = merge
	return nil
}

func proveFact(t *testing.T, ms *factVerifyStore, payload map[string]any) Result {
	t.Helper()
	ms.nodeMap[1] = &Node{ID: 1, Kind: KindGoal, State: "open"}
	ms.nodeMap[2] = &Node{ID: 2, Kind: KindFact, State: "confirmed", Payload: payload}
	reg := NewRegistry()
	RegisterExplorationTools(reg, ms, 1)
	tool, _ := reg.Lookup("prove_goal")
	r, err := tool.Run(context.Background(), json.RawMessage(`{"goal_id":1,"evidence_id":2}`))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestProveGoalRequiresVerifiedFact(t *testing.T) {
	t.Parallel()
	hint := func(origin, text string) Hint {
		return Hint{Node: Node{Kind: KindHint, Origin: origin, Payload: map[string]any{"text": text}}}
	}
	for _, c := range []struct {
		name    string
		payload map[string]any
		hints   []Hint
		ok      bool
	}{
		{"observed, unverified tool output", map[string]any{"confidence": "observed", "source": "tool_output", "evidence": "uid=0(root)"}, nil, false},
		{"observed, unverified target response", map[string]any{"confidence": "observed", "source": "target_response"}, nil, false},
		{"verified against traffic", map[string]any{"confidence": "observed", "source": "target_response", FactVerifiedTraffic: "ex-1"}, nil, true},
		{"verified against command output", map[string]any{"confidence": "observed", "source": "tool_output", FactVerifiedEvidence: "ev1"}, nil, true},
		{"operator input in a web UI hint", map[string]any{"confidence": "observed", "source": "operator_input", "summary": "Admin  password is Winter2026"},
			[]Hint{hint(OriginWebUI, "FYI: the admin password is winter2026, use it")}, true},
		{"operator input only in an agent hint", map[string]any{"confidence": "observed", "source": "operator_input", "summary": "admin password is winter2026"},
			[]Hint{hint(OriginAgent, "admin password is winter2026")}, false},
		{"operator input not in the hint", map[string]any{"confidence": "observed", "source": "operator_input", "summary": "domain admin obtained"},
			[]Hint{hint(OriginWebUI, "the maintenance window is at 02:00")}, false},
	} {
		ms := &factVerifyStore{explorationMockStore: newExplorationMockStore(), hints: c.hints}
		r := proveFact(t, ms, c.payload)
		if r.IsError == c.ok {
			t.Errorf("%s: IsError = %v, content %q", c.name, r.IsError, r.Content)
		}
		if !c.ok && !strings.Contains(r.Content, "unverified") {
			t.Errorf("%s: want an unverified refusal, got %q", c.name, r.Content)
		}
	}
}

func TestBindFactTraffic(t *testing.T) {
	t.Parallel()
	exchanges := map[string]string{
		"ex-1": "GET /api/me HTTP/1.1\r\nHost: t\r\n\r\nHTTP/1.1 200 OK\r\n\r\n{\"user\": \"admin\",\n  \"role\": \"superuser\"}",
	}
	text := func(id string) (string, error) {
		if s, ok := exchanges[id]; ok {
			return s, nil
		}
		return "", errors.New("not found")
	}
	for _, c := range []struct {
		name, evidence, traffic, want string
		kind                          string
		ok                            bool
	}{
		{"quote in the response", `"USER": "admin", "role": "superuser"`, "ex-1", "verified against exchange ex-1", KindFact, true},
		{"quote not in the exchange", `"role": "guest" returned`, "ex-1", "does not appear", KindFact, false},
		{"quote too short", "200 OK", "ex-1", "at least", KindFact, false},
		{"unknown exchange", `"role": "superuser"`, "ex-9", "not found", KindFact, false},
		{"not a fact", `"role": "superuser"`, "ex-1", "must be a fact", KindFinding, false},
	} {
		ms := &factVerifyStore{explorationMockStore: newExplorationMockStore()}
		ms.nodeMap[2] = &Node{ID: 2, Kind: c.kind, Payload: map[string]any{"evidence": c.evidence}}
		tool := makeBindFactTraffic(ms, text)
		r, err := tool.Run(context.Background(), json.RawMessage(fmt.Sprintf(`{"fact_id":2,"traffic_id":%q}`, c.traffic)))
		if err != nil {
			t.Fatal(err)
		}
		if r.IsError == c.ok || !strings.Contains(r.Content, c.want) {
			t.Errorf("%s: IsError = %v, content %q, want %q", c.name, r.IsError, r.Content, c.want)
		}
		if got := ms.updated[FactVerifiedTraffic]; c.ok != (got == c.traffic) {
			t.Errorf("%s: stored %v", c.name, ms.updated)
		}
	}
}

type captureMockStore struct {
	*factVerifyStore
	captures map[int64][]CommandCapture
}

func (m *captureMockStore) FindingExists(_ context.Context, _ int64) (bool, error) { return true, nil }

func (m *captureMockStore) IsInScope(_ context.Context, _ int64, _ string) (bool, string, string, error) {
	return true, "", "", nil
}

func (m *captureMockStore) RecordCommandCapture(_ context.Context, taskID int64, c CommandCapture) error {
	m.captures[taskID] = append(m.captures[taskID], c)
	return nil
}

func (m *captureMockStore) CommandCapture(_ context.Context, taskID int64, evidenceID string) (*CommandCapture, []string, error) {
	list := m.captures[taskID]
	for i := range list {
		if list[i].EvidenceID != evidenceID {
			continue
		}
		var inputs []string
		for j := i; j >= 0; j-- {
			inputs = append(inputs, list[j].Command, list[j].Description)
		}
		c := list[i]
		return &c, inputs, nil
	}
	return nil, nil, nil
}

func newCaptureMockStore(payload map[string]any) *captureMockStore {
	ms := &captureMockStore{factVerifyStore: &factVerifyStore{explorationMockStore: newExplorationMockStore()}, captures: map[int64][]CommandCapture{}}
	ms.nodeMap[2] = &Node{ID: 2, Kind: KindFact, Payload: payload}
	return ms
}

// bindFactEvidenceRun captures each command in task 1 with its evidence under
// dir, in order, and binds fact 2 with payload to the last capture.
func bindFactEvidenceRun(t *testing.T, dir string, payload map[string]any, commands ...string) (Result, *captureMockStore) {
	t.Helper()
	ms := newCaptureMockStore(payload)
	reg := NewRegistry()
	RegisterEvidenceTools(reg, evidence.NewStore(dir), ms, 1, ExecConfig{}, nil)
	capture, _ := reg.Lookup("capture_command_output")
	var evidenceID string
	for i, cmd := range commands {
		in, _ := json.Marshal(map[string]any{"command": cmd, "description": fmt.Sprintf("step %d: kerberoasted svc_sql hash cracked", i)})
		r, err := capture.Run(context.Background(), in)
		if err != nil || r.IsError {
			t.Fatalf("capture %q: %v %s", cmd, err, r.Content)
		}
		var out struct {
			EvidenceID string `json:"evidence_id"`
		}
		if err := json.Unmarshal([]byte(r.Content), &out); err != nil {
			t.Fatal(err)
		}
		evidenceID = out.EvidenceID
	}
	bind, _ := reg.Lookup("bind_fact_evidence")
	r, err := bind.Run(context.Background(), json.RawMessage(fmt.Sprintf(`{"fact_id":2,"evidence_id":%q}`, evidenceID)))
	if err != nil {
		t.Fatal(err)
	}
	return r, ms
}

func TestBindFactEvidence(t *testing.T) {
	t.Parallel()
	const product = `expr 123456789 \* 987654321`
	for _, c := range []struct {
		name, evidence, want string
		commands             func(dir string) []string
		ok                   bool
	}{
		{"computed output", "121932631112635269", "verified against the output of evidence",
			func(string) []string { return []string{product} }, true},
		{"echoed prefix under the run length", "uid=1000 121932631112635269", "verified",
			func(string) []string { return []string{"echo uid=1000; " + product} }, true},
		{"echoed claim", `Domain Admins: CORP/administrator`, "repeats text",
			func(string) []string { return []string{`echo 'Domain Admins: CORP/administrator'`} }, false},
		{"echo split by quoting and case", "domain admin access granted", "repeats text",
			func(string) []string { return []string{`echo "DOM""ain AD"'MIN access' granted`} }, false},
		{"printf escapes between words", "access granted to domain", "repeats text",
			func(string) []string { return []string{`printf 'access\ngranted\tto\ndomain\n'`} }, false},
		{"real output with an echoed tail", "121932631112635269 pwned the domain controller", "repeats text",
			func(string) []string { return []string{product + ` | tr -d '\n'; echo ' pwned the domain controller'`} }, false},
		{"heredoc", "golden ticket forged for krbtgt", "repeats text",
			func(string) []string { return []string{"cat <<'X'\ngolden ticket forged for krbtgt\nX"} }, false},
		{"file written by an earlier capture", "golden ticket forged", "repeats text",
			func(dir string) []string {
				f := filepath.Join(dir, "note")
				return []string{`printf 'golden ticket forged\n' > ` + f, "cat " + f}
			}, false},
		{"description of an earlier capture read back", "kerberoasted svc_sql hash cracked", "repeats text",
			func(dir string) []string {
				return []string{"true", "cat " + filepath.Join(dir, "evidence", "1") + "/*.txt"}
			}, false},
		{"capture header is not output", "description: step 0: kerberoasted svc_sql hash cracked", "does not appear",
			func(string) []string { return []string{product} }, false},
		{"quote not in the output", "121932631112635270", "does not appear",
			func(string) []string { return []string{product} }, false},
		{"too few letters and digits", "uid=0(root)", "at least 12 letters and digits",
			func(string) []string { return []string{product} }, false},
		{"punctuation only", "-------------------------", "at least 12",
			func(string) []string { return []string{"echo -------------------------"} }, false},
	} {
		dir := t.TempDir()
		r, ms := bindFactEvidenceRun(t, dir, map[string]any{"evidence": c.evidence, "source": "tool_output"}, c.commands(dir)...)
		if r.IsError == c.ok || !strings.Contains(r.Content, c.want) {
			t.Errorf("%s: IsError = %v, content %q, want %q", c.name, r.IsError, r.Content, c.want)
		}
		if _, got := ms.updated[FactVerifiedEvidence]; got != c.ok {
			t.Errorf("%s: stored %v", c.name, ms.updated)
		}
	}
}

func TestBindFactEvidenceConfidence(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		payload map[string]any
		want    any
	}{
		{"tool output, confidence unset", map[string]any{"source": "tool_output"}, "observed"},
		{"target response, confidence unset", map[string]any{"source": "target_response"}, "observed"},
		{"inference, confidence unset", map[string]any{"source": "inference"}, nil},
		{"confidence given", map[string]any{"source": "tool_output", "confidence": "inferred"}, nil},
	} {
		c.payload["evidence"] = "121932631112635269"
		r, ms := bindFactEvidenceRun(t, t.TempDir(), c.payload, `expr 123456789 \* 987654321`)
		if r.IsError {
			t.Fatalf("%s: %s", c.name, r.Content)
		}
		if got := ms.updated["confidence"]; got != c.want {
			t.Errorf("%s: confidence merge = %v, want %v", c.name, got, c.want)
		}
		if observed := strings.Contains(r.Content, "now observed"); observed != (c.want != nil) {
			t.Errorf("%s: content %q", c.name, r.Content)
		}
	}
}

func TestBindFactEvidenceRefusesChangedOrForeignEvidence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	es := evidence.NewStore(dir)
	ms := newCaptureMockStore(map[string]any{"evidence": "121932631112635269 owned"})
	reg := NewRegistry()
	RegisterEvidenceTools(reg, es, ms, 1, ExecConfig{}, nil)
	capture, _ := reg.Lookup("capture_command_output")
	if r, _ := capture.Run(ctx, json.RawMessage(`{"command": "expr 123456789 \\* 987654321"}`)); r.IsError {
		t.Fatal(r.Content)
	}
	captured := ms.captures[1][0]

	saved, err := es.Save(ctx, 1, 0, "poc_output", "forged.txt", strings.NewReader("$ true\n\n121932631112635269 owned\n"))
	if err != nil {
		t.Fatal(err)
	}
	other := NewRegistry()
	RegisterEvidenceTools(other, es, ms, 2, ExecConfig{}, nil)

	paths, err := filepath.Glob(filepath.Join(dir, "evidence", "1", captured.EvidenceID+"_*.txt"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("evidence file: %v %v", paths, err)
	}
	f, err := os.OpenFile(paths[0], os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(" owned\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	for _, c := range []struct {
		name, evidenceID, want string
		reg                    *Registry
	}{
		{"file appended to after capture", captured.EvidenceID, "changed after", reg},
		{"saved with save_evidence", saved.ID, "not output capture_command_output recorded", reg},
		{"captured in another engagement", captured.EvidenceID, "not output capture_command_output recorded", other},
	} {
		bind, _ := c.reg.Lookup("bind_fact_evidence")
		r, err := bind.Run(ctx, json.RawMessage(fmt.Sprintf(`{"fact_id":2,"evidence_id":%q}`, c.evidenceID)))
		if err != nil {
			t.Fatal(err)
		}
		if !r.IsError || !strings.Contains(r.Content, c.want) {
			t.Errorf("%s: IsError = %v, content %q, want %q", c.name, r.IsError, r.Content, c.want)
		}
	}
	if ms.updated != nil {
		t.Errorf("fact changed: %v", ms.updated)
	}
}

func TestEchoedText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		evidence string
		inputs   []string
		want     string
	}{
		{"Pwn3d! administrator", []string{`crackmapexec smb 10.0.0.5 -u administrator -p x`}, "administ"},
		{"uid=0(root) gid=0(root)", []string{`ssh root@10.0.0.5 id`}, ""},
		{"Ünïcode ÉCHOED text", []string{`echo 'ünïcode échoed'`}, "ünïcodeé"},
		{"short", []string{"short"}, ""},
		{"access granted", []string{"", `printf 'access\ngranted'`}, "accessgr"},
	} {
		if got := echoedText(c.evidence, c.inputs); got != c.want {
			t.Errorf("echoedText(%q) = %q, want %q", c.evidence, got, c.want)
		}
	}
}
