package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrSessionNotFound = errors.New("session not found")

type Session struct {
	JTI       string
	UserID    string
	CreatedAt time.Time
	ExpiresAt time.Time
	IPAddress string
	UserAgent string
	Revoked   bool
}

type SessionRepository struct {
	db *sql.DB
}

func NewSessionRepository(db *sql.DB) *SessionRepository {
	return &SessionRepository{db: db}
}

// Create records a freshly issued JWT — called once per successful
// Login, right after AuthService.jwt.Generate, with that same jti and
// expiresAt.
// CreateForProduct records a session tied to the product the user logged
// in to (empty productID stores NULL).
func (r *SessionRepository) CreateForProduct(ctx context.Context, jti, userID, productID string, expiresAt time.Time, ipAddress, userAgent string) error {
	var pid any
	if productID != "" {
		pid = productID
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO sessions (jti, user_id, product_id, expires_at, ip_address, user_agent)
		VALUES ($1, $2, (SELECT id FROM products WHERE id = $3::uuid), $4, $5, $6)`, jti, userID, pid, expiresAt, ipAddress, userAgent)
	return err
}

func (r *SessionRepository) Create(ctx context.Context, jti, userID string, expiresAt time.Time, ipAddress, userAgent string) error {
	const q = `
		INSERT INTO sessions (jti, user_id, expires_at, ip_address, user_agent)
		VALUES ($1, $2, $3, $4, $5)
	`
	_, err := r.db.ExecContext(ctx, q, jti, userID, expiresAt, ipAddress, userAgent)
	return err
}

// ListByUser returns userID's session history, most recent first, each
// row's Revoked field filled in from token_revocations (a LEFT JOIN, not a
// second query per row) so the admin UI can show "active" vs "logged out"
// without a separate round-trip per session.
func (r *SessionRepository) ListByUser(ctx context.Context, userID string) ([]Session, error) {
	const q = `
		SELECT s.jti, s.user_id, s.created_at, s.expires_at, s.ip_address, s.user_agent,
			(tr.jti IS NOT NULL) AS revoked
		FROM sessions s
		LEFT JOIN token_revocations tr ON tr.jti = s.jti
		WHERE s.user_id = $1
		ORDER BY s.created_at DESC
	`
	rows, err := r.db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sessions := []Session{}
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.JTI, &s.UserID, &s.CreatedAt, &s.ExpiresAt, &s.IPAddress, &s.UserAgent, &s.Revoked); err != nil {
			return nil, err
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// GetByJTI looks up a single session row by its token's own jti — used by
// the admin "sessiyanı sil" action to confirm a given jti actually belongs
// to the target user (so an admin acting on user A's id param can't revoke
// a jti copy-pasted from user B's own session list) and to read its
// ExpiresAt for TokenRevocationRepository.Revoke, which needs that to
// bound how long the revocation row itself is worth keeping around.
// Returns ErrSessionNotFound if no such jti was ever recorded.
func (r *SessionRepository) GetByJTI(ctx context.Context, jti string) (Session, error) {
	const q = `
		SELECT s.jti, s.user_id, s.created_at, s.expires_at, s.ip_address, s.user_agent,
			(tr.jti IS NOT NULL) AS revoked
		FROM sessions s
		LEFT JOIN token_revocations tr ON tr.jti = s.jti
		WHERE s.jti = $1
	`
	var s Session
	err := r.db.QueryRowContext(ctx, q, jti).
		Scan(&s.JTI, &s.UserID, &s.CreatedAt, &s.ExpiresAt, &s.IPAddress, &s.UserAgent, &s.Revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrSessionNotFound
	}
	if err != nil {
		return Session{}, err
	}
	return s, nil
}
