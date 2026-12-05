package cloudflare

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TunnelConfig describes an external named cloudflared tunnel. CredentialsFile
// is a path on the machine running cloudflared, not a file this process opens.
type TunnelConfig struct {
	TunnelID        string
	CredentialsFile string
	PublicURL       string
	OriginPort      int
}

func validPort(port int) bool { return port >= 1 && port <= 65535 }

func tunnelUUID(raw string) bool {
	if len(raw) != 36 {
		return false
	}
	for i, c := range raw {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func tunnelHostname(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.RawPath != "" {
		return "", errors.New("tunnel public URL must be an HTTPS DNS origin")
	}
	host := strings.ToLower(u.Host)
	if len(host) > 253 || strings.HasSuffix(host, ".") || u.Host != u.Hostname() {
		return "", errors.New("tunnel hostname must not contain a port or trailing dot")
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", errors.New("tunnel hostname must not be an IP address")
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 || labels[len(labels)-1] == "localhost" || labels[len(labels)-1] == "local" {
		return "", errors.New("tunnel requires an external DNS hostname")
	}
	for _, label := range labels {
		if !dnsLabel(label) {
			return "", errors.New("invalid tunnel DNS hostname")
		}
	}
	return host, nil
}

func yamlString(value string) string {
	// JSON's quoted strings are valid YAML double-quoted scalars; unlike raw
	// interpolation they cannot inject YAML keys, tags, aliases, or new lines.
	data, _ := json.Marshal(value)
	return string(data)
}

// GenerateTunnelConfig only returns YAML: it executes no command and neither
// opens the credentials path nor writes credentials. The origin is always
// 127.0.0.1, with fixed ingress settings and a catch-all denial rule.
func GenerateTunnelConfig(cfg TunnelConfig) ([]byte, error) {
	if !tunnelUUID(cfg.TunnelID) {
		return nil, errors.New("tunnel ID must be a UUID")
	}
	if !validPort(cfg.OriginPort) {
		return nil, errors.New("origin port must be between 1 and 65535")
	}
	hostname, err := tunnelHostname(cfg.PublicURL)
	if err != nil {
		return nil, err
	}
	if len(cfg.CredentialsFile) == 0 || len(cfg.CredentialsFile) > 4096 || !utf8.ValidString(cfg.CredentialsFile) || strings.TrimSpace(cfg.CredentialsFile) != cfg.CredentialsFile {
		return nil, errors.New("a valid credentials file path is required")
	}
	for _, c := range cfg.CredentialsFile {
		if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' {
			return nil, errors.New("credentials file path must not contain control characters")
		}
	}
	origin := "http://127.0.0.1:" + strconv.Itoa(cfg.OriginPort)
	output := fmt.Sprintf("tunnel: %s\ncredentials-file: %s\nno-autoupdate: true\ningress:\n  - hostname: %s\n    service: %s\n    originRequest:\n      connectTimeout: 5s\n      noTLSVerify: false\n  - service: %s\n",
		yamlString(strings.ToLower(cfg.TunnelID)), yamlString(cfg.CredentialsFile),
		yamlString(hostname), yamlString(origin), yamlString("http_status:404"))
	return []byte(output), nil
}
