package storage

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ni-sourcebucket/internal/domain"
)

const (
	contentsLimit  = int64(10 * 1024 * 1024)
	gistLimit      = int64(512 * 1024)
	requestTimeout = 2 * time.Minute
)

// Manager owns credentials and the local storage boundary. Network endpoints are
// deliberately unexported: configuration must not turn this proxy into an SSRF API.
type Manager struct {
	root      string
	rootErr   error
	masterKey []byte

	mu         sync.RWMutex
	config     domain.GitHubConfig
	cnbConfig  domain.CNBConfig
	privateKey *rsa.PrivateKey

	tokenMu    sync.Mutex
	tokenEpoch uint64
	tokens     map[string]cachedAppToken

	client        *http.Client
	baseURL       string
	uploadBaseURL string
	cnbBaseURL    string
	cnbGitURL     string
}

func New(root string, masterKey []byte) *Manager {
	m := &Manager{
		masterKey:     append([]byte(nil), masterKey...),
		config:        domain.GitHubConfig{AuthMode: "none"},
		cnbConfig:     domain.CNBConfig{AuthMode: "none"},
		cnbBaseURL:    "https://api.cnb.cool",
		cnbGitURL:     "https://cnb.cool",
		tokens:        make(map[string]cachedAppToken),
		baseURL:       "https://api.github.com",
		uploadBaseURL: "https://uploads.github.com",
		client: &http.Client{
			Timeout: requestTimeout,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 30 * time.Second,
				IdleConnTimeout:       90 * time.Second,
				MaxIdleConns:          100,
			},
		},
	}
	if root == "" {
		m.rootErr = errors.New("local storage root is required")
	} else if absolute, err := filepath.Abs(root); err != nil {
		m.rootErr = errors.New("local storage root is invalid")
	} else {
		m.root = filepath.Clean(absolute)
	}
	return m
}

func (m *Manager) SetGitHub(c domain.GitHubConfig) error {
	c, key, err := validateConfig(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.tokenMu.Lock()
	m.config, m.privateKey = c, key
	m.tokenEpoch++
	m.tokens = make(map[string]cachedAppToken)
	m.tokenMu.Unlock()
	m.mu.Unlock()
	return nil
}

// GitHub returns a value copy, including credentials. Redaction belongs to the API.
func (m *Manager) GitHub() domain.GitHubConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config
}

type githubSettings struct {
	config domain.GitHubConfig
	key    *rsa.PrivateKey
	epoch  uint64
}

func (m *Manager) githubSettings() githubSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.settingsForConfig(m.config, m.privateKey)
}

func (m *Manager) settingsForConfig(c domain.GitHubConfig, key *rsa.PrivateKey) githubSettings {
	m.tokenMu.Lock()
	defer m.tokenMu.Unlock()
	return githubSettings{config: c, key: key, epoch: m.tokenEpoch}
}

func (m *Manager) Put(ctx context.Context, backend, key, filename, sourcePath, projectID, version string) (domain.StoredObject, error) {
	if err := checkContext(ctx); err != nil {
		return domain.StoredObject{}, err
	}
	if backend != "local" && backend != "github_release" && backend != "github_contents" && backend != "github_gist" && backend != "cnb_repo" && backend != "cnb_release" {
		return domain.StoredObject{}, errors.New("unsupported storage backend")
	}
	if key == "" {
		var err error
		key, err = newUUID()
		if err != nil {
			return domain.StoredObject{}, err
		}
	}
	if !validUUID(key) {
		return domain.StoredObject{}, errors.New("storage key must be a canonical UUID")
	}
	if !validFilename(filename) {
		return domain.StoredObject{}, errors.New("invalid storage filename")
	}
	if (backend == "github_release" || backend == "github_contents" || backend == "cnb_repo" || backend == "cnb_release") && !validProjectID(projectID) {
		return domain.StoredObject{}, errors.New("invalid storage project ID")
	}
	if !utf8.ValidString(version) || len(version) > 200 || hasControl(version) {
		return domain.StoredObject{}, errors.New("invalid storage version")
	}
	f, size, err := openSource(sourcePath)
	if err != nil {
		return domain.StoredObject{}, err
	}
	defer f.Close()
	if backend == "local" {
		return m.putLocal(ctx, key, f, size)
	}
	if backend == "cnb_repo" || backend == "cnb_release" {
		return m.putCNB(ctx, backend, key, filename, projectID, version, f, size)
	}
	s := m.githubSettings()
	if backend == "github_gist" {
		return m.putGist(ctx, s, key, f, size)
	}
	if backend == "github_contents" && size > contentsLimit {
		return domain.StoredObject{}, errors.New("GitHub Contents objects must not exceed 10 MiB; use Releases instead")
	}
	info, token, err := m.validateRepository(ctx, s)
	if err != nil {
		return domain.StoredObject{}, err
	}
	branch := s.config.Branch
	if branch == "" {
		branch = info.DefaultBranch
	}
	if branch == "" {
		return domain.StoredObject{}, errors.New("GitHub repository is empty; initialize a branch before storing objects")
	}
	if backend == "github_release" {
		return m.putRelease(ctx, s, token, info.FullName, branch, key, filename, projectID, version, f, size)
	}
	return m.putContents(ctx, token, info.FullName, branch, key, filename, projectID, f, size)
}

func (m *Manager) Open(ctx context.Context, o domain.StoredObject) (io.ReadCloser, int64, error) {
	if err := checkContext(ctx); err != nil {
		return nil, 0, err
	}
	if err := validateObject(o); err != nil {
		return nil, 0, err
	}
	if o.Backend == "local" {
		return m.openLocal(ctx, o)
	}
	if o.Backend == "cnb_repo" || o.Backend == "cnb_release" {
		return m.openCNB(ctx, o)
	}
	s := m.githubSettings()
	if o.Backend == "github_gist" {
		return m.openGist(ctx, s, o)
	}
	s.config.Repo = o.Repo
	token, err := m.repositoryToken(ctx, s)
	if err != nil {
		return nil, 0, err
	}
	if o.Backend == "github_release" {
		return m.openRelease(ctx, token, o)
	}
	return m.openContents(ctx, token, o)
}

func (m *Manager) Delete(ctx context.Context, o domain.StoredObject) error {
	var result error
	for _, object := range o.Objects() {
		result = errors.Join(result, m.deleteObject(ctx, object))
	}
	return result
}

func (m *Manager) deleteObject(ctx context.Context, o domain.StoredObject) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := validateObject(o); err != nil {
		return err
	}
	if o.Backend == "local" {
		return m.deleteLocal(ctx, o)
	}
	if o.Backend == "cnb_repo" || o.Backend == "cnb_release" {
		return m.deleteCNB(ctx, o)
	}
	s := m.githubSettings()
	if o.Backend == "github_gist" {
		return m.deleteGist(ctx, s, o)
	}
	s.config.Repo = o.Repo
	token, err := m.repositoryToken(ctx, s)
	if err != nil {
		return err
	}
	if o.Backend == "github_release" {
		return m.deleteReleaseAsset(ctx, token, o)
	}
	return m.deleteContents(ctx, token, o)
}

func validateObject(o domain.StoredObject) error {
	if !validUUID(o.Key) || o.Size < 0 {
		return errors.New("invalid stored object")
	}
	switch o.Backend {
	case "local":
		if (o.Path != "" && o.Path != o.Key) || o.Encrypted {
			return errors.New("invalid local object path")
		}
	case "github_release":
		if !validRepo(o.Repo) || o.AssetID <= 0 || o.ReleaseID < 0 || o.Encrypted || (o.Path != "" && !validFilename(o.Path)) {
			return errors.New("invalid release object")
		}
	case "github_contents":
		parts := strings.Split(o.Path, "/")
		if !validRepo(o.Repo) || !validBranch(o.Branch) || len(parts) != 4 || parts[0] != "nsb" || !validProjectID(parts[1]) || parts[2] != o.Key || !validFilename(parts[3]) || !validSHA(o.SHA) || o.Encrypted || o.Size > contentsLimit {
			return errors.New("invalid Contents object")
		}
	case "github_gist":
		if !validGistID(o.GistID) || o.Path != gistFilename(o.Key) || !o.Encrypted || o.Size > gistLimit {
			return errors.New("invalid encrypted Gist object")
		}
	case "cnb_repo", "cnb_release":
		return validateCNBObject(o)
	default:
		return errors.New("unsupported storage backend")
	}
	return nil
}

func checkContext(ctx context.Context) error {
	if ctx == nil {
		return errors.New("storage context is required")
	}
	return ctx.Err()
}

func openSource(name string) (*os.File, int64, error) {
	before, err := os.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		return nil, 0, errors.New("storage source must be an accessible regular file, not a symlink")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, 0, errors.New("cannot open storage source")
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		f.Close()
		return nil, 0, errors.New("storage source changed while opening")
	}
	return f, after.Size(), nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func readSource(ctx context.Context, r io.Reader, size, limit int64) ([]byte, error) {
	if size > limit {
		return nil, errors.New("storage source exceeds the backend size limit")
	}
	b, err := io.ReadAll(io.LimitReader(contextReader{ctx: ctx, r: r}, limit+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot read storage source")
	}
	if int64(len(b)) != size || int64(len(b)) > limit {
		return nil, errors.New("storage source changed or exceeds the backend size limit")
	}
	return b, nil
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("cannot generate storage UUID")
	}
	b[6], b[8] = (b[6]&0x0f)|0x40, (b[8]&0x3f)|0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}

func validUUID(s string) bool {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	h := strings.ReplaceAll(s, "-", "")
	b, err := hex.DecodeString(h)
	return err == nil && len(b) == 16 && hex.EncodeToString(b) == h && b[6]>>4 >= 1 && b[6]>>4 <= 8 && b[8]&0xc0 == 0x80
}

func validFilename(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 240 || !utf8.ValidString(s) || hasControl(s) || strings.ContainsAny(s, "/\\:<>\"|?*") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") {
		return false
	}
	base := strings.ToUpper(strings.SplitN(s, ".", 2)[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || (len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9') {
		return false
	}
	return true
}

func validProjectID(s string) bool {
	if len(s) == 0 || len(s) > 100 {
		return false
	}
	for i := range s {
		c := s[i]
		if !asciiAlnum(c) && c != '-' && c != '_' {
			return false
		}
	}
	return asciiAlnum(s[0])
}

func asciiAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func hasControl(s string) bool {
	for _, c := range s {
		if c < 32 || c == 127 {
			return true
		}
	}
	return false
}
