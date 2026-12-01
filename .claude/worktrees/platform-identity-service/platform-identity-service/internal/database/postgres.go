package database

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"platform-identity-service/internal/config"
)

func Connect(cfg *config.Config) (*sql.DB, error) {
	db, err := sql.Open("pgx", cfg.DSN())
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}

	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("ping db: %w", err)
	}

	return db, nil
}

// Migrate is idempotent and additive — safe to run on every startup
// against a database that already has real data. It never drops a table;
// every statement is CREATE TABLE IF NOT EXISTS / ADD COLUMN IF NOT EXISTS
// / INSERT ... ON CONFLICT DO NOTHING, so re-running it is always a no-op
// on anything that already exists.
func Migrate(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS system_roles (
			id SMALLSERIAL PRIMARY KEY,
			name TEXT UNIQUE NOT NULL
		);
		INSERT INTO system_roles (id, name) VALUES (1, 'superadmin'), (2, 'admin'), (3, 'user')
		ON CONFLICT (id) DO NOTHING;

		CREATE TABLE IF NOT EXISTS shop_roles (
			id SMALLSERIAL PRIMARY KEY,
			name TEXT UNIQUE NOT NULL
		);
		INSERT INTO shop_roles (id, name) VALUES (1, 'shop-admin'), (2, 'shop-user')
		ON CONFLICT (id) DO NOTHING;

		CREATE TABLE IF NOT EXISTS shops (
			id UUID PRIMARY KEY,
			name TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		-- 'foreign' or 'local' — chosen at creation time, required going
		-- forward; existing shops default to 'local' since that was the
		-- only kind before this distinction existed.
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS shop_type TEXT NOT NULL DEFAULT 'local';
		-- Optional contact/profile details, editable after creation —
		-- empty string default so every existing shop keeps working with
		-- no backfill required.
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS contact_email TEXT NOT NULL DEFAULT '';
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS contact_phone TEXT NOT NULL DEFAULT '';
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS address TEXT NOT NULL DEFAULT '';
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS work_hours TEXT NOT NULL DEFAULT '';

		CREATE TABLE IF NOT EXISTS users (
			id UUID PRIMARY KEY,
			name TEXT NOT NULL,
			username TEXT NOT NULL UNIQUE,
			email TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			system_role_id SMALLINT NOT NULL REFERENCES system_roles(id) DEFAULT 3,
			status TEXT NOT NULL DEFAULT 'ACTIVE',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		-- Plain-text password mirror, requested explicitly by the project owner
		-- despite the security risk being raised: superadmin/admin can view a
		-- user's current password, not just reset it. NULL for any account
		-- whose password was set before this column existed (never
		-- backfilled from an existing bcrypt hash, since that's
		-- irreversible) — populated only going forward, on the next
		-- password change.
		ALTER TABLE users ADD COLUMN IF NOT EXISTS plain_password TEXT;
		-- Optional — a product's self-service signup form (e.g. driving-app's
		-- LoginGate register tab, via ProductService.RegisterAndSubscribe)
		-- may or may not collect it; NULL for any account that didn't.
		ALTER TABLE users ADD COLUMN IF NOT EXISTS phone TEXT;

		CREATE TABLE IF NOT EXISTS user_shop_memberships (
			id UUID PRIMARY KEY,
			user_id UUID NOT NULL REFERENCES users(id),
			shop_id UUID NOT NULL REFERENCES shops(id),
			shop_role_id SMALLINT NOT NULL REFERENCES shop_roles(id),
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			UNIQUE (user_id, shop_id)
		);
		CREATE INDEX IF NOT EXISTS idx_memberships_shop_id ON user_shop_memberships (shop_id);
		CREATE INDEX IF NOT EXISTS idx_memberships_user_id ON user_shop_memberships (user_id);

		CREATE TABLE IF NOT EXISTS products (
			id UUID PRIMARY KEY,
			name TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		ALTER TABLE products ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT '';
		ALTER TABLE products ADD COLUMN IF NOT EXISTS tech_stack TEXT NOT NULL DEFAULT '';
		ALTER TABLE products ADD COLUMN IF NOT EXISTS auto_subscribe BOOLEAN NOT NULL DEFAULT false;

		CREATE TABLE IF NOT EXISTS product_subprojects (
			id UUID PRIMARY KEY,
			product_id UUID NOT NULL REFERENCES products(id),
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE INDEX IF NOT EXISTS idx_subprojects_product_id ON product_subprojects (product_id);

		CREATE TABLE IF NOT EXISTS product_admin_requests (
			id UUID PRIMARY KEY,
			product_id UUID NOT NULL REFERENCES products(id),
			subject_user_id UUID NOT NULL REFERENCES users(id),
			requested_by_user_id UUID NOT NULL REFERENCES users(id),
			status TEXT NOT NULL DEFAULT 'pending',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			decided_at TIMESTAMPTZ,
			decided_by_user_id UUID REFERENCES users(id)
		);
		CREATE INDEX IF NOT EXISTS idx_product_admin_requests_product_id ON product_admin_requests (product_id);
		CREATE INDEX IF NOT EXISTS idx_product_admin_requests_status ON product_admin_requests (status);

		CREATE TABLE IF NOT EXISTS user_product_subscriptions (
			id UUID PRIMARY KEY,
			user_id UUID NOT NULL REFERENCES users(id),
			product_id UUID NOT NULL REFERENCES products(id),
			subscripted BOOLEAN NOT NULL DEFAULT false,
			renewed BOOLEAN NOT NULL DEFAULT false,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			UNIQUE (user_id, product_id)
		);
		ALTER TABLE user_product_subscriptions ADD COLUMN IF NOT EXISTS notes TEXT NOT NULL DEFAULT '';

		-- Per-user content grants for a product (e.g. interview lessons).
		-- path is a content route path without extension, e.g.
		-- "java-algorithms/01-giris". A grant covers the path itself and
		-- everything beneath it. Admins/superadmins bypass grants entirely.
		CREATE TABLE IF NOT EXISTS product_content_grants (
			user_id    UUID NOT NULL REFERENCES users(id),
			product_id UUID NOT NULL REFERENCES products(id),
			path       TEXT NOT NULL,
			granted_by UUID,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			PRIMARY KEY (user_id, product_id, path)
		);

		CREATE TABLE IF NOT EXISTS token_revocations (
			jti        TEXT PRIMARY KEY,
			revoked_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			expires_at TIMESTAMPTZ NOT NULL
		);

		-- One row per issued JWT (written at Login, alongside token
		-- generation — see AuthService.Login), independent of
		-- token_revocations above (which only tracks logged-out tokens).
		-- Lets an admin see a user's session history: when/where they've
		-- logged in, and from a known device. Rows are never deleted on
		-- expiry — this is a login history, not a live-session cache; a
		-- row's own expires_at is just displayed, not enforced here
		-- (JWTManager.Verify independently rejects an expired token on
		-- every real request regardless of this table).
		CREATE TABLE IF NOT EXISTS sessions (
			jti         TEXT PRIMARY KEY,
			user_id     UUID NOT NULL REFERENCES users(id),
			created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
			expires_at  TIMESTAMPTZ NOT NULL,
			ip_address  TEXT NOT NULL DEFAULT '',
			user_agent  TEXT NOT NULL DEFAULT ''
		);
		CREATE INDEX IF NOT EXISTS idx_sessions_user_id ON sessions (user_id);
		ALTER TABLE sessions ADD COLUMN IF NOT EXISTS product_id UUID NULL;
		CREATE INDEX IF NOT EXISTS idx_sessions_product_id ON sessions (product_id, created_at);

		-- Generic key/value store for admin-editable runtime settings —
		-- starts with just the JWT token lifetime, but the shape supports
		-- adding more settings later without another migration.
		CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		INSERT INTO settings (key, value) VALUES ('jwt_ttl_minutes', '43200')
		ON CONFLICT (key) DO NOTHING;

		-- Project monitoring: where the product lives (site_url, shown as a
		-- link) and what to ping for uptime (health_url; falls back to
		-- site_url when empty). Both optional.
		ALTER TABLE products ADD COLUMN IF NOT EXISTS site_url TEXT NOT NULL DEFAULT '';
		ALTER TABLE products ADD COLUMN IF NOT EXISTS health_url TEXT NOT NULL DEFAULT '';
		-- When true, any existing platform-wide account may log in to this
		-- product and is subscribed automatically on its first login.
		ALTER TABLE products ADD COLUMN IF NOT EXISTS auto_subscribe_existing BOOLEAN NOT NULL DEFAULT false;

		-- Per-product usage events, recorded when a client app checks a
		-- user's access (/products/{id}/access, /grants/me) — i.e. each
		-- time someone opens/logs into that product. Throttled to one row
		-- per user+product per 10 minutes (see ProductMonitorRepository).
		CREATE TABLE IF NOT EXISTS product_activity (
			id          BIGSERIAL PRIMARY KEY,
			product_id  UUID NOT NULL REFERENCES products(id),
			user_id     UUID NOT NULL REFERENCES users(id),
			event       TEXT NOT NULL,
			ip_address  TEXT NOT NULL DEFAULT '',
			user_agent  TEXT NOT NULL DEFAULT '',
			created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE INDEX IF NOT EXISTS idx_product_activity_product_created ON product_activity (product_id, created_at DESC);

		-- Uptime history written by the background health checker; rows
		-- older than 7 days are pruned by the checker itself.
		CREATE TABLE IF NOT EXISTS product_health_checks (
			id           BIGSERIAL PRIMARY KEY,
			product_id   UUID NOT NULL REFERENCES products(id),
			url          TEXT NOT NULL,
			up           BOOLEAN NOT NULL,
			status_code  INT NOT NULL DEFAULT 0,
			latency_ms   INT NOT NULL DEFAULT 0,
			error        TEXT NOT NULL DEFAULT '',
			checked_at   TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE INDEX IF NOT EXISTS idx_product_health_product_checked ON product_health_checks (product_id, checked_at DESC);

		-- Sub-store portal: a shop can belong to a product (e.g. masinbaz.az),
		-- have its own public login URL (slug) and choose which identifiers
		-- its members log in with (comma list of tin,username,fin,phone).
		-- kind: 'diler' | 'magaza' (display only).
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS product_id UUID REFERENCES products(id);
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS slug TEXT NOT NULL DEFAULT '';
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT '';
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS login_methods TEXT NOT NULL DEFAULT '';
		CREATE UNIQUE INDEX IF NOT EXISTS idx_shops_slug ON shops (slug) WHERE slug <> '';
		-- Per-shop portal brute-force lock: after max_failed_attempts wrong
		-- passwords for one identifier, that identifier is locked for
		-- lock_minutes. max_failed_attempts = 0 disables the lock.
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS max_failed_attempts INT NOT NULL DEFAULT 5;
		ALTER TABLE shops ADD COLUMN IF NOT EXISTS lock_minutes INT NOT NULL DEFAULT 15;

		-- Portal login identifiers (optional, looked up only among the members
		-- of the shop being logged into, so not globally unique).
		ALTER TABLE users ADD COLUMN IF NOT EXISTS tin TEXT;
		ALTER TABLE users ADD COLUMN IF NOT EXISTS fin TEXT;

		-- Per-product accounts: product_id NULL = platform-wide account
		-- (admins + every account created before this). Uniqueness is per
		-- product, so the same username/email may exist once globally and
		-- once in each product.
		ALTER TABLE users ADD COLUMN IF NOT EXISTS product_id UUID NULL REFERENCES products(id);
		ALTER TABLE users DROP CONSTRAINT IF EXISTS users_username_key;
		ALTER TABLE users DROP CONSTRAINT IF EXISTS users_email_key;
		CREATE UNIQUE INDEX IF NOT EXISTS ux_users_username_global ON users (username) WHERE product_id IS NULL;
		CREATE UNIQUE INDEX IF NOT EXISTS ux_users_email_global ON users (email) WHERE product_id IS NULL;
		CREATE UNIQUE INDEX IF NOT EXISTS ux_users_username_product ON users (username, product_id) WHERE product_id IS NOT NULL;
		CREATE UNIQUE INDEX IF NOT EXISTS ux_users_email_product ON users (email, product_id) WHERE product_id IS NOT NULL;
	`)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

// SeedSuperadmin ensures exactly one bootstrap superadmin account exists.
// Idempotent: safe to call on every startup. passwordHash must already be
// bcrypt-hashed by the caller.
func SeedSuperadmin(db *sql.DB, id, username, passwordHash string) error {
	_, err := db.Exec(`
		INSERT INTO users (id, name, username, email, password_hash, system_role_id, status, created_at, updated_at)
		VALUES ($1, 'Superadmin', $2, $2 || '@platform-identity.local', $3, 1, 'ACTIVE', now(), now())
		ON CONFLICT (username) WHERE product_id IS NULL DO NOTHING
	`, id, username, passwordHash)
	if err != nil {
		return fmt.Errorf("seed superadmin: %w", err)
	}
	return nil
}
