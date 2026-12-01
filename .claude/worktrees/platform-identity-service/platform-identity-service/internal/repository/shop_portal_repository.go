package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrPortalNotFound = errors.New("portal not found")
	ErrSlugTaken      = errors.New("slug already in use")
)

type ShopPortal struct {
	ShopID            string
	Name              string
	ProductID         string // "" when unset
	Slug              string
	Kind              string
	LoginMethods      []string
	SiteURL           string // product's site_url, for building the login link
	MaxFailedAttempts int
	LockMinutes       int
}

type MemberIdentifiers struct {
	UserID   string
	Name     string
	Username string
	TIN      string
	FIN      string
	Phone    string
}

type ShopPortalRepository struct {
	db *sql.DB
}

func NewShopPortalRepository(db *sql.DB) *ShopPortalRepository {
	return &ShopPortalRepository{db: db}
}

const selectPortal = `SELECT s.id, s.name, COALESCE(s.product_id::text, ''), s.slug, s.kind, s.login_methods, COALESCE(p.site_url, ''), s.max_failed_attempts, s.lock_minutes
	FROM shops s LEFT JOIN products p ON p.id = s.product_id `

func scanPortal(row *sql.Row) (*ShopPortal, error) {
	var p ShopPortal
	var methods string
	err := row.Scan(&p.ShopID, &p.Name, &p.ProductID, &p.Slug, &p.Kind, &methods, &p.SiteURL, &p.MaxFailedAttempts, &p.LockMinutes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPortalNotFound
	}
	if err != nil {
		return nil, err
	}
	p.LoginMethods = SplitMethods(methods)
	return &p, nil
}

func SplitMethods(s string) []string {
	out := []string{}
	for _, m := range strings.Split(s, ",") {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return out
}

func (r *ShopPortalRepository) GetByShopID(ctx context.Context, shopID string) (*ShopPortal, error) {
	return scanPortal(r.db.QueryRowContext(ctx, selectPortal+`WHERE s.id = $1`, shopID))
}

func (r *ShopPortalRepository) GetBySlug(ctx context.Context, slug string) (*ShopPortal, error) {
	return scanPortal(r.db.QueryRowContext(ctx, selectPortal+`WHERE s.slug = $1 AND s.slug <> ''`, slug))
}

func (r *ShopPortalRepository) Update(ctx context.Context, p ShopPortal) error {
	var productID any
	if p.ProductID != "" {
		productID = p.ProductID
	}
	res, err := r.db.ExecContext(ctx,
		`UPDATE shops SET product_id = $2, slug = $3, kind = $4, login_methods = $5, max_failed_attempts = $6, lock_minutes = $7 WHERE id = $1`,
		p.ShopID, productID, p.Slug, p.Kind, strings.Join(p.LoginMethods, ","), p.MaxFailedAttempts, p.LockMinutes)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrSlugTaken
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrPortalNotFound
	}
	return nil
}

// identifierExpr maps a login method to a normalized SQL expression over
// users u; the bound value must be normalized the same way (see
// NormalizeIdentifier). Only whitelisted methods ever reach SQL.
func identifierExpr(method string) (string, bool) {
	switch method {
	case "username":
		return "lower(u.username)", true
	case "tin":
		return "u.tin", true
	case "fin":
		return "upper(u.fin)", true
	case "phone":
		return "right(regexp_replace(COALESCE(u.phone, ''), '\\D', '', 'g'), 9)", true
	}
	return "", false
}

// FindMemberIDs returns the ids of shopID's members whose identifier for
// method equals value (already normalized). Callers treat !=1 as failure.
func (r *ShopPortalRepository) FindMemberIDs(ctx context.Context, shopID, method, value string) ([]string, error) {
	expr, ok := identifierExpr(method)
	if !ok || value == "" {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT u.id FROM users u
		JOIN user_shop_memberships m ON m.user_id = u.id
		WHERE m.shop_id = $1 AND `+expr+` = $2
		LIMIT 2`, shopID, value)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *ShopPortalRepository) ListMemberIdentifiers(ctx context.Context, shopID string) ([]MemberIdentifiers, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT u.id, u.name, u.username, COALESCE(u.tin, ''), COALESCE(u.fin, ''), COALESCE(u.phone, '')
		FROM users u JOIN user_shop_memberships m ON m.user_id = u.id
		WHERE m.shop_id = $1 ORDER BY u.name`, shopID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemberIdentifiers{}
	for rows.Next() {
		var m MemberIdentifiers
		if err := rows.Scan(&m.UserID, &m.Name, &m.Username, &m.TIN, &m.FIN, &m.Phone); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (r *ShopPortalRepository) SetIdentifiers(ctx context.Context, userID, tin, fin, phone string) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE users SET tin = $2, fin = $3, phone = $4, updated_at = now() WHERE id = $1`,
		userID, nullIfEmpty(tin), nullIfEmpty(fin), nullIfEmpty(phone))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrUserNotFound
	}
	return nil
}
