package security

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
)

const githubAAD = "nsb:github-credentials:v1"

func (s *Service) GetRuntime(ctx context.Context, actor Actor) (config.Runtime, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return config.Runtime{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionSettingsManage, "", actor.ip, false); err != nil {
		return config.Runtime{}, err
	}
	var encoded []byte
	err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='runtime'").Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return s.cfg.Runtime(), nil
	}
	if err != nil {
		return config.Runtime{}, err
	}
	var out config.Runtime
	if err := json.Unmarshal(encoded, &out); err != nil {
		return config.Runtime{}, err
	}
	if err := config.ValidateRuntime(out); err != nil {
		return config.Runtime{}, ErrInvalid
	}
	return out, nil
}

func (s *Service) UpdateRuntime(ctx context.Context, actor Actor, in config.Runtime) error {
	if err := config.ValidateRuntime(in); err != nil {
		return fmt.Errorf("%w: invalid runtime settings", ErrInvalid)
	}
	in.PublicURL = strings.TrimRight(in.PublicURL, "/")
	in.TrustedProxies = append([]string{}, in.TrustedProxies...)
	encoded, err := json.Marshal(in)
	if err != nil {
		return err
	}
	// Commit order must also be the order of publication to the active snapshot.
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionSettingsManage, "", actor.ip, false); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES('runtime',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, encoded, s.now().Unix()); err != nil {
		return err
	}
	if err := insertAudit(ctx, tx, actor.ID, "settings.runtime", "runtime", actor.ip, 200, s.now().Unix()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.cfg.ApplyRuntime(in)
	return nil
}

func (s *Service) loadGitHub(ctx context.Context, tx *sql.Tx) (domain.GitHubConfig, error) {
	var ciphertext []byte
	var err error
	if tx != nil {
		err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='github'").Scan(&ciphertext)
	} else {
		err = s.store.DB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key='github'").Scan(&ciphertext)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return domain.GitHubConfig{AuthMode: "none"}, nil
	}
	if err != nil {
		return domain.GitHubConfig{}, err
	}
	plain, err := Open(s.master, ciphertext, []byte(githubAAD))
	if err != nil {
		return domain.GitHubConfig{}, err
	}
	var out domain.GitHubConfig
	if err := json.Unmarshal(plain, &out); err != nil {
		return domain.GitHubConfig{}, ErrInvalid
	}
	return out, nil
}

// GitHubCredentials is for trusted storage/startup integration only. Its result
// must never be serialized into a business API or inserted into an audit record.
func (s *Service) GitHubCredentials(ctx context.Context) (domain.GitHubConfig, error) {
	return s.loadGitHub(ctx, nil)
}

func (s *Service) GetGitHub(ctx context.Context, actor Actor) (domain.GitHubConfig, error) {
	status, err := s.GitHubStatus(ctx, actor)
	return status.GitHubConfig, err
}

func (s *Service) GitHubStatus(ctx context.Context, actor Actor) (GitHubStatus, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return GitHubStatus{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionSettingsManage, "", actor.ip, false); err != nil {
		return GitHubStatus{}, err
	}
	cfg, err := s.loadGitHub(ctx, tx)
	if err != nil {
		return GitHubStatus{}, err
	}
	out := GitHubStatus{GitHubConfig: cfg, TokenConfigured: cfg.Token != "", PrivateKeyConfigured: cfg.PrivateKey != ""}
	out.Token = ""
	out.PrivateKey = ""
	return out, nil
}

// SetGitHub treats an empty credential field as "keep the existing secret".
// AuthMode="none" explicitly disconnects and erases every persisted credential.
func (s *Service) SetGitHub(ctx context.Context, actor Actor, in domain.GitHubConfig) error {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionSettingsManage, "", actor.ip, false); err != nil {
		return err
	}
	previous, err := s.loadGitHub(ctx, tx)
	if err != nil {
		return err
	}
	if in.AuthMode == "" {
		in.AuthMode = previous.AuthMode
	}
	if in.AuthMode == "none" {
		in = domain.GitHubConfig{AuthMode: "none"}
	} else {
		if in.Token == "" && previous.AuthMode == in.AuthMode {
			in.Token = previous.Token
		}
		if in.PrivateKey == "" && previous.AuthMode == in.AuthMode {
			in.PrivateKey = previous.PrivateKey
		}
		if err := validGitHubCredentials(in); err != nil {
			return err
		}
	}
	plain, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ciphertext, err := Seal(s.master, plain, []byte(githubAAD))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES('github',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, ciphertext, s.now().Unix()); err != nil {
		return err
	}
	if err := insertAudit(ctx, tx, actor.ID, "settings.github", "github", actor.ip, 200, s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func validGitHubCredentials(in domain.GitHubConfig) error {
	if in.AuthMode != "pat" && in.AuthMode != "app" {
		return fmt.Errorf("%w: unsupported GitHub authentication mode", ErrInvalid)
	}
	if len(in.Token) > 4096 || len(in.PrivateKey) > 128*1024 || len(in.Repo) > 256 || len(in.Branch) > 256 || strings.ContainsAny(in.Token, "\r\n") {
		return fmt.Errorf("%w: invalid GitHub credential format", ErrInvalid)
	}
	if in.AuthMode == "pat" {
		if in.Token == "" {
			return fmt.Errorf("%w: token is required", ErrInvalid)
		}
		for _, r := range in.Token {
			if r < 33 || r > 126 {
				return ErrInvalid
			}
		}
	}
	if in.AuthMode == "app" && (in.AppID == "" || in.InstallationID == "" || in.PrivateKey == "") {
		return fmt.Errorf("%w: App credentials are required", ErrInvalid)
	}
	return nil
}

func (s *Service) bootstrapLegacySettings(ctx context.Context) error {
	var encoded []byte
	err := s.store.DB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key='runtime'").Scan(&encoded)
	if err == nil {
		var r config.Runtime
		if err := json.Unmarshal(encoded, &r); err != nil {
			return err
		}
		if err := config.ValidateRuntime(r); err != nil {
			return ErrInvalid
		}
		s.cfg.ApplyRuntime(r)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var exists int
	err = s.store.DB().QueryRowContext(ctx, "SELECT 1 FROM settings WHERE key='github'").Scan(&exists)
	if err == nil {
		_, err = s.loadGitHub(ctx, nil)
		return err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	in := domain.GitHubConfig{AuthMode: s.cfg.GitHubAuthMode, Token: s.cfg.GitHubToken, Repo: s.cfg.GitHubRepo, Branch: s.cfg.GitHubBranch, AppID: s.cfg.GitHubAppID, InstallationID: s.cfg.GitHubInstallationID}
	if in.AuthMode == "" || in.AuthMode == "none" {
		return nil
	}
	if in.AuthMode == "app" {
		if s.cfg.GitHubAppPrivateKeyPath == "" {
			return ErrInvalid
		}
		file, err := os.Open(s.cfg.GitHubAppPrivateKeyPath)
		if err != nil {
			return fmt.Errorf("read GitHub App key file: %w", err)
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || info.Size() > 128*1024 {
			return ErrInvalid
		}
		key, err := os.ReadFile(s.cfg.GitHubAppPrivateKeyPath)
		if err != nil {
			return err
		}
		in.PrivateKey = string(key)
	}
	if err := validGitHubCredentials(in); err != nil {
		return err
	}
	plain, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ciphertext, err := Seal(s.master, plain, []byte(githubAAD))
	if err != nil {
		return err
	}
	_, err = s.store.DB().ExecContext(ctx, "INSERT INTO settings(key,value,updated_at) VALUES('github',?,?) ON CONFLICT(key) DO NOTHING", ciphertext, s.now().Unix())
	return err
}

func (s *Service) ListAudit(ctx context.Context, actor Actor, limit int) ([]domain.Audit, error) {
	if limit < 1 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionAuditRead, "", actor.ip, false); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,actor,action,resource,ip,status,created_at FROM audits ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Audit{}
	for rows.Next() {
		var entry domain.Audit
		if err := rows.Scan(&entry.ID, &entry.Actor, &entry.Action, &entry.Resource, &entry.IP, &entry.Status, &entry.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

func (s *Service) RecordAudit(ctx context.Context, entry domain.Audit) error {
	if len(entry.Actor) > 256 || len(entry.Action) > 128 || len(entry.Resource) > 512 || len(entry.IP) > 128 || strings.ContainsAny(entry.Resource, "?\r\n") {
		return ErrInvalid
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = s.now().Unix()
	}
	return insertAudit(ctx, s.store.DB(), entry.Actor, entry.Action, entry.Resource, entry.IP, entry.Status, entry.CreatedAt)
}
