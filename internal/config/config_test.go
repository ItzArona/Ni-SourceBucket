package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeysPersistAndInvalidKeyFailsClosed(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NSB_DATA_DIR", dir)
	t.Setenv("NSB_DB_PATH", filepath.Join(dir, "test.db"))
	t.Setenv("NSB_STORAGE_DIR", filepath.Join(dir, "blobs"))
	t.Setenv("NSB_MASTER_KEY", "")
	t.Setenv("NSB_SIGNING_SECRET", "")
	first, err := Load(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := Load(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.MasterKey, second.MasterKey) || !bytes.Equal(first.SigningSecret, second.SigningSecret) {
		t.Fatal("keys changed on restart")
	}
	t.Setenv("NSB_MASTER_KEY", strings.Repeat("z", 64))
	if _, err := Load(filepath.Join(dir, ".env")); err == nil {
		t.Fatal("invalid configured key was accepted")
	}
}

func TestEnvRoundTripAndPreserveComments(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(p, []byte("# preserved\nOLD=value\nSECRET=old\nSECRET=duplicate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := "  spaces # quote\" slash\\\nline  "
	if err := WriteDotEnvUpdates(p, map[string]string{"SECRET": secret, "NEW": "new"}); err != nil {
		t.Fatal(err)
	}
	vals, err := ParseDotEnvFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if vals["SECRET"] != secret || vals["OLD"] != "value" || vals["NEW"] != "new" {
		t.Fatalf("round trip failed: %#v", vals)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "# preserved") || strings.Count(string(b), "SECRET=") != 1 {
		t.Fatal("comments or duplicate keys mishandled")
	}
}

func TestRuntimeValidation(t *testing.T) {
	base := Runtime{PublicURL: "http://127.0.0.1:8480", DefaultStorage: "local", TrustedProxies: []string{"127.0.0.1/32"}}
	if err := ValidateRuntime(base); err != nil {
		t.Fatal(err)
	}
	base.TrustedProxies = []string{"not-a-cidr"}
	if err := ValidateRuntime(base); err == nil {
		t.Fatal("invalid proxy accepted")
	}
	base.TrustedProxies = nil
	base.CFAccessRequireMail = true
	if err := ValidateRuntime(base); err == nil {
		t.Fatal("email header enforcement without JWT validation accepted")
	}
}
