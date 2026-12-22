package audit

import (
	"maps"
	"slices"
	"time"
)

// EventAlert is a detection, written to the stream of the event that raised
// it.
const EventAlert = "artex.alert"

// AlertSeverity is artex.alert.severity, the five-level detection severity.
type AlertSeverity string

const (
	AlertInfo     AlertSeverity = "info"
	AlertNotice   AlertSeverity = "notice"
	AlertWarning  AlertSeverity = "warning"
	AlertHigh     AlertSeverity = "high"
	AlertCritical AlertSeverity = "critical"
)

var alertSeverities = []AlertSeverity{AlertInfo, AlertNotice, AlertWarning, AlertHigh, AlertCritical}

func (s AlertSeverity) rank() int { return slices.Index(alertSeverities, s) }

// Severity is the record's OTel severity: info and notice are INFO, warning
// is WARN, high and critical are ERROR.
func (s AlertSeverity) Severity() Severity {
	switch s {
	case AlertInfo, AlertNotice:
		return SeverityInfo
	case AlertHigh, AlertCritical:
		return SeverityError
	default:
		return SeverityWarn
	}
}

// Rule is the security_rule.* fields. Name is the signal code, such as
// scope.out, and with the identity and registered domain it is the key
// repeats are deduplicated on.
type Rule struct {
	Name        string
	Description string
	Category    string
}

// Alert is a detection. Reason becomes the record's body. Detectors see raw
// values, but an alert carries only rule ids, sizes, hosts and digests such
// as HMAC: never a secret, credential or request content, in Reason or Attrs.
type Alert struct {
	Time           time.Time
	Rule           Rule
	Severity       AlertSeverity
	Reason         string
	Identity       string
	Domain         string
	SubjectEventID string
	ExchangeID     string
	// Attrs holds the detector's own fields.
	Attrs map[string]any
	// Variant joins the dedup key, for an alert whose repeats differ in a
	// way that matters, such as the action a policy took. It is not written.
	Variant string
	// CoarseVariant, when set, is the Variant the alert is keyed on instead
	// once its rule holds too many keys with a finer one, such as one per
	// subnet. It is not written.
	CoarseVariant string
	// Host is the destination the alert is about. The records of a key whose
	// alerts set it count its distinct hosts, up to 256, in
	// artex.alert.distinct_hosts and list the first five in
	// artex.alert.sample_hosts.
	Host string
	// NoDedup writes every occurrence in full, for alerts whose details
	// matter each time, such as audit.tamper, or that their source already
	// rate-limits. It is still counted.
	NoDedup bool
}

// Event is the alert as an artex.alert record, without the dedup counters
// Log.Alert adds.
func (a Alert) Event() Event {
	attrs := make(map[string]any, len(a.Attrs)+8)
	maps.Copy(attrs, a.Attrs)
	attrs["security_rule.name"] = a.Rule.Name
	attrs["security_rule.description"] = a.Rule.Description
	attrs["security_rule.category"] = a.Rule.Category
	attrs["artex.alert.severity"] = string(a.Severity)
	for k, v := range map[string]string{
		"artex.identity":          a.Identity,
		"artex.registered_domain": a.Domain,
		"artex.subject_event_id":  a.SubjectEventID,
		"artex.exchange_id":       a.ExchangeID,
	} {
		if v != "" {
			attrs[k] = v
		}
	}
	return Event{Time: a.Time, Severity: a.Severity.Severity(), Name: EventAlert, Body: a.Reason, Attrs: attrs}
}
