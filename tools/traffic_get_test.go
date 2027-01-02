package tools

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/SREsAreHumanToo/ARTEX-CC/traffic"
)

// recordOne records an exchange on api.example.com and returns its id.
func recordOne(t *testing.T, tr *traffic.Traffic, e traffic.ExternalExchange) string {
	t.Helper()
	if err := tr.RecordExternal(e); err != nil {
		t.Fatal(err)
	}
	rows, _, err := tr.Page(t.Context(), traffic.PageQuery{Host: "api.example.com", RespMin: -1, RespMax: -1}, 0, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("Page: %d rows, err=%v; want 1", len(rows), err)
	}
	return rows[0].ID
}

func openTraffic(t *testing.T) *traffic.Traffic {
	t.Helper()
	tr, err := traffic.Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	return tr
}

func runTrafficGet(t *testing.T, tr *traffic.Traffic, in map[string]any) Result {
	t.Helper()
	reg := NewRegistry()
	reg.Register(makeTrafficGet(tr))
	tool, _ := reg.Lookup("traffic_get")
	raw, _ := json.Marshal(in)
	r, err := tool.Run(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTrafficGetPagesADecodedResponse(t *testing.T) {
	// The head, "HTTP 200" and its two headers in either order, and the
	// newline after it are 58 characters, so the body's "é" is character 58.
	body := "é" + strings.Repeat("x", 80000) + "end-of-body"
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte(body))
	w.Close()
	tr := openTraffic(t)
	id := recordOne(t, tr, traffic.ExternalExchange{
		Method: "GET", URL: "http://api.example.com/dump",
		ResponseHeaders: map[string]string{"content-type": "text/plain", "content-encoding": "gzip"},
		ResponseBody:    gz.String(),
	})

	r := runTrafficGet(t, tr, map[string]any{"id": id})
	if r.IsError || !strings.Contains(r.Content, "--- REQUEST ---\nGET /dump") ||
		!strings.Contains(r.Content, "--- RESPONSE (body decoded from its Content-Encoding) ---\nHTTP 200\n") ||
		!strings.Contains(r.Content, "[truncated at character 32768 of 80070; read on with offset 32768]") ||
		strings.Contains(r.Content, "end-of-body") {
		t.Fatalf("traffic_get without offset = %q", r.Content[max(0, len(r.Content)-300):])
	}

	r = runTrafficGet(t, tr, map[string]any{"id": id, "offset": 32768})
	if r.IsError || strings.Contains(r.Content, "--- REQUEST ---") ||
		!strings.Contains(r.Content, "--- RESPONSE (body decoded from its Content-Encoding), characters 32768-65536 of 80070 ---\nxxx") ||
		!strings.Contains(r.Content, "[truncated at character 65536 of 80070; read on with offset 65536]") {
		t.Fatalf("traffic_get at offset 32768 = %q", r.Content)
	}

	r = runTrafficGet(t, tr, map[string]any{"id": id, "offset": 65536})
	if r.IsError || !strings.Contains(r.Content, ", characters 65536-80070 of 80070 ---\n") ||
		!strings.Contains(r.Content, "xend-of-body\n") || strings.Contains(r.Content, "truncated at") {
		t.Fatalf("traffic_get at offset 65536 = %q", r.Content)
	}

	r = runTrafficGet(t, tr, map[string]any{"id": id, "offset": 57, "limit": 3})
	if r.IsError || !strings.Contains(r.Content, ", characters 57-60 of 80070 ---\n\néx\n... [truncated at character 60 of 80070; read on with offset 60] ...") {
		t.Fatalf("traffic_get at offset 57, limit 3 = %q", r.Content)
	}
}

func TestTrafficGetRefusesBadPaging(t *testing.T) {
	tr := openTraffic(t)
	id := recordOne(t, tr, traffic.ExternalExchange{Method: "GET", URL: "http://api.example.com/", ResponseBody: "ok"})
	for _, c := range []struct {
		in   map[string]any
		want string
	}{
		{map[string]any{"id": id, "direction": "s2c"}, "direction reads only those"},
		{map[string]any{"id": id, "offset": -1}, "must not be negative"},
		{map[string]any{"id": id, "limit": -1}, "must not be negative"},
		{map[string]any{"id": id, "offset": 12}, "past the end of the response, which is 12 characters"},
		{map[string]any{"id": id, "offset": 1 << 40}, "past the end of the response"},
	} {
		r := runTrafficGet(t, tr, c.in)
		if !r.IsError || !strings.Contains(r.Content, c.want) {
			t.Errorf("traffic_get %v = %q, want an error with %q", c.in, r.Content, c.want)
		}
	}
	r := runTrafficGet(t, tr, map[string]any{"id": id, "offset": 11})
	if r.IsError || !strings.Contains(r.Content, "--- RESPONSE, characters 11-12 of 12 ---\nk\n") {
		t.Fatalf("traffic_get at the last character = %q", r.Content)
	}
}

func TestPageText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		s             string
		offset, limit int
		want          string
		end, total    int
	}{
		{"", 0, 5, "", 0, 0},
		{"hello", 0, 5, "hello", 5, 5},
		{"hello", 0, 3, "hel", 3, 5},
		{"hello", 3, 10, "lo", 5, 5},
		{"aé漢b", 1, 2, "é漢", 3, 4},
		{"a\xffb", 1, 1, "\xff", 2, 3},
		{"abc", 5, 1, "", 3, 3},
	} {
		seg, end, total := pageText(c.s, c.offset, c.limit)
		if seg != c.want || end != c.end || total != c.total {
			t.Errorf("pageText(%q, %d, %d) = (%q, %d, %d), want (%q, %d, %d)", c.s, c.offset, c.limit, seg, end, total, c.want, c.end, c.total)
		}
	}
}

// bind_fact_traffic searches a body in the blob store in full, not the 8 KiB
// preview kept inline.
func TestExchangeTextReadsABodyInTheBlobStore(t *testing.T) {
	tr := openTraffic(t)
	id := recordOne(t, tr, traffic.ExternalExchange{
		Method: "GET", URL: "http://api.example.com/users",
		ResponseHeaders: map[string]string{"content-type": "text/plain"},
		ResponseBody:    strings.Repeat("a", 300*1024) + "admin:$2y$10$secrethash",
	})
	text, err := exchangeText(tr, id)
	if err != nil || !strings.HasSuffix(text, "admin:$2y$10$secrethash") {
		t.Fatalf("exchangeText = %d bytes, %v; want the end of the body", len(text), err)
	}

	ms := &factVerifyStore{explorationMockStore: newExplorationMockStore()}
	ms.nodeMap[2] = &Node{ID: 2, Kind: KindFact, Payload: map[string]any{"evidence": "admin:$2y$10$secrethash"}}
	tool := makeBindFactTraffic(ms, 1, func(id string) (string, error) { return exchangeText(tr, id) }, tr.Cite)
	in, _ := json.Marshal(map[string]any{"fact_id": 2, "traffic_id": id})
	r, err := tool.Run(context.Background(), in)
	if err != nil || r.IsError || ms.updated[FactVerifiedTraffic] != id {
		t.Fatalf("bind_fact_traffic = %q, %v; stored %v", r.Content, err, ms.updated)
	}
}

// A page of hidden characters, each written out as \x{..}, stays within 32768
// characters of output and moves on, to the end of the response.
func TestTrafficGetPagesThroughHiddenCharacters(t *testing.T) {
	const n = 70000
	tr := openTraffic(t)
	id := recordOne(t, tr, traffic.ExternalExchange{
		Method: "GET", URL: "http://api.example.com/zw",
		ResponseHeaders: map[string]string{"content-type": "text/plain"},
		ResponseBody:    strings.Repeat("\u200b", n) + "end-of-body",
	})
	next := regexp.MustCompile(`\n\.\.\. \[truncated at character (\d+) of \d+; read on with offset (\d+)] \.\.\.$`)
	in := map[string]any{"id": id}
	hidden, pages := 0, 0
	for {
		pages++
		if pages > 100 {
			t.Fatal("traffic_get did not reach the end of the response")
		}
		r := runTrafficGet(t, tr, in)
		if r.IsError {
			t.Fatalf("traffic_get %v = %q", in, r.Content)
		}
		body := r.Content[strings.Index(r.Content, "--- RESPONSE"):]
		body = body[strings.Index(body, "\n")+1 : strings.LastIndex(body, "\n[[END_TARGET_DATA")]
		m := next.FindStringSubmatchIndex(body)
		page := body
		if m != nil {
			page = body[:m[0]]
		}
		if c := utf8.RuneCountInString(page); c > 32768 {
			t.Fatalf("page %d at %v is %d characters written out", pages, in["offset"], c)
		}
		hidden += strings.Count(page, "E2 80 8B")
		if m == nil {
			if !strings.HasSuffix(page, "}end-of-body") {
				t.Fatalf("last page ends %q", page[max(0, len(page)-40):])
			}
			break
		}
		end, _ := strconv.Atoi(body[m[2]:m[3]])
		if off, _ := in["offset"].(int); end <= off {
			t.Fatalf("page %d ends at %d, not past its offset %d", pages, end, off)
		}
		in = map[string]any{"id": id, "offset": end}
	}
	if hidden != n || pages < 4 {
		t.Fatalf("read %d hidden characters in %d pages, want %d in several", hidden, pages, n)
	}

	r := runTrafficGet(t, tr, map[string]any{"id": id, "offset": 100, "limit": 3})
	if r.IsError || !strings.Contains(r.Content, "characters 100-103 of") || !strings.Contains(r.Content, "\n\\x{E2 80 8B E2 80 8B E2 80 8B}\n") {
		t.Fatalf("traffic_get with limit 3 = %q", r.Content)
	}
}

// Past the preview of an uncompressed body in the blob store, traffic_get
// points to traffic_blob.
func TestTrafficGetPointsToTrafficBlobPastThePreview(t *testing.T) {
	tr := openTraffic(t)
	id := recordOne(t, tr, traffic.ExternalExchange{
		Method: "GET", URL: "http://api.example.com/big",
		ResponseHeaders: map[string]string{"content-type": "text/plain"},
		ResponseBody:    strings.Repeat("a", 300*1024),
	})
	r := runTrafficGet(t, tr, map[string]any{"id": id, "offset": 32768})
	if !r.IsError || !regexp.MustCompile(`only the first 8 KiB of its body of 307200 bytes; read the body with traffic_blob and hash [0-9a-f]{64}$`).MatchString(r.Content) {
		t.Fatalf("traffic_get past the preview = %q", r.Content)
	}
}

// The last page of a decoded body cut at 4 MiB says so.
func TestTrafficGetSaysADecodedBodyIsCut(t *testing.T) {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte(strings.Repeat("x", traffic.MaxDecodedBody+100)))
	w.Close()
	tr := openTraffic(t)
	id := recordOne(t, tr, traffic.ExternalExchange{
		Method: "GET", URL: "http://api.example.com/huge",
		ResponseHeaders: map[string]string{"content-type": "text/plain", "content-encoding": "gzip"},
		ResponseBody:    gz.String(),
	})
	r := runTrafficGet(t, tr, map[string]any{"id": id})
	m := regexp.MustCompile(`of (\d+); read on`).FindStringSubmatch(r.Content)
	if m == nil || strings.Contains(r.Content, "decoded only up to") {
		t.Fatalf("first page = %q", r.Content[max(0, len(r.Content)-300):])
	}
	total, _ := strconv.Atoi(m[1])
	r = runTrafficGet(t, tr, map[string]any{"id": id, "offset": total - 5})
	if r.IsError || !strings.Contains(r.Content, fmt.Sprintf("characters %d-%d of %d ---\nxxxxx\n... [the body is decoded only up to its first 4 MiB; the rest is not shown] ...", total-5, total, total)) {
		t.Fatalf("last page = %q", r.Content)
	}
}
