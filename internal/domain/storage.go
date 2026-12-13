package domain

import "strings"

type CNBConfig struct {
	AuthMode string `json:"auth_mode"`
	Token    string `json:"token,omitempty"`
	Repo     string `json:"repo"`
	Branch   string `json:"branch"`
}

func StorageSource(backend string) string {
	if strings.HasPrefix(backend, "github_") {
		return "github"
	}
	if strings.HasPrefix(backend, "cnb_") {
		return "cnb"
	}
	return "local"
}

// Objects keeps the original single-object representation backward compatible.
func (o StoredObject) Objects() []StoredObject {
	primary := o
	primary.Replicas = nil
	out := []StoredObject{primary}
	for _, replica := range o.Replicas {
		replica.Replicas = nil
		out = append(out, replica)
	}
	return out
}

func (o StoredObject) Backends() []string {
	out := []string{}
	seen := map[string]bool{}
	for _, object := range o.Objects() {
		if object.Backend != "" && !seen[object.Backend] {
			out = append(out, object.Backend)
			seen[object.Backend] = true
		}
	}
	return out
}

// AutoSyncTargets keeps one copy per non-primary source.
func AutoSyncTargets(policy, primary string, available []string) []string {
	out := []string{}
	for _, backend := range []string{"local", "github_release", "cnb_release"} {
		source := StorageSource(backend)
		if source == StorageSource(primary) {
			continue
		}
		if policy != "all" && !(policy == "cloud" && source != "local") && policy != source {
			continue
		}
		for _, candidate := range available {
			if candidate == backend {
				out = append(out, backend)
				break
			}
		}
	}
	return out
}
