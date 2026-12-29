// Package db — подключение к PostgreSQL по DATABASE_URL.
//
// На проверке платформа сама поднимает базу и передаёт её адрес; локально его задаёт compose.yaml.
package db

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"time"

	_ "github.com/lib/pq" // драйвер PostgreSQL для database/sql
)

const schema = `
CREATE TABLE IF NOT EXISTS fleet_records (
 dataset text NOT NULL,
 id text NOT NULL,
 alt text,
 payload jsonb NOT NULL,
 PRIMARY KEY(dataset,id),
 UNIQUE(dataset,alt)
);
`

const timeout = 5 * time.Second

// URL — адрес базы из DATABASE_URL, без неё — локальная база. База на проверке и в compose.yaml
// работает без TLS, а драйвер по умолчанию его требует: если sslmode в адресе не задан, ставим disable.
func URL() string {
	raw := os.Getenv("DATABASE_URL")
	if raw == "" {
		raw = "postgresql://app:app@localhost:5432/app"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	if q.Get("sslmode") == "" {
		q.Set("sslmode", "disable")
	}
	if q.Get("connect_timeout") == "" {
		q.Set("connect_timeout", "5")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// Connect открывает пул соединений и проверяет, что база отвечает.
func Connect(ctx context.Context) (*sql.DB, error) {
	pool, err := sql.Open("postgres", URL())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := pool.PingContext(ctx); err != nil {
		_ = pool.Close()
		return nil, err
	}
	return pool, nil
}

// Migrate создаёт схему; повторный запуск ничего не меняет.
func Migrate(ctx context.Context, pool *sql.DB) error {
	_, err := pool.ExecContext(ctx, schema)
	return err
}

// Ping отвечает, доступна ли база.
func Ping(ctx context.Context, pool *sql.DB) bool {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, err := pool.ExecContext(ctx, "SELECT 1")
	return err == nil
}

