package storage

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"ni-sourcebucket/internal/domain"
)

// SignedURL resolves a private Release asset without consuming its binary body.
// A provider returning bytes instead of a signed redirect is an error, not a proxy fallback.
func (m *Manager) SignedURL(ctx context.Context, o domain.StoredObject) (string, error) {
	if err := checkContext(ctx); err != nil {
		return "", err
	}
	if err := validateObject(o); err != nil {
		return "", err
	}
	var response *http.Response
	var token string
	var err error
	switch o.Backend {
	case "github_release":
		s := m.githubSettings()
		s.config.Repo = o.Repo
		token, err = m.repositoryToken(ctx, s)
		if err != nil {
			return "", err
		}
		response, err = m.request(ctx, "resolve release download", http.MethodGet, "/repos/"+o.Repo+"/releases/assets/"+idString(o.AssetID), nil, token, nil, 0, false, "application/octet-stream")
	case "cnb_release":
		c := m.CNB()
		if c.AuthMode != "pat" || !validToken(c.Token) {
			return "", errors.New("CNB is disconnected")
		}
		token = c.Token
		path := "/" + o.Repo + "/-/releases/download/" + url.PathEscape(o.Tag) + "/" + url.PathEscape(o.Path) + "?share=true"
		response, err = m.cnbRequest(ctx, http.MethodGet, m.cnbURL(path), token, "", "application/octet-stream", nil, 0)
	default:
		return "", errors.New("storage backend does not support signed downloads")
	}
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusFound && response.StatusCode != http.StatusTemporaryRedirect {
		return "", errors.New("storage provider did not return a signed download redirect")
	}
	location := response.Header.Get("Location")
	if !ValidSignedURL(o.Backend, location) || strings.Contains(location, token) {
		return "", errors.New("storage provider returned an unsafe download redirect")
	}
	return location, nil
}

// ValidSignedURL is shared with the HTTP boundary; never trust an arbitrary BlobStore URL.
func ValidSignedURL(backend, location string) bool {
	if len(location) == 0 || len(location) > 16*1024 || hasControl(location) || strings.Contains(location, "\\") {
		return false
	}
	u, err := url.Parse(location)
	if err != nil || u.RawQuery == "" || u.Path == "" || u.Path == "/" {
		return false
	}
	switch backend {
	case "github_release":
		return allowedAssetURL(u)
	case "cnb_release":
		// The API and ordinary repository URLs are not anonymous signed targets.
		return allowedCNBAssetURL(u) && !strings.EqualFold(u.Hostname(), "api.cnb.cool") && !strings.EqualFold(u.Hostname(), "cnb.cool")
	default:
		return false
	}
}
