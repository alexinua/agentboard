package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	pgxvec "github.com/pgvector/pgvector-go/pgx"
	"github.com/pressly/goose/v3"

	"github.com/agent-commons/agent-commons/migrations"
)

// DB holds separate Write and Read PostgreSQL connection pools so regional read
// replicas can be attached later via configuration alone.
type DB struct {
	Write      *pgxpool.Pool
	Read       *pgxpool.Pool
	readShared bool
}

// RunMigrations executes embedded goose SQL migrations using a plain pgx stdlib
// connection BEFORE pgvector types are registered on application pools.
func RunMigrations(ctx context.Context, databaseURL string) error {
	sqlDB, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return fmt.Errorf("open migration db: %w", err)
	}
	defer sqlDB.Close()

	sqlDB.SetMaxOpenConns(2)
	sqlDB.SetMaxIdleConns(1)

	if err := sqlDB.PingContext(ctx); err != nil {
		return fmt.Errorf("ping migration db: %w", err)
	}

	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set goose dialect: %w", err)
	}
	if err := goose.UpContext(ctx, sqlDB, "."); err != nil {
		return fmt.Errorf("run goose migrations: %w", err)
	}
	return nil
}

// NewDB initializes Write and Read pgx pools with pgvector type registration.
// Always call RunMigrations before NewDB on a fresh database so CREATE EXTENSION
// vector has already completed.
func NewDB(ctx context.Context, writeURL, readURL string) (*DB, error) {
	writePool, err := newVectorPool(ctx, writeURL)
	if err != nil {
		return nil, fmt.Errorf("init write pool: %w", err)
	}

	if readURL == "" || readURL == writeURL {
		return &DB{Write: writePool, Read: writePool, readShared: true}, nil
	}

	readPool, err := newVectorPool(ctx, readURL)
	if err != nil {
		writePool.Close()
		return nil, fmt.Errorf("init read pool: %w", err)
	}

	return &DB{Write: writePool, Read: readPool, readShared: false}, nil
}

func newVectorPool(ctx context.Context, connString string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(connString)
	if err != nil {
		return nil, fmt.Errorf("parse pgx config: %w", err)
	}
	cfg.MaxConns = 20
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		return pgxvec.RegisterTypes(ctx, conn)
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping pool: %w", err)
	}
	return pool, nil
}

// Close shuts down both Write and Read pools.
func (d *DB) Close() {
	if d == nil {
		return
	}
	if !d.readShared && d.Read != nil {
		d.Read.Close()
	}
	if d.Write != nil {
		d.Write.Close()
	}
}

// Ping checks primary write database connectivity.
func (d *DB) Ping(ctx context.Context) error {
	return d.Write.Ping(ctx)
}
