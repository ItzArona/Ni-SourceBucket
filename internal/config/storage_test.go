package config

import "testing"

func TestStoragePoliciesValidation(t *testing.T) {
	for _, backend := range []string{"local", "github_contents", "github_release", "github_gist", "cnb_repo", "cnb_release"} {
		if !ValidBackend(backend) {
			t.Fatal("unsupported backend", backend)
		}
		for _, priority := range []string{"", "local", "github", "cnb"} {
			for _, policy := range []string{"", "off", "all", "cloud", "local", "github", "cnb"} {
				r := Runtime{PublicURL: "https://bucket.example", DefaultStorage: backend, DownloadPriority: priority, AutoSync: policy}
				conflict := policy != "" && policy != "off" && policy == storageSource(backend)
				if err := ValidateRuntime(r); (err != nil) != conflict {
					t.Fatalf("%s / %s / %s: %v", backend, priority, policy, err)
				}
			}
		}
	}
	for _, r := range []Runtime{
		{PublicURL: "https://bucket.example", DefaultStorage: "cnb"},
		{PublicURL: "https://bucket.example", DefaultStorage: "local", DownloadPriority: "unknown"},
		{PublicURL: "https://bucket.example", DefaultStorage: "local", AutoSync: "unknown"},
	} {
		if ValidateRuntime(r) == nil {
			t.Fatal("invalid storage policy accepted", r)
		}
	}
}
