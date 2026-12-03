package pgxstore_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/rezaulhreza/cashier-stripe-go/pgxstore"
)

func TestMigrationNames(t *testing.T) {
	t.Parallel()
	migrations, err := pgxstore.Migrations(pgxstore.Config{})
	if err != nil {
		t.Fatalf("Migrations: %v", err)
	}
	var got []string
	for _, m := range migrations {
		got = append(got, m.Name)
		if len(m.Statements) == 0 {
			t.Errorf("%s has no statements", m.Name)
		}
	}
	want := []string{
		"20261203000001_add_billing_columns",
		"20261203000002_create_subscriptions_table",
		"20261203000003_create_subscription_items_table",
	}
	if !slices.Equal(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
}

func TestMigrationsCreateSchema(t *testing.T) {
	t.Parallel()
	pool := newSchema(t, pgxstore.Config{}, createUsersBigint)
	ctx := context.Background()

	const (
		varchar   = "character varying(255)"
		timestamp = "timestamp(0) without time zone"
	)
	columns := []struct {
		table, column, typ string
		nullable           bool
	}{
		{"users", "stripe_id", varchar, true},
		{"users", "pm_type", varchar, true},
		{"users", "pm_last_four", "character varying(4)", true},
		{"users", "trial_ends_at", timestamp, true},

		{"subscriptions", "id", "bigint", false},
		{"subscriptions", "user_id", "bigint", false},
		{"subscriptions", "type", varchar, false},
		{"subscriptions", "stripe_id", varchar, false},
		{"subscriptions", "stripe_status", varchar, false},
		{"subscriptions", "stripe_price", varchar, true},
		{"subscriptions", "quantity", "integer", true},
		{"subscriptions", "trial_ends_at", timestamp, true},
		{"subscriptions", "ends_at", timestamp, true},
		{"subscriptions", "created_at", timestamp, true},
		{"subscriptions", "updated_at", timestamp, true},

		{"subscription_items", "id", "bigint", false},
		{"subscription_items", "subscription_id", "bigint", false},
		{"subscription_items", "stripe_id", varchar, false},
		{"subscription_items", "stripe_product", varchar, false},
		{"subscription_items", "stripe_price", varchar, false},
		{"subscription_items", "meter_id", varchar, true},
		{"subscription_items", "quantity", "integer", true},
		{"subscription_items", "meter_event_name", varchar, true},
		{"subscription_items", "created_at", timestamp, true},
		{"subscription_items", "updated_at", timestamp, true},
	}
	for _, c := range columns {
		var typ string
		var notNull bool
		err := pool.QueryRow(ctx, `select format_type(a.atttypid, a.atttypmod), a.attnotnull
			from pg_attribute a
			where a.attrelid = to_regclass($1) and a.attname = $2 and not a.attisdropped`,
			c.table, c.column).Scan(&typ, &notNull)
		if err != nil {
			t.Errorf("%s.%s: %v", c.table, c.column, err)
			continue
		}
		if typ != c.typ || notNull == c.nullable {
			t.Errorf("%s.%s = %s (nullable %t), want %s (nullable %t)", c.table, c.column, typ, !notNull, c.typ, c.nullable)
		}
	}

	var order []string
	rows, err := pool.Query(ctx, `select attname from pg_attribute
		where attrelid = to_regclass('subscription_items') and attnum > 0 and not attisdropped
		order by attnum`)
	if err != nil {
		t.Fatalf("subscription_items columns: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan: %v", err)
		}
		order = append(order, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("subscription_items columns: %v", err)
	}
	wantOrder := []string{"id", "subscription_id", "stripe_id", "stripe_product", "stripe_price",
		"meter_id", "quantity", "meter_event_name", "created_at", "updated_at"}
	if !slices.Equal(order, wantOrder) {
		t.Errorf("subscription_items column order = %v, want %v", order, wantOrder)
	}

	indexes := []struct{ name, columns string }{
		{"users_stripe_id_index", "(stripe_id)"},
		{"subscriptions_user_id_stripe_status_index", "(user_id, stripe_status)"},
		{"subscription_items_subscription_id_stripe_price_index", "(subscription_id, stripe_price)"},
	}
	for _, ix := range indexes {
		var def string
		err := pool.QueryRow(ctx,
			`select indexdef from pg_indexes where schemaname = current_schema() and indexname = $1`, ix.name,
		).Scan(&def)
		if err != nil {
			t.Errorf("index %s: %v", ix.name, err)
			continue
		}
		if !strings.HasSuffix(def, "USING btree "+ix.columns) || strings.Contains(def, "UNIQUE") {
			t.Errorf("index %s = %q, want a non-unique btree index on %s", ix.name, def, ix.columns)
		}
	}

	constraints := []struct{ name, kind, columns string }{
		{"subscriptions_pkey", "p", "id"},
		{"subscription_items_pkey", "p", "id"},
		{"subscriptions_stripe_id_unique", "u", "stripe_id"},
		{"subscription_items_stripe_id_unique", "u", "stripe_id"},
	}
	for _, c := range constraints {
		var kind, columns string
		err := pool.QueryRow(ctx, `select c.contype::text, string_agg(a.attname, ', ')
			from pg_constraint c
			join pg_attribute a on a.attrelid = c.conrelid and a.attnum = any (c.conkey)
			where c.conname = $1 and c.connamespace = current_schema()::regnamespace
			group by c.contype`, c.name).Scan(&kind, &columns)
		if err != nil {
			t.Errorf("constraint %s: %v", c.name, err)
			continue
		}
		if kind != c.kind || columns != c.columns {
			t.Errorf("constraint %s = %s on %s, want %s on %s", c.name, kind, columns, c.kind, c.columns)
		}
	}
}
