package traffic

import (
	"net/http"
	"net/url"
	"sync"
	"time"

	"golang.org/x/net/idna"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// nearMiss is why host, which is out of scope, is more likely a mistake than
// egress to somewhere unrelated, "" when nothing says so. A target controls
// its redirects, so this only lowers the severity of scope.out.
func (t *Traffic) nearMiss(host string, v egressVerdict, attr Attribution) string {
	if v.near != "" {
		return "it shares " + audit.RegisteredDomain(host) + " with the scope entry " + v.near
	}
	if from := t.redirects.from(redirectTo(host, v, attr), time.Now()); from != "" {
		return from + ", in scope, redirected this client to it"
	}
	return ""
}

// redirectTTL is how long after an in-scope host redirected a client to a
// host the client's request to it is a near miss, maxRedirects how many
// redirects are kept, and maxHostLen the longest host kept of one.
const (
	redirectTTL  = 5 * time.Minute
	maxRedirects = 1024
	maxHostLen   = 253
)

type redirectKey struct {
	engagement             int64
	identity, client, host string
}

func redirectTo(host string, v egressVerdict, attr Attribution) redirectKey {
	k := redirectKey{engagement: v.engagement, client: attr.ClientAddr, host: canonicalHost(host)}
	if attr.TagValid != nil && *attr.TagValid {
		k.identity = attr.Identity
	}
	return k
}

type redirect struct {
	from string
	at   time.Time
}

// redirectMemory holds the redirects in-scope hosts sent to hosts outside the
// scope. When it is full of unexpired ones a new one is not kept, which
// leaves its scope.out a warning.
type redirectMemory struct {
	mu   sync.Mutex
	seen map[redirectKey]redirect
}

func (m *redirectMemory) add(k redirectKey, from string, now time.Time) {
	if len(k.host) > maxHostLen || len(from) > maxHostLen {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.seen[k]; !ok && len(m.seen) >= maxRedirects {
		for key, r := range m.seen {
			if now.Sub(r.at) >= redirectTTL {
				delete(m.seen, key)
			}
		}
		if len(m.seen) >= maxRedirects {
			return
		}
	}
	if m.seen == nil {
		m.seen = map[redirectKey]redirect{}
	}
	m.seen[k] = redirect{from: from, at: now}
}

func (m *redirectMemory) from(k redirectKey, now time.Time) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.seen[k]; ok && now.Sub(r.at) < redirectTTL {
		return r.from
	}
	return ""
}

// noteRedirect remembers where an in-scope host's response sends its client,
// when that is outside the scope.
func (t *Traffic) noteRedirect(f *mproxy.Flow) {
	v := egressOf(f)
	if !v.inScope || f.Response == nil {
		return
	}
	host, port := redirectTarget(f.Response)
	if host == "" {
		return
	}
	if to := t.egressVerdict(host, port); to.class == destOther {
		t.redirects.add(redirectTo(host, to, t.attributionOf(f)), canonicalHost(v.host), time.Now())
	}
}

// redirectTarget is the host and port r redirects to, "" when it is no
// redirect or its Location names no host. A relative one stays on the host
// that sent it.
func redirectTarget(r *mproxy.Response) (string, int) {
	switch r.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return "", 0
	}
	u, err := url.Parse(r.Header.Get("Location"))
	if err != nil || (u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https") {
		return "", 0
	}
	host := u.Hostname()
	if a, err := idna.Lookup.ToASCII(host); err == nil {
		host = a // what clients send for a Unicode name
	}
	return host, portOf(u)
}
