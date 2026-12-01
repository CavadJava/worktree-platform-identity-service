package repository

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"

	"platform-identity-service/internal/models"
)

var (
	ErrUserNotFound         = errors.New("user not found")
	ErrUsernameTaken        = errors.New("username already registered")
	ErrEmailTaken           = errors.New("email already registered")
	ErrUserHasAdminRequests = errors.New("user has product admin request history and cannot be deleted")
)

type UserRepository struct {
	db *sql.DB
}

func NewUserRepository(db *sql.DB) *UserRepository {
	return &UserRepository{db: db}
}

func (r *UserRepository) Create(ctx context.Context, u *models.User) error {
	const q = `
		INSERT INTO users (id, name, username, email, phone, password_hash, plain_password, system_role_id, status, created_at, updated_at, product_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`
	_, err := r.db.ExecContext(ctx, q,
		u.ID, u.Name, u.Username, u.Email, u.Phone, u.PasswordHash, u.PlainPassword, u.SystemRoleID, u.Status, u.CreatedAt, u.UpdatedAt, u.ProductID,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			if isUsernameConstraint(pgErr.ConstraintName) {
				return ErrUsernameTaken
			}
			return ErrEmailTaken
		}
		return err
	}
	return nil
}

const selectUserWithSystemRole = `
	SELECT u.id, u.name, u.username, u.email, u.phone, u.password_hash, u.plain_password, u.system_role_id, sr.name, u.status, u.created_at, u.updated_at, u.product_id::text
	FROM users u
	JOIN system_roles sr ON sr.id = u.system_role_id
`

func (r *UserRepository) scanUser(row *sql.Row) (*models.User, error) {
	var u models.User
	err := row.Scan(&u.ID, &u.Name, &u.Username, &u.Email, &u.Phone, &u.PasswordHash, &u.PlainPassword,
		&u.SystemRoleID, &u.SystemRoleName, &u.Status, &u.CreatedAt, &u.UpdatedAt, &u.ProductID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *UserRepository) GetByID(ctx context.Context, id string) (*models.User, error) {
	row := r.db.QueryRowContext(ctx, selectUserWithSystemRole+" WHERE u.id = $1", id)
	return r.scanUser(row)
}

// GetByUsernameOrEmail looks up a platform-wide (product_id NULL) account.
func (r *UserRepository) GetByUsernameOrEmail(ctx context.Context, identifier string) (*models.User, error) {
	row := r.db.QueryRowContext(ctx, selectUserWithSystemRole+" WHERE u.product_id IS NULL AND (u.username = $1 OR u.email = $1) ORDER BY (u.username = $1) DESC LIMIT 1", identifier)
	return r.scanUser(row)
}

// GetProductAccount looks up an account owned by productID.
func (r *UserRepository) GetProductAccount(ctx context.Context, productID, identifier string) (*models.User, error) {
	row := r.db.QueryRowContext(ctx, selectUserWithSystemRole+" WHERE u.product_id = $2 AND (u.username = $1 OR u.email = $1) ORDER BY (u.username = $1) DESC LIMIT 1", identifier, productID)
	return r.scanUser(row)
}

// HasActiveSubscription reports whether userID is subscribed to productID.
func (r *UserRepository) HasActiveSubscription(ctx context.Context, userID, productID string) (bool, error) {
	var ok bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_product_subscriptions WHERE user_id = $1 AND product_id = $2 AND subscripted)`, userID, productID).Scan(&ok)
	return ok, err
}

// AutoSubscribeOnLogin subscribes userID to productID when the product has
// auto_subscribe_existing on and the user has NO subscription row yet (an
// admin-disabled subscription is never re-enabled). Reports whether the
// user now has an active subscription.
func (r *UserRepository) AutoSubscribeOnLogin(ctx context.Context, userID, productID string) (bool, error) {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO user_product_subscriptions (id, user_id, product_id, subscripted, renewed, notes, created_at, updated_at)
		SELECT gen_random_uuid(), $1, p.id, true, false, 'avtomatik abunə (mövcud hesabla ilk giriş)', now(), now()
		FROM products p WHERE p.id = $2 AND p.auto_subscribe_existing
		ON CONFLICT (user_id, product_id) DO NOTHING`, userID, productID)
	if err != nil {
		return false, err
	}
	return r.HasActiveSubscription(ctx, userID, productID)
}

func isUsernameConstraint(name string) bool {
	return name == "users_username_key" || name == "ux_users_username_global" || name == "ux_users_username_product"
}

func (r *UserRepository) ListAll(ctx context.Context) ([]models.User, error) {
	rows, err := r.db.QueryContext(ctx, selectUserWithSystemRole+" ORDER BY u.created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := []models.User{}
	for rows.Next() {
		var u models.User
		if err := rows.Scan(&u.ID, &u.Name, &u.Username, &u.Email, &u.Phone, &u.PasswordHash, &u.PlainPassword,
			&u.SystemRoleID, &u.SystemRoleName, &u.Status, &u.CreatedAt, &u.UpdatedAt, &u.ProductID); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (r *UserRepository) SetSystemRole(ctx context.Context, userID string, systemRoleID int16) error {
	const q = `UPDATE users SET system_role_id = $2, updated_at = now() WHERE id = $1`
	result, err := r.db.ExecContext(ctx, q, userID, systemRoleID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	return nil
}

// UserUpdate carries the optional fields Update may change — a nil field
// leaves that column untouched, so callers only pass what they're
// actually changing (name/email/password can each be edited independently).
type UserUpdate struct {
	Name          *string
	Email         *string
	PasswordHash  *string
	PlainPassword *string
}

func (r *UserRepository) Update(ctx context.Context, userID string, u UserUpdate) error {
	const q = `
		UPDATE users SET
			name = COALESCE($2, name),
			email = COALESCE($3, email),
			password_hash = COALESCE($4, password_hash),
			plain_password = COALESCE($5, plain_password),
			updated_at = now()
		WHERE id = $1
	`
	_, err := r.db.ExecContext(ctx, q, userID, u.Name, u.Email, u.PasswordHash, u.PlainPassword)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			if isUsernameConstraint(pgErr.ConstraintName) {
				return ErrUsernameTaken
			}
			return ErrEmailTaken
		}
		return err
	}
	return nil
}

// Delete permanently removes a user and their shop memberships / product
// subscriptions (both FK-reference users with no ON DELETE action, so
// they're cleared first, in their own statements, ahead of the users row).
// product_admin_requests rows are deliberately left alone — they're an
// audit trail (who requested/decided what), not live state — so deleting a
// user who shows up there as subject/requester/decider fails on that FK
// instead of silently losing the history; ErrUserHasAdminRequests surfaces
// that case distinctly from a plain "not found".
func (r *UserRepository) Delete(ctx context.Context, userID string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM user_shop_memberships WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_product_subscriptions WHERE user_id = $1`, userID); err != nil {
		return err
	}

	result, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, userID)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return ErrUserHasAdminRequests
		}
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrUserNotFound
	}

	return tx.Commit()
}

func (r *UserRepository) SetStatus(ctx context.Context, userID, status string) error {
	const q = `UPDATE users SET status = $2, updated_at = now() WHERE id = $1`
	result, err := r.db.ExecContext(ctx, q, userID, status)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	return nil
}
