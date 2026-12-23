package oob

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeServer speaks the interactsh client protocol: register a correlation
// id with an RSA public key and secret, poll for callbacks sealed with a
// fresh AES key, deregister.
type fakeServer struct {
	*httptest.Server
	token string
	// refuseExisting makes register refuse a correlation id it holds, as
	// interactsh's storage does.
	refuseExisting bool
	// pollStatus, when set, answers every poll with it and echoes the query,
	// as a misbehaving proxy might. badKey seals the AES key wrongly. pad
	// adds that many bytes of tld_data to each reply.
	pollStatus int
	badKey     bool
	pad        int

	mu        sync.Mutex
	clients   map[string]fakeClient
	queued    map[string][]string
	registers int
}

type fakeClient struct {
	secret string
	pub    *rsa.PublicKey
}

func newFakeServer(t *testing.T, token string) *fakeServer {
	t.Helper()
	f := &fakeServer{token: token, clients: map[string]fakeClient{}, queued: map[string][]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /register", f.register)
	mux.HandleFunc("GET /poll", f.poll)
	mux.HandleFunc("POST /deregister", f.deregister)
	f.Server = httptest.NewServer(f.auth(mux))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.token != "" && r.Header.Get("Authorization") != f.token {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (f *fakeServer) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PublicKey     string `json:"public-key"`
		SecretKey     string `json:"secret-key"`
		CorrelationID string `json:"correlation-id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pemBytes, err := base64.StdEncoding.DecodeString(req.PublicKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		http.Error(w, "public key is not PEM", http.StatusBadRequest)
		return
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.clients[req.CorrelationID]; ok && f.refuseExisting {
		http.Error(w, `{"error":"correlation-id provided already exists"}`, http.StatusBadRequest)
		return
	}
	f.registers++
	f.clients[req.CorrelationID] = fakeClient{secret: req.SecretKey, pub: key.(*rsa.PublicKey)}
	_, _ = w.Write([]byte(`{"message":"registration successful"}`))
}

func (f *fakeServer) poll(w http.ResponseWriter, r *http.Request) {
	if f.pollStatus != 0 {
		http.Error(w, "upstream failed for "+r.URL.RawQuery, f.pollStatus)
		return
	}
	id, secret := r.URL.Query().Get("id"), r.URL.Query().Get("secret")
	f.mu.Lock()
	c, ok := f.clients[id]
	items := f.queued[id]
	if ok && c.secret == secret {
		delete(f.queued, id)
	}
	f.mu.Unlock()
	if !ok || c.secret != secret {
		http.Error(w, `{"error":"could not get interactions: could not get correlation-id from cache"}`, http.StatusBadRequest)
		return
	}
	resp := map[string]any{"data": items, "extra": []string{`{"protocol":"dns"}`}, "tld_data": []string{strings.Repeat("t", f.pad)}}
	if len(items) > 0 {
		aesKey := f.aesKeyFor(id)
		if f.badKey {
			aesKey = aesKey[:5]
		}
		sealed, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, c.pub, aesKey, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		resp["aes_key"] = base64.StdEncoding.EncodeToString(sealed)
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (f *fakeServer) deregister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CorrelationID string `json:"correlation-id"`
		SecretKey     string `json:"secret-key"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.clients[req.CorrelationID]; !ok || c.secret != req.SecretKey {
		http.Error(w, `{"error":"invalid"}`, http.StatusBadRequest)
		return
	}
	delete(f.clients, req.CorrelationID)
	_, _ = w.Write([]byte(`{"message":"deregistration successful"}`))
}

// fixedAESKey is the key the fake seals every item with. A real server picks
// one per client; one key keeps the fake simple.
var fixedAESKey = []byte("0123456789abcdef0123456789abcdef")

func (f *fakeServer) aesKeyFor(string) []byte { return fixedAESKey }

// push queues w for the client registered as correlationID.
func (f *fakeServer) push(t *testing.T, correlationID string, w wireInteraction) {
	t.Helper()
	plain, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	f.pushRaw(correlationID, sealItem(t, plain))
}

func (f *fakeServer) pushRaw(correlationID, item string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued[correlationID] = append(f.queued[correlationID], item)
}

// forget drops every registration, as a server restart does.
func (f *fakeServer) forget() {
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.clients)
}

func (f *fakeServer) registered(correlationID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.clients[correlationID]
	return ok
}

func sealItem(t *testing.T, plain []byte) string {
	t.Helper()
	block, err := aes.NewCipher(fixedAESKey)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, aes.BlockSize+len(plain))
	if _, err := rand.Read(out[:aes.BlockSize]); err != nil {
		t.Fatal(err)
	}
	cipher.NewCTR(block, out[:aes.BlockSize]).XORKeyStream(out[aes.BlockSize:], plain)
	return base64.StdEncoding.EncodeToString(out)
}
