package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ni-sourcebucket/internal/domain"
)

var (
	ErrGitHubRepository = errors.New("GitHub repository validation failed")
	ErrGitHubBranch     = errors.New("GitHub branch validation failed")
	ErrGitHubRelease    = errors.New("GitHub release creation failed")
	ErrGitHubUpload     = errors.New("GitHub asset upload failed")
	ErrGitHubAsset      = errors.New("GitHub asset verification failed")
)

func (m *Manager) putRelease(ctx context.Context, key, filename, projectID, version string, source io.Reader, size int64) (domain.StoredObject, error) {
	s := m.githubSettings()
	info, token, err := m.validateRepository(ctx, s)
	if err != nil {
		return domain.StoredObject{}, fmt.Errorf("%w: %w", ErrGitHubRepository, err)
	}
	repo, branch := info.FullName, s.config.Branch
	if branch == "" {
		branch = info.DefaultBranch
	}
	// A release cannot create the first commit. Fail before creating anything in
	// an empty repository; explicit CreatePrivateRepo uses auto_init=true.
	if branch == "" {
		return domain.StoredObject{}, fmt.Errorf("%w: initialize a branch before storing objects", ErrGitHubBranch)
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	query := url.Values{"per_page": []string{"1"}}
	if err := m.apiJSON(ctx, "check release branch initialization", http.MethodGet, "/repos/"+repo+"/commits/"+url.PathEscape(branch), query, token, nil, &commit, http.StatusOK); err != nil {
		var status *githubAPIError
		if errors.As(err, &status) && (status.status == http.StatusConflict || status.status == http.StatusNotFound || status.status == http.StatusUnprocessableEntity) {
			return domain.StoredObject{}, fmt.Errorf("%w: %w; initialize the repository and the selected branch before creating a release", ErrGitHubBranch, err)
		}
		return domain.StoredObject{}, fmt.Errorf("%w: %w", ErrGitHubBranch, err)
	}
	if !validSHA(commit.SHA) {
		return domain.StoredObject{}, fmt.Errorf("%w: no usable commit; initialize the selected branch", ErrGitHubBranch)
	}
	tag := "nsb-" + projectID + "-" + key
	name := version
	if name == "" {
		name = tag
	}
	payload := struct {
		Tag    string `json:"tag_name"`
		Target string `json:"target_commitish"`
		Name   string `json:"name"`
		Draft  bool   `json:"draft"`
	}{tag, branch, name, false}
	var release struct {
		ID int64 `json:"id"`
	}
	if err := m.apiJSON(ctx, "create storage release", http.MethodPost, "/repos/"+repo+"/releases", nil, token, payload, &release, http.StatusCreated); err != nil {
		return domain.StoredObject{}, fmt.Errorf("%w: %w", ErrGitHubRelease, err)
	}
	if release.ID <= 0 {
		return domain.StoredObject{}, fmt.Errorf("%w: invalid release ID", ErrGitHubRelease)
	}
	// The upload endpoint is built from a returned numeric ID, never upload_url.
	operation := "upload release asset"
	response, err := m.request(ctx, operation, http.MethodPost, "/repos/"+repo+"/releases/"+idString(release.ID)+"/assets", url.Values{"name": []string{filename}}, token, source, size, true, "")
	if err != nil {
		return domain.StoredObject{}, m.compensateRelease(ctx, token, repo, release.ID, fmt.Errorf("%w: %w", ErrGitHubUpload, err))
	}
	var asset struct {
		ID    int64  `json:"id"`
		Size  int64  `json:"size"`
		State string `json:"state"`
	}
	if err = expectStatus(response, operation, http.StatusCreated); err != nil {
		err = fmt.Errorf("%w: %w", ErrGitHubUpload, err)
	} else if err = decodeResponse(response, operation, &asset); err != nil {
		err = fmt.Errorf("%w: %w", ErrGitHubAsset, err)
	} else if asset.ID <= 0 || asset.Size != size || asset.State != "uploaded" {
		err = ErrGitHubAsset
	}
	response.Body.Close()
	if err != nil {
		return domain.StoredObject{}, m.compensateRelease(ctx, token, repo, release.ID, err)
	}
	return domain.StoredObject{Backend: "github_release", Key: key, Repo: repo, Branch: branch, Path: filename, AssetID: asset.ID, ReleaseID: release.ID, Size: size}, nil
}

func (m *Manager) compensateRelease(ctx context.Context, token, repo string, releaseID int64, original error) error {
	// A canceled upload still needs bounded cleanup. Only the release ID obtained
	// from our successful POST is eligible; pre-existing releases are never touched.
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	err := m.apiJSON(cleanupCtx, "rollback created storage release", http.MethodDelete, "/repos/"+repo+"/releases/"+idString(releaseID), nil, token, nil, nil, http.StatusNoContent)
	if err != nil {
		return errors.Join(original, err)
	}
	return original
}

func (m *Manager) deleteReleaseAsset(ctx context.Context, token string, o domain.StoredObject) error {
	return m.apiJSON(ctx, "delete release asset", http.MethodDelete, "/repos/"+o.Repo+"/releases/assets/"+idString(o.AssetID), nil, token, nil, nil, http.StatusNoContent)
}

func (m *Manager) openRelease(ctx context.Context, token string, o domain.StoredObject) (io.ReadCloser, int64, error) {
	response, err := m.request(ctx, "download release asset", http.MethodGet, "/repos/"+o.Repo+"/releases/assets/"+idString(o.AssetID), nil, token, nil, 0, false, "application/octet-stream")
	if err != nil {
		return nil, 0, err
	}
	return m.downloadResponse(ctx, "download release asset", response, o.Size)
}

func allowedAssetURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Opaque != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	// Exact GitHub-owned asset hosts; no suffix wildcard that could admit an
	// attacker-controlled subdomain. raw_url and browser_download_url are unused.
	switch strings.ToLower(u.Hostname()) {
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com", "github-production-release-asset-2e65be.s3.amazonaws.com":
		return true
	}
	return false
}

func (m *Manager) downloadResponse(ctx context.Context, operation string, response *http.Response, fallbackSize int64) (io.ReadCloser, int64, error) {
	for hop := 0; ; hop++ {
		if response.StatusCode == http.StatusOK {
			size := response.ContentLength
			if size < 0 {
				size = fallbackSize
			}
			return response.Body, size, nil
		}
		if response.StatusCode != http.StatusFound || hop >= 4 {
			err := expectStatus(response, operation, http.StatusOK)
			response.Body.Close()
			return nil, 0, err
		}
		location := response.Header.Get("Location")
		response.Body.Close()
		u, err := url.Parse(location)
		if err != nil || !allowedAssetURL(u) {
			return nil, 0, fmt.Errorf("GitHub %s: refused an untrusted asset redirect", operation)
		}
		// Follow signed HTTPS asset redirects without Authorization, even if the
		// injected http.Client's redirect handler would have forwarded it.
		response, err = m.requestURL(ctx, operation, http.MethodGet, u.String(), "", nil, 0, "", "application/octet-stream")
		if err != nil {
			return nil, 0, err
		}
	}
}
