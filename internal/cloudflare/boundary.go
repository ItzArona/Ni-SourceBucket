package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"

	"ni-sourcebucket/internal/config"
)

var (
	ErrTunnelRequired = errors.New("trusted Cloudflare ingress required")
	ErrAccessDenied   = errors.New("Cloudflare Access denied")
	ErrInvalidPeer    = errors.New("invalid remote address")
)

// RequestIdentity contains peer-derived IP/scheme metadata and verified Access claims.
type RequestIdentity struct {
	ClientIP      string `json:"client_ip"`
	PeerIP        string `json:"peer_ip"`
	TrustedProxy  bool   `json:"trusted_proxy"`
	ViaCloudflare bool   `json:"via_cloudflare"`
	Proto         string `json:"proto"`
	Email         string `json:"email,omitempty"`
	Subject       string `json:"subject,omitempty"`
}

type boundaryState struct {
	proxies       []netip.Prefix
	requireTunnel bool
	access        *accessVerifier
}

// Boundary is safe for concurrent requests and runtime updates. Trusted proxies
// must sanitize CF headers and append (or replace) X-Forwarded-For themselves.
type Boundary struct {
	mu    sync.RWMutex
	state boundaryState
}

func NewBoundary(runtime config.Runtime) (*Boundary, error) {
	b := &Boundary{}
	if err := b.Update(runtime); err != nil {
		return nil, err
	}
	return b, nil
}

// Update validates before replacing the snapshot; a rejected update changes
// nothing. Only the ingress and Access boundary fields are consumed.
func (b *Boundary) Update(runtime config.Runtime) error {
	prefixes := make([]netip.Prefix, 0, len(runtime.TrustedProxies))
	for _, raw := range runtime.TrustedProxies {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Addr().Zone() != "" {
			return fmt.Errorf("invalid trusted proxy CIDR: %q", raw)
		}
		if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return errors.New("IPv4-mapped proxy CIDRs must have at least 96 prefix bits")
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	issuer, err := validateAccessSettings(runtime)
	if err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	next := boundaryState{proxies: prefixes, requireTunnel: runtime.CFRequireTunnel}
	if issuer != "" {
		var cache *jwksCache
		if b.state.access != nil && b.state.access.issuer == issuer {
			cache = b.state.access.cache
		} else {
			cache = newJWKSCache(issuer)
		}
		next.access = &accessVerifier{
			issuer: issuer, audience: runtime.CFAccessAudience,
			requireEmail: runtime.CFAccessRequireMail, cache: cache,
		}
	}
	b.state = next
	return nil
}

func (b *Boundary) snapshot() boundaryState {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.state
}

func (s boundaryState) trusts(ip netip.Addr) bool {
	for _, prefix := range s.proxies {
		if prefix.Contains(ip.Unmap()) {
			return true
		}
	}
	return false
}

func peerAddress(remote string) (netip.Addr, error) {
	if addr, err := netip.ParseAddrPort(remote); err == nil {
		if addr.Addr().Zone() == "" {
			return addr.Addr().Unmap(), nil
		}
	}
	if addr, err := netip.ParseAddr(remote); err == nil && addr.Zone() == "" {
		return addr.Unmap(), nil
	}
	return netip.Addr{}, ErrInvalidPeer
}

func headerAddress(raw string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || addr.Zone() != "" || addr.IsUnspecified() || addr.IsMulticast() {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func resolveProto(r *http.Request, trusted bool) string {
	proto := "http"
	if r.TLS != nil {
		proto = "https"
	}
	if !trusted {
		return proto
	}
	if xfp := r.Header.Values("X-Forwarded-Proto"); len(xfp) == 1 {
		first, _, _ := strings.Cut(xfp[0], ",")
		switch strings.ToLower(strings.TrimSpace(first)) {
		case "https":
			return "https"
		case "http":
			return "http"
		}
	}
	if visitor := r.Header.Values("CF-Visitor"); len(visitor) == 1 && len(visitor[0]) <= 256 {
		var parsed struct {
			Scheme string `json:"scheme"`
		}
		if json.Unmarshal([]byte(visitor[0]), &parsed) == nil {
			switch strings.ToLower(strings.TrimSpace(parsed.Scheme)) {
			case "https":
				return "https"
			case "http":
				return "http"
			}
		}
	}
	return proto
}

func resolveIdentity(r *http.Request, state boundaryState) (RequestIdentity, error) {
	peer, err := peerAddress(r.RemoteAddr)
	if err != nil {
		return RequestIdentity{}, err
	}
	trusted := state.trusts(peer)
	id := RequestIdentity{
		ClientIP:     peer.String(),
		PeerIP:       peer.String(),
		TrustedProxy: trusted,
		Proto:        resolveProto(r, trusted),
	}
	if !id.TrustedProxy {
		return id, nil
	}

	cf := r.Header.Values("CF-Connecting-IP")
	if len(cf) != 0 {
		// An ambiguous or malformed CF header never falls back to another header.
		if len(cf) == 1 {
			if ip, ok := headerAddress(cf[0]); ok {
				id.ClientIP, id.ViaCloudflare = ip.String(), true
			}
		}
		return id, nil
	}

	values := r.Header.Values("X-Forwarded-For")
	length := 0
	for _, value := range values {
		length += len(value) + 1
		if length > 4096 {
			return id, nil
		}
	}
	if len(values) == 0 {
		return id, nil
	}
	hops := strings.Split(strings.Join(values, ","), ",")
	if len(hops) > 32 {
		return id, nil
	}
	addresses := make([]netip.Addr, len(hops))
	for i, hop := range hops {
		ip, ok := headerAddress(hop)
		if !ok {
			return id, nil
		}
		addresses[i] = ip
	}
	// A client can prepend arbitrary hops; walk only through trusted hops from
	// the real peer toward the client, never blindly use the leftmost value.
	current := peer
	for i := len(addresses) - 1; i >= 0 && state.trusts(current); i-- {
		current = addresses[i]
	}
	id.ClientIP = current.String()
	return id, nil
}

// ClientIP resolves proxy headers only after authenticating the actual peer's CIDR.
func (b *Boundary) ClientIP(r *http.Request) string {
	id, err := resolveIdentity(r, b.snapshot())
	if err != nil {
		return ""
	}
	return id.ClientIP
}

// Check enforces optional ingress and Access policies, not application auth.
// Headers cannot prove a proxy process: also restrict the origin with network ACLs.
func (b *Boundary) Check(r *http.Request) (RequestIdentity, error) {
	state := b.snapshot()
	id, err := resolveIdentity(r, state)
	if err != nil {
		return id, err
	}
	if state.requireTunnel && (!id.TrustedProxy || !id.ViaCloudflare) {
		return id, ErrTunnelRequired
	}
	if state.access != nil {
		values := r.Header.Values("Cf-Access-Jwt-Assertion")
		if len(values) != 1 || values[0] == "" {
			return id, ErrAccessDenied
		}
		claims, err := state.access.verify(r.Context(), values[0])
		if err != nil {
			return id, fmt.Errorf("%w: %v", ErrAccessDenied, err)
		}
		id.Email, id.Subject = claims.Email, claims.Subject
	}
	return id, nil
}

type identityContextKey struct{}

func IdentityFromContext(ctx context.Context) (RequestIdentity, bool) {
	id, ok := ctx.Value(identityContextKey{}).(RequestIdentity)
	return id, ok
}

// ClientIP uses the middleware identity, or the actual peer when no middleware
// ran. It deliberately does not interpret raw forwarded headers on its own.
func ClientIP(r *http.Request) string {
	if id, ok := IdentityFromContext(r.Context()); ok {
		return id.ClientIP
	}
	peer, err := peerAddress(r.RemoteAddr)
	if err != nil {
		return ""
	}
	return peer.String()
}

// Proto returns the resolved request scheme ("http" or "https") from trusted
// proxy headers or direct TLS state.
func Proto(r *http.Request) string {
	if id, ok := IdentityFromContext(r.Context()); ok && id.Proto != "" {
		return id.Proto
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// IsHTTPS reports whether the client connection is HTTPS directly or via a trusted proxy.
func IsHTTPS(r *http.Request) bool {
	return Proto(r) == "https"
}

func (b *Boundary) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := b.Check(r)
		if err != nil {
			status, message := http.StatusForbidden, ErrInvalidPeer.Error()
			switch {
			case errors.Is(err, ErrTunnelRequired):
				message = ErrTunnelRequired.Error()
			case errors.Is(err, ErrAccessDenied):
				status, message = http.StatusUnauthorized, ErrAccessDenied.Error()
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("CDN-Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityContextKey{}, id)))
	})
}
