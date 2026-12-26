package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
)

func TestLogFormat(t *testing.T) {
	for _, tc := range []struct{ flag, env, want string }{
		{"", "", "text"},
		{"", "json", "json"},
		{"text", "json", "text"},
		{"json", "bogus", "json"},
	} {
		if got, err := logFormat(tc.flag, tc.env); err != nil || got != tc.want {
			t.Errorf("logFormat(%q, %q) = %q, %v, want %q", tc.flag, tc.env, got, err, tc.want)
		}
	}
	for _, bad := range []string{"JSON", "logfmt"} {
		if _, err := logFormat("", bad); err == nil {
			t.Errorf("logFormat accepted %q", bad)
		}
	}
}

func TestInitJSONLogging(t *testing.T) {
	prev, formatter, out := slog.Default(), logrus.StandardLogger().Formatter, logrus.StandardLogger().Out
	t.Cleanup(func() {
		slog.SetDefault(prev)
		logrus.SetFormatter(formatter)
		logrus.SetOutput(out)
	})
	t.Setenv("OTEL_SERVICE_NAME", "artex-lab")
	var buf bytes.Buffer
	res := processResource(0)
	initJSONLogging(&buf, false, res)
	slog.Debug("hidden")
	slog.Info("from slog", "n", 1)
	logrus.Info("from the proxy library")

	log, err := openAuditLog(t.TempDir(), 0, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	records := map[any]map[string]any{}
	for line := range strings.Lines(buf.String()) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		records[rec["msg"]] = rec
	}
	if records["hidden"] != nil {
		t.Error("a debug line was logged without --debug")
	}
	for _, msg := range []string{"from slog", "from the proxy library"} {
		rec := records[msg]
		if rec["level"] != "INFO" || rec["service.name"] != "artex-lab" || rec["service.instance.id"] != log.InstanceID() {
			t.Errorf("record = %v, want msg %q and the audit log's service.instance.id %s", rec, msg, log.InstanceID())
		}
	}
}
