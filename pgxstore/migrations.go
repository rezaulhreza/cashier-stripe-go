package pgxstore

import (
	"context"
	"fmt"
)

// Migration is one named step of the schema. Each statement is one SQL
// command. A Migration holds plain data and is not safe for concurrent writes.
type Migration struct {
	// Name is unique, and the names sort in the order to run the migrations.
	Name string
	// Statements run in order, one SQL command each.
	Statements []string
}

// Run executes the statements of m in order on db and stops at the first
// error. Run does not record that m ran, and it is not safe to run twice. Wrap
// db in a transaction if you want all-or-nothing.
func (m Migration) Run(ctx context.Context, db DB) error {
	for i, stmt := range m.Statements {
		if _, err := db.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("pgxstore: migration %s, statement %d: %w", m.Name, i+1, err)
		}
	}
	return nil
}

// Migrations returns the migrations that add the billing columns to your
// billable table and create the subscriptions and subscription_items tables,
// in the order to run them. It returns an error that wraps
// [ErrInvalidIdentifier] if a name in cfg is not a plain identifier.
//
// The migrations are for new databases only. A database that already has
// these tables and columns must skip them, because they do not check for what
// exists. Nothing in this package runs them for you, and [New] never does.
// Run them with your own migration tool, or call [Migration.Run] once for
// each.
//
// The subscriptions and subscription_items tables hold the billable's key in a
// bigint column, so they suit integer keys. If your keys are uuid or text,
// change that column type in your own copy of the migration.
//
// A released migration is never edited. A later change to the schema arrives
// as a new migration at the end of the list.
func Migrations(cfg Config) ([]Migration, error) {
	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	table := quote(cfg.BillableTable)
	fk := cfg.BillableForeignKey
	return []Migration{
		{
			Name: "20261203000001_add_billing_columns",
			Statements: []string{
				fmt.Sprintf(`alter table %s
	add column stripe_id varchar(255) null,
	add column pm_type varchar(255) null,
	add column pm_last_four varchar(4) null,
	add column trial_ends_at timestamp(0) without time zone null`, table),
				fmt.Sprintf(`create index %s on %s (stripe_id)`, quote(cfg.billableIndexName()), table),
			},
		},
		{
			Name: "20261203000002_create_subscriptions_table",
			Statements: []string{
				fmt.Sprintf(`create table subscriptions (
	id bigserial primary key,
	%s bigint not null,
	type varchar(255) not null,
	stripe_id varchar(255) not null,
	stripe_status varchar(255) not null,
	stripe_price varchar(255) null,
	quantity integer null,
	trial_ends_at timestamp(0) without time zone null,
	ends_at timestamp(0) without time zone null,
	created_at timestamp(0) without time zone null,
	updated_at timestamp(0) without time zone null
)`, quote(fk)),
				`alter table subscriptions add constraint subscriptions_stripe_id_unique unique (stripe_id)`,
				fmt.Sprintf(`create index %s on subscriptions (%s, stripe_status)`, quote(cfg.subscriptionsIndexName()), quote(fk)),
			},
		},
		{
			Name: "20261203000003_create_subscription_items_table",
			Statements: []string{
				`create table subscription_items (
	id bigserial primary key,
	subscription_id bigint not null,
	stripe_id varchar(255) not null,
	stripe_product varchar(255) not null,
	stripe_price varchar(255) not null,
	meter_id varchar(255) null,
	quantity integer null,
	meter_event_name varchar(255) null,
	created_at timestamp(0) without time zone null,
	updated_at timestamp(0) without time zone null
)`,
				`alter table subscription_items add constraint subscription_items_stripe_id_unique unique (stripe_id)`,
				`create index subscription_items_subscription_id_stripe_price_index on subscription_items (subscription_id, stripe_price)`,
			},
		},
	}, nil
}
