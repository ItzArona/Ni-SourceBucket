package storage

import (
	"context"
	"net/http"
	"net/url"
	"testing"
)

func TestCNBEncodedReleaseConfirmation(t *testing.T) {
	const filename = "mod+client 1.jar"
	const base = "/org/group/private/-/releases/12345"
	const tag = "nsb-project-" + cnbTestKey
	// CNB embeds an absolute download path as one percent-escaped parameter.
	path := base + "/asset-upload-confirmation/test-token/" + url.PathEscape("/org/group/private/-/releases/download/"+tag+"/"+filename)
	var uploaded, confirmed, cleaned bool
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/org/group/private":
			writeJSON(t, w, 200, cnbRepoJSON())
		case r.Method == "POST" && r.URL.Path == "/org/group/private/-/releases":
			writeJSON(t, w, 201, map[string]any{"id": "12345", "tag_name": tag})
		case r.Method == "POST" && r.URL.Path == base+"/asset-upload-url":
			writeJSON(t, w, 201, map[string]string{"upload_url": "https://asset.cnb.cool/assets/t/test-token", "verify_url": "https://api.cnb.cool" + path + "?ttl=1"})
		case r.Method == "PUT" && r.URL.Host == "asset.cnb.cool":
			if r.Header.Get("Authorization") != "" || r.ContentLength != 3 {
				t.Fatal("unexpected asset request")
			}
			uploaded = true
			w.WriteHeader(204)
		case r.Method == "POST" && r.URL.EscapedPath() == path:
			if !uploaded || r.URL.Host != "api.cnb.cool" || r.Header.Get("Authorization") != "Bearer "+cnbTestToken || r.URL.RawQuery != "ttl=0" {
				t.Fatal("invalid confirmation request")
			}
			confirmed = true
			w.WriteHeader(200)
		case r.Method == "GET" && r.URL.Path == base:
			writeJSON(t, w, 200, map[string]any{"id": "12345", "tag_name": tag, "assets": []cnbAsset{{ID: "67890", Name: filename, Size: 3}}})
		case r.Method == "DELETE" && r.URL.Path == base:
			cleaned = true
			w.WriteHeader(204)
		default:
			t.Fatalf("unexpected %s request", r.Method)
		}
	})
	if err := m.SetCNB(cnbTestConfig()); err != nil {
		t.Fatal(err)
	}
	o, err := m.Put(context.Background(), "cnb_release", cnbTestKey, filename, cnbSource(t, []byte("jar")), "project", "1.0")
	if err != nil || !confirmed || cleaned || o.AssetRef != "67890" || o.Path != filename {
		t.Fatalf("release: uploaded=%v confirmed=%v cleaned=%v err=%v", uploaded, confirmed, cleaned, err)
	}
}

func TestCNBConfirmationPath(t *testing.T) {
	m := fakeManager(t, nil)
	const base = "/org/group/private/-/releases/12345"
	const prefix = base + "/asset-upload-confirmation/"
	const path = prefix + "test-token/%2forg%2fgroup%2fprivate%2fasset%20name.jar"
	got, err := m.cnbConfirmationPath(path+"?ttl=7&other=1", base)
	if err != nil || got != path+"?other=1&ttl=0" {
		t.Fatalf("confirmation path was rewritten: %q, %v", got, err)
	}
	for _, raw := range []string{
		"https://other.example" + path, "http://api.cnb.cool" + path,
		"//api.cnb.cool" + path, "https://user@api.cnb.cool" + path,
		path + "#fragment", base + "6/asset-upload-confirmation/token/path",
		prefix + "token/", prefix + "/file", prefix + "a%2Fb/file",
		prefix + "token/%2Fdir%2F..%2Ffile", prefix + "token/%2F%2Ffile",
		prefix + "token/%2Fdir%5Cfile", prefix + "token/%00file",
	} {
		if _, err := m.cnbConfirmationPath(raw, base); err == nil {
			t.Errorf("accepted invalid confirmation URL %q", raw)
		}
	}
}

func TestCNBConfirmationFailureCleansOnlyNewRelease(t *testing.T) {
	const base = "/org/group/private/-/releases/12345"
	const confirm = base + "/asset-upload-confirmation/test-token/%2Fpath%2Ffile.jar"
	var uploaded, rejected, cleaned bool
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/org/group/private/-/releases":
			writeJSON(t, w, 200, cnbRelease{ID: "12345", Tag: "nsb-project-" + cnbTestKey})
		case r.Method == "POST" && r.URL.Path == base+"/asset-upload-url":
			writeJSON(t, w, 200, map[string]string{"upload_url": "https://asset.cnb.cool/assets/t/test-token", "verify_url": confirm})
		case r.Method == "PUT" && r.URL.Host == "asset.cnb.cool":
			uploaded = true
			w.WriteHeader(200)
		case r.Method == "POST" && r.URL.EscapedPath() == confirm && uploaded:
			rejected = true
			http.Error(w, "private failure", http.StatusForbidden)
		case r.Method == "DELETE" && r.URL.Path == base && rejected && !cleaned:
			cleaned = true
			w.WriteHeader(204)
		default:
			t.Fatalf("unexpected %s request", r.Method)
		}
	})
	_, err := m.putCNBRelease(context.Background(), cnbTestConfig(), cnbTestKey, "file.jar", "project", "1.0", http.NoBody, 0)
	if !cleaned || err == nil || err.Error() != "CNB asset confirmation failed: CNB API: HTTP 403" {
		t.Fatalf("expected safe confirmation error and cleanup, got %v, cleaned=%v", err, cleaned)
	}
}
