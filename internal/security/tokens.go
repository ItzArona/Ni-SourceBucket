package security

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"

	"ni-sourcebucket/internal/domain"
)

// SQLite requires expires_at > created_at. Keep an unbounded deadline in
// storage and tokenPolicy for active counts and signed-link comparisons.
// Only the API uses zero for a token with no expiration.
const unboundedTokenExpiry int64 = 1<<63 - 1

type tokenPolicy struct {
	ID, UserID                       string
	Actions, ProjectIDs, IPAllowlist []string
	RateLimit                        int
	ExpiresAt                        int64
}

func (s *Service) lookupToken(ctx context.Context, tx *sql.Tx, hash [32]byte) (string, string, string, tokenPolicy, error) {
	var user User
	var p tokenPolicy
	var actions, projects, ips string
	err := tx.QueryRowContext(ctx, `SELECT u.id,u.username,u.role,c.id,c.actions_json,c.project_ids_json,c.ip_allowlist_json,c.rate_limit,c.expires_at
		FROM api_tokens c JOIN users u ON u.id=c.user_id WHERE c.secret_hash=? AND c.revoked=0 AND c.expires_at>? AND u.revoked=0`, hash[:], s.now().Unix()).Scan(&user.ID, &user.Username, &user.Role, &p.ID, &actions, &projects, &ips, &p.RateLimit, &p.ExpiresAt)
	if err != nil {
		return "", "", "", tokenPolicy{}, mapDBError(err)
	}
	p.UserID = user.ID
	if json.Unmarshal([]byte(actions), &p.Actions) != nil || json.Unmarshal([]byte(projects), &p.ProjectIDs) != nil || json.Unmarshal([]byte(ips), &p.IPAllowlist) != nil {
		return "", "", "", tokenPolicy{}, ErrForbidden
	}
	return user.ID, user.Username, user.Role, p, nil
}

func (s *Service) validateActor(ctx context.Context, tx *sql.Tx, actor Actor) (User, tokenPolicy, error) {
	if actor.service != s || actor.IsAPIKey != (actor.source == AuthAPIKey) {
		return User{}, tokenPolicy{}, ErrUnauthorized
	}
	var user User
	var policy tokenPolicy
	if actor.source == AuthSession {
		var sessionID string
		err := tx.QueryRowContext(ctx, `SELECT u.id,u.username,u.display_name,u.avatar,u.role,c.id FROM sessions c JOIN users u ON u.id=c.user_id
			WHERE c.secret_hash=? AND c.revoked=0 AND c.expires_at>? AND u.revoked=0`, actor.credential[:], s.now().Unix()).Scan(&user.ID, &user.Username, &user.DisplayName, &user.Avatar, &user.Role, &sessionID)
		if err != nil || sessionID != actor.SessionID {
			if err == nil {
				err = ErrUnauthorized
			}
			return User{}, tokenPolicy{}, mapDBError(err)
		}
	} else if actor.source == AuthAPIKey {
		var err error
		user.ID, user.Username, user.Role, policy, err = s.lookupToken(ctx, tx, actor.credential)
		if err != nil {
			return User{}, tokenPolicy{}, err
		}
	} else {
		return User{}, tokenPolicy{}, ErrUnauthorized
	}
	if user.ID != actor.ID || user.Role != actor.Role || user.Username != actor.Username {
		return User{}, tokenPolicy{}, ErrUnauthorized
	}
	return user, policy, nil
}

func contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func validAction(action string) bool {
	switch action {
	case ActionProjectsRead, ActionProjectsWrite, ActionProjectsDelete,
		ActionVersionsRead, ActionVersionsWrite, ActionVersionsDelete,
		ActionDownload, ActionLinksRead, ActionLinksWrite,
		ActionTokensManage, ActionSettingsManage, ActionAuditRead:
		return true
	}
	return false
}

func (s *Service) authorizeTx(ctx context.Context, tx *sql.Tx, actor Actor, action, projectID, ip string, count bool) error {
	if !validAction(action) {
		return ErrForbidden
	}
	user, policy, err := s.validateActor(ctx, tx, actor)
	if err != nil {
		return err
	}
	if actor.source == AuthSession {
		if user.Role == "admin" {
			return nil
		}
		if action == ActionTokensManage || action == ActionSettingsManage || action == ActionAuditRead {
			return ErrForbidden
		}
		var owner string
		if projectID == "" || tx.QueryRowContext(ctx, "SELECT owner_id FROM projects WHERE id=?", projectID).Scan(&owner) != nil || owner != user.ID {
			return ErrForbidden
		}
		return nil
	}
	if action == ActionTokensManage || action == ActionSettingsManage || action == ActionAuditRead || !contains(policy.Actions, action) {
		return ErrForbidden
	}
	if !matchesIP(policy.IPAllowlist, ip) {
		return ErrForbidden
	}
	if projectID == "" {
		// Collection operations can only list a filtered whitelist or create new
		// projects with an explicit wildcard. Empty scope never means all projects.
		if action == ActionProjectsRead {
			if len(policy.ProjectIDs) == 0 {
				return ErrForbidden
			}
		} else if !contains(policy.ProjectIDs, "*") {
			return ErrForbidden
		}
	} else if !contains(policy.ProjectIDs, "*") && !contains(policy.ProjectIDs, projectID) {
		return ErrForbidden
	}
	// Rate is charged by Authenticate exactly once per request.
	return nil
}

func (s *Service) takeTokenRate(ctx context.Context, tx *sql.Tx, p tokenPolicy) error {
	window := s.now().Unix() / 60
	result, err := tx.ExecContext(ctx, `INSERT INTO rate_buckets(token_id,window_start,uses) VALUES(?,?,1)
		ON CONFLICT(token_id) DO UPDATE SET window_start=excluded.window_start,
		uses=CASE WHEN rate_buckets.window_start=excluded.window_start THEN rate_buckets.uses+1 ELSE 1 END
		WHERE rate_buckets.window_start<>excluded.window_start OR rate_buckets.uses<?`, p.ID, window, p.RateLimit)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrRateLimited
	}
	_, err = tx.ExecContext(ctx, "UPDATE api_tokens SET last_used_at=? WHERE id=?", s.now().Unix(), p.ID)
	return err
}

func (s *Service) Authorize(ctx context.Context, actor Actor, action, projectID, ip string) error {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, action, projectID, ip, true); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) ListTokens(ctx context.Context, actor Actor) ([]domain.Token, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionTokensManage, "", actor.ip, false); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,name,actions_json,project_ids_json,ip_allowlist_json,rate_limit,expires_at,created_at,last_used_at,revoked FROM api_tokens WHERE user_id=? ORDER BY created_at DESC,id`, actor.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Token{}
	for rows.Next() {
		token, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, token)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(...any) error }

func scanToken(row scanner) (domain.Token, error) {
	var t domain.Token
	var actions, projects, ips string
	err := row.Scan(&t.ID, &t.Name, &actions, &projects, &ips, &t.RateLimit, &t.ExpiresAt, &t.CreatedAt, &t.LastUsedAt, &t.Revoked)
	if err != nil {
		return t, err
	}
	if t.ExpiresAt == unboundedTokenExpiry {
		t.ExpiresAt = 0
	}
	t.Prefix = "nsb_key_"
	if err := json.Unmarshal([]byte(actions), &t.Actions); err != nil {
		return t, err
	}
	if err := json.Unmarshal([]byte(projects), &t.ProjectIDs); err != nil {
		return t, err
	}
	err = json.Unmarshal([]byte(ips), &t.IPAllowlist)
	return t, err
}

func (s *Service) CreateToken(ctx context.Context, actor Actor, in TokenInput) (domain.Token, string, error) {
	in.Name = strings.TrimSpace(in.Name)
	if len(in.Name) < 1 || len(in.Name) > 128 || len(in.Actions) < 1 || len(in.Actions) > 32 || len(in.ProjectIDs) > 1024 || len(in.IPAllowlist) > 128 || in.RateLimit < 1 || in.RateLimit > 1000000 {
		return domain.Token{}, "", ErrInvalid
	}
	for _, action := range in.Actions {
		if !validAction(action) || action == ActionTokensManage || action == ActionSettingsManage || action == ActionAuditRead {
			return domain.Token{}, "", fmt.Errorf("%w: unsupported token action", ErrInvalid)
		}
	}
	for _, rule := range in.IPAllowlist {
		if prefix, err := netip.ParsePrefix(rule); err == nil {
			if prefix.Addr().Zone() != "" {
				return domain.Token{}, "", ErrInvalid
			}
		} else if address, err := netip.ParseAddr(rule); err != nil || address.Zone() != "" {
			return domain.Token{}, "", ErrInvalid
		}
	}
	// Ensure nil slices have array JSON, not null, in constrained columns.
	if in.ProjectIDs == nil {
		in.ProjectIDs = []string{}
	}
	if in.IPAllowlist == nil {
		in.IPAllowlist = []string{}
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Token{}, "", err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionTokensManage, "", actor.ip, false); err != nil {
		return domain.Token{}, "", err
	}
	for _, project := range in.ProjectIDs {
		if project == "*" {
			if len(in.ProjectIDs) != 1 {
				return domain.Token{}, "", ErrInvalid
			}
			continue
		}
		var found int
		if tx.QueryRowContext(ctx, "SELECT 1 FROM projects WHERE id=?", project).Scan(&found) != nil {
			return domain.Token{}, "", fmt.Errorf("%w: project does not exist", ErrInvalid)
		}
	}
	now := s.now().Unix()
	deadline := in.ExpiresAt
	if deadline == 0 {
		deadline = unboundedTokenExpiry
	} else if deadline <= now || deadline == unboundedTokenExpiry {
		return domain.Token{}, "", ErrInvalid
	}
	var existing int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM api_tokens WHERE user_id=? AND revoked=0 AND expires_at>?", actor.ID, now).Scan(&existing); err != nil {
		return domain.Token{}, "", err
	}
	if existing >= 1000 {
		return domain.Token{}, "", fmt.Errorf("%w: too many active tokens", ErrInvalid)
	}
	id, err := newID("tok_")
	if err != nil {
		return domain.Token{}, "", err
	}
	raw, hash, err := secretWithPrefix("nsb_key_")
	if err != nil {
		return domain.Token{}, "", err
	}
	actions, _ := json.Marshal(in.Actions)
	projects, _ := json.Marshal(in.ProjectIDs)
	ips, _ := json.Marshal(in.IPAllowlist)
	token := domain.Token{ID: id, Name: in.Name, Prefix: "nsb_key_", Actions: in.Actions, ProjectIDs: in.ProjectIDs, IPAllowlist: in.IPAllowlist, RateLimit: in.RateLimit, ExpiresAt: in.ExpiresAt, CreatedAt: now}
	_, err = tx.ExecContext(ctx, `INSERT INTO api_tokens(id,secret_hash,user_id,name,actions_json,project_ids_json,ip_allowlist_json,rate_limit,expires_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, hash[:], actor.ID, in.Name, string(actions), string(projects), string(ips), in.RateLimit, deadline, token.CreatedAt)
	if err != nil {
		return domain.Token{}, "", mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "token.create", id, actor.ip, 201, now); err != nil {
		return domain.Token{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return domain.Token{}, "", err
	}
	return token, raw, nil
}

func (s *Service) RevokeToken(ctx context.Context, actor Actor, id string) error {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionTokensManage, "", actor.ip, false); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE api_tokens SET revoked=1 WHERE id=? AND user_id=?", id, actor.ID)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM rate_buckets WHERE token_id=?", id); err != nil {
		return err
	}
	if err := insertAudit(ctx, tx, actor.ID, "token.revoke", id, actor.ip, 200, s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}
