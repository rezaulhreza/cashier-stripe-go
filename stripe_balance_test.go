package cashier_test

import "testing"

// This test calls the real Stripe API in test mode and skips without
// STRIPE_SECRET.

func TestStripeCustomerBalance(t *testing.T) {
	ctx := t.Context()
	c, u := newStripePayingCustomer(t)
	cu := c.For(u)

	if _, err := cu.CreditBalance(ctx, 500, "Goodwill credit", nil); err != nil {
		t.Fatalf("CreditBalance: %v", err)
	}
	debit, err := cu.DebitBalance(ctx, 200, "", nil)
	if err != nil || debit.RawEndingBalance() != -300 {
		t.Fatalf("DebitBalance = %+v, %v", debit, err)
	}
	if balance, err := cu.Balance(ctx); balance != "-$3.00" || err != nil {
		t.Fatalf("Balance = %s, %v", balance, err)
	}

	inv, err := cu.InvoiceFor(ctx, "Consulting", 1000, nil, nil)
	if err != nil {
		t.Fatalf("InvoiceFor: %v", err)
	}
	if inv.RawStartingBalance() != -300 || inv.RawAmountDue() != 700 || !inv.HasAppliedBalance() {
		t.Fatalf("invoice: starting %d, due %d", inv.RawStartingBalance(), inv.RawAmountDue())
	}
	txs, err := cu.BalanceTransactions(ctx, 10, nil)
	if err != nil || len(txs) != 3 || txs[0].BalanceType() != "applied_to_invoice" {
		t.Fatalf("BalanceTransactions = %v, %v", txs, err)
	}
	if applied, err := txs[0].Invoice(ctx); err != nil || applied == nil || applied.Invoice.ID != inv.Invoice.ID {
		t.Fatalf("transaction invoice = %+v, %v", applied, err)
	}
}
