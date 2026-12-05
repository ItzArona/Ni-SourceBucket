package cloudflare

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
)

func localTestPort(t *testing.T, server *httptest.Server) int {
	t.Helper()
	_, raw, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestDiagnosticsFixedOriginAndJWKS(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/healthz" || r.URL.RawQuery != "" || r.Method != http.MethodGet {
			t.Errorf("unexpected diagnostic origin request %s %s", r.Method, r.URL)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	keys := signingKeys(t)
	f := newAccessFixture(t, keys[0])
	result, err := f.b.Diagnose(context.Background(), localTestPort(t, server))
	if err != nil || !result.Origin.OK || result.Origin.StatusCode != http.StatusNoContent || result.AccessJWKS == nil || !result.AccessJWKS.OK || f.requests.Load() != 1 || requests.Load() != 1 {
		t.Fatalf("unexpected diagnostic results: %+v err=%v", result, err)
	}
	b := testBoundary(t, config.Runtime{})
	result, err = b.Diagnose(context.Background(), localTestPort(t, server))
	if err != nil || !result.Origin.OK || result.AccessJWKS != nil {
		t.Fatalf("disabled Access diagnostic unexpected: %+v %v", result, err)
	}
}

func TestDiagnosticsRejectsRedirectAndReportsHTTPFailure(t *testing.T) {
	var followed atomic.Int64
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer evil.Close()
	for _, status := range []int{http.StatusFound, http.StatusServiceUnavailable} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", evil.URL)
			w.WriteHeader(status)
		}))
		b := testBoundary(t, config.Runtime{})
		result, err := b.Diagnose(context.Background(), localTestPort(t, server))
		server.Close()
		if err != nil || result.Origin.OK || result.Origin.StatusCode != status || result.Origin.Error == "" {
			t.Fatalf("HTTP failure not diagnosed: %+v %v", result, err)
		}
	}
	if followed.Load() != 0 {
		t.Fatal("origin diagnostic followed redirect to another service")
	}
}

func TestDiagnosticsTimeoutAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	b := testBoundary(t, config.Runtime{})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	result, err := b.Diagnose(ctx, localTestPort(t, server))
	if !errors.Is(err, context.DeadlineExceeded) || result.Origin.OK || result.Origin.Error == "" || time.Since(start) > time.Second {
		t.Fatalf("diagnostic deadline ignored: %+v %v elapsed %s", result, err, time.Since(start))
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if _, err := b.Diagnose(ctx, localTestPort(t, server)); !errors.Is(err, context.Canceled) {
		t.Fatal("diagnostic ignored cancellation", err)
	}
	for _, port := range []int{-1, 0, 65536} {
		if _, err := b.Diagnose(context.Background(), port); err == nil {
			t.Fatal("accepted invalid diagnostic port", port)
		}
	}
}

func TestDiagnosticsAccessTimeoutAndInvalidJWKS(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	keys := signingKeys(t)
	f := newAccessFixture(t, keys[0])
	f.v.cache.client = &http.Client{Timeout: time.Second, CheckRedirect: noRedirect, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	result, err := f.b.Diagnose(ctx, localTestPort(t, server))
	if !errors.Is(err, context.DeadlineExceeded) || !result.Origin.OK || result.AccessJWKS == nil || result.AccessJWKS.OK || result.AccessJWKS.Error == "" {
		t.Fatalf("Access timeout not diagnosed: %+v %v", result, err)
	}
	f.v.cache.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(http.NoBody), Header: make(http.Header), Request: r}, nil
	}), Timeout: time.Second, CheckRedirect: noRedirect}
	result, err = f.b.Diagnose(context.Background(), localTestPort(t, server))
	if err != nil || !result.Origin.OK || result.AccessJWKS == nil || result.AccessJWKS.OK {
		t.Fatalf("invalid JWKS not diagnosed: %+v %v", result, err)
	}
	client := originHTTPClient(8480)
	transport := client.Transport.(*http.Transport)
	if transport.Proxy != nil || client.Timeout == 0 || client.CheckRedirect == nil {
		t.Fatal("unsafe origin diagnostic client")
	}
	if _, err := transport.DialContext(context.Background(), "tcp", "127.0.0.1:9999"); err == nil {
		t.Fatal("origin diagnostic dialed a different port")
	}
	if _, err := transport.DialContext(context.Background(), "tcp", "10.0.0.1:8480"); err == nil {
		t.Fatal("origin diagnostic dialed a different host")
	}
}

func TestDiagnosticsDistinguishesBoundaryDenial(t *testing.T) {
	for _, tc := range []struct {
		name    string
		runtime config.Runtime
		status  int
	}{
		{"tunnel", config.Runtime{TrustedProxies: []string{"127.0.0.1/32"}, CFRequireTunnel: true}, http.StatusForbidden},
		{"access", config.Runtime{CFAccessTeamDomain: "https://test-team.cloudflareaccess.com", CFAccessAudience: "expected-aud"}, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := testBoundary(t, tc.runtime)
			var healthCalls atomic.Int64
			server := httptest.NewServer(b.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				healthCalls.Add(1)
				w.WriteHeader(http.StatusNoContent)
			})))
			defer server.Close()
			result, err := probeOrigin(context.Background(), localTestPort(t, server))
			if err != nil || result.OK || result.StatusCode != tc.status || !strings.Contains(result.Error, "boundary/auth policy") || !strings.Contains(result.Error, "not a cloudflared startup failure") {
				t.Fatalf("boundary denial not distinguished: %+v %v", result, err)
			}
			if healthCalls.Load() != 0 {
				t.Fatal("diagnostic probe bypassed the configured boundary")
			}
		})
	}
}
