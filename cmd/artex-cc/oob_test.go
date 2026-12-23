package main

import (
	"context"
	"strings"
	"testing"
)

func TestNewOOBClientOffWhenUnset(t *testing.T) {
	t.Setenv("ARTEX_OOB_URL", "")
	c, err := newOOBClient(context.Background(), t.TempDir(), "")
	if err != nil || c != nil {
		t.Fatalf("newOOBClient with no server = %v, %v; want nil, nil", c, err)
	}
}

func TestNewOOBClientRefusesPublicServer(t *testing.T) {
	t.Setenv("ARTEX_OOB_HOSTED_OK", "")
	for _, tc := range []struct{ name, url, domain string }{
		{"public host", "https://oast.pro", ""},
		{"scheme-less public host", "oast.pro", ""},
		{"public domain", "https://127.0.0.1:1", "sub.oast.fun"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ARTEX_OOB_DOMAIN", tc.domain)
			if _, err := newOOBClient(context.Background(), t.TempDir(), tc.url); err == nil || !strings.Contains(err.Error(), "ARTEX_OOB_HOSTED_OK") {
				t.Fatalf("refusal error = %v, want it to mention ARTEX_OOB_HOSTED_OK", err)
			}
		})
	}
}

func TestNewOOBListenerValidatesEnv(t *testing.T) {
	t.Setenv("ARTEX_OOB_RETENTION", "nonsense")
	if _, err := newOOBListener(nil, oobListenerOptions{}); err == nil {
		t.Error("a bad ARTEX_OOB_RETENTION was accepted")
	}
	t.Setenv("ARTEX_OOB_RETENTION", "")
	t.Setenv("ARTEX_OOB_MAX", "-5")
	if _, err := newOOBListener(nil, oobListenerOptions{}); err == nil {
		t.Error("a negative ARTEX_OOB_MAX was accepted")
	}
	t.Setenv("ARTEX_OOB_MAX", "")
	if _, err := newOOBListener(nil, oobListenerOptions{}); err != nil {
		t.Errorf("the defaults were rejected: %v", err)
	}
}
