package traffic

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	"github.com/SREsAreHumanToo/ARTEX-CC/audit/schematest"
)

func TestExfilAlertsMatchSchema(t *testing.T) {
	dir := t.TempDir()
	log, err := audit.Open(audit.Options{
		Dir:          dir,
		Resource:     audit.Resource{ServiceVersion: schematest.ServiceVersion, InstanceID: schematest.InstanceID, EngagementID: 7},
		Heartbeat:    time.Hour,
		Correlations: []audit.Correlation{ExfilCorrelation},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	tr := &Traffic{}
	tr.SetAudit(log)
	tr.SetExfilHosts(exfilHosts(t, ""))
	valid := true
	tagged := Attribution{Identity: "chat/0b6f1c2e", TagValid: &valid, ClientAddr: "127.0.0.1"}

	tr.checkEgress("paste.ee", 443, Attribution{ClientAddr: "127.0.0.1"})
	tr.SetScope(scopeOf("app.example.test"))
	v := tr.checkEgress("abc.trycloudflare.com", 443, tagged)
	tr.checkBodySize("abc.trycloudflare.com", 443, "http.request.body.size", 1<<20, v, tagged)
	v = tr.checkEgress("203.0.113.9", 9001, Attribution{ClientAddr: "127.0.0.1"})
	tr.checkBodySize("203.0.113.9", 9001, "artex.tcp.bytes_sent", 1<<20, v, Attribution{ClientAddr: "127.0.0.1"})
	tr.SetEgressPolicy(EgressBlock, nil)
	tr.checkEgress("webhook.site", 443, tagged)
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	schematest.Check(t, audit.EventAlert+".exfil", schematest.ReadLines(t, filepath.Join(dir, "target.jsonl"), 8))
}
