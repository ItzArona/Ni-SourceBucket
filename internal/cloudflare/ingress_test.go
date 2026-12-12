package cloudflare

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"ni-sourcebucket/internal/config"
)

func TestOptionalIngressPolicyStillRejectsUntrustedTraffic(t *testing.T) {
	b := testBoundary(t, config.Runtime{TrustedProxies: []string{"127.0.0.1/32"}, CFRequireTunnel: true})
	for _, tc := range []struct {
		name, peer, cf string
		allowed        bool
	}{
		{"direct local", "127.0.0.1:1234", "", false},
		{"untrusted forged header", "198.51.100.2:1234", "203.0.113.8", false},
		{"trusted malformed header", "127.0.0.1:1234", "not-an-ip", false},
		{"trusted ingress", "127.0.0.1:1234", "203.0.113.8", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := requestWithHeaders(tc.peer, tc.cf, "")
			_, err := b.Check(r)
			if tc.allowed {
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, ErrTunnelRequired) {
				t.Fatalf("ingress policy did not reject traffic: %v", err)
			}
			calls := 0
			h := b.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(http.StatusNoContent)
			}))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if tc.allowed {
				if w.Code != http.StatusNoContent || calls != 1 {
					t.Fatal(w.Code, calls)
				}
			} else if w.Code != http.StatusForbidden || calls != 0 || w.Header().Get("CDN-Cache-Control") != "no-store" {
				t.Fatal("rejected ingress reached app or can be cached", w.Code, calls, w.Header())
			}
		})
	}
}

func TestInvalidAccessUpdatePreservesPolicyAndCache(t *testing.T) {
	r := config.Runtime{CFAccessTeamDomain: "https://test-team.cloudflareaccess.com", CFAccessAudience: "expected-aud", CFAccessRequireMail: true}
	b := testBoundary(t, r)
	cache := b.snapshot().access.cache
	r.CFAccessAudience = "updated-aud"
	if err := b.Update(r); err != nil || b.snapshot().access.cache != cache {
		t.Fatal("safe audience change lost verifier cache", err)
	}
	for _, bad := range []config.Runtime{
		{CFAccessTeamDomain: "https://nested.test-team.cloudflareaccess.com", CFAccessAudience: "expected-aud"},
		{CFAccessTeamDomain: "https://test-team.cloudflareaccess.com", CFAccessAudience: " leading-space"},
		{CFAccessRequireMail: true},
	} {
		if err := b.Update(bad); err == nil {
			t.Fatal("invalid security update accepted", bad)
		}
		state := b.snapshot()
		if state.access == nil || state.access.audience != "updated-aud" || state.access.cache != cache {
			t.Fatal("invalid update replaced active security policy")
		}
		if _, err := b.Check(requestWithHeaders("198.51.100.2:1234", "", "")); !errors.Is(err, ErrAccessDenied) {
			t.Fatal("Access no longer enforced after invalid update", err)
		}
	}
}
