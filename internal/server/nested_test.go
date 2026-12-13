package server

import (
	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
	"testing"
)

func TestNestedVersionRejectsCrossProjectBinding(t *testing.T) {
	repo := newMemoryRepo()
	repo.versions["v1"] = domain.Version{ID: "v1", ProjectID: "private", Filename: "private.jar", Size: 4, Storage: domain.StoredObject{Backend: "local"}}
	blobs := &trackingBlobs{}
	s := New(&config.Config{PublicURL: "https://bucket.example"}, &fakeAuth{}, WithRepository(repo), WithStorage(blobs))
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/projects/other/versions/v1/download"},
		{"POST", "/api/v1/projects/other/versions/v1/publish"},
		{"DELETE", "/api/v1/projects/other/versions/v1"},
	} {
		w := authenticatedRequest(s, tc.method, tc.path, "{}")
		if w.Code != 404 {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	if blobs.open != 0 || blobs.delete != 0 {
		t.Fatal("cross-project access reached storage")
	}
	w := authenticatedRequest(s, "GET", "/api/v1/projects/private/versions/v1/download", "")
	if w.Code != 200 || w.Body.String() != "blob" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = authenticatedRequest(s, "POST", "/api/v1/projects/private/versions/v1/publish", "{}")
	if w.Code != 200 || blobs.put != 0 {
		t.Fatal("publish not idempotent", w.Code, blobs.put)
	}
}
