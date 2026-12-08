package traffic

import (
	"net/http"
	"net/url"
	"slices"
	"testing"
)

func TestOnExchangeGetsRecordedHost(t *testing.T) {
	t.Parallel()
	tr := openTestTraffic(t)
	var hosts, ids []string
	tr.OnExchange(func(host, identity string) { hosts = append(hosts, host); ids = append(ids, identity) })

	u, _ := url.Parse("https://App.Example.test:8443/login")
	tr.recordViews(requestView{method: "GET", url: u, proto: "HTTP/1.1", header: http.Header{}},
		responseView{status: 200, header: http.Header{}}, nil)
	if len(hosts) != 1 || hosts[0] != "App.Example.test" || ids[0] != "" {
		t.Fatalf("hook saw %v %q, want the recorded host and no identity", hosts, ids)
	}
	valid, invalid := true, false
	for _, tag := range []bool{valid, invalid} {
		tr.recordViews(requestView{method: "GET", url: u, proto: "HTTP/1.1", header: http.Header{}, attr: Attribution{Identity: "chat/7", TagValid: &tag}},
			responseView{status: 200, header: http.Header{}}, nil)
	}
	if !slices.Equal(ids[1:], []string{"chat/7", ""}) {
		t.Fatalf("hook saw identities %q, want a valid tag's label only", ids[1:])
	}
	hosts = hosts[:1]

	tr.OnExchange(nil)
	tr.recordViews(requestView{method: "GET", url: u, proto: "HTTP/1.1", header: http.Header{}},
		responseView{status: 200, header: http.Header{}}, nil)
	if len(hosts) != 1 {
		t.Errorf("cleared hook still called: %v", hosts)
	}
}
