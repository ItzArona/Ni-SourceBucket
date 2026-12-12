package security

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/database"
	"ni-sourcebucket/internal/media"

	"golang.org/x/crypto/bcrypt"
)

// Service is the authenticated business boundary. Its Actor values bind to
// hashed credentials, which are checked again for every sensitive operation.
type Service struct {
	store          *database.Store
	cfg            *config.Config
	master         []byte
	signing        []byte
	dummyHash      string
	now            func() time.Time
	runtimeMu      sync.Mutex
	adminRecovered bool
}

func (s *Service) AdminRecovered() bool {
	return s != nil && s.adminRecovered
}

func New(db *database.Store, cfg *config.Config) (*Service, error) {
	if db == nil || db.DB() == nil || cfg == nil || len(cfg.MasterKey) != 32 || len(cfg.SigningSecret) != 32 {
		return nil, fmt.Errorf("%w: database and 32-byte master/signing keys are required", ErrInvalid)
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("unknown-user-dummy-password"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	s := &Service{store: db, cfg: cfg, master: append([]byte(nil), cfg.MasterKey...), signing: append([]byte(nil), cfg.SigningSecret...), dummyHash: string(dummy), now: time.Now}
	if (cfg.InitAdminUser == "") != (cfg.InitAdminPass == "") {
		return nil, fmt.Errorf("%w: both preset admin fields are required", ErrInvalid)
	}
	if err := s.bootstrapSettings(context.Background()); err != nil {
		return nil, err
	}
	if cfg.InitAdminUser != "" {
		status, err := s.BootstrapStatus(context.Background())
		if err != nil {
			return nil, err
		}
		if !status.Complete {
			_, _, err = s.createAdmin(context.Background(), cfg.InitAdminUser, cfg.InitAdminPass, "", false)
			if err != nil && !errors.Is(err, ErrConflict) {
				return nil, err
			}
		}
	}
	if cfg.ResetAdminUser != "" && cfg.ResetAdminPass == "" {
		return nil, fmt.Errorf("%w: NSB_RESET_ADMIN_PASS is required when NSB_RESET_ADMIN_USER is set", ErrInvalid)
	}
	if cfg.ResetAdminPass != "" {
		if err := s.applyAdminReset(context.Background(), cfg.ResetAdminUser, cfg.ResetAdminPass); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Service) applyAdminReset(ctx context.Context, newUsername, newPassword string) error {
	newUsername = strings.TrimSpace(newUsername)
	if newUsername != "" && !validUsername(newUsername) {
		return fmt.Errorf("%w: invalid NSB_RESET_ADMIN_USER", ErrInvalid)
	}
	passwordHash, err := HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("invalid NSB_RESET_ADMIN_PASS: %w", err)
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var adminID, currentUsername string
	err = tx.QueryRowContext(ctx, "SELECT id, username FROM users WHERE role='admin'").Scan(&adminID, &currentUsername)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	targetUsername := currentUsername
	if newUsername != "" {
		targetUsername = newUsername
	}
	if _, err := tx.ExecContext(ctx, "UPDATE users SET username=?, password_hash=?, revoked=0 WHERE id=?", targetUsername, passwordHash, adminID); err != nil {
		return mapDBError(err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sessions SET revoked=1 WHERE user_id=?", adminID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE signed_links SET revoked=1 WHERE created_by=? AND creator_is_api=0", adminID); err != nil {
		return err
	}
	if err := insertAudit(ctx, tx, adminID, "admin.recovery", "env_reset", "", 200, s.now().Unix()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.adminRecovered = true
	return nil
}

func (s *Service) BootstrapStatus(ctx context.Context) (BootstrapStatus, error) {
	var count int
	err := s.store.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE role='admin'").Scan(&count)
	return BootstrapStatus{Complete: count != 0, SetupRequired: count == 0}, err
}

func (s *Service) Bootstrap(ctx context.Context, in BootstrapInput, ip string) (User, string, error) {
	if len(s.cfg.SetupToken) < 20 || len(in.SetupToken) > 4096 || !constantSecretEqual(s.cfg.SetupToken, in.SetupToken) {
		return User{}, "", ErrUnauthorized
	}
	return s.createAdmin(ctx, in.Username, in.Password, ip, true)
}

func (s *Service) createAdmin(ctx context.Context, username, password, ip string, withSession bool) (User, string, error) {
	username = strings.TrimSpace(username)
	if !validUsername(username) {
		return User{}, "", fmt.Errorf("%w: invalid username", ErrInvalid)
	}
	passwordHash, err := HashPassword(password)
	if err != nil {
		return User{}, "", err
	}
	id, err := newID("usr_")
	if err != nil {
		return User{}, "", err
	}
	user := User{ID: id, Username: username, Role: "admin"}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return User{}, "", err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,role,admin_slot,created_at)
		SELECT ?,?,?, 'admin',1,? WHERE NOT EXISTS (SELECT 1 FROM users WHERE role='admin')`, id, username, passwordHash, s.now().Unix())
	if err != nil {
		return User{}, "", mapDBError(err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return User{}, "", err
	}
	if rows != 1 {
		return User{}, "", ErrConflict
	}
	var raw string
	if withSession {
		raw, err = s.issueSession(ctx, tx, user.ID, ip, "")
		if err != nil {
			return User{}, "", err
		}
	}
	if err := insertAudit(ctx, tx, user.ID, "setup", "admin", ip, 201, s.now().Unix()); err != nil {
		return User{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return User{}, "", err
	}
	return user, raw, nil
}

func validUsername(value string) bool {
	if len(value) < 1 || len(value) > 64 || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == '@') {
			return false
		}
	}
	return true
}

func (s *Service) Login(ctx context.Context, username, password, ip, userAgent string) (User, string, error) {
	var user User
	var hash string
	err := s.store.DB().QueryRowContext(ctx, "SELECT id,username,display_name,avatar,role,password_hash FROM users WHERE username=? COLLATE NOCASE AND revoked=0", strings.TrimSpace(username)).Scan(&user.ID, &user.Username, &user.DisplayName, &user.Avatar, &user.Role, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		_ = VerifyPassword(s.dummyHash, password)
		return User{}, "", ErrUnauthorized
	}
	if err != nil {
		return User{}, "", err
	}
	if !VerifyPassword(hash, password) {
		return User{}, "", ErrUnauthorized
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return User{}, "", err
	}
	defer tx.Rollback()
	raw, err := s.issueSession(ctx, tx, user.ID, ip, userAgent)
	if err != nil {
		return User{}, "", err
	}
	if err := insertAudit(ctx, tx, user.ID, "login", "session", ip, 200, s.now().Unix()); err != nil {
		return User{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return User{}, "", err
	}
	return user, raw, nil
}

func (s *Service) issueSession(ctx context.Context, tx *sql.Tx, userID, ip, userAgent string) (string, error) {
	raw, hash, err := secretWithPrefix("nsb_session_")
	if err != nil {
		return "", err
	}
	id, err := newID("ses_")
	if err != nil {
		return "", err
	}
	now := s.now().Unix()
	if len(userAgent) > 512 {
		userAgent = userAgent[:512]
	}
	// Retain only a bounded number of live sessions for this single-user platform.
	_, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=? AND (revoked=1 OR expires_at<=? OR id IN
		(SELECT id FROM sessions WHERE user_id=? ORDER BY created_at DESC,id DESC LIMIT -1 OFFSET 99))`, userID, now, userID)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO sessions(id,secret_hash,user_id,created_at,expires_at,last_used_at,ip,user_agent) VALUES(?,?,?,?,?,?,?,?)`, id, hash[:], userID, now, now+int64(SessionTTL/time.Second), now, ip, userAgent)
	return raw, err
}

func (s *Service) Authenticate(ctx context.Context, credential string, source AuthSource, ip string) (Actor, error) {
	if len(credential) < 32 || len(credential) > 256 || (source != AuthSession && source != AuthAPIKey) {
		return Actor{}, ErrUnauthorized
	}
	if source == AuthSession && !strings.HasPrefix(credential, "nsb_session_") || source == AuthAPIKey && !strings.HasPrefix(credential, "nsb_key_") {
		return Actor{}, ErrUnauthorized
	}
	hash := HashSecret(credential)
	actor := Actor{service: s, credential: hash, source: source, ip: ip, IsAPIKey: source == AuthAPIKey}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return Actor{}, err
	}
	defer tx.Rollback()
	if source == AuthSession {
		err = tx.QueryRowContext(ctx, `SELECT u.id,u.username,u.display_name,u.avatar,u.role,c.id FROM sessions c JOIN users u ON u.id=c.user_id
			WHERE c.secret_hash=? AND c.revoked=0 AND c.expires_at>? AND u.revoked=0`, hash[:], s.now().Unix()).Scan(&actor.ID, &actor.Username, &actor.DisplayName, &actor.Avatar, &actor.Role, &actor.SessionID)
	} else {
		var policy tokenPolicy
		actor.ID, actor.Username, actor.Role, policy, err = s.lookupToken(ctx, tx, hash)
		if err == nil && !matchesIP(policy.IPAllowlist, ip) {
			err = ErrForbidden
		}
		if err == nil {
			err = s.takeTokenRate(ctx, tx, policy)
		}
	}
	if err != nil {
		return Actor{}, mapDBError(err)
	}
	if err := tx.Commit(); err != nil {
		return Actor{}, err
	}
	return actor, nil
}

func (s *Service) Me(ctx context.Context, actor Actor) (User, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	user, _, err := s.validateActor(ctx, tx, actor)
	return user, err
}

func (s *Service) UpdateProfile(ctx context.Context, actor Actor, in ProfileInput) (User, error) {
	if actor.source != AuthSession {
		return User{}, ErrForbidden
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	user, _, err := s.validateActor(ctx, tx, actor)
	if err != nil {
		return User{}, err
	}
	if in.DisplayName != nil {
		name := strings.TrimSpace(*in.DisplayName)
		if !validDisplayName(name) {
			return User{}, fmt.Errorf("%w: invalid display_name", ErrInvalid)
		}
		user.DisplayName = name
	}
	if in.Avatar != nil {
		if !validAvatar(*in.Avatar) {
			return User{}, fmt.Errorf("%w: invalid avatar", ErrInvalid)
		}
		user.Avatar = *in.Avatar
	}
	if _, err := tx.ExecContext(ctx, "UPDATE users SET display_name=?, avatar=? WHERE id=?", user.DisplayName, user.Avatar, user.ID); err != nil {
		return User{}, mapDBError(err)
	}
	if err := insertAudit(ctx, tx, user.ID, "profile.update", user.ID, actor.ip, 200, s.now().Unix()); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

func validDisplayName(value string) bool {
	if len(value) > 128 || utf8.RuneCountInString(value) > 64 || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

func validAvatar(value string) bool {
	if value == "" {
		return true
	}
	_, _, ok := media.DecodeDataURL(value)
	return ok
}

func (s *Service) Logout(ctx context.Context, actor Actor, credential string) error {
	if actor.service != s || actor.source != AuthSession || !constantHashEqual(actor.credential, HashSecret(credential)) {
		return ErrUnauthorized
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, _, err := s.validateActor(ctx, tx, actor); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sessions SET revoked=1 WHERE secret_hash=? AND user_id=?", actor.credential[:], actor.ID); err != nil {
		return err
	}
	if err := insertAudit(ctx, tx, actor.ID, "logout", actor.SessionID, actor.ip, 200, s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func constantHashEqual(a, b [32]byte) bool { return equalBytes(a[:], b[:]) }

type queryExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func insertAudit(ctx context.Context, db queryExecutor, actor, action, resource, ip string, status int, now int64) error {
	_, err := db.ExecContext(ctx, "INSERT INTO audits(actor,action,resource,ip,status,created_at) VALUES(?,?,?,?,?,?)", actor, action, resource, ip, status, now)
	return err
}

func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnauthorized
	}
	if strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrConflict
	}
	if strings.Contains(err.Error(), "CHECK constraint failed") || strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		return ErrInvalid
	}
	return err
}

func matchesIP(allowlist []string, ip string) bool {
	if len(allowlist) == 0 {
		return true
	}
	address, err := netip.ParseAddr(ip)
	if err != nil || address.Zone() != "" {
		return false
	}
	address = address.Unmap()
	for _, rule := range allowlist {
		if prefix, err := netip.ParsePrefix(rule); err == nil {
			if prefix.Contains(address) {
				return true
			}
		} else if exact, err := netip.ParseAddr(rule); err == nil && exact.Unmap() == address {
			return true
		}
	}
	return false
}
