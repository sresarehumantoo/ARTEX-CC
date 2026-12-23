package oob

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestAgainstRealInteractshServer registers with a real interactsh server,
// mints a correlation subdomain, triggers an HTTP callback to it, and polls it
// back, exercising the live register/poll protocol end to end: the RSA key
// exchange, the AES-CTR item decryption and the zbase32 nonce the server
// accepts. A protocol change in a new interactsh release shows up here as a
// registration or decryption failure rather than as silently empty polls.
//
// It is skipped unless ARTEX_OOB_IT_URL names a self-hosted interactsh server
// (projectdiscovery/interactsh-server, last checked against v1.4.1). Set:
//
//	ARTEX_OOB_IT_URL     the server's https:// base URL
//	ARTEX_OOB_IT_TOKEN   the -auth token, if the server was started with one
//	ARTEX_OOB_IT_DOMAIN  the -domain it serves (default: the URL host)
//	ARTEX_OOB_IT_HTTP    host:port of its HTTP listener, hit directly with the
//	                     minted host as the Host header so the interaction is
//	                     recorded without DNS resolving the subdomain
//	                     (default: the server host on port 80)
func TestAgainstRealInteractshServer(t *testing.T) {
	serverURL := os.Getenv("ARTEX_OOB_IT_URL")
	if serverURL == "" {
		t.Skip("set ARTEX_OOB_IT_URL to run against a real interactsh server")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c, err := New(ctx, Config{
		ServerURL: serverURL,
		Token:     os.Getenv("ARTEX_OOB_IT_TOKEN"),
		Domain:    os.Getenv("ARTEX_OOB_IT_DOMAIN"),
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	defer c.Close(context.Background())

	sub, err := c.NewSubdomain()
	if err != nil {
		t.Fatalf("NewSubdomain: %v", err)
	}
	host := sub + "." + c.Domain()

	httpAddr := os.Getenv("ARTEX_OOB_IT_HTTP")
	if httpAddr == "" {
		httpAddr = c.ServerHost() + ":80"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+httpAddr+"/"+sub, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("trigger callback: %v", err)
	}
	resp.Body.Close()

	// The server records asynchronously, so poll a few times before giving up.
	for i := 0; i < 10; i++ {
		ins, err := c.Poll(ctx)
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		for _, in := range ins {
			if strings.EqualFold(in.UniqueID, sub) || strings.Contains(strings.ToLower(in.FullID), strings.ToLower(sub)) {
				return
			}
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("no interaction was decrypted for the minted subdomain %s within the poll window", sub)
}
