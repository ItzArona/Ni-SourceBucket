package cloudflare

import (
	"encoding/json"
	"strings"
	"testing"
)

func validTunnelConfig() TunnelConfig {
	return TunnelConfig{
		TunnelID: "AB123456-1234-4234-9234-123456789ABC", CredentialsFile: `C:\ProgramData\cloudflared\credentials.json`,
		PublicURL: "https://Bucket.Example.test/", OriginPort: 8480,
	}
}

func TestGenerateTunnelConfigFixedOriginAndParameters(t *testing.T) {
	cfg := validTunnelConfig()
	data, err := GenerateTunnelConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := "tunnel: \"ab123456-1234-4234-9234-123456789abc\"\n" +
		"credentials-file: \"C:\\\\ProgramData\\\\cloudflared\\\\credentials.json\"\n" +
		"no-autoupdate: true\ningress:\n  - hostname: \"bucket.example.test\"\n" +
		"    service: \"http://127.0.0.1:8480\"\n    originRequest:\n" +
		"      connectTimeout: 5s\n      noTLSVerify: false\n  - service: \"http_status:404\"\n"
	if string(data) != want {
		t.Fatalf("unexpected config:\n%s\nwant:\n%s", data, want)
	}
}

func TestTunnelYAMLInjectionAndEscaping(t *testing.T) {
	for _, injection := range []string{
		"file.json\ningress:\n  - service: http://evil.test", "file.json\r\ntunnel: evil",
		"file.json\x00", "file.json\tother", "file.json\u2028ingress: bad", "file.json\u2029bad",
	} {
		cfg := validTunnelConfig()
		cfg.CredentialsFile = injection
		if _, err := GenerateTunnelConfig(cfg); err == nil {
			t.Errorf("accepted credential path injection %q", injection)
		}
	}
	for _, path := range []string{
		`C:\dir with spaces\credential.json`, `/etc/cloudflared/credential.json`,
		`file" : {ingress: [!!evil, &anchor, *anchor]} # comment`,
	} {
		cfg := validTunnelConfig()
		cfg.CredentialsFile = path
		data, err := GenerateTunnelConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		if len(lines) != 11 || strings.Count(string(data), "\ningress:") != 1 {
			t.Fatalf("injected YAML structure: %s", data)
		}
		encoded := strings.TrimPrefix(lines[1], "credentials-file: ")
		var decoded string
		if err := json.Unmarshal([]byte(encoded), &decoded); err != nil || decoded != path {
			t.Fatalf("scalar escaping failed: %q decoded %q err %v", encoded, decoded, err)
		}
	}
}

func TestTunnelConfigRejectsUnsafeInputs(t *testing.T) {
	for _, public := range []string{
		"http://bucket.example.test", "https://127.0.0.1", "https://[::1]", "https://bucket.example.test:443",
		"https://user@bucket.example.test", "https://bucket.example.test/path", "https://bucket.example.test?x=1",
		"https://bucket.example.test?", "https://bucket.example.test#x", "https://bucket.example.test.planet\nservice:evil",
		"https://*.example.test", "https://-bad.example.test", "https://localhost", "https://bucket.local",
	} {
		cfg := validTunnelConfig()
		cfg.PublicURL = public
		if _, err := GenerateTunnelConfig(cfg); err == nil {
			t.Errorf("accepted unsafe public origin %q", public)
		}
	}
	for _, edit := range []func(*TunnelConfig){
		func(c *TunnelConfig) { c.TunnelID = "bad\ningress: []" },
		func(c *TunnelConfig) { c.OriginPort = 0 }, func(c *TunnelConfig) { c.OriginPort = 65536 },
		func(c *TunnelConfig) { c.CredentialsFile = "" },
	} {
		cfg := validTunnelConfig()
		edit(&cfg)
		if _, err := GenerateTunnelConfig(cfg); err == nil {
			t.Fatal("accepted invalid tunnel config")
		}
	}
}
