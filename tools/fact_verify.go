package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/SREsAreHumanToo/ARTEX-CC/evidence"
)

// FactVerifiedTraffic is the fact payload key bind_fact_traffic sets to the
// recorded exchange that contains the fact's evidence quote. Only the server
// writes it: record_fact builds its payload from named fields.
const FactVerifiedTraffic = "verified_traffic_id"

// FactVerifiedEvidence is the fact payload key bind_fact_evidence sets to the
// capture_command_output evidence whose output contains the fact's evidence
// quote. Like FactVerifiedTraffic, only the server writes it.
const FactVerifiedEvidence = "verified_evidence_id"

// minEvidenceQuote is the shortest normalized evidence quote bind_fact_traffic
// accepts, so a fragment such as "200" or "admin" cannot match by chance.
const minEvidenceQuote = 12

func normalizeQuote(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// factVerified reports whether a fact may prove a goal: its evidence quote was
// found in a recorded exchange or in captured command output, or it is
// operator input whose summary an operator's web UI hint contains. why says
// how to verify it otherwise.
func factVerified(ctx context.Context, store Store, explorationID int64, fact *Node) (ok bool, why string, err error) {
	if id, _ := fact.Payload[FactVerifiedTraffic].(string); id != "" {
		return true, "", nil
	}
	if id, _ := fact.Payload[FactVerifiedEvidence].(string); id != "" {
		return true, "", nil
	}
	source, _ := fact.Payload["source"].(string)
	if source == "operator_input" {
		summary, _ := fact.Payload["summary"].(string)
		if want := normalizeQuote(summary); want != "" {
			hints, err := store.ListHints(ctx, explorationID)
			if err != nil {
				return false, "", err
			}
			for _, h := range hints {
				if h.Origin != OriginWebUI {
					continue
				}
				if text, _ := h.Payload["text"].(string); strings.Contains(normalizeQuote(text), want) {
					return true, "", nil
				}
			}
		}
		return false, "its summary is not contained in any operator hint from the web UI", nil
	}
	return false, "bind it to the recorded exchange its evidence quotes with bind_fact_traffic, or to the capture_command_output evidence it quotes with bind_fact_evidence, or prove the goal with a finding", nil
}

// verifiedFields is the payload merge that marks fact verified under key. A
// tool_output or target_response fact that left its confidence unset is
// labeled observed: the server has now seen its quote, so the label is all
// prove_goal would still be missing.
func verifiedFields(fact *Node, key, id string) (merge map[string]any, observed bool) {
	merge = map[string]any{key: id}
	confidence, _ := fact.Payload["confidence"].(string)
	source, _ := fact.Payload["source"].(string)
	if strings.TrimSpace(confidence) == "" && (source == "tool_output" || source == "target_response") {
		merge["confidence"] = "observed"
		observed = true
	}
	return merge, observed
}

func verifiedMessage(factID int64, against string, observed bool) string {
	msg := fmt.Sprintf("fact %d verified against %s", factID, against)
	if observed {
		msg += "; its confidence was unset and is now observed"
	}
	return msg
}

func makeBindFactTraffic(store Store, exchangeText func(id string) (string, error)) Tool {
	return Tool{
		Name:     "bind_fact_traffic",
		Category: CategoryExploration,
		Description: "Verify a fact against captured traffic so it can prove a goal. " +
			"The server reads the exchange and checks that the fact's evidence line appears in its request or response " +
			"(case and whitespace ignored; decoded body; at least " + fmt.Sprint(minEvidenceQuote) + " characters). " +
			"On a match the fact is marked verified, and a tool_output or target_response fact with no confidence becomes observed; " +
			"prove_goal accepts a fact only when it is verified this way or with bind_fact_evidence, " +
			"or when it is operator_input whose summary an operator hint contains. " +
			"Quote the exchange exactly in record_fact's evidence, then call this with the traffic_search id.",
		Schema: obj(map[string]any{
			"fact_id":    intp("fact node id"),
			"traffic_id": str("exchange id from traffic_search/traffic_get whose request or response contains the fact's evidence"),
		}, "fact_id", "traffic_id"),
		Run: func(ctx context.Context, in json.RawMessage) (Result, error) {
			var a struct {
				FactID    json.RawMessage `json:"fact_id"`
				TrafficID string          `json:"traffic_id"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return errResult("invalid input: " + err.Error()), nil
			}
			factID := pid(a.FactID)
			trafficID := strings.TrimSpace(a.TrafficID)
			if factID <= 0 || trafficID == "" {
				return errResult("fact_id and traffic_id are required"), nil
			}
			node, err := store.NodeDetail(ctx, factID)
			if err != nil || node == nil || node.Kind != KindFact {
				return errResult("fact_id must be a fact node"), nil
			}
			evidence, _ := node.Payload["evidence"].(string)
			quote := normalizeQuote(evidence)
			if len(quote) < minEvidenceQuote {
				return errResult(fmt.Sprintf("fact %d needs an evidence line of at least %d characters quoted from the exchange; record a new fact with one", factID, minEvidenceQuote)), nil
			}
			text, err := exchangeText(trafficID)
			if err != nil {
				return errResult(fmt.Sprintf("traffic %q: %s", trafficID, err.Error())), nil
			}
			if !strings.Contains(normalizeQuote(text), quote) {
				return errResult(fmt.Sprintf("fact %d not verified: its evidence does not appear in exchange %s (bodies stored as blobs are not searched)", factID, trafficID)), nil
			}
			merge, observed := verifiedFields(node, FactVerifiedTraffic, trafficID)
			if err := store.UpdateNodeFields(ctx, factID, "", merge); err != nil {
				return errResult("bind_fact_traffic failed: " + err.Error()), nil
			}
			return textResult(verifiedMessage(factID, "exchange "+trafficID, observed)), nil
		},
	}
}

// minEvidenceAlnum is the fewest letters and digits a fact's evidence quote
// needs for bind_fact_evidence, so punctuation cannot make up its length.
const minEvidenceAlnum = 12

// echoRun is the length, in letters and digits, of the shortest stretch of a
// fact's evidence that refuses bind_fact_evidence when the command or
// description of a capture in the engagement holds it too. Text written into
// a command (echo, printf, a heredoc, a file one command writes and a later
// one reads, a saved capture's header) comes back in its output without
// anything having been observed.
const echoRun = 8

// squash keeps only the letters and digits of s, lowercased, so quoting,
// escaping and spacing in a command cannot hide its text from echoedText.
func squash(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// dropEscapes removes each backslash with the character after it, so an
// escape such as printf's \n between two words leaves no letter behind.
func dropEscapes(s string) string {
	var b strings.Builder
	escaped := false
	for _, r := range s {
		switch {
		case escaped:
			escaped = false
		case r == '\\':
			escaped = true
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// echoedText returns a stretch of echoRun letters and digits of evidence that
// one of inputs also holds, both as squash leaves them, or "" when none does.
func echoedText(evidence string, inputs []string) string {
	ev := []rune(squash(evidence))
	runs := map[string]bool{}
	for i := 0; i+echoRun <= len(ev); i++ {
		runs[string(ev[i:i+echoRun])] = true
	}
	if len(runs) == 0 {
		return ""
	}
	for _, in := range inputs {
		for _, text := range []string{squash(in), squash(dropEscapes(in))} {
			var starts []int
			for i := range text {
				starts = append(starts, i)
			}
			starts = append(starts, len(text))
			for i := 0; i+echoRun < len(starts); i++ {
				if run := text[starts[i]:starts[i+echoRun]]; runs[run] {
					return run
				}
			}
		}
	}
	return ""
}

func makeBindFactEvidence(es *evidence.Store, store Store, taskID int64) Tool {
	return Tool{
		Name:     "bind_fact_evidence",
		Category: CategoryExploration,
		Description: "Verify a fact against captured command output so it can prove a goal, for protocols the recording proxy does not see (SSH, SMB, LDAP). " +
			"Run the command with capture_command_output (finding_id may be omitted), quote its output exactly in record_fact's evidence, then call this with the evidence_id. " +
			"The server reads the output capture_command_output recorded in this engagement, refuses a file changed since, and checks that the fact's evidence line appears in the output " +
			"(case and whitespace ignored; at least " + fmt.Sprint(minEvidenceAlnum) + " letters and digits). " +
			"It refuses evidence that repeats " + fmt.Sprint(echoRun) + " or more consecutive letters and digits of the command or description of that capture or of one before it in this engagement, " +
			"ignoring case, spacing, quoting and backslash escapes, since text written into a command (echo, printf, a heredoc, a file written earlier) is not an observation; " +
			"so quote output lines that do not repeat the command's hosts, users or arguments. " +
			"On a match the fact is marked verified, and a tool_output or target_response fact with no confidence becomes observed.",
		Schema: obj(map[string]any{
			"fact_id":     intp("fact node id"),
			"evidence_id": str("evidence_id capture_command_output returned for the command whose output the fact's evidence quotes"),
		}, "fact_id", "evidence_id"),
		Run: func(ctx context.Context, in json.RawMessage) (Result, error) {
			var a struct {
				FactID     json.RawMessage `json:"fact_id"`
				EvidenceID string          `json:"evidence_id"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return errResult("invalid input: " + err.Error()), nil
			}
			factID := pid(a.FactID)
			evidenceID := strings.TrimSpace(a.EvidenceID)
			if factID <= 0 || evidenceID == "" {
				return errResult("fact_id and evidence_id are required"), nil
			}
			node, err := store.NodeDetail(ctx, factID)
			if err != nil || node == nil || node.Kind != KindFact {
				return errResult("fact_id must be a fact node"), nil
			}
			quote, _ := node.Payload["evidence"].(string)
			if len([]rune(squash(quote))) < minEvidenceAlnum {
				return errResult(fmt.Sprintf("fact %d needs an evidence line of at least %d letters and digits quoted from the command's output; record a new fact with one", factID, minEvidenceAlnum)), nil
			}
			capture, inputs, err := store.CommandCapture(ctx, taskID, evidenceID)
			if err != nil {
				return errResult("bind_fact_evidence failed: " + err.Error()), nil
			}
			if capture == nil || es == nil {
				return errResult(fmt.Sprintf("evidence %q is not output capture_command_output recorded in this engagement", evidenceID)), nil
			}
			output, err := capturedOutput(ctx, es, capture)
			if err != nil {
				return errResult(fmt.Sprintf("evidence %s: %s", evidenceID, err.Error())), nil
			}
			if !strings.Contains(normalizeQuote(output), normalizeQuote(quote)) {
				return errResult(fmt.Sprintf("fact %d not verified: its evidence does not appear in the output of evidence %s", factID, evidenceID)), nil
			}
			if run := echoedText(quote, inputs); run != "" {
				return errResult(fmt.Sprintf("fact %d not verified: its evidence repeats text from the input of a command captured in this engagement (%q, letters and digits only), "+
					"and text written into a command is not an observation; quote output lines that do not repeat a command, or prove the goal with a finding", factID, run)), nil
			}
			merge, observed := verifiedFields(node, FactVerifiedEvidence, evidenceID)
			if err := store.UpdateNodeFields(ctx, factID, "", merge); err != nil {
				return errResult("bind_fact_evidence failed: " + err.Error()), nil
			}
			return textResult(verifiedMessage(factID, "the output of evidence "+evidenceID, observed)), nil
		},
	}
}

// capturedOutput reads a capture's command output from its evidence file,
// refusing a file whose content no longer has the hash recorded at capture.
func capturedOutput(ctx context.Context, es *evidence.Store, c *CommandCapture) (string, error) {
	rc, err := es.Read(ctx, c.EvidenceID)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, c.OutputOffset+int64(maxCaptureBytes)+1))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != c.SHA256 || int64(len(data)) < c.OutputOffset {
		return "", fmt.Errorf("the file changed after capture_command_output saved it")
	}
	return string(data[c.OutputOffset:]), nil
}
