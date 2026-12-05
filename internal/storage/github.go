package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ni-sourcebucket/internal/domain"
)

const jsonResponseLimit = int64(2 * 1024 * 1024)

type githubAPIError struct {
	operation string
	status    int
}

func (e *githubAPIError) Error() string {
	return fmt.Sprintf("GitHub %s: HTTP %d", e.operation, e.status)
}

func safeNetworkError(ctx context.Context, operation string, err error) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return fmt.Errorf("GitHub %s: request timed out", operation)
	}
	// In particular, url.Error and response bodies may contain signed URLs or
	// credentials. Never wrap them in an error that will reach the HTTP server.
	return fmt.Errorf("GitHub %s: network request failed", operation)
}

func (m *Manager) httpClient() *http.Client {
	client := m.client
	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}
	copy := *client
	if copy.Timeout <= 0 || copy.Timeout > requestTimeout {
		copy.Timeout = requestTimeout
	}
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copy
}

func (m *Manager) endpoint(path string, query url.Values, upload bool) (string, error) {
	base := m.baseURL
	if upload {
		base = m.uploadBaseURL
	}
	if base == "" {
		base = "https://api.github.com"
		if upload {
			base = "https://uploads.github.com"
		}
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return "", errors.New("invalid internal GitHub API endpoint")
	}
	result := strings.TrimRight(base, "/") + path
	if len(query) > 0 {
		result += "?" + query.Encode()
	}
	return result, nil
}

func (m *Manager) request(ctx context.Context, operation, method, path string, query url.Values, token string, body io.Reader, size int64, upload bool, accept string) (*http.Response, error) {
	endpoint, err := m.endpoint(path, query, upload)
	if err != nil {
		return nil, err
	}
	return m.requestURL(ctx, operation, method, endpoint, token, body, size, accept)
}

func (m *Manager) requestURL(ctx context.Context, operation, method, endpoint, token string, body io.Reader, size int64, accept string) (*http.Response, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	if body != nil {
		body = contextReader{ctx: requestCtx, r: body}
	}
	req, err := http.NewRequestWithContext(requestCtx, method, endpoint, body)
	if err != nil {
		cancel()
		return nil, errors.New("cannot construct GitHub API request")
	}
	if body != nil {
		req.ContentLength = size
		if size == 0 {
			req.Body = http.NoBody
		}
		if accept == "application/octet-stream" && method == http.MethodPost {
			req.Header.Set("Content-Type", "application/octet-stream")
		} else {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "ni-sourcebucket-storage")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := m.httpClient().Do(req)
	if err != nil {
		cancel()
		return nil, safeNetworkError(ctx, operation, err)
	}
	response.Body = &safeResponseBody{ReadCloser: response.Body, ctx: requestCtx, cancel: cancel, operation: operation}
	return response, nil
}

type safeResponseBody struct {
	io.ReadCloser
	ctx       context.Context
	cancel    context.CancelFunc
	operation string
	once      sync.Once
}

func (b *safeResponseBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		return n, safeNetworkError(b.ctx, b.operation, err)
	}
	return n, err
}

func (b *safeResponseBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.cancel)
	if err != nil {
		return fmt.Errorf("GitHub %s: cannot close response stream", b.operation)
	}
	return nil
}

func expectStatus(response *http.Response, operation string, allowed ...int) error {
	for _, status := range allowed {
		if response.StatusCode == status {
			return nil
		}
	}
	return &githubAPIError{operation: operation, status: response.StatusCode}
}

func decodeResponse(response *http.Response, operation string, out any) error {
	if out == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, jsonResponseLimit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > jsonResponseLimit || json.Unmarshal(data, out) != nil {
		return fmt.Errorf("GitHub %s: invalid API response", operation)
	}
	return nil
}

func (m *Manager) apiJSON(ctx context.Context, operation, method, path string, query url.Values, token string, input, out any, allowed ...int) error {
	var body io.Reader
	var size int64
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return fmt.Errorf("GitHub %s: cannot encode request", operation)
		}
		body, size = bytes.NewReader(encoded), int64(len(encoded))
	}
	response, err := m.request(ctx, operation, method, path, query, token, body, size, false, "")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if err = expectStatus(response, operation, allowed...); err != nil {
		return err
	}
	return decodeResponse(response, operation, out)
}

type repositoryResponse struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	Permissions   struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

func (m *Manager) ValidateGitHub(ctx context.Context, c domain.GitHubConfig) (domain.RepositoryInfo, error) {
	if err := checkContext(ctx); err != nil {
		return domain.RepositoryInfo{}, err
	}
	validated, key, err := validateConfig(c)
	if err != nil {
		return domain.RepositoryInfo{}, err
	}
	info, _, err := m.validateRepository(ctx, m.settingsForConfig(validated, key))
	return info, err
}

func (m *Manager) validateRepository(ctx context.Context, s githubSettings) (domain.RepositoryInfo, string, error) {
	if !validRepo(s.config.Repo) {
		return domain.RepositoryInfo{}, "", errors.New("an explicit GitHub owner/repository is required")
	}
	token, err := m.repositoryToken(ctx, s)
	if err != nil {
		return domain.RepositoryInfo{}, "", err
	}
	var repo repositoryResponse
	if err = m.apiJSON(ctx, "validate repository", http.MethodGet, "/repos/"+s.config.Repo, nil, token, nil, &repo, http.StatusOK); err != nil {
		return domain.RepositoryInfo{}, "", err
	}
	if !validRepo(repo.FullName) || !strings.EqualFold(repo.FullName, s.config.Repo) {
		return domain.RepositoryInfo{}, "", errors.New("GitHub API did not return the explicitly selected repository")
	}
	if !repo.Private {
		return domain.RepositoryInfo{}, "", errors.New("GitHub storage requires a private repository; public repositories are rejected")
	}
	canPush := repo.Permissions.Push || s.config.AuthMode == "app"
	if !canPush {
		return domain.RepositoryInfo{}, "", errors.New("GitHub PAT cannot write the selected private repository (permissions.push required)")
	}
	if repo.DefaultBranch != "" && !validBranch(repo.DefaultBranch) {
		return domain.RepositoryInfo{}, "", errors.New("GitHub returned an invalid repository branch")
	}
	return domain.RepositoryInfo{FullName: repo.FullName, Private: true, DefaultBranch: repo.DefaultBranch, CanPush: true, AuthMode: s.config.AuthMode}, token, nil
}

func (m *Manager) CreatePrivateRepo(ctx context.Context, c domain.GitHubConfig, name string) (domain.RepositoryInfo, error) {
	if err := checkContext(ctx); err != nil {
		return domain.RepositoryInfo{}, err
	}
	c, key, err := validateConfig(c)
	if err != nil {
		return domain.RepositoryInfo{}, err
	}
	if !validRepo("owner/" + name) {
		return domain.RepositoryInfo{}, errors.New("invalid GitHub repository name")
	}
	s := m.settingsForConfig(c, key)
	var token, owner, path string
	if c.AuthMode == "pat" {
		token = c.Token
		var user struct {
			Login string `json:"login"`
		}
		if err = m.apiJSON(ctx, "verify repository creator", http.MethodGet, "/user", nil, token, nil, &user, http.StatusOK); err != nil {
			return domain.RepositoryInfo{}, err
		}
		owner, path = user.Login, "/user/repos"
		if c.Repo != "" && !strings.EqualFold(strings.SplitN(c.Repo, "/", 2)[0], owner) {
			owner = strings.SplitN(c.Repo, "/", 2)[0]
			var organization struct {
				Login string `json:"login"`
			}
			if err = m.apiJSON(ctx, "verify repository organization", http.MethodGet, "/orgs/"+owner, nil, token, nil, &organization, http.StatusOK); err != nil {
				return domain.RepositoryInfo{}, err
			}
			if !strings.EqualFold(organization.Login, owner) {
				return domain.RepositoryInfo{}, errors.New("GitHub repository creation is limited to the authenticated user or an authorized organization")
			}
			path = "/orgs/" + owner + "/repos"
		}
	} else if c.AuthMode == "app" {
		jwt, jwtErr := appJWT(s, time.Now())
		if jwtErr != nil {
			return domain.RepositoryInfo{}, jwtErr
		}
		var installation struct {
			ID      int64 `json:"id"`
			Account struct {
				Login string `json:"login"`
				Type  string `json:"type"`
			} `json:"account"`
			Permissions         map[string]string `json:"permissions"`
			RepositorySelection string            `json:"repository_selection"`
		}
		if err = m.apiJSON(ctx, "verify App repository creator", http.MethodGet, "/app/installations/"+c.InstallationID, nil, jwt, nil, &installation, http.StatusOK); err != nil {
			return domain.RepositoryInfo{}, err
		}
		if strconv.FormatInt(installation.ID, 10) != strings.TrimLeft(c.InstallationID, "0") || installation.Account.Type != "Organization" || installation.RepositorySelection != "all" || installation.Permissions["administration"] != "write" || installation.Permissions["contents"] != "write" {
			return domain.RepositoryInfo{}, errors.New("GitHub App repository creation requires an organization installation with all-repository access and Administration/Contents write permissions; otherwise create the private repository yourself")
		}
		owner = installation.Account.Login
		if c.Repo != "" && !strings.EqualFold(strings.SplitN(c.Repo, "/", 2)[0], owner) {
			return domain.RepositoryInfo{}, errors.New("GitHub App installation does not own the configured repository owner")
		}
		path = "/orgs/" + owner + "/repos"
		token, err = m.installationToken(ctx, s, true)
		if err != nil {
			return domain.RepositoryInfo{}, err
		}
	} else {
		return domain.RepositoryInfo{}, errors.New("GitHub authentication is disconnected")
	}
	if !validRepo(owner + "/" + name) {
		return domain.RepositoryInfo{}, errors.New("GitHub returned an invalid repository owner")
	}
	// Explicit creation is the only operation allowed to create a repository.
	// No PATCH, visibility changes, or writes to an existing repository happen here.
	payload := struct {
		Name     string `json:"name"`
		Private  bool   `json:"private"`
		AutoInit bool   `json:"auto_init"`
	}{name, true, true}
	var created repositoryResponse
	if err = m.apiJSON(ctx, "create private repository", http.MethodPost, path, nil, token, payload, &created, http.StatusCreated); err != nil {
		return domain.RepositoryInfo{}, err
	}
	if !created.Private || !strings.EqualFold(created.FullName, owner+"/"+name) {
		return domain.RepositoryInfo{}, errors.New("GitHub did not confirm creation of the requested private repository")
	}
	s.config.Repo = created.FullName
	info, _, err := m.validateRepository(ctx, s)
	return info, err
}

func escapedPath(path string) string {
	parts := strings.Split(path, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func idString(id int64) string { return strconv.FormatInt(id, 10) }
