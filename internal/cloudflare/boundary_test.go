package cloudflare

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ni-sourcebucket/internal/config"
)

func testBoundary(t *testing.T, runtime config.Runtime) *Boundary {
	t.Helper()
	b, err := NewBoundary(runtime)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func requestWithHeaders(peer, cf, forwarded string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://bucket.test/", nil)
	r.RemoteAddr = peer
	if cf != "" {
		r.Header.Set("CF-Connecting-IP", cf)
	}
	if forwarded != "" {
		r.Header.Set("X-Forwarded-For", forwarded)
	}
	return r
}

func TestClientIPTrustBoundary(t *testing.T) {
	b := testBoundary(t, config.Runtime{TrustedProxies: []string{"127.0.0.1/32", "::1/128", "10.0.0.0/8", "::ffff:192.168.0.0/112"}})
	for _, tc := range []struct {
		name, peer, cf, xff, want string
		trusted, cloudflare       bool
	}{
		{"untrusted CF spoof", "198.51.100.2:1234", "203.0.113.8", "192.0.2.7", "198.51.100.2", false, false},
		{"trusted CF", "127.0.0.1:1234", "203.0.113.8", "192.0.2.7", "203.0.113.8", true, true},
		{"trusted IPv6", "[::1]:1234", "2001:db8::8", "", "2001:db8::8", true, true},
		{"mapped peer", "[::ffff:127.0.0.1]:1234", "::ffff:203.0.113.8", "", "203.0.113.8", true, true},
		{"mapped CIDR", "192.168.1.2:1234", "203.0.113.8", "", "203.0.113.8", true, true},
		{"ignore client prepended XFF", "127.0.0.1:1234", "", "192.0.2.66, 198.51.100.2", "198.51.100.2", true, false},
		{"trusted XFF chain", "10.1.1.1:1234", "", "192.0.2.66, 198.51.100.2, 10.2.2.2", "198.51.100.2", true, false},
		{"malformed XFF", "127.0.0.1:1234", "", "not-an-ip, 10.2.2.2", "127.0.0.1", true, false},
		{"invalid CF no XFF fallback", "127.0.0.1:1234", "bad", "198.51.100.2", "127.0.0.1", true, false},
		{"ambiguous CF", "127.0.0.1:1234", "198.51.100.2, 192.0.2.1", "", "127.0.0.1", true, false},
		{"zone header rejected", "127.0.0.1:1234", "fe80::1%eth0", "", "127.0.0.1", true, false},
		{"unspecified header", "127.0.0.1:1234", "0.0.0.0", "", "127.0.0.1", true, false},
		{"multicast header", "127.0.0.1:1234", "224.0.0.1", "", "127.0.0.1", true, false},
		{"too many hops", "127.0.0.1:1234", "", strings.Repeat("10.0.0.1,", 33) + "198.51.100.2", "127.0.0.1", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := requestWithHeaders(tc.peer, tc.cf, tc.xff)
			id, err := b.Check(r)
			if err != nil || id.ClientIP != tc.want || id.TrustedProxy != tc.trusted || id.ViaCloudflare != tc.cloudflare {
				t.Fatalf("Check = %+v, %v; want IP=%s trusted=%v cf=%v", id, err, tc.want, tc.trusted, tc.cloudflare)
			}
			if got := b.ClientIP(r); got != tc.want {
				t.Fatalf("ClientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDuplicateCFHeaderFailsClosed(t *testing.T) {
	b := testBoundary(t, config.Runtime{TrustedProxies: []string{"127.0.0.1/32"}})
	r := requestWithHeaders("127.0.0.1:1234", "198.51.100.2", "198.51.100.3")
	r.Header.Add("CF-Connecting-IP", "192.0.2.1")
	id, err := b.Check(r)
	if err != nil || id.ViaCloudflare || id.ClientIP != "127.0.0.1" {
		t.Fatalf("duplicate CF accepted: %+v %v", id, err)
	}
	if got := b.ClientIP(r); got != "127.0.0.1" {
		t.Fatalf("duplicate CF changed IP to %s", got)
	}
}

func TestForwardedProtoAndMiddleware(t *testing.T) {
	b := testBoundary(t, config.Runtime{TrustedProxies: []string{"127.0.0.1/32"}})
	calls := 0
	var gotProto string
	var gotHTTPS bool
	handler := b.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotProto = Proto(r)
		gotHTTPS = IsHTTPS(r)
		if r.Header.Get("x-api-key") != "test-key" {
			t.Error("middleware changed application credentials")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		name, peer, cf, xfp, visitor string
		status                       int
		wantProto                    string
	}{
		{"trusted xfp https", "127.0.0.1:1234", "198.51.100.2", "https", "", http.StatusNoContent, "https"},
		{"trusted cf-visitor https", "127.0.0.1:1234", "198.51.100.2", "", `{"scheme":"https"}`, http.StatusNoContent, "https"},
		{"untrusted xfp spoof ignored", "198.51.100.3:1234", "198.51.100.2", "https", "", http.StatusNoContent, "http"},
		{"malformed peer rejected", "malformed:peer", "198.51.100.2", "https", "", http.StatusForbidden, ""},
	} {
		r := requestWithHeaders(tc.peer, tc.cf, "")
		if tc.xfp != "" {
			r.Header.Set("X-Forwarded-Proto", tc.xfp)
		}
		if tc.visitor != "" {
			r.Header.Set("CF-Visitor", tc.visitor)
		}
		r.Header.Set("x-api-key", "test-key")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code != tc.status {
			t.Fatalf("%s: middleware HTTP %d, want %d (%s)", tc.name, rec.Code, tc.status, rec.Body.String())
		}
		if tc.status == http.StatusNoContent && (gotProto != tc.wantProto || gotHTTPS != (tc.wantProto == "https")) {
			t.Fatalf("%s: proto=%q https=%v, want %q", tc.name, gotProto, gotHTTPS, tc.wantProto)
		}
		if tc.status == http.StatusForbidden && (!strings.Contains(rec.Body.String(), `"error"`) || rec.Header().Get("Content-Type") != "application/json") {
			t.Fatal("middleware error is not JSON")
		}
	}
	if calls != 3 {
		t.Fatalf("unexpected handler call count: %d", calls)
	}
	r := requestWithHeaders("198.51.100.2:1234", "192.0.2.9", "192.0.2.9")
	if ClientIP(r) != "198.51.100.2" {
		t.Fatal("context-free ClientIP trusted raw header")
	}
	if _, err := b.Check(requestWithHeaders("bad", "", "")); !errors.Is(err, ErrInvalidPeer) {
		t.Fatalf("invalid peer error = %v", err)
	}
}

func TestRuntimeValidationAndAtomicUpdate(t *testing.T) {
	valid := config.Runtime{TrustedProxies: []string{"127.0.0.1/32"}}
	b := testBoundary(t, valid)
	badRuntime := valid
	badRuntime.TrustedProxies = []string{"not-a-cidr"}
	if err := b.Update(badRuntime); err == nil {
		t.Fatal("invalid update accepted")
	}
	r := requestWithHeaders("127.0.0.1:1234", "198.51.100.2", "")
	if b.ClientIP(r) != "198.51.100.2" {
		t.Fatal("invalid update replaced active snapshot")
	}
	if _, err := NewBoundary(config.Runtime{TrustedProxies: []string{"::ffff:192.0.2.0/80"}}); err == nil {
		t.Error("accepted invalid IPv4-mapped proxy CIDR")
	}
}
