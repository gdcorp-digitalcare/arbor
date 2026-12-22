package postgres

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ParsePoolConfig is the pool configuration for url, with the node's query
// execution mode applied. K-23: pgx's default mode prepares each Go statement
// by name and the server keeps its generic plan, which a connection that
// prepared the statement while the tables were young keeps after they grow.
// cache_describe caches only the statement's description and sends each call
// as an unnamed statement, so the server plans every call for its values; the
// internal plans of a procedure's own statements are unaffected. A url that
// sets default_query_exec_mode itself keeps the operator's choice. The node
// and the tests' pools both open through it, so the tests run the mode
// production runs.
func ParsePoolConfig(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(url, "default_query_exec_mode") {
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheDescribe
	}
	return cfg, nil
}

// NewPool opens a pool on url through ParsePoolConfig.
func NewPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := ParsePoolConfig(url)
	if err != nil {
		return nil, err
	}
	return pgxpool.NewWithConfig(ctx, cfg)
}
