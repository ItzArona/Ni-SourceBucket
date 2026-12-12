package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustedProxiesRequireExplicitConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configured *string
		want       []string
	}{
		{name: "omitted"},
		{name: "empty", configured: stringPointer("")},
		{name: "explicit", configured: stringPointer("127.0.0.1/32, ::1/128"), want: []string{"127.0.0.1/32", "::1/128"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("NSB_DATA_DIR", dir)
			t.Setenv("NSB_DB_PATH", filepath.Join(dir, "test.db"))
			t.Setenv("NSB_STORAGE_DIR", filepath.Join(dir, "blobs"))
			t.Setenv("NSB_PUBLIC_URL", "https://bucket.example")
			t.Setenv("NSB_DEFAULT_STORAGE", "local")
			t.Setenv("NSB_MASTER_KEY", strings.Repeat("1", 64))
			t.Setenv("NSB_SIGNING_SECRET", strings.Repeat("2", 64))
			t.Setenv("NSB_TRUSTED_PROXIES", "")
			if tc.configured == nil {
				if err := os.Unsetenv("NSB_TRUSTED_PROXIES"); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Setenv("NSB_TRUSTED_PROXIES", *tc.configured); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := Load(filepath.Join(dir, ".env"))
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.Runtime().TrustedProxies
			if len(got) != len(tc.want) || strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("trusted proxies got %v, want explicit %v", got, tc.want)
			}
		})
	}
}

func stringPointer(value string) *string { return &value }
