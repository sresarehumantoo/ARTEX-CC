package traffic

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path"
	"strings"
)

const (
	// constantMinInputs is how many distinct inputs a route must have answered
	// identically before it is reported as constant.
	constantMinInputs = 5
	// constantCandidates bounds how many routes have their bodies compared.
	constantCandidates = 100
	constantMaxRoutes  = 10
)

// staticExts are path extensions of static assets, whose identical answer to
// cache-busting query strings is expected.
var staticExts = map[string]bool{
	".css": true, ".js": true, ".mjs": true, ".map": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".svg": true,
	".ico": true, ".webp": true, ".avif": true, ".bmp": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".mp3": true, ".mp4": true, ".webm": true,
}

// ConstantRoute is a route (host, method and url_template) that answered every
// recorded request with the same status, Location and body although the
// requests carried distinct inputs (URL, so path parameters and query string,
// plus request body; headers are not inputs).
type ConstantRoute struct {
	Host       string `json:"host"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Inputs     int    `json:"distinct_inputs"`
	Requests   int    `json:"requests"`
	Status     int    `json:"status"`
	RespLen    int    `json:"resp_len"`
	BodySHA256 string `json:"body_sha256"`
	Location   string `json:"location,omitempty"`
	SampleID   string `json:"sample_id"`
}

// constantRoutes finds routes with at least constantMinInputs distinct inputs
// and a single status, Location and response body. Status and body length are
// compared in SQL first, so bodies are read only for routes that pass. Legacy
// exchanges without an exchange_bodies row and stream exchanges are skipped.
func (t *Traffic) constantRoutes(host string) ([]ConstantRoute, error) {
	hostCond := ""
	args := []any{}
	if h := strings.TrimSpace(host); h != "" {
		hostCond = " AND e.host LIKE ?"
		args = append(args, "%"+h+"%")
	}
	args = append(args, constantMinInputs, constantCandidates)
	rows, err := t.db.Query(`SELECT e.host, e.method, e.url_template, MIN(e.status), MIN(e.resp_len), COUNT(*),
  COUNT(DISTINCT COALESCE(e.url, '') || ' ' || COALESCE(b.req_blob, hex(b.req_body), '')) AS inputs
FROM exchanges e JOIN exchange_bodies b ON b.id = e.id
WHERE NOT EXISTS (SELECT 1 FROM stream_messages s WHERE s.exchange_id = e.id)`+hostCond+`
GROUP BY e.host, e.method, e.url_template
HAVING COUNT(DISTINCT e.status) = 1 AND COUNT(DISTINCT e.resp_len) = 1 AND inputs >= ?
ORDER BY inputs DESC, COUNT(*) DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	var candidates []ConstantRoute
	for rows.Next() {
		var c ConstantRoute
		if err := rows.Scan(&c.Host, &c.Method, &c.Path, &c.Status, &c.RespLen, &c.Requests, &c.Inputs); err != nil {
			rows.Close()
			return nil, err
		}
		if !staticExts[strings.ToLower(path.Ext(c.Path))] {
			candidates = append(candidates, c)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var out []ConstantRoute
	for _, c := range candidates {
		ok, err := t.constantResponse(&c)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		out = append(out, c)
		if len(out) == constantMaxRoutes {
			break
		}
	}
	return out, nil
}

// constantResponse reports whether every exchange of c's route has the same
// body and Location, filling in the body hash, Location and the most recent
// exchange's id. It stops at the first difference.
func (t *Traffic) constantResponse(c *ConstantRoute) (bool, error) {
	rows, err := t.db.Query(`SELECT e.id, b.resp_head, b.resp_body, b.resp_blob
FROM exchanges e JOIN exchange_bodies b ON b.id = e.id
WHERE e.host = ? AND e.method = ? AND e.url_template = ?
  AND NOT EXISTS (SELECT 1 FROM stream_messages s WHERE s.exchange_id = e.id)
ORDER BY e.ts DESC, e.id DESC`, c.Host, c.Method, c.Path)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, head string
		var body []byte
		var blob sql.NullString
		if err := rows.Scan(&id, &head, &body, &blob); err != nil {
			return false, err
		}
		sum := blob.String
		if !blob.Valid {
			h := sha256.Sum256(body)
			sum = hex.EncodeToString(h[:])
		}
		loc := headValue(head, "Location")
		if c.SampleID == "" {
			c.SampleID, c.BodySHA256, c.Location = id, sum, loc
			continue
		}
		if sum != c.BodySHA256 || loc != c.Location {
			return false, nil
		}
	}
	return c.SampleID != "", rows.Err()
}

// headValue is the first value of header name in a recorded head.
func headValue(head, name string) string {
	for _, line := range strings.Split(head, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), name) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
