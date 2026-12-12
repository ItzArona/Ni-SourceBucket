package config

import (
	"encoding/json"
	"testing"
)

func TestMCPRuntimeDefaultsAndSnapshot(t *testing.T) {
	cfg := &Config{PublicURL: "https://bucket.example", DefaultStorage: "local"}
	if cfg.Runtime().MCPEnabled {
		t.Fatal("MCP must be disabled by default")
	}
	var legacy Runtime
	if err := json.Unmarshal([]byte(`{"public_url":"https://bucket.example","trusted_proxies":[],"default_storage":"local"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.MCPEnabled {
		t.Fatal("legacy persisted runtime implicitly enabled MCP")
	}
	legacy.MCPEnabled = true
	cfg.ApplyRuntime(legacy)
	if !cfg.Runtime().MCPEnabled {
		t.Fatal("MCP flag lost from runtime snapshot")
	}
	encoded, err := json.Marshal(cfg.Runtime())
	if err != nil {
		t.Fatal(err)
	}
	var roundtrip Runtime
	if err := json.Unmarshal(encoded, &roundtrip); err != nil || !roundtrip.MCPEnabled {
		t.Fatalf("MCP field did not persist in JSON: %s (%v)", encoded, err)
	}
	legacy.MCPEnabled = false
	cfg.ApplyRuntime(legacy)
	if cfg.Runtime().MCPEnabled {
		t.Fatal("MCP disable did not apply immediately")
	}
}
