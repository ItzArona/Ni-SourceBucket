package cloudflare

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ni-sourcebucket/internal/config"
)

const (
	networkTimeout = 5 * time.Second
	maxJWKSBytes   = 1 << 20
	defaultKeyTTL  = 5 * time.Minute
	maxKeyTTL      = 15 * time.Minute
	missCooldown   = 30 * time.Second
	failureBackoff = 5 * time.Second
)

func dnsLabel(label string) bool {
	if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, c := range label {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func canonicalAccessIssuer(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return "", errors.New("Access team domain must be https://TEAM.cloudflareaccess.com")
	}
	host := strings.ToLower(u.Host)
	const suffix = ".cloudflareaccess.com"
	if !strings.HasSuffix(host, suffix) || !dnsLabel(strings.TrimSuffix(host, suffix)) || raw != "https://"+u.Host {
		return "", errors.New("Access team domain must contain exactly one Cloudflare team label and no port")
	}
	return "https://" + host, nil
}

func validateAccessSettings(runtime config.Runtime) (string, error) {
	if runtime.CFAccessTeamDomain == "" {
		if runtime.CFAccessAudience != "" || runtime.CFAccessRequireMail {
			return "", errors.New("Access audience and required email need a team domain")
		}
		return "", nil
	}
	issuer, err := canonicalAccessIssuer(runtime.CFAccessTeamDomain)
	if err != nil {
		return "", err
	}
	aud := runtime.CFAccessAudience
	if len(aud) == 0 || len(aud) > 1024 || strings.TrimSpace(aud) != aud || strings.ContainsAny(aud, "\r\n\x00") {
		return "", errors.New("Access requires a nonempty audience")
	}
	return issuer, nil
}

// Resolve and pin only public addresses for the fixed Cloudflare hostname. This
// also prevents a DNS change from redirecting the connection to a local service.
func publicAccessAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
		return false
	}
	for _, raw := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32"} {
		if netip.MustParsePrefix(raw).Contains(addr) {
			return false
		}
	}
	return true
}

func accessHTTPClient(host string) *http.Client {
	dialer := &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			requestedHost, port, err := net.SplitHostPort(address)
			if err != nil || !strings.EqualFold(requestedHost, host) || port != "443" {
				return nil, errors.New("unexpected Access network destination")
			}
			addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(addresses) == 0 || len(addresses) > 64 {
				return nil, errors.New("Access DNS lookup failed")
			}
			for _, addr := range addresses {
				if !publicAccessAddress(addr) {
					return nil, errors.New("Access DNS returned a non-public address")
				}
			}
			var lastErr error
			for _, addr := range addresses {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   3 * time.Second,
		ResponseHeaderTimeout: 3 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          4,
		MaxConnsPerHost:       4,
	}
	return &http.Client{Transport: transport, Timeout: networkTimeout, CheckRedirect: noRedirect}
}

func noRedirect(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

type jwksCache struct {
	mu              sync.Mutex
	endpoint        string
	client          *http.Client
	now             func() time.Time
	keys            map[string]*rsa.PublicKey
	expiresAt       time.Time
	nextMissRefresh time.Time
	nextRetry       time.Time
	loading         chan struct{}
	lastErr         error
}

func newJWKSCache(issuer string) *jwksCache {
	return &jwksCache{
		endpoint: issuer + "/cdn-cgi/access/certs",
		client:   accessHTTPClient(strings.TrimPrefix(issuer, "https://")),
		now:      time.Now,
	}
}

func (c *jwksCache) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		now := c.now()
		fresh := now.Before(c.expiresAt)
		if key := c.keys[kid]; fresh && key != nil {
			c.mu.Unlock()
			return key, nil
		}
		if waiting := c.loading; waiting != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-waiting:
				continue
			}
		}
		if now.Before(c.nextRetry) {
			err := c.lastErr
			c.mu.Unlock()
			return nil, err
		}
		forced := fresh
		if forced && now.Before(c.nextMissRefresh) {
			c.mu.Unlock()
			return nil, errors.New("unknown Access key ID")
		}
		if forced {
			c.nextMissRefresh = now.Add(missCooldown)
		}
		c.loading = make(chan struct{})
		waiting := c.loading
		c.mu.Unlock()

		keys, ttl, _, err := c.fetch(ctx)
		c.mu.Lock()
		now = c.now()
		c.lastErr = err
		if err == nil {
			// Replace the set rather than retaining removed keys indefinitely.
			c.keys, c.expiresAt, c.nextRetry = keys, now.Add(ttl), time.Time{}
			if !forced {
				c.nextMissRefresh = time.Time{}
			}
			if keys[kid] == nil {
				c.nextMissRefresh = now.Add(missCooldown)
			}
		} else {
			c.nextRetry = now.Add(failureBackoff)
		}
		c.loading = nil
		close(waiting)
		key := keys[kid]
		c.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if key == nil {
			return nil, errors.New("unknown Access key ID")
		}
		return key, nil
	}
}

func keyTTL(header http.Header) time.Duration {
	ttl := defaultKeyTTL
	for _, field := range strings.Split(strings.Join(header.Values("Cache-Control"), ","), ",") {
		field = strings.TrimSpace(strings.ToLower(field))
		if field == "no-store" || field == "no-cache" {
			return 0
		}
		if strings.HasPrefix(field, "max-age=") {
			seconds, err := strconv.ParseInt(strings.Trim(strings.TrimPrefix(field, "max-age="), "\""), 10, 64)
			if err == nil && seconds >= 0 {
				if seconds > int64(maxKeyTTL/time.Second) {
					seconds = int64(maxKeyTTL / time.Second)
				}
				ttl = time.Duration(seconds) * time.Second
			}
		}
	}
	return ttl
}

func (c *jwksCache) fetch(ctx context.Context) (map[string]*rsa.PublicKey, time.Duration, int, error) {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint, nil)
	if err != nil {
		return nil, 0, 0, err
	}
	r.Header.Set("Accept", "application/json")
	response, err := c.client.Do(r)
	if err != nil {
		return nil, 0, 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, 0, response.StatusCode, fmt.Errorf("Access certs returned HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxJWKSBytes+1))
	if err != nil || len(data) > maxJWKSBytes {
		return nil, 0, response.StatusCode, errors.New("invalid or oversized Access certs response")
	}
	keys, err := parseJWKS(data)
	return keys, keyTTL(response.Header), response.StatusCode, err
}

type rsaJWK struct {
	KeyID    string   `json:"kid"`
	KeyType  string   `json:"kty"`
	Alg      string   `json:"alg"`
	Use      string   `json:"use"`
	KeyOps   []string `json:"key_ops"`
	Modulus  string   `json:"n"`
	Exponent string   `json:"e"`
}

func parseJWKS(data []byte) (map[string]*rsa.PublicKey, error) {
	var document struct {
		Keys []rsaJWK `json:"keys"`
	}
	if err := decodeStrictObject(data, &document); err != nil || len(document.Keys) == 0 || len(document.Keys) > 64 {
		return nil, errors.New("invalid Access JWKS")
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, jwk := range document.Keys {
		if jwk.KeyType != "RSA" || (jwk.Alg != "" && jwk.Alg != "RS256") || (jwk.Use != "" && jwk.Use != "sig") {
			continue
		}
		if len(jwk.KeyOps) != 0 {
			canVerify := false
			for _, op := range jwk.KeyOps {
				canVerify = canVerify || op == "verify"
			}
			if !canVerify {
				continue
			}
		}
		if !validKeyID(jwk.KeyID) || keys[jwk.KeyID] != nil {
			return nil, errors.New("missing or duplicate Access key ID")
		}
		n, errN := base64.RawURLEncoding.Strict().DecodeString(jwk.Modulus)
		e, errE := base64.RawURLEncoding.Strict().DecodeString(jwk.Exponent)
		if errN != nil || errE != nil || len(n) < 256 || len(n) > 1024 || len(e) == 0 || len(e) > 4 || n[0] == 0 || e[0] == 0 {
			return nil, errors.New("invalid Access RSA parameters")
		}
		modulus := new(big.Int).SetBytes(n)
		exponent := new(big.Int).SetBytes(e).Int64()
		if modulus.BitLen() < 2048 || modulus.BitLen() > 8192 || modulus.Bit(0) == 0 || exponent < 3 || exponent > 2147483647 || exponent%2 == 0 {
			return nil, errors.New("unsupported Access RSA parameters")
		}
		keys[jwk.KeyID] = &rsa.PublicKey{N: modulus, E: int(exponent)}
	}
	if len(keys) == 0 {
		return nil, errors.New("no Access RS256 signing keys")
	}
	return keys, nil
}

func validKeyID(kid string) bool {
	if len(kid) == 0 || len(kid) > 256 {
		return false
	}
	for _, c := range kid {
		if c <= 32 || c > 126 {
			return false
		}
	}
	return true
}

// Reject duplicate claims/headers rather than letting JSON's last-wins behavior
// create an ambiguous JWT. Bound nesting even for fields this verifier ignores.
func decodeStrictObject(data []byte, out any) error {
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return errors.New("expected JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var consume func(int) error
	consume = func(depth int) error {
		if depth > 16 {
			return errors.New("JSON nesting limit exceeded")
		}
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, compound := token.(json.Delim)
		if !compound {
			return nil
		}
		switch delim {
		case '{':
			seen := make(map[string]bool)
			for decoder.More() {
				name, err := decoder.Token()
				if err != nil {
					return err
				}
				key, ok := name.(string)
				if !ok || seen[key] {
					return errors.New("duplicate JSON field")
				}
				seen[key] = true
				if err := consume(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for decoder.More() {
				if err := consume(depth + 1); err != nil {
					return err
				}
			}
		default:
			return errors.New("unexpected JSON delimiter")
		}
		end, err := decoder.Token()
		if err != nil || (delim == '{' && end != json.Delim('}')) || (delim == '[' && end != json.Delim(']')) {
			return errors.New("invalid JSON delimiter")
		}
		return nil
	}
	if err := consume(0); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON data")
	}
	return json.Unmarshal(data, out)
}

type jwtAudience []string

func (a *jwtAudience) UnmarshalJSON(data []byte) error {
	var single string
	if len(data) > 0 && data[0] == '"' {
		if err := json.Unmarshal(data, &single); err != nil {
			return err
		}
		*a = jwtAudience{single}
		return nil
	}
	var multiple []string
	if err := json.Unmarshal(data, &multiple); err != nil || len(multiple) == 0 || len(multiple) > 32 {
		return errors.New("invalid Access audience")
	}
	*a = multiple
	return nil
}

type accessClaims struct {
	Issuer     string      `json:"iss"`
	Subject    string      `json:"sub"`
	Audience   jwtAudience `json:"aud"`
	Expiration *int64      `json:"exp"`
	NotBefore  *int64      `json:"nbf"`
	Email      string      `json:"email"`
}

type accessVerifier struct {
	issuer       string
	audience     string
	requireEmail bool
	cache        *jwksCache
}

func (v *accessVerifier) verify(ctx context.Context, token string) (accessClaims, error) {
	var claims accessClaims
	if len(token) == 0 || len(token) > 65536 {
		return claims, errors.New("invalid Access JWT size")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims, errors.New("invalid Access JWT format")
	}
	headerData, err := base64.RawURLEncoding.Strict().DecodeString(parts[0])
	if err != nil || len(headerData) > 4096 {
		return claims, errors.New("invalid Access JWT header")
	}
	var header struct {
		Alg  string   `json:"alg"`
		Kid  string   `json:"kid"`
		Crit []string `json:"crit"`
		B64  *bool    `json:"b64"`
	}
	if err := decodeStrictObject(headerData, &header); err != nil || header.Alg != "RS256" || !validKeyID(header.Kid) || len(header.Crit) != 0 || (header.B64 != nil && !*header.B64) {
		return claims, errors.New("unsupported Access JWT header")
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil || len(payload) > 32768 {
		return claims, errors.New("invalid Access JWT claims")
	}
	if err := decodeStrictObject(payload, &claims); err != nil {
		return claims, errors.New("invalid Access JWT claims")
	}
	now := v.cache.now().Unix()
	if claims.Issuer != v.issuer || claims.Expiration == nil || *claims.Expiration <= now || (claims.NotBefore != nil && (*claims.NotBefore > now || *claims.NotBefore >= *claims.Expiration)) {
		return accessClaims{}, errors.New("invalid Access issuer or token lifetime")
	}
	matched := false
	for _, audience := range claims.Audience {
		matched = matched || audience == v.audience
	}
	if !matched {
		return accessClaims{}, errors.New("invalid Access audience")
	}
	if v.requireEmail && claims.Email == "" {
		return accessClaims{}, errors.New("Access email required")
	}
	if claims.Email != "" {
		address, err := mail.ParseAddress(claims.Email)
		if err != nil || address.Address != claims.Email || len(claims.Email) > 320 || strings.ContainsAny(claims.Email, "\r\n\x00") {
			return accessClaims{}, errors.New("invalid Access email")
		}
	}
	signature, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil || len(signature) < 256 || len(signature) > 1024 {
		return accessClaims{}, errors.New("invalid Access JWT signature")
	}
	key, err := v.cache.key(ctx, header.Kid)
	if err != nil {
		return accessClaims{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature); err != nil {
		return accessClaims{}, errors.New("Access JWT signature verification failed")
	}
	// A JWKS network fetch may outlive a token that was valid at entry.
	now = v.cache.now().Unix()
	if *claims.Expiration <= now || (claims.NotBefore != nil && *claims.NotBefore > now) {
		return accessClaims{}, errors.New("Access JWT expired during verification")
	}
	if err := ctx.Err(); err != nil {
		return accessClaims{}, err
	}
	return claims, nil
}
