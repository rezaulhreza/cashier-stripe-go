package pgxstore_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/rezaulhreza/cashier-stripe-go/pgxstore"
)

const postgresURLEnv = "CASHIER_TEST_POSTGRES_URL"

// newPool returns a pool whose search_path is a fresh schema. The schema is
// dropped when the test ends. The test is skipped when no database is set.
func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv(postgresURLEnv)
	if url == "" {
		t.Skipf("%s is not set", postgresURLEnv)
	}
	ctx := context.Background()

	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("random schema name: %v", err)
	}
	schema := "cashier_" + hex.EncodeToString(suffix)

	execOnce(t, url, "create schema "+schema)
	t.Cleanup(func() { execOnce(t, url, "drop schema "+schema+" cascade") })

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("parse %s: %v", postgresURLEnv, err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func execOnce(t *testing.T, url, sql string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// newSchema creates the billable table with createTable, runs every migration
// for cfg and returns the pool.
func newSchema(t *testing.T, cfg pgxstore.Config, createTable string) *pgxpool.Pool {
	t.Helper()
	pool := newPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, createTable); err != nil {
		t.Fatalf("create billable table: %v", err)
	}
	runMigrations(t, pool, cfg)
	return pool
}

func runMigrations(t *testing.T, pool *pgxpool.Pool, cfg pgxstore.Config) {
	t.Helper()
	migrations, err := pgxstore.Migrations(cfg)
	if err != nil {
		t.Fatalf("Migrations: %v", err)
	}
	for _, m := range migrations {
		if err := m.Run(context.Background(), pool); err != nil {
			t.Fatalf("run %s: %v", m.Name, err)
		}
	}
}

func newStore(t *testing.T, pool *pgxpool.Pool, cfg pgxstore.Config) *pgxstore.Store {
	t.Helper()
	store, err := pgxstore.New(pool, cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return store
}

const createUsersBigint = `create table users (id bigint primary key, name text)`

func TestPostgresConformance(t *testing.T) {
	t.Parallel()
	pool := newSchema(t, pgxstore.Config{}, createUsersBigint)
	store := newStore(t, pool, pgxstore.Config{})

	cashiertest.TestStore(t, store, func(ctx context.Context, key any) error {
		_, err := pool.Exec(ctx, `insert into users (id, name) values ($1, 'Ada Lovelace')`, key)
		return err
	})
}

func TestPostgresUUIDKey(t *testing.T) {
	t.Parallel()
	const key = "1b4e28ba-2fa1-11d2-883f-0016e7a0c1b7"
	pool := newSchema(t, pgxstore.Config{}, `create table users (id uuid primary key, name text)`)
	store := newStore(t, pool, pgxstore.Config{})
	ctx := context.Background()

	if _, err := pool.Exec(ctx, `insert into users (id, name) values ($1, 'Ada Lovelace')`, key); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	id := "cus_u"
	if err := store.SetBillableStripeID(ctx, key, &id); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := store.FindBillableByStripeID(ctx, id)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got.Key != key {
		t.Errorf("Key = %#v, want %q", got.Key, key)
	}
}

func TestPostgresIntegerKeyTypes(t *testing.T) {
	t.Parallel()
	for _, typ := range []string{"smallint", "integer", "bigint"} {
		t.Run(typ, func(t *testing.T) {
			t.Parallel()
			pool := newSchema(t, pgxstore.Config{}, `create table users (id `+typ+` primary key, name text)`)
			store := newStore(t, pool, pgxstore.Config{})
			ctx := context.Background()

			if _, err := pool.Exec(ctx, `insert into users (id, name) values (5, 'Ada Lovelace')`); err != nil {
				t.Fatalf("insert user: %v", err)
			}
			id := "cus_i"
			if err := store.SetBillableStripeID(ctx, int64(5), &id); err != nil {
				t.Fatalf("set: %v", err)
			}
			got, err := store.FindBillableByStripeID(ctx, id)
			if err != nil {
				t.Fatalf("find: %v", err)
			}
			if got.Key != int64(5) {
				t.Errorf("Key = %#v, want int64(5)", got.Key)
			}
		})
	}
}

func TestStoreRejectsUnsupportedKeyType(t *testing.T) {
	t.Parallel()
	pool := newSchema(t, pgxstore.Config{}, `create table users (id numeric primary key, name text)`)
	store := newStore(t, pool, pgxstore.Config{})
	ctx := context.Background()

	if _, err := pool.Exec(ctx, `insert into users (id, name, stripe_id) values (5, 'Ada Lovelace', 'cus_n')`); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	got, err := store.FindBillableByStripeID(ctx, "cus_n")
	if err == nil {
		t.Fatalf("find returned %#v and no error, want an error for a numeric key", got)
	}
	if errors.Is(err, cashier.ErrBillableNotFound) {
		t.Errorf("error = %v, want one that is not ErrBillableNotFound", err)
	}
}

func TestCustomTableAndKeyNames(t *testing.T) {
	t.Parallel()
	cfg := pgxstore.Config{BillableTable: "accounts", BillableKey: "account_id", BillableForeignKey: "account_id"}
	pool := newSchema(t, cfg, `create table accounts (account_id bigint primary key, name text)`)
	store := newStore(t, pool, cfg)
	ctx := context.Background()

	if _, err := pool.Exec(ctx, `insert into accounts (account_id, name) values (7, 'Ada Lovelace')`); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	id := "cus_a"
	if err := store.SetBillableStripeID(ctx, int64(7), &id); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := store.FindBillableByStripeID(ctx, id)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got.Key != int64(7) {
		t.Errorf("Key = %#v, want int64(7)", got.Key)
	}

	for _, name := range []string{"accounts_stripe_id_index", "subscriptions_account_id_stripe_status_index"} {
		var found string
		err := pool.QueryRow(ctx,
			`select indexname from pg_indexes where schemaname = current_schema() and indexname = $1`, name,
		).Scan(&found)
		if err != nil {
			t.Errorf("index %s: %v", name, err)
		}
	}
}

func TestStoreReadsTimestampsInConfiguredLocation(t *testing.T) {
	t.Parallel()
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	tests := []struct {
		name string
		loc  *time.Location
		want time.Time
	}{
		{"configured zone", london, time.Date(2026, 7, 1, 10, 0, 0, 0, london)},
		{"default is UTC", nil, time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := pgxstore.Config{Location: tt.loc}
			pool := newSchema(t, cfg, createUsersBigint)
			store := newStore(t, pool, cfg)
			ctx := context.Background()

			_, err := pool.Exec(ctx, `insert into users (id, name, stripe_id, trial_ends_at)
				values (1, 'Ada Lovelace', 'cus_t', '2026-07-01 10:00:00')`)
			if err != nil {
				t.Fatalf("insert user: %v", err)
			}
			got, err := store.FindBillableByStripeID(ctx, "cus_t")
			if err != nil {
				t.Fatalf("find: %v", err)
			}
			if got.TrialEndsAt == nil {
				t.Fatal("TrialEndsAt is nil")
			}
			if !got.TrialEndsAt.Equal(tt.want) {
				t.Errorf("TrialEndsAt = %v, want %v", got.TrialEndsAt, tt.want)
			}
			if got.TrialEndsAt.Location().String() != tt.want.Location().String() {
				t.Errorf("TrialEndsAt location = %v, want %v", got.TrialEndsAt.Location(), tt.want.Location())
			}
		})
	}
}

func TestStoreReadsPaymentMethodColumns(t *testing.T) {
	t.Parallel()
	pool := newSchema(t, pgxstore.Config{}, createUsersBigint)
	store := newStore(t, pool, pgxstore.Config{})
	ctx := context.Background()

	_, err := pool.Exec(ctx, `insert into users (id, name, stripe_id, pm_type, pm_last_four)
		values (1, 'Ada Lovelace', 'cus_p', 'visa', '4242')`)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	got, err := store.FindBillableByStripeID(ctx, "cus_p")
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got.PMType == nil || *got.PMType != "visa" {
		t.Errorf("PMType = %v, want visa", got.PMType)
	}
	if got.PMLastFour == nil || *got.PMLastFour != "4242" {
		t.Errorf("PMLastFour = %v, want 4242", got.PMLastFour)
	}
}

// unusedDB is a non-nil DB for tests that build a Store and never query.
type unusedDB struct{ pgxstore.DB }

func TestNewRejectsNilDB(t *testing.T) {
	t.Parallel()
	store, err := pgxstore.New(nil, pgxstore.Config{})
	if !errors.Is(err, cashier.ErrMissingConfig) {
		t.Errorf("New error = %v, want one that wraps cashier.ErrMissingConfig", err)
	}
	if store != nil {
		t.Errorf("New store = %v, want nil", store)
	}
}

func TestNewRejectsUnsafeIdentifiers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		cfg  pgxstore.Config
	}{
		{"table", pgxstore.Config{BillableTable: "users; drop table x"}},
		{"key", pgxstore.Config{BillableKey: "id--"}},
		{"foreign key", pgxstore.Config{BillableForeignKey: "1user"}},
		{"table too long", pgxstore.Config{BillableTable: strings.Repeat("a", 64)}},
		{"table index name too long", pgxstore.Config{BillableTable: strings.Repeat("a", 48)}},
		{"foreign key index name too long", pgxstore.Config{BillableForeignKey: strings.Repeat("a", 30)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := pgxstore.New(unusedDB{}, tt.cfg); !errors.Is(err, pgxstore.ErrInvalidIdentifier) {
				t.Errorf("New error = %v, want one that wraps ErrInvalidIdentifier", err)
			}
			if _, err := pgxstore.Migrations(tt.cfg); !errors.Is(err, pgxstore.ErrInvalidIdentifier) {
				t.Errorf("Migrations error = %v, want one that wraps ErrInvalidIdentifier", err)
			}
		})
	}
}

func TestNewAcceptsLongestNames(t *testing.T) {
	t.Parallel()
	cfg := pgxstore.Config{
		BillableTable:      strings.Repeat("a", 47),
		BillableKey:        strings.Repeat("k", 63),
		BillableForeignKey: strings.Repeat("f", 29),
	}
	if _, err := pgxstore.New(unusedDB{}, cfg); err != nil {
		t.Errorf("New: %v", err)
	}
	if _, err := pgxstore.Migrations(cfg); err != nil {
		t.Errorf("Migrations: %v", err)
	}
}

func TestStoreWrapsNotFound(t *testing.T) {
	t.Parallel()
	pool := newSchema(t, pgxstore.Config{}, createUsersBigint)
	store := newStore(t, pool, pgxstore.Config{})

	_, err := store.FindBillableByStripeID(context.Background(), "cus_none")
	if !errors.Is(err, cashier.ErrBillableNotFound) {
		t.Errorf("error = %v, want one that wraps cashier.ErrBillableNotFound", err)
	}
}

func TestPostgresUUIDSubscriptions(t *testing.T) {
	t.Parallel()
	const key = "1b4e28ba-2fa1-11d2-883f-0016e7a0c1b7"
	cfg := pgxstore.Config{BillableKeyType: "uuid"}
	pool := newSchema(t, cfg, `create table users (id uuid primary key, name text)`)
	store := newStore(t, pool, cfg)
	ctx := context.Background()

	var typ string
	err := pool.QueryRow(ctx, `select data_type from information_schema.columns
		where table_schema = current_schema() and table_name = 'subscriptions' and column_name = 'user_id'`).Scan(&typ)
	if err != nil || typ != "uuid" {
		t.Fatalf("subscriptions.user_id type = %q, %v; want uuid", typ, err)
	}
	created := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	sub := &cashier.Subscription{BillableKey: key, Type: "default", StripeID: "sub_u", StripeStatus: "active", CreatedAt: &created, UpdatedAt: &created}
	if err := store.CreateSubscription(ctx, sub); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := store.Subscriptions(ctx, cashier.SubscriptionQuery{BillableKey: key})
	if err != nil || len(got) != 1 {
		t.Fatalf("Subscriptions = %d, %v; want 1", len(got), err)
	}
	if got[0].BillableKey != key {
		t.Errorf("BillableKey = %#v, want %q", got[0].BillableKey, key)
	}
}

func TestPostgresSubscriptionTimesRoundTrip(t *testing.T) {
	t.Parallel()
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	cfg := pgxstore.Config{Location: london}
	pool := newSchema(t, cfg, createUsersBigint)
	store := newStore(t, pool, cfg)
	ctx := context.Background()

	// 09:00 UTC is 10:00 in London in July.
	trial := time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC)
	sub := &cashier.Subscription{BillableKey: int64(1), Type: "default", StripeID: "sub_t", StripeStatus: "trialing", TrialEndsAt: &trial, CreatedAt: &trial, UpdatedAt: &trial}
	if err := store.CreateSubscription(ctx, sub); err != nil {
		t.Fatalf("create: %v", err)
	}
	var wall string
	if err := pool.QueryRow(ctx, `select to_char(trial_ends_at, 'HH24:MI') from subscriptions`).Scan(&wall); err != nil {
		t.Fatalf("read column: %v", err)
	}
	if wall != "10:00" {
		t.Errorf("stored wall clock = %s, want 10:00", wall)
	}
	got, err := store.Subscriptions(ctx, cashier.SubscriptionQuery{StripeID: "sub_t"})
	if err != nil || len(got) != 1 {
		t.Fatalf("Subscriptions = %d, %v; want 1", len(got), err)
	}
	if !got[0].TrialEndsAt.Equal(trial) {
		t.Errorf("TrialEndsAt = %v, want %v", got[0].TrialEndsAt, trial)
	}
	onTrial, err := store.Subscriptions(ctx, cashier.SubscriptionQuery{Scopes: []cashier.SubscriptionScope{cashier.ScopeOnTrial}, Now: trial.Add(-time.Minute)})
	if err != nil || len(onTrial) != 1 {
		t.Errorf("on trial a minute before the end = %d, %v; want 1", len(onTrial), err)
	}
}

func TestBillableKeyTypeValidation(t *testing.T) {
	t.Parallel()
	for _, typ := range []string{"", "bigint", "uuid", "text"} {
		if _, err := pgxstore.Migrations(pgxstore.Config{BillableKeyType: typ}); err != nil {
			t.Errorf("BillableKeyType %q: %v", typ, err)
		}
	}
	for _, typ := range []string{"integer", "uuid; drop table x", "UUID"} {
		if _, err := pgxstore.Migrations(pgxstore.Config{BillableKeyType: typ}); !errors.Is(err, pgxstore.ErrInvalidIdentifier) {
			t.Errorf("BillableKeyType %q: error = %v, want ErrInvalidIdentifier", typ, err)
		}
	}
}
