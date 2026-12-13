package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"ni-sourcebucket/internal/domain"
)

type unreadDownloadBody struct {
	reads, closes int
}

func (b *unreadDownloadBody) Read([]byte) (int, error) {
	b.reads++
	return 0, io.EOF
}
func (b *unreadDownloadBody) Close() error { b.closes++; return nil }

func signedTestObject(backend string) domain.StoredObject {
	return domain.StoredObject{Backend: backend, Key: testKey, Repo: "owner/repo", AssetID: 202, ReleaseID: 101, Path: "mod file.jar", Tag: "nsb-project-" + testKey, AssetRef: "asset-1", ReleaseRef: "release-1", Size: 123}
}

func TestSignedDownloadsResolveWithoutReadingOrFollowing(t *testing.T) {
	for _, backend := range []string{"github_release", "cnb_release"} {
		for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusOK, http.StatusUnauthorized, http.StatusInternalServerError} {
			t.Run(backend+"/"+http.StatusText(status), func(t *testing.T) {
				m := New(t.TempDir(), testMasterKey())
				if err := m.SetGitHub(patConfig()); err != nil {
					t.Fatal(err)
				}
				if err := m.SetCNB(cnbTestConfig()); err != nil {
					t.Fatal(err)
				}
				body, calls := &unreadDownloadBody{}, 0
				location := "https://release-assets.githubusercontent.com/file?signature=private"
				if backend == "cnb_release" {
					location = "https://bucket-123.cos.ap-guangzhou.myqcloud.com/file?signature=private"
				}
				m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.Method != http.MethodGet || r.Header.Get("Accept") != "application/octet-stream" {
						t.Fatal("incorrect signed request")
					}
					if backend == "github_release" {
						requirePAT(t, r)
						if r.URL.Host != "api.github.com" || r.URL.Path != "/repos/owner/repo/releases/assets/202" {
							t.Fatal("wrong GitHub request")
						}
					} else if r.URL.Host != "api.cnb.cool" || r.Header.Get("Authorization") != "Bearer "+cnbTestToken || r.URL.Query().Get("share") != "true" || r.URL.Path != "/owner/repo/-/releases/download/nsb-project-"+testKey+"/mod file.jar" {
						t.Fatal("CNB did not authenticate and request a shareable download")
					}
					return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{location}}, Body: body, Request: r}, nil
				})}
				got, err := m.SignedURL(context.Background(), signedTestObject(backend))
				redirect := status == http.StatusFound || status == http.StatusTemporaryRedirect
				if redirect && (err != nil || got != location) || !redirect && (err == nil || got != "") {
					t.Fatal("unexpected signed result", status, err)
				}
				if calls != 1 || body.reads != 0 || body.closes != 1 {
					t.Fatal("signed resolver read binary bytes or followed CDN redirect", calls, body)
				}
			})
		}
	}
}

func TestSignedDownloadRejectsUnsafeAndCredentialURLs(t *testing.T) {
	for _, backend := range []string{"github_release", "cnb_release"} {
		for _, location := range []string{
			"https://evil.test/file?signature=x", "http://release-assets.githubusercontent.com/file?signature=x",
			"https://release-assets.githubusercontent.com.evil.test/file?signature=x", "https://127.0.0.1/file?signature=x",
			"https://user:pass@release-assets.githubusercontent.com/file?signature=x", "https://release-assets.githubusercontent.com:444/file?signature=x",
			"https://release-assets.githubusercontent.com/file", "https://release-assets.githubusercontent.com/file?signature=x#fragment",
			"//release-assets.githubusercontent.com/file?signature=x", "https://api.cnb.cool/owner/repo?share=true",
			"https://release-assets.githubusercontent.com/file?token=" + testToken,
			"https://bucket.cos.ap-shanghai.myqcloud.com/file?token=" + cnbTestToken,
		} {
			m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
			})
			m.SetGitHub(patConfig())
			m.SetCNB(cnbTestConfig())
			got, err := m.SignedURL(context.Background(), signedTestObject(backend))
			if err == nil || got != "" || strings.Contains(err.Error(), location) {
				t.Fatal("unsafe signed target accepted or exposed", backend, err)
			}
		}
	}
}

func TestSignedDownloadContextAndBackendBoundary(t *testing.T) {
	m := fakeManager(t, func(http.ResponseWriter, *http.Request) { t.Fatal("invalid object reached provider") })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.SignedURL(ctx, signedTestObject("github_release")); !errors.Is(err, context.Canceled) {
		t.Fatal("lost cancellation", err)
	}
	for _, backend := range []string{"local", "unknown"} {
		if _, err := m.SignedURL(context.Background(), signedTestObject(backend)); err == nil {
			t.Fatal("unsupported signed backend", backend)
		}
	}
	if !reflect.DeepEqual(m.AvailableBackends(), []string{"local"}) {
		t.Fatal("disconnected cloud available")
	}
	m.SetGitHub(patConfig())
	m.SetCNB(cnbTestConfig())
	if !reflect.DeepEqual(m.AvailableBackends(), []string{"local", "github_release", "cnb_release"}) {
		t.Fatal("incorrect available backends")
	}
}
