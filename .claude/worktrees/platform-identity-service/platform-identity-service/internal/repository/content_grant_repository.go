package repository

import (
	"context"
	"database/sql"
)

type ContentGrantRepository struct {
	db *sql.DB
}

func NewContentGrantRepository(db *sql.DB) *ContentGrantRepository {
	return &ContentGrantRepository{db: db}
}

// Add grants userID access to each path for productID. Re-granting an
// existing path is a no-op.
func (r *ContentGrantRepository) Add(ctx context.Context, userID, productID string, paths []string, grantedBy string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	const q = `
		INSERT INTO product_content_grants (user_id, product_id, path, granted_by)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, product_id, path) DO NOTHING
	`
	for _, p := range paths {
		if _, err := tx.ExecContext(ctx, q, userID, productID, p, grantedBy); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *ContentGrantRepository) Remove(ctx context.Context, userID, productID, path string) error {
	const q = `DELETE FROM product_content_grants WHERE user_id = $1 AND product_id = $2 AND path = $3`
	_, err := r.db.ExecContext(ctx, q, userID, productID, path)
	return err
}

// ListByUser returns the granted paths for userID in productID, sorted.
func (r *ContentGrantRepository) ListByUser(ctx context.Context, userID, productID string) ([]string, error) {
	const q = `SELECT path FROM product_content_grants WHERE user_id = $1 AND product_id = $2 ORDER BY path`
	rows, err := r.db.QueryContext(ctx, q, userID, productID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	paths := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	return paths, rows.Err()
}
