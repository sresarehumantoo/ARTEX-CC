package audit

// Event names of the target stream, written by the recording proxy.
const (
	EventHTTP   = "artex.http"
	EventTunnel = "artex.tunnel"
	EventTCP    = "artex.tcp"
	// EventOOB is one out-of-band interaction callback (DNS, HTTP, SMTP) the
	// interactsh poller recorded.
	EventOOB = "artex.oob"
)
