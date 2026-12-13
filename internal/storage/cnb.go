package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"ni-sourcebucket/internal/domain"
)

var cnbAssetHost = regexp.MustCompile(`^[a-z0-9-]+\.cos\.[a-z0-9-]+\.myqcloud\.com$`)

func validCNBRepo(repo string) bool {
	parts := strings.Split(repo, "/")
	if len(parts) < 2 || len(repo) > 256 {
		return false
	}
	for _, part := range parts {
		if !validProjectID(part) {
			return false
		}
	}
	return true
}

func validateCNBConfig(c domain.CNBConfig) (domain.CNBConfig, error) {
	if c.AuthMode == "" || c.AuthMode == "none" {
		return domain.CNBConfig{AuthMode: "none"}, nil
	}
	if c.AuthMode != "pat" || !validToken(c.Token) || !validCNBRepo(c.Repo) || c.Branch != "" && !validBranch(c.Branch) {
		return domain.CNBConfig{}, errors.New("CNB requires a Personal Token and an explicit private repository path")
	}
	return c, nil
}

func (m *Manager) SetCNB(c domain.CNBConfig) error {
	c, err := validateCNBConfig(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.cnbConfig = c
	m.mu.Unlock()
	return nil
}

func (m *Manager) CNB() domain.CNBConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cnbConfig
}

func (m *Manager) cnbURL(path string) string {
	return strings.TrimRight(m.cnbBaseURL, "/") + path
}

func (m *Manager) cnbRequest(ctx context.Context, method, endpoint, token, contentType, accept string, body io.Reader, size int64) (*http.Response, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	req, err := http.NewRequestWithContext(requestCtx, method, endpoint, body)
	if err != nil {
		cancel()
		return nil, errors.New("cannot construct CNB request")
	}
	if body != nil {
		req.ContentLength = size
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "ni-sourcebucket-storage")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := m.httpClient().Do(req)
	if err != nil {
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("CNB network request failed")
	}
	response.Body = &safeResponseBody{ReadCloser: response.Body, ctx: requestCtx, cancel: cancel, operation: "CNB storage"}
	return response, nil
}

func (m *Manager) cnbJSON(ctx context.Context, method, path, token string, input, out any, statuses ...int) error {
	var body io.Reader
	var size int64
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return errors.New("cannot encode CNB request")
		}
		body, size = bytes.NewReader(encoded), int64(len(encoded))
	}
	response, err := m.cnbRequest(ctx, method, m.cnbURL(path), token, "application/json", "application/vnd.cnb.api+json", body, size)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	allowed := false
	for _, status := range statuses {
		allowed = allowed || response.StatusCode == status
	}
	if !allowed {
		return fmt.Errorf("CNB API: HTTP %d", response.StatusCode)
	}
	if out == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, jsonResponseLimit+1))
	if err != nil || int64(len(data)) > jsonResponseLimit || json.Unmarshal(data, out) != nil {
		return errors.New("invalid CNB API response")
	}
	return nil
}

func (m *Manager) ValidateCNB(ctx context.Context, c domain.CNBConfig) (domain.RepositoryInfo, error) {
	c, err := validateCNBConfig(c)
	if err != nil || c.AuthMode != "pat" {
		return domain.RepositoryInfo{}, errors.New("CNB Personal Token authentication is required")
	}
	var repo struct {
		Path       string `json:"path"`
		Visibility string `json:"visibility_level"`
		Access     string `json:"access"`
		Freeze     bool   `json:"freeze"`
	}
	if err := m.cnbJSON(ctx, http.MethodGet, "/"+c.Repo, c.Token, nil, &repo, http.StatusOK); err != nil {
		return domain.RepositoryInfo{}, err
	}
	if repo.Path != c.Repo || repo.Visibility != "Private" || repo.Freeze || repo.Access != "Developer" && repo.Access != "Master" && repo.Access != "Owner" {
		return domain.RepositoryInfo{}, errors.New("CNB storage requires the explicitly selected private writable repository")
	}
	return domain.RepositoryInfo{FullName: c.Repo, Private: true, CanPush: true, DefaultBranch: c.Branch, AuthMode: "pat"}, nil
}

// Only these fixed stage errors are safe to report to a publishing client.
// Never forward the provider response, repository or signed URLs.
var (
	ErrCNBRepository = errors.New("CNB repository validation failed")
	ErrCNBRelease    = errors.New("CNB release creation failed")
	ErrCNBUploadURL  = errors.New("CNB upload URL request failed")
	ErrCNBUpload     = errors.New("CNB asset upload failed")
	ErrCNBConfirm    = errors.New("CNB asset confirmation failed")
	ErrCNBReadback   = errors.New("CNB asset verification failed")
)

func (m *Manager) putCNB(ctx context.Context, key, filename, projectID, version string, source io.Reader, size int64) (domain.StoredObject, error) {
	c := m.CNB()
	if _, err := m.ValidateCNB(ctx, c); err != nil {
		return domain.StoredObject{}, fmt.Errorf("%w: %w", ErrCNBRepository, err)
	}
	return m.putCNBRelease(ctx, c, key, filename, projectID, version, source, size)
}

type cnbAsset struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type cnbRelease struct {
	ID     string     `json:"id"`
	Tag    string     `json:"tag_name"`
	Assets []cnbAsset `json:"assets"`
}

func (m *Manager) putCNBRelease(ctx context.Context, c domain.CNBConfig, key, filename, projectID, version string, source io.Reader, size int64) (result domain.StoredObject, err error) {
	tag := "nsb-" + projectID + "-" + key
	var release cnbRelease
	payload := map[string]any{"tag_name": tag, "target_commitish": c.Branch, "name": version, "draft": false, "make_latest": "false"}
	if err = m.cnbJSON(ctx, http.MethodPost, "/"+c.Repo+"/-/releases", c.Token, payload, &release, http.StatusOK, http.StatusCreated); err != nil {
		return result, fmt.Errorf("%w: %w", ErrCNBRelease, err)
	}
	if !validProjectID(release.ID) || release.Tag != tag {
		return result, fmt.Errorf("%w: invalid release identity", ErrCNBRelease)
	}
	base := "/" + c.Repo + "/-/releases/" + release.ID
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			defer cancel()
			_ = m.cnbJSON(cleanup, http.MethodDelete, base, c.Token, nil, nil, 200, 204, 404)
		}
	}()
	var upload struct {
		URL    string `json:"upload_url"`
		Verify string `json:"verify_url"`
	}
	if err = m.cnbJSON(ctx, http.MethodPost, base+"/asset-upload-url", c.Token, map[string]any{"asset_name": filename, "size": size, "overwrite": false, "ttl": 0}, &upload, 200, 201); err != nil {
		return result, fmt.Errorf("%w: %w", ErrCNBUploadURL, err)
	}
	u, parseErr := url.Parse(upload.URL)
	if parseErr != nil || !allowedCNBAssetURL(u) {
		return result, fmt.Errorf("%w: untrusted upload URL", ErrCNBUploadURL)
	}
	confirmation, err := m.cnbConfirmationPath(upload.Verify, base)
	if err != nil {
		return result, fmt.Errorf("%w: %w", ErrCNBUploadURL, err)
	}
	response, err := m.cnbRequest(ctx, http.MethodPut, upload.URL, "", "application/octet-stream", "application/octet-stream", source, size)
	if err != nil {
		return result, fmt.Errorf("%w: %w", ErrCNBUpload, err)
	}
	response.Body.Close()
	if response.StatusCode != 200 && response.StatusCode != 201 && response.StatusCode != 204 {
		return result, fmt.Errorf("%w: HTTP %d", ErrCNBUpload, response.StatusCode)
	}
	if err = m.cnbJSON(ctx, http.MethodPost, confirmation, c.Token, nil, nil, 200, 201, 204); err != nil {
		return result, fmt.Errorf("%w: %w", ErrCNBConfirm, err)
	}
	var verified cnbRelease
	if err = m.cnbJSON(ctx, http.MethodGet, base, c.Token, nil, &verified, 200); err != nil {
		return result, fmt.Errorf("%w: %w", ErrCNBReadback, err)
	}
	if verified.ID != release.ID || verified.Tag != tag {
		return result, fmt.Errorf("%w: inconsistent release identity", ErrCNBReadback)
	}
	for _, asset := range verified.Assets {
		if asset.Name == filename && asset.Size == size && validProjectID(asset.ID) {
			return domain.StoredObject{Backend: "cnb_release", Key: key, Repo: c.Repo, Path: filename, ReleaseRef: release.ID, AssetRef: asset.ID, Tag: tag, Size: size}, nil
		}
	}
	return result, ErrCNBReadback
}

func (m *Manager) cnbConfirmationPath(raw, base string) (string, error) {
	verify, err := url.Parse(raw)
	api, apiErr := url.Parse(m.cnbBaseURL)
	if err != nil || apiErr != nil || verify.User != nil || verify.Fragment != "" || verify.Opaque != "" ||
		(verify.Host != "" || verify.Scheme != "") && (verify.Host != api.Host || verify.Scheme != api.Scheme) {
		return "", errors.New("untrusted CNB upload confirmation URL")
	}
	// asset_path is one escaped parameter, often beginning with %2F. Splitting
	// URL.Path would decode it first and create a spurious empty segment.
	path := verify.EscapedPath()
	suffix, ok := strings.CutPrefix(path, base+"/asset-upload-confirmation/")
	token, asset, found := strings.Cut(suffix, "/")
	if !ok || !found || strings.Contains(asset, "/") {
		return "", errors.New("invalid CNB upload confirmation path")
	}
	token, err = url.PathUnescape(token)
	if err != nil || token == "" || token == "." || token == ".." || strings.ContainsAny(token, "/\\") || hasControl(token) {
		return "", errors.New("invalid CNB upload confirmation token")
	}
	asset, err = url.PathUnescape(asset)
	if err != nil || strings.Contains(asset, "\\") || hasControl(asset) {
		return "", errors.New("invalid CNB confirmation asset path")
	}
	for _, part := range strings.Split(strings.TrimPrefix(asset, "/"), "/") {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("invalid CNB confirmation asset path")
		}
	}
	// Keep the exact path encoding issued by CNB and request permanent retention.
	query := verify.Query()
	query.Set("ttl", "0")
	return path + "?" + query.Encode(), nil
}

func allowedCNBAssetURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Opaque != "" || u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "cnb.cool" || strings.HasSuffix(host, ".cnb.cool") || cnbAssetHost.MatchString(host)
}

func validateCNBObject(o domain.StoredObject) error {
	if !validCNBRepo(o.Repo) || !validFilename(o.Path) || !validProjectID(o.ReleaseRef) || !validProjectID(o.AssetRef) || !validBranch(o.Tag) || !strings.HasSuffix(o.Tag, "-"+o.Key) || !strings.HasPrefix(o.Tag, "nsb-") {
		return errors.New("invalid CNB Releases object")
	}
	return nil
}

func (m *Manager) openCNB(ctx context.Context, o domain.StoredObject) (io.ReadCloser, int64, error) {
	c := m.CNB()
	if c.AuthMode != "pat" || !validToken(c.Token) {
		return nil, 0, errors.New("CNB is disconnected")
	}
	path := "/" + o.Repo + "/-/releases/download/" + url.PathEscape(o.Tag) + "/" + url.PathEscape(o.Path)
	response, err := m.cnbRequest(ctx, http.MethodGet, m.cnbURL(path), c.Token, "", "application/octet-stream", nil, 0)
	if err != nil {
		return nil, 0, err
	}
	for hop := 0; ; hop++ {
		if response.StatusCode == 200 {
			size := response.ContentLength
			if size < 0 {
				size = o.Size
			}
			return response.Body, size, nil
		}
		location := response.Header.Get("Location")
		status := response.StatusCode
		response.Body.Close()
		if status != 302 && status != 307 || hop >= 4 {
			return nil, 0, fmt.Errorf("CNB download: HTTP %d", status)
		}
		u, err := url.Parse(location)
		if err != nil || !allowedCNBAssetURL(u) {
			return nil, 0, errors.New("refused an untrusted CNB asset redirect")
		}
		// A presigned object URL is consumed by the server, without the PAT.
		response, err = m.cnbRequest(ctx, http.MethodGet, u.String(), "", "", "application/octet-stream", nil, 0)
		if err != nil {
			return nil, 0, err
		}
	}
}

func (m *Manager) deleteCNB(ctx context.Context, o domain.StoredObject) error {
	c := m.CNB()
	if c.AuthMode != "pat" || !validToken(c.Token) {
		return errors.New("CNB is disconnected")
	}
	path := "/" + o.Repo + "/-/releases/" + o.ReleaseRef + "/assets/" + o.AssetRef
	return m.cnbJSON(ctx, http.MethodDelete, path, c.Token, nil, nil, 200, 204, 404)
}
