package repository

import (
	"context"
	"database/sql"
	"time"
)

// ProductMonitorRepository backs the per-product monitoring page:
// usage activity, subscription stats and uptime history.
type ProductMonitorRepository struct {
	db *sql.DB
}

func NewProductMonitorRepository(db *sql.DB) *ProductMonitorRepository {
	return &ProductMonitorRepository{db: db}
}

type ProductMonitorConfig struct {
	ProductID string
	Name      string
	SiteURL   string
	HealthURL string
	// AutoSubscribeExisting: existing platform-wide accounts may log in
	// and get subscribed on first login.
	AutoSubscribeExisting bool
}

type ProductActivity struct {
	ID           int64
	UserID       string
	UserName     string
	UserUsername string
	Event        string
	IPAddress    string
	UserAgent    string
	CreatedAt    time.Time
}

type ProductStats struct {
	TotalSubscribers   int
	ActiveSubscribers  int
	RenewedSubscribers int
	NewSubscribers7d   int
	NewSubscribers30d  int
	Events24h          int
	UniqueUsers24h     int
	UniqueUsers7d      int
	UniqueUsers30d     int
	LastActivityAt     *time.Time
}

type DailyCount struct {
	Day         time.Time
	Events      int
	UniqueUsers int
}

type HealthCheck struct {
	URL        string
	Up         bool
	StatusCode int
	LatencyMS  int
	Error      string
	CheckedAt  time.Time
}

func (r *ProductMonitorRepository) GetConfig(ctx context.Context, productID string) (*ProductMonitorConfig, error) {
	var c ProductMonitorConfig
	err := r.db.QueryRowContext(ctx,
		`SELECT id, name, site_url, health_url, auto_subscribe_existing FROM products WHERE id = $1`, productID,
	).Scan(&c.ProductID, &c.Name, &c.SiteURL, &c.HealthURL, &c.AutoSubscribeExisting)
	if err == sql.ErrNoRows {
		return nil, ErrProductNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *ProductMonitorRepository) ListConfigs(ctx context.Context) ([]ProductMonitorConfig, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, site_url, health_url FROM products`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProductMonitorConfig{}
	for rows.Next() {
		var c ProductMonitorConfig
		if err := rows.Scan(&c.ProductID, &c.Name, &c.SiteURL, &c.HealthURL); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *ProductMonitorRepository) SetConfig(ctx context.Context, productID, siteURL, healthURL string, autoSubscribe *bool) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE products SET site_url = $2, health_url = $3, auto_subscribe_existing = COALESCE($4, auto_subscribe_existing) WHERE id = $1`, productID, siteURL, healthURL, autoSubscribe)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrProductNotFound
	}
	return nil
}

// RecordActivity inserts an event unless the same user already has one for
// this product in the last 10 minutes (clients may check access on every
// page load; we want "visits", not request counts).
func (r *ProductMonitorRepository) RecordActivity(ctx context.Context, productID, userID, event, ip, ua string) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO product_activity (product_id, user_id, event, ip_address, user_agent)
		SELECT $1, $2, $3, $4, $5
		WHERE EXISTS (SELECT 1 FROM products WHERE id = $1)
		  AND NOT EXISTS (
			SELECT 1 FROM product_activity
			WHERE product_id = $1 AND user_id = $2 AND created_at > now() - interval '10 minutes'
		)`, productID, userID, event, ip, ua)
	return err
}

func (r *ProductMonitorRepository) ListActivity(ctx context.Context, productID string, limit int) ([]ProductActivity, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT a.id, a.user_id, u.name, u.username, a.event, a.ip_address, a.user_agent, a.created_at
		FROM (SELECT a.id, a.product_id, a.user_id, a.event, a.ip_address, a.user_agent, a.created_at FROM product_activity a WHERE a.product_id = $1 UNION ALL SELECT 0::bigint, se.product_id, se.user_id, 'login', se.ip_address, se.user_agent, se.created_at FROM sessions se WHERE se.product_id = $1) a
		JOIN users u ON u.id = a.user_id
		ORDER BY a.created_at DESC
		LIMIT $2`, productID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProductActivity{}
	for rows.Next() {
		var a ProductActivity
		if err := rows.Scan(&a.ID, &a.UserID, &a.UserName, &a.UserUsername, &a.Event, &a.IPAddress, &a.UserAgent, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *ProductMonitorRepository) Stats(ctx context.Context, productID string) (*ProductStats, error) {
	var s ProductStats
	err := r.db.QueryRowContext(ctx, `
		SELECT
			count(*),
			count(*) FILTER (WHERE subscripted),
			count(*) FILTER (WHERE renewed),
			count(*) FILTER (WHERE created_at > now() - interval '7 days'),
			count(*) FILTER (WHERE created_at > now() - interval '30 days')
		FROM user_product_subscriptions WHERE product_id = $1`, productID,
	).Scan(&s.TotalSubscribers, &s.ActiveSubscribers, &s.RenewedSubscribers, &s.NewSubscribers7d, &s.NewSubscribers30d)
	if err != nil {
		return nil, err
	}
	err = r.db.QueryRowContext(ctx, `
		SELECT
			count(*) FILTER (WHERE created_at > now() - interval '24 hours'),
			count(DISTINCT user_id) FILTER (WHERE created_at > now() - interval '24 hours'),
			count(DISTINCT user_id) FILTER (WHERE created_at > now() - interval '7 days'),
			count(DISTINCT user_id) FILTER (WHERE created_at > now() - interval '30 days'),
			max(created_at)
		FROM (SELECT a.id, a.product_id, a.user_id, a.event, a.ip_address, a.user_agent, a.created_at FROM product_activity a WHERE a.product_id = $1 UNION ALL SELECT 0::bigint, se.product_id, se.user_id, 'login', se.ip_address, se.user_agent, se.created_at FROM sessions se WHERE se.product_id = $1) x`, productID,
	).Scan(&s.Events24h, &s.UniqueUsers24h, &s.UniqueUsers7d, &s.UniqueUsers30d, &s.LastActivityAt)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// DailyActivity returns one row per day for the last `days` days
// (zero-filled), oldest first.
func (r *ProductMonitorRepository) DailyActivity(ctx context.Context, productID string, days int) ([]DailyCount, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT d::date, count(a.id), count(DISTINCT a.user_id)
		FROM generate_series(current_date - ($2::int - 1), current_date, interval '1 day') d
		LEFT JOIN (SELECT a.id, a.product_id, a.user_id, a.event, a.ip_address, a.user_agent, a.created_at FROM product_activity a WHERE a.product_id = $1 UNION ALL SELECT 0::bigint, se.product_id, se.user_id, 'login', se.ip_address, se.user_agent, se.created_at FROM sessions se WHERE se.product_id = $1) a
			ON a.created_at::date = d::date
		GROUP BY d ORDER BY d`, productID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DailyCount{}
	for rows.Next() {
		var d DailyCount
		if err := rows.Scan(&d.Day, &d.Events, &d.UniqueUsers); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *ProductMonitorRepository) InsertHealthCheck(ctx context.Context, productID string, h HealthCheck) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO product_health_checks (product_id, url, up, status_code, latency_ms, error, checked_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		productID, h.URL, h.Up, h.StatusCode, h.LatencyMS, h.Error, h.CheckedAt)
	return err
}

func (r *ProductMonitorRepository) ListHealthChecks(ctx context.Context, productID string, limit int) ([]HealthCheck, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT url, up, status_code, latency_ms, error, checked_at
		FROM product_health_checks WHERE product_id = $1
		ORDER BY checked_at DESC LIMIT $2`, productID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HealthCheck{}
	for rows.Next() {
		var h HealthCheck
		if err := rows.Scan(&h.URL, &h.Up, &h.StatusCode, &h.LatencyMS, &h.Error, &h.CheckedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// Uptime returns the share (0..100) of successful checks in the window,
// or nil when there were no checks.
func (r *ProductMonitorRepository) Uptime(ctx context.Context, productID string, window time.Duration) (*float64, error) {
	var total, up int
	err := r.db.QueryRowContext(ctx, `
		SELECT count(*), count(*) FILTER (WHERE up)
		FROM product_health_checks
		WHERE product_id = $1 AND checked_at > $2`, productID, time.Now().Add(-window),
	).Scan(&total, &up)
	if err != nil || total == 0 {
		return nil, err
	}
	pct := float64(up) * 100 / float64(total)
	return &pct, nil
}

func (r *ProductMonitorRepository) PruneHealthChecks(ctx context.Context, olderThan time.Duration) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM product_health_checks WHERE checked_at < $1`, time.Now().Add(-olderThan))
	return err
}
