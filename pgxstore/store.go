// Package pgxstore is a [cashier.Store] for Postgres, built on pgx. It reads
// and writes the billing columns of your billable table, and it ships the
// schema migrations that create them.
//
// This is the only package of the module that imports pgx.
package pgxstore

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

// ErrInvalidIdentifier reports a table or column name that is not a plain
// Postgres identifier: a letter or underscore, then letters, digits or
// underscores, at most 63 bytes in all. A name also fails when an index name
// that [Migrations] derives from it would pass 63 bytes, the Postgres limit.
var ErrInvalidIdentifier = errors.New("pgxstore: invalid identifier")

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

// DB is the part of pgx that the store needs. A *pgxpool.Pool, a *pgx.Conn and
// a pgx.Tx all satisfy it.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Config names the billable table and its columns. A zero field takes its
// default. Every name must be a plain identifier, because the store puts it
// into SQL text. The store quotes each name, so names are case-sensitive:
// "Users" is not "users". A Config holds plain data and is not safe for
// concurrent writes.
type Config struct {
	// BillableTable is the table that holds the billing columns. The default
	// is "users".
	BillableTable string

	// BillableKey is the primary key column of BillableTable. The default is
	// "id". It may be an integer, uuid or text column.
	BillableKey string

	// BillableForeignKey is the column that points at the billable's key in
	// the tables that [Migrations] creates. The default is "user_id". The
	// column is a bigint, so the generated tables suit integer keys. If your
	// keys are uuid or text, change the column type in your own copy of the
	// migration.
	BillableForeignKey string

	// Location is the time zone of the timestamp columns, which hold no zone.
	// The default is [time.UTC].
	Location *time.Location
}

// withDefaults returns cfg with its defaults filled in, or an error that wraps
// [ErrInvalidIdentifier].
func (cfg Config) withDefaults() (Config, error) {
	if cfg.BillableTable == "" {
		cfg.BillableTable = "users"
	}
	if cfg.BillableKey == "" {
		cfg.BillableKey = "id"
	}
	if cfg.BillableForeignKey == "" {
		cfg.BillableForeignKey = "user_id"
	}
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	for _, name := range []string{cfg.BillableTable, cfg.BillableKey, cfg.BillableForeignKey,
		cfg.billableIndexName(), cfg.subscriptionsIndexName()} {
		if !identifier.MatchString(name) {
			return Config{}, fmt.Errorf("%w: %q", ErrInvalidIdentifier, name)
		}
	}
	return cfg, nil
}

func (cfg Config) billableIndexName() string { return cfg.BillableTable + "_stripe_id_index" }

func (cfg Config) subscriptionsIndexName() string {
	return "subscriptions_" + cfg.BillableForeignKey + "_stripe_status_index"
}

// Store is a [cashier.Store] on Postgres. It never creates or changes tables;
// see [Migrations]. It is safe for concurrent use when its DB is.
type Store struct {
	db      DB
	loc     *time.Location
	findSQL string
	setSQL  string
}

var _ cashier.Store = (*Store)(nil)

// New returns a Store that uses db. It returns an error that wraps
// [cashier.ErrMissingConfig] if db is nil, and one that wraps
// [ErrInvalidIdentifier] if a name in cfg is not a plain identifier.
func New(db DB, cfg Config) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("pgxstore: db is nil: %w", cashier.ErrMissingConfig)
	}
	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	table := quote(cfg.BillableTable)
	key := quote(cfg.BillableKey)
	return &Store{
		db:      db,
		loc:     cfg.Location,
		findSQL: fmt.Sprintf(`select %s, stripe_id, pm_type, pm_last_four, trial_ends_at from %s where stripe_id = $1`, key, table),
		setSQL:  fmt.Sprintf(`update %s set stripe_id = $1 where %s = $2`, table, key),
	}, nil
}

// FindBillableByStripeID implements [cashier.Store]. The Key of the record is
// an int64 for an integer key column, and a string for a uuid or text column.
func (s *Store) FindBillableByStripeID(ctx context.Context, stripeID string) (*cashier.BillableRecord, error) {
	var (
		rec   cashier.BillableRecord
		key   any
		trial *time.Time
	)
	err := s.db.QueryRow(ctx, s.findSQL, stripeID).Scan(&key, &rec.StripeID, &rec.PMType, &rec.PMLastFour, &trial)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("pgxstore: stripe id %q: %w", stripeID, cashier.ErrBillableNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("pgxstore: find billable: %w", err)
	}
	if rec.Key, err = normaliseKey(key); err != nil {
		return nil, err
	}
	if trial != nil {
		// The column has no zone, and pgx reads it as UTC. Keep the wall
		// clock and attach the configured zone.
		t := time.Date(trial.Year(), trial.Month(), trial.Day(),
			trial.Hour(), trial.Minute(), trial.Second(), trial.Nanosecond(), s.loc)
		rec.TrialEndsAt = &t
	}
	return &rec, nil
}

// SetBillableStripeID implements [cashier.Store]. The key must have a type
// that suits the key column: an integer, or a string for a uuid or text
// column.
func (s *Store) SetBillableStripeID(ctx context.Context, key any, stripeID *string) error {
	tag, err := s.db.Exec(ctx, s.setSQL, stripeID, key)
	if err != nil {
		return fmt.Errorf("pgxstore: set stripe id: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("pgxstore: key %v: %w", key, cashier.ErrBillableNotFound)
	}
	return nil
}

//nolint:misspell // Sanitize is the pgx method name.
func quote(name string) string { return pgx.Identifier{name}.Sanitize() }

// normaliseKey turns the value that pgx scans for the key column into the
// int64 or string that [cashier.BillableRecord] documents. For a key column,
// pgx gives an int16, int32 or int64, a [16]byte for uuid, or a string. A key
// of any other type, such as a numeric column, is an error.
func normaliseKey(key any) (any, error) {
	switch v := key.(type) {
	case int16:
		return int64(v), nil
	case int32:
		return int64(v), nil
	case int64, string:
		return v, nil
	case [16]byte:
		return fmt.Sprintf("%x-%x-%x-%x-%x", v[0:4], v[4:6], v[6:8], v[8:10], v[10:16]), nil
	default:
		return nil, fmt.Errorf("pgxstore: key column type %T is not an integer, uuid or text", key)
	}
}
