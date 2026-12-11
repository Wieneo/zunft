// Package testdb starts a throwaway Postgres (with pgvector) for integration tests and applies
// all migrations. Tests are skipped when Docker isn't available.
package testdb

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"zunft/internal/db"
)

// Image is the same Postgres image as in deploy/docker-compose.yml.
const Image = "pgvector/pgvector:pg18"

// New returns a pool on a fresh, fully migrated database.
func New(t *testing.T) *pgxpool.Pool {
	t.Helper()
	testcontainers.SkipIfProviderIsNotHealthy(t)
	ctx := t.Context()
	pg, err := tcpostgres.Run(ctx, Image,
		tcpostgres.WithDatabase("zunft"), tcpostgres.WithUsername("zunft"), tcpostgres.WithPassword("zunft"),
		tcpostgres.BasicWaitStrategies())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(pg) })
	url, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}
