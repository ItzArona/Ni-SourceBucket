package security

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"ni-sourcebucket/internal/domain"
)

// UploadTicketTTL bounds how long an AI/agent terminal has to stream a file to
// an upload ticket's URL before it expires and a new one must be minted.
const UploadTicketTTL = 15 * time.Minute

// UploadTicketInput mints a scoped, single-use capability to stream exactly one
// declared archive to a server-side URL, instead of the caller reading and
// base64-encoding the whole file into a tool call. The caller still supplies
// every business field up front (project, filename, declared sha256/size, and
// for a publish ticket the release fields); only the bytes travel separately.
type UploadTicketInput struct {
	Purpose   string // "inspect" or "publish"
	ProjectID string // required for "publish", ignored for "inspect"
	Filename  string
	SHA256    string // lowercase hex, 64 characters
	Size      int64  // declared byte length, revalidated against the actual stream
	MaxBytes  int64  // the deployment's current upload ceiling
	Payload   map[string]string
}

// UploadTicketRecord is what a verified, claimed ticket resolves to: enough to
// finish the inspection or publish it was minted for, and nothing more.
type UploadTicketRecord struct {
	Purpose   string
	ProjectID string
	Filename  string
	SHA256    string
	Size      int64
	Payload   map[string]string
}

func validSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// CreateUploadTicket authorizes the same action an equivalent direct upload
// would require (projects:write for inspection, versions:write for the target
// project to publish), then stores a creator-bound, single-use ticket. Deep
// business validation of release fields is deliberately deferred to the
// moment the archive is actually available, exactly like the existing
// multipart/base64 paths; this only needs to be safe to mint.
func (s *Service) CreateUploadTicket(ctx context.Context, actor Actor, in UploadTicketInput) (id, token string, expiresAt int64, err error) {
	if in.Purpose != "inspect" && in.Purpose != "publish" {
		return "", "", 0, ErrInvalid
	}
	if _, ok := domain.NormalizeFilename(in.Filename); !ok {
		return "", "", 0, ErrInvalid
	}
	if !validSHA256(strings.ToLower(in.SHA256)) {
		return "", "", 0, ErrInvalid
	}
	if in.MaxBytes <= 0 || in.Size <= 0 || in.Size > in.MaxBytes {
		return "", "", 0, ErrInvalid
	}
	payload := in.Payload
	if payload == nil {
		payload = map[string]string{}
	}
	encodedPayload, err := json.Marshal(payload)
	if err != nil {
		return "", "", 0, ErrInvalid
	}
	projectID := ""
	action := ActionProjectsWrite
	if in.Purpose == "publish" {
		projectID, action = in.ProjectID, ActionVersionsWrite
	}
	now := s.now().Unix()
	expiresAt = now + int64(UploadTicketTTL/time.Second)
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return "", "", 0, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, action, projectID, actor.ip, true); err != nil {
		return "", "", 0, err
	}
	ticketID, err := newID("upl_")
	if err != nil {
		return "", "", 0, err
	}
	secret, _, err := NewSecret()
	if err != nil {
		return "", "", 0, err
	}
	secretHash := HashSecret(secret)
	_, err = tx.ExecContext(ctx, `INSERT INTO upload_tickets(id,secret_hash,purpose,project_id,filename,sha256,size,payload_json,created_by,creator_secret_hash,creator_is_api,expires_at,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ticketID, secretHash[:], in.Purpose, projectID, in.Filename, strings.ToLower(in.SHA256), in.Size, string(encodedPayload), actor.ID, actor.credential[:], actor.source == AuthAPIKey, expiresAt, now)
	if err != nil {
		return "", "", 0, mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "upload_ticket.create", ticketID, actor.ip, 201, now); err != nil {
		return "", "", 0, err
	}
	if err := tx.Commit(); err != nil {
		return "", "", 0, err
	}
	return ticketID, signUploadTicket(s.signing, ticketID, secret), expiresAt, nil
}

// ConsumeUploadTicket claims a ticket exactly once and re-authorizes its
// creator's live scope for the action it was minted under, the same defense
// ResolveSignedLink applies to a download link's creator. The claim commits
// before the caller streams any archive bytes, so a slow upload never holds
// the single SQLite connection open, and a failed byte-for-byte check after
// claiming burns the ticket rather than racing a second attempt against it.
// The returned Actor lets the caller finish the inspection or publish the
// ticket was minted for through the normal, already-authorized service path.
func (s *Service) ConsumeUploadTicket(ctx context.Context, raw, ip string) (UploadTicketRecord, Actor, error) {
	id, secretHash, err := verifyUploadTicket(s.signing, raw)
	if err != nil {
		return UploadTicketRecord{}, Actor{}, err
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return UploadTicketRecord{}, Actor{}, err
	}
	defer tx.Rollback()
	var record UploadTicketRecord
	var payloadJSON string
	var createdBy string
	var creatorHash []byte
	var creatorIsAPI int
	var expiresAt, createdAt int64
	var consumed int
	err = tx.QueryRowContext(ctx, `SELECT purpose,project_id,filename,sha256,size,payload_json,created_by,creator_secret_hash,creator_is_api,expires_at,created_at,consumed FROM upload_tickets WHERE id=? AND secret_hash=?`, id, secretHash[:]).
		Scan(&record.Purpose, &record.ProjectID, &record.Filename, &record.SHA256, &record.Size, &payloadJSON, &createdBy, &creatorHash, &creatorIsAPI, &expiresAt, &createdAt, &consumed)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return UploadTicketRecord{}, Actor{}, ErrUnauthorized
		}
		return UploadTicketRecord{}, Actor{}, err
	}
	if consumed != 0 || expiresAt <= s.now().Unix() || len(creatorHash) != 32 {
		return UploadTicketRecord{}, Actor{}, ErrUnauthorized
	}
	if json.Unmarshal([]byte(payloadJSON), &record.Payload) != nil {
		return UploadTicketRecord{}, Actor{}, ErrUnauthorized
	}
	var ch [32]byte
	copy(ch[:], creatorHash)
	source := AuthSession
	if creatorIsAPI != 0 {
		source = AuthAPIKey
	}
	action := ActionProjectsWrite
	if record.Purpose == "publish" {
		action = ActionVersionsWrite
	}
	actor, err := s.reauthorizeCreator(ctx, tx, ch, source, createdBy, record.ProjectID, action, ip, expiresAt)
	if err != nil {
		return UploadTicketRecord{}, Actor{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE upload_tickets SET consumed=1 WHERE id=? AND secret_hash=? AND consumed=0 AND expires_at>?`, id, secretHash[:], s.now().Unix())
	if err != nil {
		return UploadTicketRecord{}, Actor{}, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return UploadTicketRecord{}, Actor{}, err
	}
	if n != 1 {
		return UploadTicketRecord{}, Actor{}, ErrUnauthorized
	}
	if err := insertAudit(ctx, tx, createdBy, "upload_ticket.consume", id, ip, 200, s.now().Unix()); err != nil {
		return UploadTicketRecord{}, Actor{}, err
	}
	if err := tx.Commit(); err != nil {
		return UploadTicketRecord{}, Actor{}, err
	}
	return record, actor, nil
}

// reauthorizeCreator revalidates the creator's live session/token exactly as
// ResolveSignedLink does for a download link's creator, scoped to the action
// the ticket was minted for rather than download+links:write, and rebuilds
// the same fully populated Actor Authenticate would produce so the caller can
// drive ordinary, self-authorizing service calls with it.
func (s *Service) reauthorizeCreator(ctx context.Context, tx *sql.Tx, credentialHash [32]byte, source AuthSource, createdBy, projectID, action, ip string, ticketExpiresAt int64) (Actor, error) {
	actor := Actor{service: s, credential: credentialHash, source: source, ip: ip, IsAPIKey: source == AuthAPIKey}
	var policy tokenPolicy
	var err error
	if source == AuthAPIKey {
		actor.ID, actor.Username, actor.Role, policy, err = s.lookupToken(ctx, tx, credentialHash)
	} else {
		var sessionExpiry int64
		err = tx.QueryRowContext(ctx, "SELECT u.id,u.username,u.display_name,u.avatar,u.role,c.id,c.expires_at FROM sessions c JOIN users u ON u.id=c.user_id WHERE c.secret_hash=? AND c.revoked=0 AND c.expires_at>? AND u.revoked=0", credentialHash[:], s.now().Unix()).
			Scan(&actor.ID, &actor.Username, &actor.DisplayName, &actor.Avatar, &actor.Role, &actor.SessionID, &sessionExpiry)
		if err == nil && sessionExpiry < ticketExpiresAt {
			return Actor{}, ErrUnauthorized
		}
	}
	if err != nil || actor.ID != createdBy {
		return Actor{}, ErrUnauthorized
	}
	if source == AuthSession {
		// A single-admin deployment's only session role bypasses project
		// ownership entirely, exactly like authorizeTx's own admin shortcut.
		if actor.Role == "admin" {
			return actor, nil
		}
		var owner string
		if projectID == "" || tx.QueryRowContext(ctx, "SELECT owner_id FROM projects WHERE id=?", projectID).Scan(&owner) != nil || owner != actor.ID {
			return Actor{}, ErrUnauthorized
		}
		return actor, nil
	}
	if !contains(policy.Actions, action) || !matchesIP(policy.IPAllowlist, ip) {
		return Actor{}, ErrUnauthorized
	}
	if projectID == "" {
		if !contains(policy.ProjectIDs, "*") {
			return Actor{}, ErrUnauthorized
		}
	} else if !contains(policy.ProjectIDs, "*") && !contains(policy.ProjectIDs, projectID) {
		return Actor{}, ErrUnauthorized
	}
	if policy.ExpiresAt < ticketExpiresAt {
		return Actor{}, ErrUnauthorized
	}
	if err := s.takeTokenRate(ctx, tx, policy); err != nil {
		return Actor{}, err
	}
	return actor, nil
}
