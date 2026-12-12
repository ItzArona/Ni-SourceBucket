package storage

import "ni-sourcebucket/internal/domain"

// Availability is configuration-based: provider validation happens on each write.
// It never exposes tokens or repository names to publishing clients.
func (m *Manager) AvailableBackends() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []string{"local"}
	if m.config.AuthMode != "none" && m.config.AuthMode != "" && m.config.Repo != "" {
		out = append(out, "github_contents", "github_release")
	}
	if m.config.AuthMode == "pat" && m.config.Token != "" {
		out = append(out, "github_gist")
	}
	if m.cnbConfig.AuthMode == "pat" && m.cnbConfig.Token != "" && m.cnbConfig.Repo != "" {
		out = append(out, "cnb_repo", "cnb_release")
	}
	return out
}

func (m *Manager) BackendAvailable(backend string) bool {
	for _, available := range m.AvailableBackends() {
		if backend == available {
			return true
		}
	}
	return false
}

func OrderedObjects(storage domain.StoredObject, priority string) []domain.StoredObject {
	order := []string{"local", "cnb", "github"}
	switch priority {
	case "cnb":
		order = []string{"cnb", "github", "local"}
	case "github":
		order = []string{"github", "cnb", "local"}
	}
	objects := storage.Objects()
	out := make([]domain.StoredObject, 0, len(objects))
	for _, source := range order {
		for _, object := range objects {
			if domain.StorageSource(object.Backend) == source {
				out = append(out, object)
			}
		}
	}
	return out
}
