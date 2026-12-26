package traffic

import "github.com/SREsAreHumanToo/ARTEX-CC/audit"

// nearMiss is why host, which is out of scope, is more likely a mistake than
// egress to somewhere unrelated, "" when nothing says so. It only lowers the
// severity of scope.out.
func (t *Traffic) nearMiss(host string, v egressVerdict, attr Attribution) string {
	if v.near != "" {
		return "it shares " + audit.RegisteredDomain(host) + " with the scope entry " + v.near
	}
	return ""
}
