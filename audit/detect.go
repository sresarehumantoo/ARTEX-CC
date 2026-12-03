package audit

import (
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"
)

// DedupWindow is how often one dedup key may write an alert record. Repeats
// inside it only count; when it ends, a record with the count reports any that
// went unwritten. A key idle for a whole window starts its count again.
const DedupWindow = time.Hour

// A Detector inspects every record written to the audit streams, except
// alerts and heartbeats, and returns the alerts it raises. It runs on the
// producer's goroutine, so it must be quick. An alert it leaves without an
// identity, registered domain, exchange or subject event takes them from the
// record, and its time defaults to the record's.
//
// A detector that needs values the record does not hold, such as a request
// body, runs where they are and calls Log.Alert instead.
type Detector interface {
	Detect(rec *Record) []Alert
}

type DetectorFunc func(rec *Record) []Alert

func (f DetectorFunc) Detect(rec *Record) []Alert { return f(rec) }

// Correlation raises an alert to at least Severity when its identity has also
// raised every other signal in Signals within Window before it. Alerts
// without an identity correlate with each other.
type Correlation struct {
	Name     string
	Signals  []string
	Window   time.Duration
	Severity AlertSeverity
}

type alertKey struct{ signal, identity, domain string }

type alertState struct {
	first, last time.Time
	count       int64
	written     time.Time
	writtenSev  AlertSeverity
	pending     *Alert
	stream      Stream
}

type sighting struct {
	at      time.Time
	subject string
}

type detections struct {
	detectors    []Detector
	correlations []Correlation

	mu     sync.Mutex
	states map[alertKey]*alertState
	seen   map[string]map[string]sighting
}

func newDetections(opts Options) *detections {
	return &detections{
		detectors:    opts.Detectors,
		correlations: opts.Correlations,
		states:       map[alertKey]*alertState{},
		seen:         map[string]map[string]sighting{},
	}
}

// Alert writes a to stream as an artex.alert record, after correlation and
// deduplication: a repeat of its (signal, identity or anon, registered
// domain) key within DedupWindow is counted but not written, unless
// correlation or the detector raised its severity above the last one written,
// or a.NoDedup is set.
// Written records carry artex.alert.count, .first_seen and .last_seen.
func (l *Log) Alert(stream Stream, a Alert) error {
	if a.Time.IsZero() {
		a.Time = l.opts.now()
	}
	ev, ok := l.detect.raise(stream, a)
	if !ok {
		return nil
	}
	return l.Emit(stream, ev)
}

func (l *Log) runDetectors(rec *Record) {
	for _, d := range l.detect.detectors {
		for _, a := range d.Detect(rec) {
			fromSubject(&a, rec)
			if err := l.Alert(rec.Stream, a); err != nil {
				slog.Warn("could not write an audit alert", "rule", a.Rule.Name, "err", err)
			}
		}
	}
}

func fromSubject(a *Alert, rec *Record) {
	if a.Time.IsZero() {
		a.Time = rec.Time
	}
	if a.SubjectEventID == "" {
		a.SubjectEventID = rec.UID
	}
	if a.ExchangeID == "" {
		a.ExchangeID, _ = rec.Attrs["artex.exchange_id"].(string)
	}
	if a.Domain == "" {
		a.Domain, _ = rec.Attrs["artex.registered_domain"].(string)
	}
	if a.Identity == "" {
		a.Identity, _ = rec.Attrs["artex.identity"].(string)
		if a.Identity != "" {
			a.Attrs = maps.Clone(a.Attrs)
			if a.Attrs == nil {
				a.Attrs = map[string]any{}
			}
			for _, k := range []string{"artex.attribution.identity_source", "artex.attribution.identity_trust"} {
				if v, ok := rec.Attrs[k]; ok {
					a.Attrs[k] = v
				}
			}
		}
	}
}

func (d *detections) raise(stream Stream, a Alert) (Event, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.correlate(&a)

	key := alertKey{a.Rule.Name, a.Identity, a.Domain}
	st := d.states[key]
	if st == nil {
		st = &alertState{first: a.Time}
		d.states[key] = st
	}
	st.count++
	if a.Time.After(st.last) {
		st.last = a.Time
	}
	if !a.NoDedup && !st.written.IsZero() && a.Time.Sub(st.written) < DedupWindow && a.Severity.rank() <= st.writtenSev.rank() {
		st.pending = &a
		st.stream = stream
		return Event{}, false
	}
	st.pending = nil
	st.written = a.Time
	st.writtenSev = a.Severity
	return st.event(a), true
}

// correlate raises a's severity to the highest correlation it completes and
// records the sighting of its signal.
func (d *detections) correlate(a *Alert) {
	seen := d.seen[a.Identity]
	var best *Correlation
	var related []string
	for i := range d.correlations {
		c := &d.correlations[i]
		if !slices.Contains(c.Signals, a.Rule.Name) || (best != nil && c.Severity.rank() <= best.Severity.rank()) {
			continue
		}
		var subjects []string
		matched := true
		for _, sig := range c.Signals {
			if sig == a.Rule.Name {
				continue
			}
			s, ok := seen[sig]
			if !ok || a.Time.Sub(s.at) > c.Window {
				matched = false
				break
			}
			if s.subject != "" {
				subjects = append(subjects, s.subject)
			}
		}
		if matched {
			best, related = c, subjects
		}
	}
	if best != nil {
		if best.Severity.rank() > a.Severity.rank() {
			a.Severity = best.Severity
		}
		a.Attrs = maps.Clone(a.Attrs)
		if a.Attrs == nil {
			a.Attrs = map[string]any{}
		}
		a.Attrs["artex.alert.correlation"] = best.Name
		if len(related) > 0 {
			slices.Sort(related)
			a.Attrs["artex.alert.related_event_ids"] = slices.Compact(related)
		}
	}
	if seen == nil {
		seen = map[string]sighting{}
		d.seen[a.Identity] = seen
	}
	if prev, ok := seen[a.Rule.Name]; !ok || !a.Time.Before(prev.at) {
		seen[a.Rule.Name] = sighting{at: a.Time, subject: a.SubjectEventID}
	}
}

func (st *alertState) event(a Alert) Event {
	ev := a.Event()
	ev.Attrs["artex.alert.count"] = st.count
	ev.Attrs["artex.alert.first_seen"] = st.first.UTC().Format(timeLayout)
	ev.Attrs["artex.alert.last_seen"] = st.last.UTC().Format(timeLayout)
	return ev
}

type pendingAlert struct {
	stream Stream
	ev     Event
}

// flush returns a record for every key whose window has ended, or every key
// when all is set, with repeats not yet written, and forgets keys and
// sightings idle for longer than they can matter.
func (d *detections) flush(now time.Time, all bool) []pendingAlert {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []pendingAlert
	for k, st := range d.states {
		if st.pending != nil && (all || now.Sub(st.written) >= DedupWindow) {
			a := *st.pending
			a.Time = st.last
			out = append(out, pendingAlert{st.stream, st.event(a)})
			st.pending = nil
			st.written = now
			st.writtenSev = a.Severity
			continue
		}
		if st.pending == nil && now.Sub(st.last) >= DedupWindow && now.Sub(st.written) >= DedupWindow {
			delete(d.states, k)
		}
	}
	var keep time.Duration
	for _, c := range d.correlations {
		keep = max(keep, c.Window)
	}
	for id, seen := range d.seen {
		for sig, s := range seen {
			if now.Sub(s.at) > keep {
				delete(seen, sig)
			}
		}
		if len(seen) == 0 {
			delete(d.seen, id)
		}
	}
	return out
}

func (l *Log) flushAlerts(all bool) {
	for _, p := range l.detect.flush(l.opts.now(), all) {
		if err := l.Emit(p.stream, p.ev); err != nil {
			slog.Warn("could not write an audit alert", "rule", p.ev.Attrs["security_rule.name"], "err", err)
		}
	}
}
