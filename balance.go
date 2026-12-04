package cashier

import (
	"context"
	"fmt"
	"net/http"

	"github.com/stripe/stripe-go/v87"
)

// Balance returns [Customer.RawBalance] formatted in
// [Customer.PreferredCurrency].
func (cu *Customer[M]) Balance(ctx context.Context) (string, error) {
	raw, err := cu.RawBalance(ctx)
	if err != nil {
		return "", err
	}
	return cu.c.formatAmount(raw, cu.PreferredCurrency()), nil
}

// RawBalance returns the customer's Stripe balance in the smallest unit of
// the currency. A negative balance is a credit that Stripe takes off the
// next invoices; a positive one is added to them. A model without a Stripe
// ID has a balance of 0, and no request is made.
func (cu *Customer[M]) RawBalance(ctx context.Context) (int64, error) {
	if !cu.HasStripeID() {
		return 0, nil
	}
	customer, err := cu.AsStripeCustomer(ctx)
	if err != nil {
		return 0, err
	}
	return customer.Balance, nil
}

// BalanceTransactions returns the customer's latest balance transactions,
// at most limit of them, newest first. Keys in opts go to Stripe, for example
// "starting_after". A model without a Stripe ID has none, and no request is
// made.
func (cu *Customer[M]) BalanceTransactions(ctx context.Context, limit int, opts Options) ([]*CustomerBalanceTransaction, error) {
	if !cu.HasStripeID() {
		return nil, nil
	}
	path, err := cu.customerPath()
	if err != nil {
		return nil, err
	}
	var list stripe.CustomerBalanceTransactionList
	if err := cu.c.call(ctx, http.MethodGet, path+"/balance_transactions", mergeOptions(Options{"limit": limit}, opts), &list); err != nil {
		return nil, err
	}
	a := cu.account()
	out := make([]*CustomerBalanceTransaction, len(list.Data))
	for i, tx := range list.Data {
		out[i] = &CustomerBalanceTransaction{Transaction: tx, a: a}
	}
	return out, nil
}

// CreditBalance gives the customer a credit of amount, in the smallest unit
// of the currency, which Stripe takes off the next invoices. It is
// [Customer.ApplyBalance] with the amount negated.
func (cu *Customer[M]) CreditBalance(ctx context.Context, amount int64, description string, opts Options) (*CustomerBalanceTransaction, error) {
	return cu.ApplyBalance(ctx, -amount, description, opts)
}

// DebitBalance adds amount, in the smallest unit of the currency, to the
// customer's next invoice. It is [Customer.ApplyBalance] with a positive
// amount.
func (cu *Customer[M]) DebitBalance(ctx context.Context, amount int64, description string, opts Options) (*CustomerBalanceTransaction, error) {
	return cu.ApplyBalance(ctx, amount, description, opts)
}

// ApplyBalance adds amount to the customer's balance: a negative amount is a
// credit, a positive one a debit. The currency defaults to
// [Customer.PreferredCurrency]; an empty description is left out. Keys in
// opts go to Stripe. It returns an error that wraps [ErrInvalidCustomer] when
// the model has no Stripe ID.
func (cu *Customer[M]) ApplyBalance(ctx context.Context, amount int64, description string, opts Options) (*CustomerBalanceTransaction, error) {
	path, err := cu.customerPath()
	if err != nil {
		return nil, err
	}
	params := Options{"amount": amount, "currency": cu.PreferredCurrency()}
	if description != "" {
		params["description"] = description
	}
	var tx stripe.CustomerBalanceTransaction
	if err := cu.c.call(ctx, http.MethodPost, path+"/balance_transactions", mergeOptions(params, opts), &tx); err != nil {
		return nil, err
	}
	return cu.account().newBalanceTransaction(&tx)
}

// CustomerBalanceTransaction is one change to a customer's balance. Read any
// other field through Transaction. It is safe for concurrent reads.
type CustomerBalanceTransaction struct {
	Transaction *stripe.CustomerBalanceTransaction

	a *account
}

// newBalanceTransaction wraps tx, which must belong to the account's
// customer. Otherwise the error wraps [ErrInvalidBalanceTransaction].
func (a *account) newBalanceTransaction(tx *stripe.CustomerBalanceTransaction) (*CustomerBalanceTransaction, error) {
	if tx.Customer == nil || tx.Customer.ID != a.stripeID() {
		return nil, fmt.Errorf("%w: balance transaction %s does not belong to Stripe customer %q", ErrInvalidBalanceTransaction, tx.ID, a.stripeID())
	}
	return &CustomerBalanceTransaction{Transaction: tx, a: a}, nil
}

// Owner returns the billable model that the transaction belongs to, or nil
// for a value that the library did not return.
func (t *CustomerBalanceTransaction) Owner() BillableModel {
	if t.a == nil {
		return nil
	}
	return t.a.model
}

// Amount returns [CustomerBalanceTransaction.RawAmount] formatted.
func (t *CustomerBalanceTransaction) Amount() string { return t.format(t.RawAmount()) }

// RawAmount returns the change to the balance. A negative amount is a
// credit.
func (t *CustomerBalanceTransaction) RawAmount() int64 { return t.Transaction.Amount }

// EndingBalance returns [CustomerBalanceTransaction.RawEndingBalance]
// formatted.
func (t *CustomerBalanceTransaction) EndingBalance() string {
	return t.format(t.RawEndingBalance())
}

// RawEndingBalance returns the customer's balance after the transaction.
func (t *CustomerBalanceTransaction) RawEndingBalance() int64 { return t.Transaction.EndingBalance }

// BalanceType returns the kind of transaction, such as "adjustment" or
// "applied_to_invoice".
func (t *CustomerBalanceTransaction) BalanceType() string { return string(t.Transaction.Type) }

// CheckoutSession returns the ID of the Checkout session that made the
// transaction, or "".
func (t *CustomerBalanceTransaction) CheckoutSession() string {
	if t.Transaction.CheckoutSession == nil {
		return ""
	}
	return t.Transaction.CheckoutSession.ID
}

// IsCheckoutSessionSubscriptionPayment reports whether a Checkout session
// for a subscription paid with the balance.
func (t *CustomerBalanceTransaction) IsCheckoutSessionSubscriptionPayment() bool {
	return t.Transaction.Type == stripe.CustomerBalanceTransactionTypeCheckoutSessionSubscriptionPayment
}

// IsCheckoutSessionSubscriptionPaymentCanceled reports whether the
// transaction gives back a balance payment of a cancelled Checkout session.
func (t *CustomerBalanceTransaction) IsCheckoutSessionSubscriptionPaymentCanceled() bool {
	return t.Transaction.Type == stripe.CustomerBalanceTransactionTypeCheckoutSessionSubscriptionPaymentCanceled
}

// Invoice returns the invoice that the transaction belongs to, or nil when it
// belongs to none.
func (t *CustomerBalanceTransaction) Invoice(ctx context.Context) (*Invoice, error) {
	if t.Transaction.Invoice == nil || t.Transaction.Invoice.ID == "" {
		return nil, nil
	}
	if t.a == nil {
		return nil, fmt.Errorf("%w: balance transaction %s", ErrDetached, t.Transaction.ID)
	}
	return t.a.findInvoice(ctx, t.Transaction.Invoice.ID)
}

func (t *CustomerBalanceTransaction) format(amount int64) string {
	var e *engine
	if t.a != nil {
		e = t.a.e
	}
	return formatWith(e, amount, string(t.Transaction.Currency))
}
