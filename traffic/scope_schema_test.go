package traffic

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	"github.com/SREsAreHumanToo/ARTEX-CC/audit/schematest"
)

func TestScopeRecordsMatchSchema(t *testing.T) {
	log, path := openFixtureLog(t)
	tr := &Traffic{}
	tr.SetAudit(log)
	tr.SetScope(scopeOf("app.example.test"))
	tr.SetEgressPolicy(EgressAlert, []string{"proxy.golang.org"})
	valid := true
	tagged := Attribution{Identity: "chat/0b6f1c2e", TagValid: &valid, ClientAddr: "127.0.0.1"}

	for _, u := range []string{"https://app.example.test/login", "https://proxy.golang.org/x/net/@v/list", "https://paste.evil.test/new"} {
		pu, _ := url.Parse(u)
		tr.emitHTTP(exchangeEvent{id: "1767225600-0001", method: http.MethodGet, url: pu, header: http.Header{}, reqSize: 0, status: http.StatusOK, respSize: 2, attr: tagged, egress: tr.egressVerdict(pu.Hostname(), portOf(pu))})
	}
	schematest.Check(t, audit.EventHTTP+".scope", schematest.ReadLines(t, path, 3))

	tr.checkEgress("paste.evil.test", 443, tagged)
	tr.SetEgressPolicy(EgressBlock, nil)
	tr.checkEgress("203.0.113.9", 80, Attribution{ClientAddr: "127.0.0.1"})
	tr.checkEgress("203.0.113.77", 80, Attribution{ClientAddr: "127.0.0.1"})
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	lines := schematest.ReadLines(t, path, 6)[3:]
	schematest.Check(t, audit.EventAlert+".scope.out", lines)
}
