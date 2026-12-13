package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/SREsAreHumanToo/ARTEX-CC/evidence"
)

// minEvidenceAlnum is the fewest letters and digits a fact's evidence quote
// needs for bind_fact_evidence, and the fewest of them that must not repeat
// an input, so punctuation or echoed text cannot make up its length.
const minEvidenceAlnum = 12

// echoRun is the length, in letters and digits, of the shortest stretch of a
// fact's evidence that counts as repeating an input when an input holds it.
// Text written into a command (echo, printf, a heredoc, a file one command
// writes and a later one reads, a saved evidence file read back) comes back in
// its output without anything having been observed.
const echoRun = 8

// maxEvidenceInput is how much of a save_evidence file counts as an input.
const maxEvidenceInput = 1 << 20

// squash keeps only the letters and digits of s, lowercased, so quoting,
// escaping and spacing in an input cannot hide its text.
func squash(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// dropEscapes removes each backslash or percent sign with the character after
// it, so an escape such as printf's \n or a %s directive between two words
// leaves no letter behind.
func dropEscapes(s string) string {
	var b strings.Builder
	escaped := false
	for _, r := range s {
		switch {
		case escaped:
			escaped = false
		case r == '\\' || r == '%':
			escaped = true
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// percentDecode decodes each %XX of s, leaving any other percent sign as is.
func percentDecode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return strings.ToValidUTF8(b.String(), " ")
}

// inputForms is the text bind_fact_evidence compares a fact's evidence with:
// each text squashed as written, without escapes and percent-decoded, the
// forms separated by spaces so no stretch runs from one into the next.
func inputForms(texts ...string) string {
	var forms []string
	for _, t := range texts {
		forms = append(forms, squash(t), squash(dropEscapes(t)), squash(percentDecode(t)))
	}
	return strings.Join(forms, " ")
}

// echoCover marks the letters and digits of a fact's evidence that lie in a
// stretch of echoRun or more that an input also holds.
type echoCover struct {
	starts  map[string][]int
	covered []bool
	offs    []int
}

func newEchoCover(evidence string) *echoCover {
	ev := []rune(squash(evidence))
	c := &echoCover{starts: map[string][]int{}, covered: make([]bool, len(ev))}
	for i := 0; i+echoRun <= len(ev); i++ {
		w := string(ev[i : i+echoRun])
		c.starts[w] = append(c.starts[w], i)
	}
	return c
}

// scan marks what forms covers. A stretch found once is not looked for
// again, so the work stays linear in the inputs.
func (c *echoCover) scan(forms string) {
	for field := range strings.FieldsSeq(forms) {
		if len(c.starts) == 0 {
			return
		}
		c.offs = c.offs[:0]
		for i := range field {
			c.offs = append(c.offs, i)
		}
		c.offs = append(c.offs, len(field))
		for i := 0; i+echoRun < len(c.offs); i++ {
			w := field[c.offs[i]:c.offs[i+echoRun]]
			starts, ok := c.starts[w]
			if !ok {
				continue
			}
			for _, s := range starts {
				for j := s; j < s+echoRun; j++ {
					c.covered[j] = true
				}
			}
			delete(c.starts, w)
		}
	}
}

// echoed says why the evidence counts as repeating inputs, or returns "" when
// it does not: fewer than minEvidenceAlnum of its letters and digits are its
// own, or more than half of them repeat an input.
func (c *echoCover) echoed() string {
	covered := 0
	for _, v := range c.covered {
		if v {
			covered++
		}
	}
	total := len(c.covered)
	if total-covered < minEvidenceAlnum || 2*covered > total {
		return fmt.Sprintf("%d of its %d letters and digits repeat text written into a command or saved evidence", covered, total)
	}
	return ""
}

// stripANSI removes CSI and OSC terminal escape sequences from s, so colored
// tool output matches the plain text a fact quotes.
func stripANSI(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		switch s[i+1] {
		case '[':
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
		case ']':
			j := i + 2
			for j < len(s) && s[j] != 0x07 && (s[j] != 0x1b || j+1 >= len(s) || s[j+1] != '\\') {
				j++
			}
			if j < len(s) && s[j] == 0x1b {
				j++
			}
			i = j
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func makeBindFactEvidence(es *evidence.Store, store Store, taskID int64) Tool {
	return Tool{
		Name:     "bind_fact_evidence",
		Category: CategoryExploration,
		Description: "Verify a fact against captured command output so it can prove a goal, for protocols the recording proxy does not see (SSH, SMB, LDAP). " +
			"Run the command with capture_command_output (finding_id may be omitted), quote its output exactly in record_fact's evidence, then call this with the evidence_id. " +
			"The server reads the output capture_command_output recorded in this engagement, refuses a file changed since, and checks that the fact's evidence line appears in the output " +
			"(case, whitespace and terminal color codes ignored; at least " + fmt.Sprint(minEvidenceAlnum) + " letters and digits). " +
			"Text written into a command is not an observation, so the evidence is compared with every command and description captured, and every file saved with save_evidence, " +
			"in any engagement up to the end of that capture, ignoring case, spacing, quoting and backslash and percent escapes: " +
			"letters and digits in a stretch of " + fmt.Sprint(echoRun) + " or more that one of them holds count as repeated, and the fact is refused when more than half of its letters and digits repeat " +
			"or fewer than " + fmt.Sprint(minEvidenceAlnum) + " do not. Quote output lines the target produced, not ones repeating the command's hosts, users or arguments. " +
			"Files written outside ARTEX (your own shell or editor) are not seen, so a verified fact does not prove where its text came from. " +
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
			capture, err := store.CommandCapture(ctx, taskID, evidenceID)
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
			if !strings.Contains(normalizeQuote(stripANSI(output)), normalizeQuote(quote)) {
				return errResult(fmt.Sprintf("fact %d not verified: its evidence does not appear in the output of evidence %s", factID, evidenceID)), nil
			}
			cover := newEchoCover(quote)
			if err := store.EachCaptureInput(ctx, capture.FinishedAt, cover.scan); err != nil {
				return errResult("bind_fact_evidence failed: " + err.Error()), nil
			}
			if why := cover.echoed(); why != "" {
				return errResult(fmt.Sprintf("fact %d not verified: %s, and text written into a command is not an observation; "+
					"quote output lines the target produced rather than ones repeating a command, or prove the goal with a finding", factID, why)), nil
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
	data, err := io.ReadAll(rc)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != c.SHA256 || int64(len(data)) < c.OutputOffset {
		return "", fmt.Errorf("the file changed after capture_command_output saved it")
	}
	return string(data[c.OutputOffset:]), nil
}
