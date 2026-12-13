package domain

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestStorageCopiesPreserveLegacyJSON(t *testing.T) {
	var legacy StoredObject
	if err := json.Unmarshal([]byte(`{"backend":"local","key":"legacy","size":7}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(legacy.Backends(), []string{"local"}) || len(legacy.Objects()) != 1 {
		t.Fatal("legacy single-object storage changed")
	}
	legacy.Replicas = []StoredObject{{Backend: "cnb_release", Replicas: []StoredObject{{Backend: "github_release"}}}, {Backend: "cnb_release"}, {Backend: "github_release"}}
	if !reflect.DeepEqual(legacy.Backends(), []string{"local", "cnb_release", "github_release"}) {
		t.Fatal("backend list is not flat and unique", legacy.Backends())
	}
	for _, object := range legacy.Objects() {
		if len(object.Replicas) != 0 {
			t.Fatal("copy enumeration returned recursive replicas")
		}
	}
}

func TestAutoSyncExcludesPrimarySourceAndUnavailableTargets(t *testing.T) {
	all := []string{"local", "github_release", "cnb_release"}
	for _, tc := range []struct {
		policy, primary string
		available, want []string
	}{
		{"all", "cnb_release", all, []string{"local", "github_release"}},
		{"cloud", "local", all, []string{"github_release", "cnb_release"}},
		{"cloud", "github_release", all, []string{"cnb_release"}},
		{"cnb", "cnb_release", all, []string{}},
		{"github", "local", all, []string{"github_release"}},
		{"local", "cnb_release", all, []string{"local"}},
		{"all", "local", []string{"local"}, []string{}},
		{"cloud", "local", []string{"local", "github_release"}, []string{"github_release"}},
		{"off", "local", all, []string{}},
	} {
		if got := AutoSyncTargets(tc.policy, tc.primary, tc.available); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s / %s: got %v, want %v", tc.policy, tc.primary, got, tc.want)
		}
	}
}
