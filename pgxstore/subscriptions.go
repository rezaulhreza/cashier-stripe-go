package pgxstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
)

// SetBillablePaymentMethod implements [cashier.Store].
func (s *Store) SetBillablePaymentMethod(ctx context.Context, key any, pmType, pmLastFour *string) error {
	return s.updateBillable(ctx, "set payment method", key, s.sql.setPaymentMethod, pmType, pmLastFour, key)
}

// SetBillableTrialEndsAt implements [cashier.Store].
func (s *Store) SetBillableTrialEndsAt(ctx context.Context, key any, trialEndsAt *time.Time) error {
	return s.updateBillable(ctx, "set trial end", key, s.sql.setTrial, s.toColumn(trialEndsAt), key)
}

func (s *Store) updateBillable(ctx context.Context, op string, key any, sql string, args ...any) error {
	tag, err := s.db.Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("pgxstore: %s: %w", op, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("pgxstore: key %v: %w", key, cashier.ErrBillableNotFound)
	}
	return nil
}

// Billables implements [cashier.Store]. The records come in no fixed order.
func (s *Store) Billables(ctx context.Context, q cashier.BillableQuery) ([]*cashier.BillableRecord, error) {
	var cond string
	switch q.Scope {
	case cashier.ScopeOnGenericTrial:
		cond = `trial_ends_at > $1`
	case cashier.ScopeExpiredGenericTrial:
		cond = `trial_ends_at < $1`
	default:
		return nil, nil
	}
	rows, err := s.db.Query(ctx, s.sql.billables+cond, s.toColumn(&q.Now))
	if err != nil {
		return nil, fmt.Errorf("pgxstore: billables: %w", err)
	}
	defer rows.Close()
	var out []*cashier.BillableRecord
	for rows.Next() {
		var (
			rec   cashier.BillableRecord
			key   any
			trial *time.Time
		)
		if err := rows.Scan(&key, &rec.StripeID, &rec.PMType, &rec.PMLastFour, &trial); err != nil {
			return nil, fmt.Errorf("pgxstore: billables: %w", err)
		}
		if rec.Key, err = normaliseKey(key); err != nil {
			return nil, err
		}
		rec.TrialEndsAt = s.fromColumn(trial)
		out = append(out, &rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgxstore: billables: %w", err)
	}
	return out, nil
}

// Subscriptions implements [cashier.Store].
func (s *Store) Subscriptions(ctx context.Context, q cashier.SubscriptionQuery) ([]*cashier.Subscription, error) {
	where, args := s.subscriptionWhere(q)
	sql := s.sql.selectSubs
	if len(where) > 0 {
		sql += " where " + strings.Join(where, " and ")
	}
	sql += " order by created_at desc nulls last, id desc"
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("pgxstore: subscriptions: %w", err)
	}
	subs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*cashier.Subscription, error) {
		var (
			sub                               cashier.Subscription
			key                               any
			trial, ends, createdAt, updatedAt *time.Time
			quantity                          *int32
		)
		if err := row.Scan(&sub.ID, &key, &sub.Type, &sub.StripeID, &sub.StripeStatus, &sub.StripePrice,
			&quantity, &trial, &ends, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		k, err := normaliseKey(key)
		if err != nil {
			return nil, err
		}
		sub.BillableKey = k
		sub.Quantity = widen(quantity)
		sub.TrialEndsAt, sub.EndsAt = s.fromColumn(trial), s.fromColumn(ends)
		sub.CreatedAt, sub.UpdatedAt = s.fromColumn(createdAt), s.fromColumn(updatedAt)
		return &sub, nil
	})
	if err != nil {
		return nil, fmt.Errorf("pgxstore: subscriptions: %w", err)
	}
	if len(subs) == 0 {
		return subs, nil
	}

	ids := make([]int64, len(subs))
	byID := make(map[int64]*cashier.Subscription, len(subs))
	for i, sub := range subs {
		ids[i] = sub.ID
		byID[sub.ID] = sub
	}
	rows, err = s.db.Query(ctx, `select id, subscription_id, stripe_id, stripe_product, stripe_price, quantity,
	meter_id, meter_event_name, created_at, updated_at
	from subscription_items where subscription_id = any($1) order by id`, ids)
	if err != nil {
		return nil, fmt.Errorf("pgxstore: subscription items: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			item               cashier.SubscriptionItem
			quantity           *int32
			createdAt, updated *time.Time
		)
		if err := rows.Scan(&item.ID, &item.SubscriptionID, &item.StripeID, &item.StripeProduct, &item.StripePrice,
			&quantity, &item.MeterID, &item.MeterEventName, &createdAt, &updated); err != nil {
			return nil, fmt.Errorf("pgxstore: subscription items: %w", err)
		}
		item.Quantity = widen(quantity)
		item.CreatedAt, item.UpdatedAt = s.fromColumn(createdAt), s.fromColumn(updated)
		sub := byID[item.SubscriptionID]
		sub.Items = append(sub.Items, &item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgxstore: subscription items: %w", err)
	}
	return subs, nil
}

// subscriptionWhere returns the conditions and arguments for q. Each scope
// selects the same rows as [cashier.SubscriptionQuery.Matches].
func (s *Store) subscriptionWhere(q cashier.SubscriptionQuery) ([]string, []any) {
	var (
		where []string
		args  []any
	)
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if q.BillableKey != nil {
		where = append(where, s.sql.fk+" = "+arg(q.BillableKey))
	}
	if q.Type != "" {
		where = append(where, "type = "+arg(q.Type))
	}
	if q.StripeID != "" {
		where = append(where, "stripe_id = "+arg(q.StripeID))
	}
	if len(q.Scopes) == 0 {
		return where, args
	}
	// Postgres rejects a parameter that the text never uses, so $n for now is
	// added on first use.
	var nowArg string
	now := func() string {
		if nowArg == "" {
			nowArg = arg(s.toColumn(&q.Now))
		}
		return nowArg
	}
	onTrial := func() string { return "(trial_ends_at is not null and trial_ends_at > " + now() + ")" }
	onGrace := func() string { return "(ends_at is not null and ends_at > " + now() + ")" }
	for _, scope := range q.Scopes {
		var cond string
		switch scope {
		case cashier.ScopeActive:
			parts := []string{
				"(ends_at is null or ends_at > " + now() + ")",
				"stripe_status not in ('incomplete_expired', 'unpaid')",
			}
			if !q.KeepPastDueActive {
				parts = append(parts, "stripe_status <> 'past_due'")
			}
			if !q.KeepIncompleteActive {
				parts = append(parts, "stripe_status <> 'incomplete'")
			}
			cond = "(" + strings.Join(parts, " and ") + ")"
		case cashier.ScopeIncomplete:
			cond = "stripe_status = 'incomplete'"
		case cashier.ScopePastDue:
			cond = "stripe_status = 'past_due'"
		case cashier.ScopeRecurring:
			cond = "(not " + onTrial() + " and ends_at is null)"
		case cashier.ScopeCanceled:
			cond = "ends_at is not null"
		case cashier.ScopeNotCanceled:
			cond = "ends_at is null"
		case cashier.ScopeEnded:
			cond = "(ends_at is not null and ends_at <= " + now() + ")"
		case cashier.ScopeOnTrial:
			cond = onTrial()
		case cashier.ScopeExpiredTrial:
			cond = "(trial_ends_at is not null and trial_ends_at < " + now() + ")"
		case cashier.ScopeNotOnTrial:
			cond = "not " + onTrial()
		case cashier.ScopeOnGracePeriod:
			cond = onGrace()
		case cashier.ScopeNotOnGracePeriod:
			cond = "not " + onGrace()
		default:
			cond = "false"
		}
		where = append(where, cond)
	}
	return where, args
}

// CreateSubscription implements [cashier.Store]. It writes the subscription
// and its items in one transaction.
func (s *Store) CreateSubscription(ctx context.Context, sub *cashier.Subscription) error {
	return s.inTx(ctx, "create subscription", func(tx pgx.Tx) error {
		var id int64
		err := tx.QueryRow(ctx, s.sql.insertSub, sub.BillableKey, sub.Type, sub.StripeID, sub.StripeStatus,
			sub.StripePrice, sub.Quantity, s.toColumn(sub.TrialEndsAt), s.toColumn(sub.EndsAt),
			s.toColumn(sub.CreatedAt), s.toColumn(sub.UpdatedAt)).Scan(&id)
		if err != nil {
			return err
		}
		ids := make([]int64, len(sub.Items))
		for i, item := range sub.Items {
			if err := tx.QueryRow(ctx, insertItemSQL, s.itemArgs(id, item)...).Scan(&ids[i]); err != nil {
				return err
			}
		}
		// Set the IDs only once every insert worked.
		sub.ID = id
		for i, item := range sub.Items {
			item.ID, item.SubscriptionID = ids[i], id
		}
		return nil
	})
}

const (
	insertItemBase = `insert into subscription_items (subscription_id, stripe_id, stripe_product, stripe_price,
	quantity, meter_id, meter_event_name, created_at, updated_at)
	values ($1, $2, $3, $4, $5, $6, $7, $8, $9)`
	insertItemSQL = insertItemBase + ` returning id`
	upsertItemSQL = insertItemBase + `
	on conflict (stripe_id) do update set stripe_product = excluded.stripe_product,
		stripe_price = excluded.stripe_price, quantity = excluded.quantity,
		meter_id = excluded.meter_id, meter_event_name = excluded.meter_event_name,
		updated_at = excluded.updated_at
	where subscription_items.subscription_id = excluded.subscription_id
	returning id`
)

func (s *Store) itemArgs(subscriptionID int64, item *cashier.SubscriptionItem) []any {
	return []any{subscriptionID, item.StripeID, item.StripeProduct, item.StripePrice, item.Quantity,
		item.MeterID, item.MeterEventName, s.toColumn(item.CreatedAt), s.toColumn(item.UpdatedAt)}
}

// UpdateSubscription implements [cashier.Store]. With u.Items it writes the
// subscription and its items in one transaction.
func (s *Store) UpdateSubscription(ctx context.Context, sub *cashier.Subscription, u cashier.SubscriptionUpdate) error {
	set := []string{"updated_at = $1"}
	args := []any{s.toColumn(sub.UpdatedAt)}
	for _, f := range u.Fields {
		var col string
		var v any
		switch f {
		case cashier.FieldStripeStatus:
			col, v = "stripe_status", sub.StripeStatus
		case cashier.FieldStripePrice:
			col, v = "stripe_price", sub.StripePrice
		case cashier.FieldQuantity:
			col, v = "quantity", sub.Quantity
		case cashier.FieldTrialEndsAt:
			col, v = "trial_ends_at", s.toColumn(sub.TrialEndsAt)
		case cashier.FieldEndsAt:
			col, v = "ends_at", s.toColumn(sub.EndsAt)
		default:
			continue
		}
		args = append(args, v)
		set = append(set, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	args = append(args, sub.ID)
	sql := fmt.Sprintf("update subscriptions set %s where id = $%d", strings.Join(set, ", "), len(args))

	write := func(ctx context.Context, db interface {
		Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	}) error {
		tag, err := db.Exec(ctx, sql, args...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return subscriptionNotFound(sub.ID)
		}
		return nil
	}
	if !u.Items {
		err := write(ctx, s.db)
		if err != nil && !errors.Is(err, cashier.ErrSubscriptionNotFound) {
			return fmt.Errorf("pgxstore: update subscription: %w", err)
		}
		return err
	}
	return s.inTx(ctx, "update subscription", func(tx pgx.Tx) error {
		if err := write(ctx, tx); err != nil {
			return err
		}
		ids := make([]int64, len(sub.Items))
		keep := make([]string, len(sub.Items))
		for i, item := range sub.Items {
			err := tx.QueryRow(ctx, upsertItemSQL, s.itemArgs(sub.ID, item)...).Scan(&ids[i])
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("subscription item %s belongs to another subscription", item.StripeID)
			}
			if err != nil {
				return err
			}
			keep[i] = item.StripeID
		}
		if _, err := tx.Exec(ctx, `delete from subscription_items
	where subscription_id = $1 and not (stripe_id = any($2))`, sub.ID, keep); err != nil {
			return err
		}
		for i, item := range sub.Items {
			item.ID, item.SubscriptionID = ids[i], sub.ID
		}
		return nil
	})
}

// DeleteSubscription implements [cashier.Store].
func (s *Store) DeleteSubscription(ctx context.Context, id int64) error {
	return s.inTx(ctx, "delete subscription", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `delete from subscription_items where subscription_id = $1`, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `delete from subscriptions where id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return subscriptionNotFound(id)
		}
		return nil
	})
}

func subscriptionNotFound(id int64) error {
	return fmt.Errorf("pgxstore: subscription %d: %w", id, cashier.ErrSubscriptionNotFound)
}

// inTx runs fn in a transaction, or in a savepoint when the store's DB is a
// transaction, and commits when fn returns nil.
func (s *Store) inTx(ctx context.Context, op string, fn func(pgx.Tx) error) (err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("pgxstore: %s: %w", op, err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()
	if err := fn(tx); err != nil {
		if errors.Is(err, cashier.ErrSubscriptionNotFound) {
			return err
		}
		return fmt.Errorf("pgxstore: %s: %w", op, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("pgxstore: %s: %w", op, err)
	}
	return nil
}

// toColumn returns the wall clock of t in the configured zone, as the
// timestamp columns hold no zone. pgx writes the wall clock of the value it
// is given.
func (s *Store) toColumn(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.In(s.loc)
}

// fromColumn attaches the configured zone to a value read from a timestamp
// column, which pgx reads as UTC with the stored wall clock.
func (s *Store) fromColumn(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), s.loc)
	return &v
}

func widen(v *int32) *int64 {
	if v == nil {
		return nil
	}
	w := int64(*v)
	return &w
}
