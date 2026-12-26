package traffic

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sirupsen/logrus"
)

// LogProxyJSON makes go-mitmproxy, which logs through logrus, write its lines
// to w as slog's JSON handler writes ARTEX's own, each with attrs. URLs in
// them are redacted, since go-mitmproxy logs a failed request's in full. They
// do not go through slog.Default, which also feeds the web UI's log page.
func LogProxyJSON(w io.Writer, attrs []slog.Attr) {
	logrus.SetFormatter(proxyLogJSON{attrs})
	logrus.SetOutput(w)
}

type proxyLogJSON struct{ attrs []slog.Attr }

func (f proxyLogJSON) Format(e *logrus.Entry) ([]byte, error) {
	level := slog.LevelDebug
	switch {
	case e.Level <= logrus.ErrorLevel:
		level = slog.LevelError
	case e.Level == logrus.WarnLevel:
		level = slog.LevelWarn
	case e.Level == logrus.InfoLevel:
		level = slog.LevelInfo
	}
	r := slog.NewRecord(e.Time, level, redactURLs(strings.TrimSpace(e.Message)), 0)
	for _, k := range slices.Sorted(maps.Keys(e.Data)) {
		if u, ok := e.Data[k].(*url.URL); ok {
			r.AddAttrs(slog.String(k, redactedURL(u)))
		} else {
			r.AddAttrs(slog.String(k, redactURLs(fmt.Sprint(e.Data[k]))))
		}
	}
	var buf bytes.Buffer
	err := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: level}).WithAttrs(f.attrs).Handle(context.Background(), r)
	return buf.Bytes(), err
}

// loggedURL matches a quoted URL to its closing quote, as url.Error writes it,
// since it can hold escaped quotes and spaces, or an unquoted one. The closing
// quote is optional: requiring it takes quadratic time on text without one.
var loggedURL = regexp.MustCompile(`(?i)"[a-z][a-z0-9+.-]*://(?:[^"\\\n]|\\.)*"?|\b[a-z][a-z0-9+.-]*://[^\s"]+`)

func redactURLs(s string) string {
	return loggedURL.ReplaceAllStringFunc(s, func(m string) string {
		if !strings.HasPrefix(m, `"`) {
			return redactRawURL(m)
		}
		raw, err := strconv.Unquote(m)
		if err != nil {
			return strconv.Quote(unparsableURL)
		}
		return strconv.Quote(redactRawURL(raw))
	})
}

const unparsableURL = "[unparsable URL]"

func redactRawURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return unparsableURL
	}
	return redactedURL(u)
}
