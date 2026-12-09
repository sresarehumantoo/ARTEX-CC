// Package ingest parses scanner output (nmap, nuclei, httpx, ffuf, masscan) into asset results.
package ingest

import (
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type nmapRun struct {
	XMLName xml.Name   `xml:"nmaprun"`
	Hosts   []nmapHost `xml:"host"`
}

type nmapHost struct {
	Status     nmapStatus       `xml:"status"`
	Addresses  []nmapAddress    `xml:"address"`
	Hostnames  []nmapHostname   `xml:"hostnames>hostname"`
	Ports      []nmapPort       `xml:"ports>port"`
	ExtraPorts []nmapExtraPorts `xml:"ports>extraports"`
}

type nmapStatus struct {
	State string `xml:"state,attr"`
}

type nmapAddress struct {
	Addr     string `xml:"addr,attr"`
	AddrType string `xml:"addrtype,attr"`
}

type nmapHostname struct {
	Name string `xml:"name,attr"`
	Type string `xml:"type,attr"`
}

type nmapPort struct {
	Protocol string      `xml:"protocol,attr"`
	PortID   int         `xml:"portid,attr"`
	State    nmapState   `xml:"state"`
	Service  nmapService `xml:"service"`
}

type nmapState struct {
	State  string `xml:"state,attr"`
	Reason string `xml:"reason,attr"`
}

type nmapService struct {
	Name    string `xml:"name,attr"`
	Product string `xml:"product,attr"`
	Version string `xml:"version,attr"`
	Tunnel  string `xml:"tunnel,attr"`
}

type nmapExtraPorts struct {
	State   string            `xml:"state,attr"`
	Count   int               `xml:"count,attr"`
	Reasons []nmapExtraReason `xml:"extrareasons"`
}

type nmapExtraReason struct {
	Reason string `xml:"reason,attr"`
	Count  int    `xml:"count,attr"`
}

type nmapPortKey struct {
	proto string
	port  int
}

const (
	nmapMaxPorts   = 65535
	nmapMaxReasons = 16
)

// nmapFilteredReasons maps the reasons nmap gives for filtered ports to
// whether they show the probes never reached the host.
var nmapFilteredReasons = map[string]bool{
	"net-unreach":      true,
	"host-unreach":     true,
	"proto-unreach":    true,
	"admin-prohibited": true,
	"net-prohibited":   true,
	"host-prohibited":  true,
	"comm-prohibited":  true,
	"no-route":         true,
	"no-response":      false,
	"ttl-exceeded":     false,
}

// ParseNmap parses nmap XML output into asset results.
func ParseNmap(data string) (*Result, error) {
	data = strings.TrimSpace(data)
	if strings.HasPrefix(data, "<") {
		return parseNmapXML(data)
	}
	return parseNmapGreppable(data)
}

func parseNmapXML(data string) (*Result, error) {
	var run nmapRun
	if err := xml.Unmarshal([]byte(data), &run); err != nil {
		return nil, fmt.Errorf("parse nmap XML: %w", err)
	}

	r := &Result{}
	allReasons := map[string]bool{}
	for _, host := range run.Hosts {
		if host.Status.State != "" && host.Status.State != "up" {
			r.HostsDown++
			continue
		}
		var ip string
		for _, addr := range host.Addresses {
			if addr.AddrType == "ipv4" || addr.AddrType == "ipv6" {
				ip = addr.Addr
				break
			}
		}
		if ip == "" {
			continue
		}

		var services []Asset
		var filtered int
		var reached, unreach bool
		reasons := map[string]bool{}
		addReason := func(raw string) {
			reason, isUnreach := nmapFilteredReason(raw)
			if reason == "" {
				return
			}
			unreach = unreach || isUnreach
			if len(reasons) < nmapMaxReasons {
				reasons[reason] = true
			}
		}
		seen := map[nmapPortKey]bool{}
		for _, port := range host.Ports {
			key := nmapPortKey{port.Protocol, port.PortID}
			if seen[key] {
				continue
			}
			seen[key] = true
			switch state := port.State.State; {
			case state == "open":
				services = append(services, nmapServiceAsset(ip, port.PortID, port.Protocol, port.Service.Name, port.Service.Tunnel))
			case nmapReachedState(state):
				reached = true
			case nmapFilteredState(state):
				filtered++
				addReason(port.State.Reason)
			}
		}
		for _, ep := range host.ExtraPorts {
			if ep.Count <= 0 {
				continue
			}
			switch {
			case nmapReachedState(ep.State):
				reached = true
			case nmapFilteredState(ep.State):
				filtered += min(ep.Count, nmapMaxPorts)
				for _, er := range ep.Reasons {
					if er.Count > 0 {
						addReason(er.Reason)
					}
				}
			}
		}

		r.FilteredPorts += filtered
		for reason := range reasons {
			if len(allReasons) < nmapMaxReasons {
				allReasons[reason] = true
			}
		}
		if len(services) == 0 && !reached && unreach {
			r.Inconclusive = append(r.Inconclusive, InconclusiveHost{
				IP:              ip,
				FilteredPorts:   filtered,
				FilteredReasons: sortedKeys(reasons),
			})
			continue
		}

		r.Assets = append(r.Assets, Asset{Type: "ip", IP: ip})
		for _, hn := range host.Hostnames {
			if hn.Name != "" {
				r.Assets = append(r.Assets, Asset{Type: "subdomain", Domain: hn.Name, IP: ip})
			}
		}
		r.Assets = append(r.Assets, services...)
	}
	r.FilteredReasons = sortedKeys(allReasons)

	return r, nil
}

func nmapFilteredState(state string) bool {
	return state == "filtered" || state == "open|filtered"
}

func nmapReachedState(state string) bool {
	return state == "closed" || state == "unfiltered"
}

// nmapFilteredReason returns the canonical form of a filtered-port reason and
// whether it shows the host was unreachable. extrareasons entries use plurals
// such as "host-unreaches" and "no-responses". An unknown reason is kept only
// when it looks like an nmap reason token.
func nmapFilteredReason(raw string) (string, bool) {
	r := strings.ToLower(strings.TrimSpace(raw))
	for _, c := range []string{r, strings.TrimSuffix(r, "es"), strings.TrimSuffix(r, "s")} {
		if unreach, ok := nmapFilteredReasons[c]; ok {
			return c, unreach
		}
	}
	if r == "" || len(r) > 32 || strings.Trim(r, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return "", false
	}
	return r, false
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// nmapServiceAsset builds the asset for an open port. XML marks an
// SSL-wrapped service with the tunnel attribute, greppable output writes it as
// "ssl|http" and normal output as "ssl/http".
func nmapServiceAsset(ip string, port int, proto, name, tunnel string) Asset {
	if name == "" {
		name = fmt.Sprintf("unknown-%d", port)
	}
	base := name
	for _, prefix := range []string{"ssl/", "ssl|"} {
		if s, ok := strings.CutPrefix(base, prefix); ok {
			base, tunnel = s, "ssl"
		}
	}
	scheme := ""
	switch base {
	case "https", "https-alt":
		scheme = "https"
	case "http", "http-alt", "http-proxy":
		scheme = "http"
		if tunnel == "ssl" || port == 443 || port == 8443 {
			scheme = "https"
		}
	}
	if scheme == "" {
		return Asset{Type: "service", IP: ip, Port: port, Proto: proto, ServiceName: name}
	}
	h := ip
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	return Asset{Type: "service", URL: fmt.Sprintf("%s://%s:%d", scheme, h, port), IP: ip, Port: port}
}

func parseNmapGreppable(data string) (*Result, error) {
	r := &Result{}
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "Host:") {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ip := fields[1]

		if strings.Contains(line, "\tStatus: ") && !strings.Contains(line, "\tStatus: Up") {
			r.HostsDown++
			continue
		}

		r.Assets = append(r.Assets, Asset{Type: "ip", IP: ip})

		portIdx := strings.Index(line, "Ports:")
		if portIdx < 0 {
			continue
		}
		portSection := line[portIdx+len("Ports:"):]
		if tabIdx := strings.Index(portSection, "\t"); tabIdx >= 0 {
			portSection = portSection[:tabIdx]
		}
		portSection = strings.TrimSpace(portSection)

		seen := map[nmapPortKey]bool{}
		for _, portEntry := range strings.Split(portSection, ",") {
			portEntry = strings.TrimSpace(portEntry)
			if portEntry == "" {
				continue
			}
			parts := strings.Split(portEntry, "/")
			if len(parts) < 3 {
				continue
			}
			portNum, err := strconv.Atoi(strings.TrimSpace(parts[0]))
			if err != nil {
				continue
			}
			state := strings.TrimSpace(parts[1])
			if state != "open" {
				continue
			}
			proto := strings.TrimSpace(parts[2])
			key := nmapPortKey{proto, portNum}
			if seen[key] {
				continue
			}
			seen[key] = true
			svcName := ""
			if len(parts) > 4 {
				svcName = strings.TrimSpace(parts[4])
			}
			r.Assets = append(r.Assets, nmapServiceAsset(ip, portNum, proto, svcName, ""))
		}
	}

	if len(r.Assets) == 0 && r.HostsDown == 0 {
		return nil, fmt.Errorf("no hosts found in nmap greppable output")
	}
	return r, nil
}
