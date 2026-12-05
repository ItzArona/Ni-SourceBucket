package security

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"ni-sourcebucket/internal/domain"
)

func (s *Service) ListSignedLinks(ctx context.Context, actor Actor, projectID, versionID string) ([]domain.SignedLink, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionLinksRead, projectID, actor.ip, false); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,version_id,project_id,created_by,expires_at,max_uses,uses,created_at,revoked FROM signed_links WHERE project_id=? AND (?='' OR version_id=?) AND created_by=? ORDER BY created_at DESC,id`, projectID, versionID, versionID, actor.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.SignedLink{}
	for rows.Next() {
		var link domain.SignedLink
		var revoked int
		if err := rows.Scan(&link.ID, &link.VersionID, &link.ProjectID, &link.CreatedBy, &link.ExpiresAt, &link.MaxUses, &link.Uses, &link.CreatedAt, &revoked); err != nil {
			return nil, err
		}
		link.Revoked = revoked != 0
		out = append(out, link)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) CreateSignedLink(ctx context.Context, actor Actor, projectID, versionID string, in SignedLinkInput) (domain.SignedLink, string, error) {
	now := s.now().Unix()
	if in.ExpiresAt <= now || in.ExpiresAt > now+int64((30*24*time.Hour)/time.Second) || in.MaxUses < 1 || in.MaxUses > 1000 {
		return domain.SignedLink{}, "", ErrInvalid
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.SignedLink{}, "", err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionLinksWrite, projectID, actor.ip, false); err != nil {
		return domain.SignedLink{}, "", err
	}
	if err := s.authorizeTx(ctx, tx, actor, ActionDownload, projectID, actor.ip, false); err != nil {
		return domain.SignedLink{}, "", err
	}
	var published int
	if err := tx.QueryRowContext(ctx, "SELECT published FROM versions WHERE id=? AND project_id=?", versionID, projectID).Scan(&published); err != nil {
		return domain.SignedLink{}, "", mapDBError(err)
	}
	if published != 1 {
		return domain.SignedLink{}, "", ErrForbidden
	}
	if actor.source == AuthAPIKey {
		var policy tokenPolicy
		_, _, _, policy, err = s.lookupToken(ctx, tx, actor.credential)
		if err != nil {
			return domain.SignedLink{}, "", err
		}
		if policy.ExpiresAt < in.ExpiresAt || !contains(policy.ProjectIDs, "*") && !contains(policy.ProjectIDs, projectID) {
			return domain.SignedLink{}, "", ErrForbidden
		}
	} else {
		var expiresAt int64
		if err := tx.QueryRowContext(ctx, "SELECT expires_at FROM sessions WHERE secret_hash=? AND revoked=0", actor.credential[:]).Scan(&expiresAt); err != nil {
			return domain.SignedLink{}, "", ErrUnauthorized
		}
		if in.ExpiresAt > expiresAt {
			return domain.SignedLink{}, "", ErrForbidden
		}
	}
	id, err := newID("lnk_")
	if err != nil {
		return domain.SignedLink{}, "", err
	}
	secret, _, err := NewSecret()
	if err != nil {
		return domain.SignedLink{}, "", err
	}
	secretHash := HashSecret(secret)
	link := domain.SignedLink{ID: id, VersionID: versionID, ProjectID: projectID, CreatedBy: actor.ID, ExpiresAt: in.ExpiresAt, MaxUses: in.MaxUses, CreatedAt: now}
	_, err = tx.ExecContext(ctx, `INSERT INTO signed_links(id,secret_hash,version_id,project_id,created_by,creator_secret_hash,creator_is_api,expires_at,max_uses,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, secretHash[:], versionID, projectID, actor.ID, actor.credential[:], actor.source == AuthAPIKey, in.ExpiresAt, in.MaxUses, now)
	if err != nil {
		return domain.SignedLink{}, "", mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "link.create", id, actor.ip, 201, now); err != nil {
		return domain.SignedLink{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return domain.SignedLink{}, "", err
	}
	return link, signLink(s.signing, id, secret), nil
}

// ResolveSignedLink consumes a use with one conditional update in the same
// transaction that validates the signed capability and its creator's live scope.
func (s *Service) ResolveSignedLink(ctx context.Context, raw, ip string) (domain.Version, error) {
	id, secretHash, err := verifyLink(s.signing, raw)
	if err != nil {
		return domain.Version{}, err
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Version{}, err
	}
	defer tx.Rollback()
	var link domain.SignedLink
	var creatorHash []byte
	var creatorIsAPI int
	var revoked int
	err = tx.QueryRowContext(ctx, `SELECT version_id,project_id,created_by,creator_secret_hash,creator_is_api,expires_at,max_uses,uses,created_at,revoked FROM signed_links WHERE id=? AND secret_hash=?`, id, secretHash[:]).Scan(&link.VersionID, &link.ProjectID, &link.CreatedBy, &creatorHash, &creatorIsAPI, &link.ExpiresAt, &link.MaxUses, &link.Uses, &link.CreatedAt, &revoked)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Version{}, ErrUnauthorized
		}
		return domain.Version{}, err
	}
	if revoked != 0 || link.ExpiresAt <= s.now().Unix() || link.Uses >= link.MaxUses {
		return domain.Version{}, ErrUnauthorized
	}
	if len(creatorHash) != 32 {
		return domain.Version{}, ErrUnauthorized
	}
	var ch [32]byte
	copy(ch[:], creatorHash)
	creator := Actor{service: s, credential: ch, ID: link.CreatedBy, source: AuthSession, ip: ip}
	if creatorIsAPI != 0 {
		creator.source = AuthAPIKey
		creator.IsAPIKey = true
	}
	var user User
	var policy tokenPolicy
	if creatorIsAPI != 0 {
		user.ID, user.Username, user.Role, policy, err = s.lookupToken(ctx, tx, ch)
	} else {
		var sessionExpiry int64
		err = tx.QueryRowContext(ctx, "SELECT u.id,u.username,u.role,c.id,c.expires_at FROM sessions c JOIN users u ON u.id=c.user_id WHERE c.secret_hash=? AND c.revoked=0 AND c.expires_at>? AND u.revoked=0", ch[:], s.now().Unix()).Scan(&user.ID, &user.Username, &user.Role, &creator.SessionID, &sessionExpiry)
		if err == nil && sessionExpiry < link.ExpiresAt {
			return domain.Version{}, ErrUnauthorized
		}
	}
	if err != nil || user.ID != link.CreatedBy {
		return domain.Version{}, ErrUnauthorized
	}
	if creatorIsAPI != 0 {
		if !contains(policy.Actions, ActionDownload) || !contains(policy.Actions, ActionLinksWrite) || !matchesIP(policy.IPAllowlist, ip) || !contains(policy.ProjectIDs, "*") && !contains(policy.ProjectIDs, link.ProjectID) || policy.ExpiresAt < link.ExpiresAt {
			return domain.Version{}, ErrUnauthorized
		}
		if err := s.takeTokenRate(ctx, tx, policy); err != nil {
			return domain.Version{}, err
		}
	} else if user.Role != "admin" {
		var owner string
		if tx.QueryRowContext(ctx, "SELECT owner_id FROM projects WHERE id=?", link.ProjectID).Scan(&owner) != nil || owner != link.CreatedBy {
			return domain.Version{}, ErrUnauthorized
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE signed_links SET uses=uses+1 WHERE id=? AND secret_hash=? AND revoked=0 AND expires_at>? AND uses<max_uses`, id, secretHash[:], s.now().Unix())
	if err != nil {
		return domain.Version{}, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return domain.Version{}, err
	}
	if n != 1 {
		return domain.Version{}, ErrUnauthorized
	}
	v, err := s.store.Repository(tx).GetVersion(ctx, link.VersionID)
	if err != nil || v.ProjectID != link.ProjectID {
		return domain.Version{}, ErrUnauthorized
	}
	if err := s.store.Repository(tx).RecordDownload(ctx, v.ID); err != nil {
		return domain.Version{}, err
	}
	if err := insertAudit(ctx, tx, "signed-link", "link.consume", id, ip, 200, s.now().Unix()); err != nil {
		return domain.Version{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Version{}, err
	}
	return v, nil
}

func (s *Service) RevokeSignedLink(ctx context.Context, actor Actor, id string) error {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var projectID string
	var creator string
	var creatorHash []byte
	var creatorAPI int
	if err := tx.QueryRowContext(ctx, "SELECT project_id,created_by,creator_secret_hash,creator_is_api FROM signed_links WHERE id=?", id).Scan(&projectID, &creator, &creatorHash, &creatorAPI); err != nil {
		return mapDBError(err)
	}
	if creator != actor.ID || actor.service != s || len(creatorHash) != 32 || !equalBytes(creatorHash, actor.credential[:]) || (creatorAPI != 0) != (actor.source == AuthAPIKey) {
		return ErrForbidden
	}
	if err := s.authorizeTx(ctx, tx, actor, ActionLinksWrite, projectID, actor.ip, false); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE signed_links SET revoked=1 WHERE id=? AND created_by=? AND creator_secret_hash=? AND creator_is_api=?", id, actor.ID, actor.credential[:], creatorAPI)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrNotFound
	}
	if err := insertAudit(ctx, tx, actor.ID, "link.revoke", id, actor.ip, 200, s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
