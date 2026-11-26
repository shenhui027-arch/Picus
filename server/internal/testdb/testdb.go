// Package testdb provisions disposable PostgreSQL databases for tests.
package testdb

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/store"
)

const env = "PICUS_TEST_DATABASE_URL"

// Enabled reports whether database integration tests are configured.
func Enabled() bool { return os.Getenv(env) != "" }

// Suite owns one migrated database for a test package.
type Suite struct {
	packageName string
	template    bool
	once        sync.Once
	db          database
	pool        *pgxpool.Pool
	err         error
}

// New shares a migrated database across the package's tests.
func New(packageName string) *Suite { return &Suite{packageName: packageName} }

// NewTemplate serves tests that need a fresh copy of the migrated schema per fixture.
func NewTemplate(packageName string) *Suite {
	return &Suite{packageName: packageName, template: true}
}

// Run runs a package whose tests open the database lazily through Pool.
func (s *Suite) Run(m *testing.M) int {
	defer s.Close()
	return m.Run()
}

// Open initializes the shared pool for package setup in TestMain. It returns nil
// when database integration tests are disabled.
func (s *Suite) Open() *pgxpool.Pool {
	if !Enabled() {
		return nil
	}
	s.init()
	if s.err != nil {
		panic(s.err)
	}
	return s.pool
}

// Pool gets the test database, skipping the test if no test server is configured.
func (s *Suite) Pool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	require(t)
	s.init()
	if s.err != nil {
		t.Fatal(s.err)
	}
	if !s.template {
		return s.pool
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	db := createForTest(t, ctx, s.packageName, s.db.name)
	pool, err := pgxpool.New(ctx, db.url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func (s *Suite) init() {
	s.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s.db, s.err = create(ctx, s.packageName, "")
		if s.err != nil {
			return
		}
		pool, err := store.Open(ctx, s.db.url)
		if err != nil {
			s.err = errors.Join(err, s.db.drop())
			s.db = database{}
			return
		}
		if s.template {
			pool.Close()
			return
		}
		s.pool = pool
	})
}

func (s *Suite) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
	if s.db.drop != nil {
		if err := s.db.drop(); err != nil {
			panic(err)
		}
	}
}

// Empty creates an unmigrated database for a test that exercises migrations itself.
func Empty(t testing.TB, packageName string) string {
	t.Helper()
	require(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	return createForTest(t, ctx, packageName, "").url
}

func require(t testing.TB) {
	t.Helper()
	if !Enabled() {
		t.Skip(env + " is not set")
	}
}

type database struct {
	name string
	url  string
	drop func() error
}

func createForTest(t testing.TB, ctx context.Context, packageName, template string) database {
	t.Helper()
	db, err := create(ctx, packageName, template)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.drop(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func create(ctx context.Context, packageName, template string) (database, error) {
	base := os.Getenv(env)
	target, err := url.Parse(base)
	if err != nil || (target.Scheme != "postgres" && target.Scheme != "postgresql") {
		return database{}, fmt.Errorf("invalid %s", env)
	}
	config, err := pgxpool.ParseConfig(base)
	if err != nil {
		return database{}, fmt.Errorf("invalid %s", env)
	}

	var nonce [8]byte
	rand.Read(nonce[:])
	name := fmt.Sprintf("picus_test_%s_%d_%x", packageName, os.Getpid(), nonce)
	if len(name) > 63 {
		return database{}, fmt.Errorf("test database name is too long for package %s", packageName)
	}
	quoted := pgx.Identifier{name}.Sanitize()
	target.Path, target.RawPath = "/"+name, ""
	query := target.Query()
	query.Del("dbname")
	query.Del("database")
	target.RawQuery = query.Encode()

	statement := "CREATE DATABASE " + quoted
	if template != "" {
		statement += " TEMPLATE " + pgx.Identifier{template}.Sanitize()
	}
	if err := exec(ctx, config.ConnConfig, statement); err != nil {
		return database{}, fmt.Errorf("create test database %s: %w", name, err)
	}
	return database{name: name, url: target.String(), drop: func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := exec(ctx, config.ConnConfig, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			return fmt.Errorf("drop test database %s: %w", name, err)
		}
		return nil
	}}, nil
}

func exec(ctx context.Context, config *pgx.ConnConfig, statement string) error {
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, statement)
	return err
}
