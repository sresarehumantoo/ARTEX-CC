package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
	"github.com/SREsAreHumanToo/ARTEX-CC/oob"
	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// newOOBClient builds the interactsh client when --oob (or ARTEX_OOB_URL) is
// set, and returns a nil client and nil error when the feature is off. serveURL
// is the --oob flag, which wins over the environment. A shared public server,
// named by the URL host or by ARTEX_OOB_DOMAIN, is refused before the client
// registers, unless ARTEX_OOB_HOSTED_OK is set.
func newOOBClient(ctx context.Context, dataDir, serveURL string) (*oob.Client, error) {
	serverURL := strings.TrimSpace(serveURL)
	if serverURL == "" {
		serverURL = strings.TrimSpace(os.Getenv("ARTEX_OOB_URL"))
	}
	if serverURL == "" {
		return nil, nil
	}
	domain := strings.TrimSpace(os.Getenv("ARTEX_OOB_DOMAIN"))
	if !envEnabled("ARTEX_OOB_HOSTED_OK") {
		if err := oob.CheckNotPublic(serverURL, domain); err != nil {
			return nil, err
		}
	}
	return oob.New(ctx, oob.Config{
		ServerURL:   serverURL,
		Domain:      domain,
		Token:       os.Getenv("ARTEX_OOB_TOKEN"),
		SessionPath: filepath.Join(dataDir, "oob-session.json"),
	})
}

// oobListenerOptions is what newOOBListener needs beyond the stored-callback
// limits read from the environment.
type oobListenerOptions struct {
	Store   oob.Store
	InScope func(ctx context.Context, taskID int64, host string) (bool, error)
	Auditor tools.AuditEmitter
}

// newOOBListener wraps client in the on-demand listener that oob_interactions
// drives. ARTEX_OOB_RETENTION and ARTEX_OOB_MAX tune the stored-callback age
// and per-engagement cap; unset, they default to oob's values, and an explicit
// 0 means no limit.
func newOOBListener(client *oob.Client, opt oobListenerOptions) (tools.OOBSource, error) {
	var err error
	retention := oob.DefaultRetention
	if rv := strings.TrimSpace(os.Getenv("ARTEX_OOB_RETENTION")); rv != "" {
		retention, err = audit.ParseRetention(rv)
		if err != nil {
			return nil, fmt.Errorf("ARTEX_OOB_RETENTION: %w", err)
		}
	}
	maxPer := oob.DefaultMaxPerEngagement
	if mv := strings.TrimSpace(os.Getenv("ARTEX_OOB_MAX")); mv != "" {
		if maxPer, err = strconv.Atoi(mv); err != nil || maxPer < 0 {
			return nil, fmt.Errorf("ARTEX_OOB_MAX=%q is not a non-negative integer", mv)
		}
	}
	return oob.NewListener(client, opt.Store, oob.ListenerConfig{
		Retention:        retention,
		MaxPerEngagement: maxPer,
		InScope:          opt.InScope,
		OnRecord:         oob.AuditOnRecord(opt.Auditor),
		OnUnmatched:      oob.AuditOnUnmatched(opt.Auditor),
	}), nil
}
