package server

import (
	"container/list"
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	loginAttemptsPerWindow = 10
	loginWindow            = time.Minute
	loginIPCapacity        = 4096
)

type loginBucket struct {
	ip       string
	reset    time.Time
	uses     int
	notified bool
}

// loginLimiter keeps only IPs, counts and deadlines. Windows never slide on a
// rejected request, and successful logins do not clear a shared IP's budget.
type loginLimiter struct {
	mu                 sync.Mutex
	buckets            map[string]*loginBucket
	expiry             list.List
	limit              int
	window             time.Duration
	capacity           int
	capacityAuditUntil time.Time
	now                func() time.Time
}

func newLoginLimiter(limit int, window time.Duration, capacity int) *loginLimiter {
	return &loginLimiter{buckets: make(map[string]*loginBucket), limit: limit, window: window, capacity: capacity, now: time.Now}
}

func (l *loginLimiter) take(ip string) (retry time.Duration, audit bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Read the monotonic clock under the lock to keep windows expiry-ordered.
	now := l.now()
	for first := l.expiry.Front(); first != nil; first = l.expiry.Front() {
		bucket := first.Value.(*loginBucket)
		if now.Before(bucket.reset) {
			break
		}
		delete(l.buckets, bucket.ip)
		l.expiry.Remove(first)
	}
	if bucket, ok := l.buckets[ip]; ok {
		if bucket.uses >= l.limit {
			audit = !bucket.notified
			bucket.notified = true
			return bucket.reset.Sub(now), audit
		}
		bucket.uses++
		return 0, false
	}
	if len(l.buckets) >= l.capacity {
		// Do not evict a live bucket: IP churn must not reset an attacker's budget.
		reset := l.expiry.Front().Value.(*loginBucket).reset
		audit = !now.Before(l.capacityAuditUntil)
		if audit {
			l.capacityAuditUntil = reset
		}
		return reset.Sub(now), audit
	}
	bucket := &loginBucket{ip: ip, reset: now.Add(l.window), uses: 1}
	l.buckets[ip] = bucket
	l.expiry.PushBack(bucket)
	return 0, false
}

func rateLimited(w http.ResponseWriter, retry time.Duration) {
	seconds := retry / time.Second
	if retry%time.Second != 0 {
		seconds++
	}
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.FormatInt(int64(seconds), 10))
	fail(w, http.StatusTooManyRequests, "rate limit exceeded")
}

// Auditing is optional at the HTTP boundary and never changes a login outcome.
func (s *Server) auditLogin(ctx context.Context, ip string, status int) {
	if recorder, ok := s.auth.(interface {
		recordLoginAudit(context.Context, string, int) error
	}); ok {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = recorder.recordLoginAudit(ctx, ip, status)
	}
}
