package cashier_test

import (
	"encoding/json"
	"errors"
	"testing"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/stripe/stripe-go/v87"
)

func unitBalanceTransaction(t *testing.T, raw string) *cashier.CustomerBalanceTransaction {
	t.Helper()
	var tx stripe.CustomerBalanceTransaction
	if err := json.Unmarshal([]byte(raw), &tx); err != nil {
		t.Fatalf("decode transaction: %v", err)
	}
	c, _ := cashiertest.New[*user](t, storeWithKey1())
	u := &user{ID: 1}
	u.StripeID = ptr("cus_test_456")
	got, err := cashier.NewBalanceTransaction(c.For(u), &tx)
	if err != nil {
		t.Fatalf("NewBalanceTransaction: %v", err)
	}
	return got
}

func TestBalanceTransactionCheckoutSession(t *testing.T) {
	t.Parallel()
	tx := unitBalanceTransaction(t, `{"id":"cbtxn_test_123","object":"customer_balance_transaction",
		"type":"checkout_session_subscription_payment","checkout_session":"cs_test_123","amount":1000,
		"currency":"usd","customer":"cus_test_456","ending_balance":1000}`)
	if tx.BalanceType() != "checkout_session_subscription_payment" || tx.CheckoutSession() != "cs_test_123" {
		t.Errorf("type %q, session %q", tx.BalanceType(), tx.CheckoutSession())
	}
	if !tx.IsCheckoutSessionSubscriptionPayment() || tx.IsCheckoutSessionSubscriptionPaymentCanceled() {
		t.Error("checkout session payment checks")
	}
	if tx.Amount() != "$10.00" || tx.RawAmount() != 1000 || tx.EndingBalance() != "$10.00" || tx.RawEndingBalance() != 1000 {
		t.Errorf("amount %s, ending balance %s", tx.Amount(), tx.EndingBalance())
	}

	canceled := unitBalanceTransaction(t, `{"id":"cbtxn_test_123","type":"checkout_session_subscription_payment_canceled",
		"checkout_session":"cs_test_123","amount":-1000,"currency":"usd","customer":"cus_test_456","ending_balance":0}`)
	if canceled.IsCheckoutSessionSubscriptionPayment() || !canceled.IsCheckoutSessionSubscriptionPaymentCanceled() {
		t.Error("cancelled checkout session payment checks")
	}
}

func TestBalanceTransactionWithoutAnInvoice(t *testing.T) {
	t.Parallel()
	tx := unitBalanceTransaction(t, `{"id":"cbtxn_test_123","amount":-500,"currency":"usd","customer":"cus_test_456","invoice":null}`)
	if inv, err := tx.Invoice(t.Context()); inv != nil || err != nil {
		t.Fatalf("Invoice = %v, %v", inv, err)
	}
}

func TestBalanceTransactionBelongsToItsCustomer(t *testing.T) {
	t.Parallel()
	c, _ := cashiertest.New[*user](t, storeWithKey1())
	u := &user{ID: 1}
	u.StripeID = ptr("cus_foo")
	_, err := cashier.NewBalanceTransaction(c.For(u), &stripe.CustomerBalanceTransaction{ID: "cbtxn_1", Customer: &stripe.Customer{ID: "cus_bar"}})
	if !errors.Is(err, cashier.ErrInvalidBalanceTransaction) {
		t.Fatalf("NewBalanceTransaction = %v, want ErrInvalidBalanceTransaction", err)
	}
}

func TestCustomerBalance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, fake, u := payingCustomer(t, "pm_card_visa")
	cu := c.For(u)
	if raw, err := cu.RawBalance(ctx); raw != 0 || err != nil {
		t.Fatalf("RawBalance = %d, %v", raw, err)
	}

	credit, err := cu.CreditBalance(ctx, 500, "Goodwill credit", nil)
	if err != nil || credit.RawAmount() != -500 || credit.EndingBalance() != "-$5.00" || credit.Owner() != u {
		t.Fatalf("CreditBalance = %+v, %v", credit, err)
	}
	if credit.Transaction.Description != "Goodwill credit" {
		t.Fatalf("description = %q", credit.Transaction.Description)
	}
	debit, err := cu.DebitBalance(ctx, 200, "", cashier.Options{"metadata": cashier.Options{"reason": "late fee"}})
	if err != nil || debit.RawAmount() != 200 || debit.RawEndingBalance() != -300 {
		t.Fatalf("DebitBalance = %+v, %v", debit, err)
	}
	reqs := fake.Requests()
	if form := reqs[len(reqs)-1].Params; form.Has("description") || form.Get("currency") != "usd" || form.Get("metadata[reason]") != "late fee" {
		t.Fatalf("debit request = %v", form)
	}
	if balance, err := cu.Balance(ctx); balance != "-$3.00" || err != nil {
		t.Fatalf("Balance = %s, %v", balance, err)
	}

	inv, err := cu.InvoiceFor(ctx, "Consulting", 1000, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if inv.RawStartingBalance() != -300 || !inv.HasAppliedBalance() || inv.RawAmountDue() != 700 || inv.Total() != "$7.00" {
		t.Fatalf("invoice balances: starting %d, due %d, total %s", inv.RawStartingBalance(), inv.RawAmountDue(), inv.Total())
	}

	txs, err := cu.BalanceTransactions(ctx, 10, nil)
	if err != nil || len(txs) != 3 || txs[0].BalanceType() != "applied_to_invoice" {
		t.Fatalf("BalanceTransactions = %v, %v", txs, err)
	}
	applied, err := txs[0].Invoice(ctx)
	if err != nil || applied == nil || applied.Invoice.ID != inv.Invoice.ID {
		t.Fatalf("transaction invoice = %+v, %v", applied, err)
	}
	if limited, _ := cu.BalanceTransactions(ctx, 1, nil); len(limited) != 1 {
		t.Fatalf("limit 1 gave %d", len(limited))
	}
}

func TestCustomerBalanceWithoutAStripeCustomer(t *testing.T) {
	t.Parallel()
	c, fake := cashiertest.New[*user](t, storeWithKey1())
	cu := c.For(&user{ID: 1})
	if raw, err := cu.RawBalance(t.Context()); raw != 0 || err != nil {
		t.Fatalf("RawBalance = %d, %v", raw, err)
	}
	if txs, err := cu.BalanceTransactions(t.Context(), 10, nil); txs != nil || err != nil {
		t.Fatalf("BalanceTransactions = %v, %v", txs, err)
	}
	if _, err := cu.ApplyBalance(t.Context(), 100, "", nil); !errors.Is(err, cashier.ErrInvalidCustomer) {
		t.Fatalf("ApplyBalance = %v, want ErrInvalidCustomer", err)
	}
	if n := len(fake.Requests()); n != 0 {
		t.Fatalf("%d requests sent", n)
	}
}
