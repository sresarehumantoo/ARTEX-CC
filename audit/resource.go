package audit

import (
	"os"
	"strings"
)

// DefaultServiceName is the service.name used when OTEL_SERVICE_NAME is unset.
const DefaultServiceName = ServiceName

// DefaultServiceNamespace is the service.namespace used when
// OTEL_RESOURCE_ATTRIBUTES does not set one.
const DefaultServiceNamespace = "artex"

// BuildResource constructs the canonical resource attributes that every
// signal must share. It reads the OTel environment variables so the JSONL
// file and any future OTLP export carry identical identity.
//
// Precedence, highest to lowest:
//
//   - Explicit parameters (serviceVersion, engagementID)
//   - OTEL_SERVICE_NAME (service.name only)
//   - OTEL_RESOURCE_ATTRIBUTES (key=value,key=value)
//   - Compiled defaults (service.name=artex-cc, service.namespace=artex)
//
// InstanceID is left empty here; audit.Open generates one when it is unset.
func BuildResource(serviceVersion string, engagementID int64) Resource {
	return buildResource(serviceVersion, engagementID, os.Getenv)
}

func buildResource(serviceVersion string, engagementID int64, getenv func(string) string) Resource {
	res := Resource{
		ServiceName:      DefaultServiceName,
		ServiceNamespace: DefaultServiceNamespace,
		ServiceVersion:   serviceVersion,
		EngagementID:     engagementID,
	}

	otelAttrs := parseOTELResourceAttributes(getenv("OTEL_RESOURCE_ATTRIBUTES"))

	if v, ok := otelAttrs["service.name"]; ok && v != "" {
		res.ServiceName = v
	}
	if v, ok := otelAttrs["service.namespace"]; ok && v != "" {
		res.ServiceNamespace = v
	}
	if v, ok := otelAttrs["service.version"]; ok && v != "" && res.ServiceVersion == "" {
		res.ServiceVersion = v
	}
	if v, ok := otelAttrs["service.instance.id"]; ok && v != "" {
		res.InstanceID = v
	}
	if v, ok := otelAttrs["deployment.environment"]; ok && v != "" {
		res.DeploymentEnvironment = v
	}

	if v := getenv("OTEL_SERVICE_NAME"); v != "" {
		res.ServiceName = v
	}

	return res
}

// parseOTELResourceAttributes splits the standard key=value,key=value
// format defined by the OTel environment variable specification.
func parseOTELResourceAttributes(s string) map[string]string {
	if s == "" {
		return nil
	}
	m := make(map[string]string)
	for _, pair := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" {
			m[k] = v
		}
	}
	return m
}
