package cloudflare

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"
)

type ProbeResult struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

type Diagnostics struct {
	Origin     ProbeResult  `json:"origin"`
	AccessJWKS *ProbeResult `json:"access_jwks,omitempty"`
}

func originHTTPClient(port int) *http.Client {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			parsed, err := netip.ParseAddrPort(target)
			if err != nil || !parsed.Addr().Is4() || parsed.Addr().String() != "127.0.0.1" || int(parsed.Port()) != port {
				return nil, errors.New("unexpected origin diagnostic destination")
			}
			return dialer.DialContext(ctx, network, address)
		},
		ResponseHeaderTimeout: 3 * time.Second,
		DisableKeepAlives:     true,
	}
	return &http.Client{Transport: transport, Timeout: networkTimeout, CheckRedirect: noRedirect}
}

func probeOrigin(ctx context.Context, port int) (ProbeResult, error) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	result := ProbeResult{}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/healthz", nil)
	if err == nil {
		client := originHTTPClient(port)
		response, requestErr := client.Do(r)
		err = requestErr
		if response != nil {
			result.StatusCode = response.StatusCode
			response.Body.Close()
			result.OK = err == nil && response.StatusCode >= 200 && response.StatusCode < 300
		}
		client.CloseIdleConnections()
	}
	result.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		result.Error = "origin connection failed or timed out"
	} else if !result.OK {
		switch result.StatusCode {
		case http.StatusForbidden, http.StatusUnauthorized:
			// A protected health route can reject this intentionally unauthenticated
			// local probe. An HTTP response confirms origin reachability, not a
			// cloudflared process failure or its tunnel's external connectivity.
			result.Error = "origin reachable but health probe denied by boundary/auth policy; this is not a cloudflared startup failure"
		default:
			result.Error = "origin returned an unexpected HTTP status"
		}
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, nil
}

func probeAccess(ctx context.Context, cache *jwksCache) (ProbeResult, error) {
	start := time.Now()
	_, _, status, err := cache.fetch(ctx)
	result := ProbeResult{OK: err == nil, StatusCode: status, DurationMS: time.Since(start).Milliseconds()}
	if err != nil {
		result.Error = "Access JWKS unavailable or invalid"
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, nil
}

// Diagnose checks only the fixed loopback health endpoint and the configured
// Access certs endpoint. The caller must pass the boot Config.Port, not an
// arbitrary URL or an untrusted request parameter. Probe failures are expressed
// in the result; cancellation and invalid ports additionally return an error.
func (b *Boundary) Diagnose(ctx context.Context, originPort int) (Diagnostics, error) {
	if !validPort(originPort) {
		return Diagnostics{}, errors.New("origin port must be between 1 and 65535")
	}
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	state := b.snapshot()
	type outcome struct {
		probe ProbeResult
		err   error
	}
	origin := make(chan outcome, 1)
	go func() {
		probe, err := probeOrigin(ctx, originPort)
		origin <- outcome{probe: probe, err: err}
	}()
	var access chan outcome
	if state.access != nil {
		access = make(chan outcome, 1)
		go func() {
			probe, err := probeAccess(ctx, state.access.cache)
			access <- outcome{probe: probe, err: err}
		}()
	}
	originResult := <-origin
	result := Diagnostics{Origin: originResult.probe}
	var accessErr error
	if access != nil {
		accessResult := <-access
		result.AccessJWKS, accessErr = &accessResult.probe, accessResult.err
	}
	return result, errors.Join(originResult.err, accessErr, ctx.Err())
}
