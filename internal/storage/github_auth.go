package storage

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ni-sourcebucket/internal/domain"
)

func validateConfig(c domain.GitHubConfig) (domain.GitHubConfig, *rsa.PrivateKey, error) {
	if c.AuthMode == "" {
		c.AuthMode = "none"
	}
	if c.AuthMode == "none" {
		return c, nil, nil
	}
	if c.AuthMode != "pat" && c.AuthMode != "app" {
		return c, nil, errors.New("GitHub auth mode must be none, pat, or app")
	}
	if c.Repo != "" && !validRepo(c.Repo) {
		return c, nil, errors.New("GitHub repository must be owner/name, not a URL")
	}
	if c.Branch != "" && !validBranch(c.Branch) {
		return c, nil, errors.New("invalid GitHub branch")
	}
	if c.AuthMode == "pat" {
		if !validToken(c.Token) {
			return c, nil, errors.New("a valid GitHub personal access token is required")
		}
		return c, nil, nil
	}
	if !validNumericID(c.AppID) || !validNumericID(c.InstallationID) {
		return c, nil, errors.New("GitHub App ID and Installation ID must be positive decimal integers")
	}
	key, err := parsePrivateKey(c.PrivateKey)
	if err != nil {
		return c, nil, err
	}
	return c, key, nil
}

func parsePrivateKey(value string) (*rsa.PrivateKey, error) {
	if len(value) == 0 || len(value) > 64*1024 {
		return nil, errors.New("GitHub App RSA private key PEM is required")
	}
	block, rest := pem.Decode([]byte(value))
	if block == nil || len(strings.TrimSpace(string(rest))) != 0 || len(block.Headers) != 0 {
		return nil, errors.New("invalid GitHub App RSA private key PEM")
	}
	var key *rsa.PrivateKey
	var err error
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		var parsed any
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		key, _ = parsed.(*rsa.PrivateKey)
	default:
		return nil, errors.New("GitHub App key must be an unencrypted RSA private key")
	}
	if err != nil || key == nil || key.N.BitLen() < 2048 || key.N.BitLen() > 8192 || key.Validate() != nil {
		return nil, errors.New("invalid GitHub App RSA private key; use RSA 2048 bits or stronger")
	}
	key.Precompute()
	return key, nil
}

func validToken(token string) bool {
	if len(token) == 0 || len(token) > 4096 {
		return false
	}
	for i := range token {
		if token[i] < 33 || token[i] > 126 {
			return false
		}
	}
	return true
}

func validNumericID(s string) bool {
	if s == "" || len(s) > 19 {
		return false
	}
	for i := range s {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0
}

func validRepo(s string) bool {
	parts := strings.Split(s, "/")
	if len(parts) != 2 || len(parts[0]) == 0 || len(parts[0]) > 39 || len(parts[1]) == 0 || len(parts[1]) > 100 || !asciiAlnum(parts[0][0]) || !asciiAlnum(parts[0][len(parts[0])-1]) || parts[1] == "." || parts[1] == ".." {
		return false
	}
	for i := range parts[0] {
		if !asciiAlnum(parts[0][i]) && parts[0][i] != '-' {
			return false
		}
	}
	for i := range parts[1] {
		c := parts[1][i]
		if !asciiAlnum(c) && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

func validBranch(s string) bool {
	if s == "" || len(s) > 255 || s != strings.TrimSpace(s) || hasControl(s) || strings.ContainsAny(s, " ~^:?*[\\") || strings.Contains(s, "..") || strings.Contains(s, "@{") || s == "@" || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.HasSuffix(s, ".") {
		return false
	}
	for _, component := range strings.Split(s, "/") {
		if component == "" || strings.HasPrefix(component, ".") || strings.HasSuffix(component, ".lock") {
			return false
		}
	}
	return true
}

func validSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validGistID(s string) bool {
	if len(s) < 5 || len(s) > 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func appJWT(s githubSettings, now time.Time) (string, error) {
	if s.key == nil {
		return "", errors.New("GitHub App RSA private key is not configured")
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
		Expiry int64  `json:"exp"`
	}{s.config.AppID, now.Add(-60 * time.Second).Unix(), now.Add(9 * time.Minute).Unix()})
	if err != nil {
		return "", errors.New("cannot create GitHub App JWT")
	}
	unsigned := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", errors.New("cannot sign GitHub App JWT")
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

type cachedAppToken struct {
	token     string
	expiresAt time.Time
}

func tokenCacheKey(s githubSettings, scope string) string {
	// Credential hashes prevent accidental cache reuse after a key/config change.
	sum := sha256.Sum256([]byte(s.config.AppID + "\x00" + s.config.InstallationID + "\x00" + s.config.PrivateKey + "\x00" + scope))
	return hex.EncodeToString(sum[:])
}

func (m *Manager) repositoryToken(ctx context.Context, s githubSettings) (string, error) {
	switch s.config.AuthMode {
	case "pat":
		if !validToken(s.config.Token) {
			return "", errors.New("GitHub personal access token is not configured")
		}
		return s.config.Token, nil
	case "app":
		if !validRepo(s.config.Repo) {
			return "", errors.New("GitHub App access requires an explicitly selected owner/repository")
		}
		return m.installationToken(ctx, s, false)
	default:
		return "", errors.New("GitHub authentication is disconnected")
	}
}

func (m *Manager) installationToken(ctx context.Context, s githubSettings, createRepo bool) (string, error) {
	if err := checkContext(ctx); err != nil {
		return "", err
	}
	scope := strings.ToLower(s.config.Repo)
	if createRepo {
		scope = "create-repository"
	}
	cacheKey := tokenCacheKey(s, scope)
	m.tokenMu.Lock()
	cached, exists := m.tokens[cacheKey]
	epoch := m.tokenEpoch
	m.tokenMu.Unlock()
	if s.epoch != epoch {
		return "", errors.New("GitHub configuration changed during authentication; retry the operation")
	}
	if exists && time.Now().Before(cached.expiresAt.Add(-time.Minute)) {
		return cached.token, nil
	}
	jwt, err := appJWT(s, time.Now())
	if err != nil {
		return "", err
	}
	permissions := map[string]string{"contents": "write"}
	body := struct {
		Repositories []string          `json:"repositories,omitempty"`
		Permissions  map[string]string `json:"permissions"`
	}{Permissions: permissions}
	if createRepo {
		permissions["administration"] = "write"
	} else {
		if err = m.verifyRepositoryInstallation(ctx, jwt, s.config.InstallationID, s.config.Repo); err != nil {
			return "", err
		}
		body.Repositories = []string{strings.SplitN(s.config.Repo, "/", 2)[1]}
	}
	var response struct {
		Token        string            `json:"token"`
		ExpiresAt    time.Time         `json:"expires_at"`
		Permissions  map[string]string `json:"permissions"`
		Repositories []struct {
			ID       int64  `json:"id"`
			FullName string `json:"full_name"`
		} `json:"repositories"`
	}
	if err = m.apiJSON(ctx, "exchange installation token", http.MethodPost, "/app/installations/"+s.config.InstallationID+"/access_tokens", nil, jwt, body, &response, http.StatusCreated); err != nil {
		return "", err
	}
	if !validToken(response.Token) || response.Permissions["contents"] != "write" || !response.ExpiresAt.After(time.Now().Add(time.Minute)) {
		return "", errors.New("GitHub App token lacks Contents write permission or a valid expiry")
	}
	if createRepo && response.Permissions["administration"] != "write" {
		return "", errors.New("GitHub App repository creation requires Administration write permission")
	}
	if !createRepo && len(response.Repositories) != 0 {
		if len(response.Repositories) != 1 || response.Repositories[0].ID <= 0 || !strings.EqualFold(response.Repositories[0].FullName, s.config.Repo) {
			return "", errors.New("GitHub App token is not restricted to the selected repository")
		}
	}
	m.tokenMu.Lock()
	defer m.tokenMu.Unlock()
	if m.tokenEpoch != epoch {
		return "", errors.New("GitHub configuration changed during authentication; retry the operation")
	}
	m.tokens[cacheKey] = cachedAppToken{token: response.Token, expiresAt: response.ExpiresAt}
	return response.Token, nil
}

func (m *Manager) verifyRepositoryInstallation(ctx context.Context, jwt, installationID, repo string) error {
	var installation struct {
		ID      int64 `json:"id"`
		Account struct {
			Login string `json:"login"`
		} `json:"account"`
		Permissions map[string]string `json:"permissions"`
	}
	// Verify the exact repo's installation with the App JWT before requesting
	// a name-scoped Contents-write token. No all-repository token is issued here.
	if err := m.apiJSON(ctx, "verify repository installation", http.MethodGet, "/repos/"+repo+"/installation", nil, jwt, nil, &installation, http.StatusOK); err != nil {
		return err
	}
	owner := strings.SplitN(repo, "/", 2)[0]
	if strconv.FormatInt(installation.ID, 10) != strings.TrimLeft(installationID, "0") || !strings.EqualFold(owner, installation.Account.Login) || installation.Permissions["contents"] != "write" {
		return errors.New("GitHub App installation does not own the selected repository or lacks Contents write permission")
	}
	return nil
}

func gistToken(s githubSettings) (string, error) {
	if s.config.AuthMode == "app" {
		return "", errors.New("GitHub App installation tokens cannot write Gists; use a PAT with Gist permission")
	}
	if s.config.AuthMode != "pat" || !validToken(s.config.Token) {
		return "", errors.New("encrypted Secret Gists require a GitHub PAT with Gist permission")
	}
	return s.config.Token, nil
}
