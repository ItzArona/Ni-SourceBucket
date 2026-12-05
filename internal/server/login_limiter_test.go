package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ni-sourcebucket/internal/cloudflare"
	"ni-sourcebucket/internal/config"
)

func TestLoginLimiterWindowCapacityAndAuditDebounce(t *testing.T) {
	now := time.Unix(1700000000, 0)
	l := newLoginLimiter(2, time.Minute, 2)
	l.now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		if retry, audit := l.take("192.0.2.1"); retry != 0 || audit {
			t.Fatal(retry, audit)
		}
	}
	if retry, audit := l.take("192.0.2.1"); retry != time.Minute || !audit {
		t.Fatal(retry, audit)
	}
	now = now.Add(1500 * time.Millisecond)
	if retry, audit := l.take("192.0.2.1"); retry != 58500*time.Millisecond || audit {
		t.Fatal("rejections extended/reset the window or duplicated audit", retry, audit)
	}
	if retry, _ := l.take("192.0.2.2"); retry != 0 {
		t.Fatal("different IP shares a budget", retry)
	}
	for i := 0; i < 100; i++ {
		if retry, audit := l.take(fmt.Sprintf("198.51.100.%d", i)); retry != 58500*time.Millisecond || audit != (i == 0) {
			t.Fatal("capacity did not fail closed or debounce", i, retry, audit)
		}
	}
	if len(l.buckets) != 2 || l.expiry.Len() != 2 {
		t.Fatal("unbounded limiter state", len(l.buckets), l.expiry.Len())
	}
	if retry, _ := l.take("192.0.2.1"); retry == 0 {
		t.Fatal("IP churn evicted active attacker's bucket")
	}
	now = now.Add(58500 * time.Millisecond)
	if retry, _ := l.take("203.0.113.1"); retry != 0 || len(l.buckets) != 2 {
		t.Fatal("expired capacity was not reclaimed", retry, len(l.buckets))
	}
	now = now.Add(1500 * time.Millisecond)
	if retry, _ := l.take("192.0.2.1"); retry != 0 || l.expiry.Len() != 2 {
		t.Fatal("expired IP did not reset", retry)
	}
}

type countedLoginAuth struct {
	fakeAuth
	calls atomic.Int32
}

func (a *countedLoginAuth) Login(ctx context.Context, user, password, ip, agent string) (Session, error) {
	a.calls.Add(1)
	return a.fakeAuth.Login(ctx, user, password, ip, agent)
}

func TestLoginLimiterConcurrentHTTPAdmission(t *testing.T) {
	auth := &countedLoginAuth{fakeAuth: fakeAuth{ready: true}}
	s := New(&config.Config{PublicURL: "https://bucket.example"}, auth)
	now := time.Unix(1700000000, 0)
	s.loginLimits.now = func() time.Time { return now }
	var wg sync.WaitGroup
	var denied atomic.Int32
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := request(s, "POST", "/api/v1/auth/login", `{"username":"admin","password":"wrong"}`)
			if w.Code == 429 {
				denied.Add(1)
				if w.Header().Get("Retry-After") != "60" {
					t.Error("inconsistent Retry-After", w.Header())
				}
			} else if w.Code != 401 {
				t.Error(w.Code, w.Body.String())
			}
		}()
	}
	wg.Wait()
	if auth.calls.Load() != loginAttemptsPerWindow || denied.Load() != 200-loginAttemptsPerWindow {
		t.Fatal("non-atomic login admission", auth.calls.Load(), denied.Load())
	}
}

func TestLoginSuccessDoesNotClearAndWindowRecovers(t *testing.T) {
	s := testServer()
	now := time.Unix(1700000000, 0)
	s.loginLimits.now = func() time.Time { return now }
	for i := 0; i < loginAttemptsPerWindow; i++ {
		w := request(s, "POST", "/api/v1/auth/login", `{"username":"admin","password":"long-password"}`)
		if w.Code != 200 {
			t.Fatal(i, w.Code)
		}
	}
	if w := request(s, "POST", "/api/v1/auth/login", `{}`); w.Code != 429 || w.Header().Get("Retry-After") != "60" || len(w.Result().Cookies()) != 0 {
		t.Fatal("success reset budget", w.Code, w.Header())
	}
	now = now.Add(59999 * time.Millisecond)
	if w := request(s, "POST", "/api/v1/auth/login", `{}`); w.Code != 429 || w.Header().Get("Retry-After") != "1" {
		t.Fatal("Retry-After not rounded up", w.Code, w.Header())
	}
	now = now.Add(time.Millisecond)
	if w := request(s, "POST", "/api/v1/auth/login", `{"username":"admin","password":"long-password"}`); w.Code != 200 {
		t.Fatal("window did not reset", w.Code)
	}
}

func TestLoginLimiterUsesOnlyTrustedClientIP(t *testing.T) {
	for _, middleware := range []bool{false, true} {
		t.Run(fmt.Sprint(middleware), func(t *testing.T) {
			cfg := &config.Config{PublicURL: "https://bucket.example", TrustedProxies: []string{"127.0.0.1/32"}}
			s := New(cfg, &fakeAuth{ready: true})
			var handler http.Handler = s
			if middleware {
				boundary, err := cloudflare.NewBoundary(cfg.Runtime())
				if err != nil {
					t.Fatal(err)
				}
				handler = boundary.Middleware(handler)
			}
			login := func(peer, forwarded string) int {
				r := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"wrong"}`))
				r.RemoteAddr = peer
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("CF-Connecting-IP", forwarded)
				r.Header.Set("X-Forwarded-For", forwarded)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				return w.Code
			}
			for i := 0; i < loginAttemptsPerWindow; i++ {
				if status := login("192.0.2.9:1234", fmt.Sprintf("203.0.113.%d", i+1)); status != 401 {
					t.Fatal(status)
				}
			}
			if status := login("192.0.2.9:1234", "203.0.113.250"); status != 429 {
				t.Fatal("untrusted forwarding bypassed limiter", status)
			}
			if status := login("192.0.2.10:1234", "203.0.113.250"); status != 401 {
				t.Fatal("different remote IP blocked", status)
			}
			if middleware {
				for i := 0; i < loginAttemptsPerWindow; i++ {
					if status := login("127.0.0.1:4321", "198.51.100.1"); status != 401 {
						t.Fatal(status)
					}
				}
				if status := login("127.0.0.1:4321", "198.51.100.1"); status != 429 {
					t.Fatal("trusted IP budget not enforced", status)
				}
				if status := login("127.0.0.1:4321", "198.51.100.2"); status != 401 {
					t.Fatal("trusted clients share proxy budget", status)
				}
			}
		})
	}
}

func TestRateLimitedErrorsHaveRetryAfter(t *testing.T) {
	w := httptest.NewRecorder()
	respondError(w, ErrRateLimited)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal(w.Code, w.Header())
	}
}
