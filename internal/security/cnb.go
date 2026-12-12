package security

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"ni-sourcebucket/internal/domain"
)

const cnbAAD = "nsb:cnb-credentials:v1"

func (s *Service) loadCNB(ctx context.Context, tx *sql.Tx) (domain.CNBConfig, error) {
	var ciphertext []byte
	var err error
	if tx == nil {
		err = s.store.DB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key='cnb'").Scan(&ciphertext)
	} else {
		err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='cnb'").Scan(&ciphertext)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return domain.CNBConfig{AuthMode: "none"}, nil
	}
	if err != nil {
		return domain.CNBConfig{}, err
	}
	plain, err := Open(s.master, ciphertext, []byte(cnbAAD))
	if err != nil {
		return domain.CNBConfig{}, err
	}
	var value domain.CNBConfig
	if err := json.Unmarshal(plain, &value); err != nil {
		return domain.CNBConfig{}, ErrInvalid
	}
	return value, nil
}

// CNBCredentials is trusted startup/storage integration only, never an HTTP DTO.
func (s *Service) CNBCredentials(ctx context.Context) (domain.CNBConfig, error) {
	return s.loadCNB(ctx, nil)
}

func (s *Service) SetCNB(ctx context.Context, actor Actor, in domain.CNBConfig) error {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionSettingsManage, "", actor.ip, false); err != nil {
		return err
	}
	old, err := s.loadCNB(ctx, tx)
	if err != nil {
		return err
	}
	if in.AuthMode == "" {
		in.AuthMode = old.AuthMode
	}
	if in.AuthMode == "none" {
		in = domain.CNBConfig{AuthMode: "none"}
	} else {
		if in.Token == "" && old.AuthMode == in.AuthMode {
			in.Token = old.Token
		}
		if !validCNBCredentials(in) {
			return ErrInvalid
		}
	}
	plain, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ciphertext, err := Seal(s.master, plain, []byte(cnbAAD))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES('cnb',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, ciphertext, s.now().Unix()); err != nil {
		return err
	}
	if err := insertAudit(ctx, tx, actor.ID, "settings.cnb", "cnb", actor.ip, 200, s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func validCNBCredentials(in domain.CNBConfig) bool {
	if in.AuthMode != "pat" || len(in.Token) == 0 || len(in.Token) > 4096 || len(in.Repo) == 0 || len(in.Repo) > 256 || len(in.Branch) > 255 || strings.ContainsAny(in.Repo+in.Branch, "\r\n") {
		return false
	}
	for _, c := range in.Token {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}

func (s *Service) bootstrapSettings(ctx context.Context) error {
	if err := s.bootstrapLegacySettings(ctx); err != nil {
		return err
	}
	var exists int
	err := s.store.DB().QueryRowContext(ctx, "SELECT 1 FROM settings WHERE key='cnb'").Scan(&exists)
	if err == nil {
		_, err = s.loadCNB(ctx, nil)
		return err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	in := domain.CNBConfig{AuthMode: s.cfg.CNBAuthMode, Token: s.cfg.CNBToken, Repo: s.cfg.CNBRepo, Branch: s.cfg.CNBBranch}
	if in.AuthMode == "" || in.AuthMode == "none" {
		return nil
	}
	if !validCNBCredentials(in) {
		return ErrInvalid
	}
	plain, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ciphertext, err := Seal(s.master, plain, []byte(cnbAAD))
	if err != nil {
		return err
	}
	_, err = s.store.DB().ExecContext(ctx, "INSERT INTO settings(key,value,updated_at) VALUES('cnb',?,?) ON CONFLICT(key) DO NOTHING", ciphertext, s.now().Unix())
	return err
}
