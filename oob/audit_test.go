package oob

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	"github.com/SREsAreHumanToo/ARTEX-CC/audit/schematest"
	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func TestAuditRecordsMatchSchema(t *testing.T) {
	dir := t.TempDir()
	log, err := audit.Open(audit.Options{
		Dir:       dir,
		Resource:  audit.Resource{ServiceVersion: schematest.ServiceVersion, InstanceID: schematest.InstanceID, EngagementID: 7},
		Heartbeat: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	onRecord := AuditOnRecord(log)
	onUnmatched := AuditOnUnmatched(log)
	ok := true
	onRecord(context.Background(), tools.OOBInteraction{
		ID: 1, TokenID: 5, Subdomain: "chq4l0m2v8r1sabcde0123456789ab999", Protocol: "dns", SourceIP: "203.0.113.5", InScopeSource: &ok,
	}, 7)
	onRecord(context.Background(), tools.OOBInteraction{
		ID: 2, TokenID: 6, Protocol: "http", SourceIP: "198.51.100.9",
	}, 7)
	onUnmatched(context.Background(), tools.OOBInteraction{
		Protocol: "dns", Subdomain: "deadbeefcafe1234567890abcdef00000", SourceIP: "198.51.100.2",
	})

	lines := schematest.ReadLines(t, filepath.Join(dir, "target.jsonl"), 3)
	schematest.Check(t, audit.EventOOB, lines[0:2])
	schematest.Check(t, audit.EventAlert+".oob.unmatched", lines[2:3])
}
