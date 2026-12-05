package cloudflare

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var (
	testKeysOnce sync.Once
	testKeys     [2]*rsa.PrivateKey
	testKeysErr  error
)

func signingKeys(t *testing.T) [2]*rsa.PrivateKey {
	t.Helper()
	testKeysOnce.Do(func() {
		for i := range testKeys {
			testKeys[i], testKeysErr = rsa.GenerateKey(rand.Reader, 2048)
			if testKeysErr != nil {
				return
			}
		}
	})
	if testKeysErr != nil {
		t.Fatal(testKeysErr)
	}
	return testKeys
}

func jwksDocument(t *testing.T, keys map[string]*rsa.PrivateKey) string {
	t.Helper()
	document := make([]rsaJWK, 0, len(keys))
	for kid, key := range keys {
		document = append(document, rsaJWK{
			KeyID: kid, KeyType: "RSA", Alg: "RS256", Use: "sig", KeyOps: []string{"verify"},
			Modulus:  base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			Exponent: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		})
	}
	data, err := json.Marshal(map[string]any{"keys": document})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func signAccessJWT(t *testing.T, key *rsa.PrivateKey, header, payload any) string {
	t.Helper()
	h, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	p, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	input := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(p)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

var accessTestNow = time.Unix(1800000000, 0)

func validClaims() map[string]any {
	return map[string]any{
		"iss": "https://test-team.cloudflareaccess.com", "aud": []string{"expected-aud"},
		"exp": accessTestNow.Unix() + 3600, "nbf": accessTestNow.Unix() - 60,
		"sub": "user-123", "email": "user@example.test",
	}
}

type accessFixture struct {
	b        *Boundary
	v        *accessVerifier
	requests atomic.Int64
	body     atomic.Value
	clock    atomic.Int64
}

func newAccessFixture(t *testing.T, key *rsa.PrivateKey) *accessFixture {
	t.Helper()
	f := &accessFixture{b: testBoundary(t, config.Runtime{
		CFAccessTeamDomain: "https://test-team.cloudflareaccess.com", CFAccessAudience: "expected-aud", CFAccessRequireMail: true,
	})}
	f.body.Store(jwksDocument(t, map[string]*rsa.PrivateKey{"key-1": key}))
	f.clock.Store(accessTestNow.Unix())
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if r.URL.Path != "/cdn-cgi/access/certs" || r.URL.RawQuery != "" || r.Method != http.MethodGet {
			t.Errorf("unexpected certs request %s %s", r.Method, r.URL)
		}
		w.Header().Set("Cache-Control", "max-age=900")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, f.body.Load().(string))
	}))
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.v = f.b.snapshot().access
	f.v.cache.now = func() time.Time { return time.Unix(f.clock.Load(), 0) }
	baseTransport := server.Client().Transport
	f.v.cache.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://test-team.cloudflareaccess.com/cdn-cgi/access/certs" {
				t.Errorf("network destination not fixed: %s", r.URL)
			}
			copy := r.Clone(r.Context())
			u := *r.URL
			u.Scheme, u.Host = target.Scheme, target.Host
			copy.URL, copy.Host = &u, target.Host
			return baseTransport.RoundTrip(copy)
		}),
		Timeout: time.Second, CheckRedirect: noRedirect,
	}
	return f
}

func TestAccessJWTClaimsAndSignature(t *testing.T) {
	keys := signingKeys(t)
	for _, tc := range []struct {
		name string
		edit func(map[string]any)
		ok   bool
	}{
		{"happy", func(map[string]any) {}, true},
		{"single audience", func(p map[string]any) { p["aud"] = "expected-aud" }, true},
		{"multiple audiences", func(p map[string]any) { p["aud"] = []string{"another", "expected-aud"} }, true},
		{"expired", func(p map[string]any) { p["exp"] = accessTestNow.Unix() - 1 }, false},
		{"expiry at current time", func(p map[string]any) { p["exp"] = accessTestNow.Unix() }, false},
		{"wrong audience", func(p map[string]any) { p["aud"] = []string{"other-aud"} }, false},
		{"wrong issuer", func(p map[string]any) { p["iss"] = "https://evil.cloudflareaccess.com" }, false},
		{"issuer slash", func(p map[string]any) { p["iss"] = "https://test-team.cloudflareaccess.com/" }, false},
		{"future not before", func(p map[string]any) { p["nbf"] = accessTestNow.Unix() + 60 }, false},
		{"missing exp", func(p map[string]any) { delete(p, "exp") }, false},
		{"null exp", func(p map[string]any) { p["exp"] = nil }, false},
		{"fractional exp", func(p map[string]any) { p["exp"] = float64(accessTestNow.Unix()) + 0.5 }, false},
		{"missing email", func(p map[string]any) { delete(p, "email") }, false},
		{"invalid email", func(p map[string]any) { p["email"] = "not-an-email" }, false},
		{"display email", func(p map[string]any) { p["email"] = "Admin <user@example.test>" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAccessFixture(t, keys[0])
			payload := validClaims()
			tc.edit(payload)
			token := signAccessJWT(t, keys[0], map[string]any{"alg": "RS256", "kid": "key-1"}, payload)
			r := requestWithHeaders("198.51.100.2:1234", "192.0.2.8", "")
			r.Header.Set("Cf-Access-Jwt-Assertion", token)
			r.Header.Set("Cf-Access-Authenticated-User-Email", "spoof@example.test")
			id, err := f.b.Check(r)
			if tc.ok {
				if err != nil || id.Email != "user@example.test" || id.Subject != "user-123" || id.ClientIP != "198.51.100.2" {
					t.Fatalf("valid JWT identity=%+v error=%v", id, err)
				}
				if _, err := f.b.Check(r); err != nil || f.requests.Load() != 1 {
					t.Fatalf("JWKS cache not reused: err=%v requests=%d", err, f.requests.Load())
				}
			} else {
				if !errors.Is(err, ErrAccessDenied) || id.Email != "" {
					t.Fatalf("invalid JWT accepted: %+v %v", id, err)
				}
				if f.requests.Load() != 0 {
					t.Fatal("invalid claims caused a network fetch")
				}
			}
		})
	}
	f := newAccessFixture(t, keys[0])
	for _, header := range []map[string]any{
		{"alg": "none", "kid": "key-1"}, {"alg": "HS256", "kid": "key-1"},
		{"alg": "RS256"}, {"alg": "RS256", "kid": "key-1", "crit": []string{"unknown"}},
		{"alg": "RS256", "kid": "key-1", "b64": false},
	} {
		token := signAccessJWT(t, keys[0], header, validClaims())
		if _, err := f.v.verify(context.Background(), token); err == nil {
			t.Fatalf("unsupported JWT header accepted: %+v", header)
		}
	}
	tampered := signAccessJWT(t, keys[1], map[string]any{"alg": "RS256", "kid": "key-1"}, validClaims())
	if _, err := f.v.verify(context.Background(), tampered); err == nil {
		t.Fatal("forged RSA signature accepted")
	}
	f.v.requireEmail = false
	payload := validClaims()
	delete(payload, "email")
	token := signAccessJWT(t, keys[0], map[string]any{"alg": "RS256", "kid": "key-1"}, payload)
	if claims, err := f.v.verify(context.Background(), token); err != nil || claims.Email != "" {
		t.Fatalf("optional email rejected: %v", err)
	}
}

func TestAccessMiddlewareDenialAndVerifiedContext(t *testing.T) {
	keys := signingKeys(t)
	f := newAccessFixture(t, keys[0])
	token := signAccessJWT(t, keys[0], map[string]any{"alg": "RS256", "kid": "key-1"}, validClaims())
	calls := 0
	h := f.b.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		id, ok := IdentityFromContext(r.Context())
		if !ok || id.Email != "user@example.test" {
			t.Errorf("Access context missing verified email: %+v", id)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, mode := range []string{"missing", "bad", "duplicate", "valid"} {
		r := requestWithHeaders("198.51.100.2:1234", "", "")
		if mode != "missing" {
			r.Header.Set("Cf-Access-Jwt-Assertion", token)
		}
		if mode == "bad" {
			r.Header.Set("Cf-Access-Jwt-Assertion", "invalid")
		}
		if mode == "duplicate" {
			r.Header.Add("Cf-Access-Jwt-Assertion", token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if mode == "valid" {
			if rec.Code != http.StatusNoContent {
				t.Fatal(rec.Code, rec.Body.String())
			}
		} else if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "JWT") {
			t.Fatal("Access denial leaks internals or has wrong status", rec.Code, rec.Body.String())
		}
	}
	if calls != 1 {
		t.Fatalf("denied requests reached handler: %d", calls)
	}
}

func TestJWKSKeyRotationTTLAndMissCooldown(t *testing.T) {
	keys := signingKeys(t)
	f := newAccessFixture(t, keys[0])
	first := signAccessJWT(t, keys[0], map[string]any{"alg": "RS256", "kid": "key-1"}, validClaims())
	if _, err := f.v.verify(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	f.body.Store(jwksDocument(t, map[string]*rsa.PrivateKey{"key-2": keys[1]}))
	second := signAccessJWT(t, keys[1], map[string]any{"alg": "RS256", "kid": "key-2"}, validClaims())
	if _, err := f.v.verify(context.Background(), second); err != nil || f.requests.Load() != 2 {
		t.Fatalf("kid rotation failed: %v requests=%d", err, f.requests.Load())
	}
	if _, err := f.v.verify(context.Background(), first); err == nil {
		t.Fatal("removed key survived refreshed JWKS")
	}
	for i := 0; i < 10; i++ {
		unknown := signAccessJWT(t, keys[0], map[string]any{"alg": "RS256", "kid": "missing"}, validClaims())
		if _, err := f.v.verify(context.Background(), unknown); err == nil {
			t.Fatal("unknown kid accepted")
		}
	}
	if f.requests.Load() != 2 {
		t.Fatal("unknown kid flood triggered unbounded fetches")
	}
	f.clock.Add(901)
	if _, err := f.v.verify(context.Background(), second); err != nil || f.requests.Load() != 3 {
		t.Fatalf("expired cache did not refresh: %v requests=%d", err, f.requests.Load())
	}
}

func TestJWKSConcurrentRefreshIsMerged(t *testing.T) {
	keys := signingKeys(t)
	f := newAccessFixture(t, keys[0])
	token := signAccessJWT(t, keys[0], map[string]any{"alg": "RS256", "kid": "key-1"}, validClaims())
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.v.verify(context.Background(), token); err != nil {
				t.Errorf("concurrent validation failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if f.requests.Load() != 1 {
		t.Fatalf("concurrent requests fetched JWKS %d times", f.requests.Load())
	}
}

func TestJWKSFixedURLIgnoresJWTURLsAndRejectsRedirect(t *testing.T) {
	keys := signingKeys(t)
	f := newAccessFixture(t, keys[0])
	token := signAccessJWT(t, keys[0], map[string]any{
		"alg": "RS256", "kid": "key-1", "jku": "http://127.0.0.1:1/evil", "x5u": "http://169.254.169.254/metadata",
	}, validClaims())
	if _, err := f.v.verify(context.Background(), token); err != nil || f.requests.Load() != 1 {
		t.Fatal("fixed certs validation failed", err)
	}
	var requests atomic.Int64
	v := newAccessFixture(t, keys[0]).v
	v.cache.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		return &http.Response{
			StatusCode: http.StatusFound, Header: http.Header{"Location": []string{"http://127.0.0.1:1/evil"}},
			Body: io.NopCloser(strings.NewReader("redirect")), Request: r,
		}, nil
	}), CheckRedirect: noRedirect, Timeout: time.Second}
	if _, err := v.verify(context.Background(), token); err == nil || requests.Load() != 1 {
		t.Fatal("redirect followed or accepted", err, requests.Load())
	}
	for _, raw := range []string{"127.0.0.1", "::1", "10.0.0.1", "100.64.0.1", "169.254.169.254", "192.0.2.1", "::ffff:127.0.0.1", "fc00::1", "2001:db8::1"} {
		if publicAccessAddress(netip.MustParseAddr(raw)) {
			t.Errorf("accepted non-public Access DNS destination %s", raw)
		}
	}
	if !publicAccessAddress(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("public Cloudflare address rejected")
	}
	client := accessHTTPClient("test-team.cloudflareaccess.com")
	transport := client.Transport.(*http.Transport)
	if transport.Proxy != nil || client.Timeout == 0 || client.CheckRedirect == nil || transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("unsafe production Access client")
	}
	if _, err := transport.DialContext(context.Background(), "tcp", "127.0.0.1:443"); err == nil {
		t.Fatal("Access transport dialed a different host")
	}
}

func TestJWKSLimitsTimeoutAndFailureBackoff(t *testing.T) {
	keys := signingKeys(t)
	for _, body := range []string{strings.Repeat("x", maxJWKSBytes+1), `{"keys":[]}`, `{"keys":[],"keys":[]}`} {
		f := newAccessFixture(t, keys[0])
		f.body.Store(body)
		if _, err := f.v.cache.key(context.Background(), "key-1"); err == nil {
			t.Fatal("malformed JWKS accepted")
		}
		if _, err := f.v.cache.key(context.Background(), "key-1"); err == nil || f.requests.Load() != 1 {
			t.Fatal("failed fetch was not rate limited")
		}
	}
	f := newAccessFixture(t, keys[0])
	f.v.cache.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}), Timeout: 20 * time.Millisecond, CheckRedirect: noRedirect}
	start := time.Now()
	if _, err := f.v.cache.key(context.Background(), "key-1"); err == nil || time.Since(start) > time.Second {
		t.Fatal("JWKS timeout not enforced", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.v.cache.key(ctx, "key-1"); !errors.Is(err, context.Canceled) {
		t.Fatal("JWKS ignored cancelled context", err)
	}
	for _, tc := range []struct {
		control string
		want    time.Duration
	}{
		{"", defaultKeyTTL}, {"max-age=999999999", maxKeyTTL}, {"max-age=60", time.Minute},
		{"no-store, max-age=60", 0}, {"max-age=60, no-cache", 0},
	} {
		if got := keyTTL(http.Header{"Cache-Control": []string{tc.control}}); got != tc.want {
			t.Errorf("keyTTL(%q)=%s want=%s", tc.control, got, tc.want)
		}
	}
}

func TestStrictJWTAndRSAParsing(t *testing.T) {
	for _, raw := range []string{`{"alg":"none","alg":"RS256"}`, `{"exp":1,"exp":2}`, `{"a":{"x":1,"x":2}}`, `{} {}`, `[]`} {
		var out map[string]any
		if err := decodeStrictObject([]byte(raw), &out); err == nil {
			t.Errorf("ambiguous JSON accepted: %s", raw)
		}
	}
	keys := signingKeys(t)
	var document struct {
		Keys []rsaJWK `json:"keys"`
	}
	if err := json.Unmarshal([]byte(jwksDocument(t, map[string]*rsa.PrivateKey{"key-1": keys[0]})), &document); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*rsaJWK){
		func(k *rsaJWK) { k.Exponent = "AA" }, func(k *rsaJWK) { k.Exponent = "Ag" },
		func(k *rsaJWK) { k.Modulus = "AQ" }, func(k *rsaJWK) { k.KeyID = "" },
	} {
		key := document.Keys[0]
		edit(&key)
		data, _ := json.Marshal(map[string]any{"keys": []rsaJWK{key}})
		if _, err := parseJWKS(data); err == nil {
			t.Fatal("invalid RSA JWK accepted")
		}
	}
	duplicate, _ := json.Marshal(map[string]any{"keys": []rsaJWK{document.Keys[0], document.Keys[0]}})
	if _, err := parseJWKS(duplicate); err == nil {
		t.Fatal("duplicate RSA kid accepted")
	}
}

func TestJWTExpiresDuringJWKSFetchAndStaleKeysFailClosed(t *testing.T) {
	keys := signingKeys(t)
	f := newAccessFixture(t, keys[0])
	payload := validClaims()
	payload["exp"] = accessTestNow.Unix() + 1
	token := signAccessJWT(t, keys[0], map[string]any{"alg": "RS256", "kid": "key-1"}, payload)
	transport := f.v.cache.client.Transport
	f.v.cache.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		response, err := transport.RoundTrip(r)
		f.clock.Add(2)
		return response, err
	})
	if _, err := f.v.verify(context.Background(), token); err == nil {
		t.Fatal("token expired while fetching keys was accepted")
	}
	f = newAccessFixture(t, keys[0])
	token = signAccessJWT(t, keys[0], map[string]any{"alg": "RS256", "kid": "key-1"}, validClaims())
	if _, err := f.v.verify(context.Background(), token); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(901)
	f.body.Store(`{"keys":[]}`)
	if _, err := f.v.verify(context.Background(), token); err == nil {
		t.Fatal("expired cached key accepted after refresh failed")
	}
	f.clock.Add(6)
	f.body.Store(jwksDocument(t, map[string]*rsa.PrivateKey{"key-1": keys[0]}))
	if _, err := f.v.verify(context.Background(), token); err != nil {
		t.Fatal("JWKS fetch did not recover after failure backoff", err)
	}
}
