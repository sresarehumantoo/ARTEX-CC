package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBuildResourceDefaults(t *testing.T) {
	res := buildResource("1.2.3", 7, func(string) string { return "" })
	if res.ServiceName != DefaultServiceName {
		t.Errorf("ServiceName = %q, want %q", res.ServiceName, DefaultServiceName)
	}
	if res.ServiceNamespace != DefaultServiceNamespace {
		t.Errorf("ServiceNamespace = %q, want %q", res.ServiceNamespace, DefaultServiceNamespace)
	}
	if res.ServiceVersion != "1.2.3" {
		t.Errorf("ServiceVersion = %q, want 1.2.3", res.ServiceVersion)
	}
	if res.DeploymentEnvironment != "" {
		t.Errorf("DeploymentEnvironment = %q, want empty", res.DeploymentEnvironment)
	}
}

func TestBuildResourceOTELServiceName(t *testing.T) {
	res := buildResource("1.0.0", 1, func(k string) string {
		if k == "OTEL_SERVICE_NAME" {
			return "custom-name"
		}
		return ""
	})
	if res.ServiceName != "custom-name" {
		t.Errorf("ServiceName = %q, want custom-name", res.ServiceName)
	}
}

func TestBuildResourceOTELResourceAttributes(t *testing.T) {
	env := map[string]string{
		"OTEL_RESOURCE_ATTRIBUTES": "service.namespace=pentesting,deployment.environment=lab,service.name=from-attrs",
	}
	res := buildResource("2.0.0", 1, func(k string) string { return env[k] })
	if res.ServiceName != "from-attrs" {
		t.Errorf("ServiceName = %q, want from-attrs", res.ServiceName)
	}
	if res.ServiceNamespace != "pentesting" {
		t.Errorf("ServiceNamespace = %q, want pentesting", res.ServiceNamespace)
	}
	if res.DeploymentEnvironment != "lab" {
		t.Errorf("DeploymentEnvironment = %q, want lab", res.DeploymentEnvironment)
	}
}

func TestBuildResourceOTELServiceNameBeatsAttributes(t *testing.T) {
	env := map[string]string{
		"OTEL_SERVICE_NAME":        "explicit",
		"OTEL_RESOURCE_ATTRIBUTES": "service.name=from-attrs",
	}
	res := buildResource("1.0.0", 1, func(k string) string { return env[k] })
	if res.ServiceName != "explicit" {
		t.Errorf("ServiceName = %q, want explicit (OTEL_SERVICE_NAME wins)", res.ServiceName)
	}
}

func TestBuildResourceVersionParamBeatsAttributes(t *testing.T) {
	env := map[string]string{
		"OTEL_RESOURCE_ATTRIBUTES": "service.version=from-attrs",
	}
	res := buildResource("from-build", 1, func(k string) string { return env[k] })
	if res.ServiceVersion != "from-build" {
		t.Errorf("ServiceVersion = %q, want from-build", res.ServiceVersion)
	}
}

func TestBuildResourceVersionFallback(t *testing.T) {
	env := map[string]string{
		"OTEL_RESOURCE_ATTRIBUTES": "service.version=from-attrs",
	}
	res := buildResource("", 1, func(k string) string { return env[k] })
	if res.ServiceVersion != "from-attrs" {
		t.Errorf("ServiceVersion = %q, want from-attrs", res.ServiceVersion)
	}
}

func TestAllStreamsShareResource(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	res := Resource{
		ServiceName:           "artex-cc",
		ServiceNamespace:      "artex",
		ServiceVersion:        "0.0.0-test",
		InstanceID:            "01KDX0000000000000000000ST",
		DeploymentEnvironment: "testing",
		EngagementID:          7,
	}
	l, err := Open(Options{
		Dir:       filepath.Join(t.TempDir(), "audit"),
		Resource:  res,
		Heartbeat: time.Hour,
		now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range Streams {
		if err := l.Emit(s, Event{Name: eventForStream(s), Body: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	resourceKeys := []string{
		"service.name", "service.namespace", "service.version",
		"service.instance.id", "deployment.environment", "artex.engagement_id",
	}
	var reference map[string]any
	for _, s := range Streams {
		path := filepath.Join(l.Dir(), string(s)+".jsonl")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(data[:len(data)-1], &m); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		got := map[string]any{}
		for _, k := range resourceKeys {
			if v, ok := m[k]; ok {
				got[k] = v
			}
		}
		if reference == nil {
			reference = got
			continue
		}
		for _, k := range resourceKeys {
			if got[k] != reference[k] {
				t.Errorf("stream %s: %s = %v, want %v (from %s)", s, k, got[k], reference[k], Streams[0])
			}
		}
	}

	want := map[string]any{
		"service.name":           "artex-cc",
		"service.namespace":      "artex",
		"service.version":        "0.0.0-test",
		"service.instance.id":    "01KDX0000000000000000000ST",
		"deployment.environment": "testing",
		"artex.engagement_id":    float64(7),
	}
	for k, v := range want {
		if reference[k] != v {
			t.Errorf("%s = %v, want %v", k, reference[k], v)
		}
	}
}

func TestResourceKeysNotRepeatedAtRecordLevel(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	l, err := Open(Options{
		Dir:       filepath.Join(t.TempDir(), "audit"),
		Resource:  Resource{ServiceName: "artex-cc", ServiceVersion: "0.0.0", InstanceID: "inst"},
		Heartbeat: time.Hour,
		now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	err = l.Emit(StreamAgent, Event{
		Name: "artex.tool_call",
		Body: "test",
		Attrs: map[string]any{
			"service.name":           "injected",
			"service.namespace":      "injected",
			"deployment.environment": "injected",
			"gen_ai.tool.name":       "ping",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(l.Dir(), "agent.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data[:len(data)-1], &m); err != nil {
		t.Fatal(err)
	}
	if m["service.name"] != "artex-cc" {
		t.Errorf("service.name = %v, want artex-cc (resource wins)", m["service.name"])
	}
	if m["gen_ai.tool.name"] != "ping" {
		t.Errorf("gen_ai.tool.name = %v, want ping", m["gen_ai.tool.name"])
	}
}

func eventForStream(s Stream) string {
	switch s {
	case StreamTarget:
		return EventHTTP
	case StreamAgent:
		return EventToolCall
	case StreamAnthropic:
		return EventModelRequest
	default:
		return "artex.test"
	}
}
