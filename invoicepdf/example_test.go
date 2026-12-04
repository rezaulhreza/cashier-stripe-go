package invoicepdf_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	cashier "github.com/rezaulhreza/cashier-stripe-go"
	"github.com/rezaulhreza/cashier-stripe-go/cashiertest"
	"github.com/rezaulhreza/cashier-stripe-go/invoicepdf"
)

type User struct {
	ID    int64
	Email string
	cashier.Billable
}

func (u *User) BillableKey() any    { return u.ID }
func (u *User) StripeEmail() string { return u.Email }

func ExampleRender() {
	// The fake and the memory store keep this example off the network.
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	c, err := cashier.New[*User](cashier.Config{
		Secret:   "sk_test_123",
		Backends: cashiertest.NewFakeStripe().Backends(),
	}, store)
	if err != nil {
		fmt.Println(err)
		return
	}
	ctx := context.Background()
	user := &User{ID: 1, Email: "ada@example.com"}
	if _, err := c.For(user).CreateAsStripeCustomer(ctx, nil); err != nil {
		fmt.Println(err)
		return
	}
	inv, err := c.For(user).CreateInvoice(ctx, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	if _, err := inv.Tab(ctx, "Conference ticket", 49900, nil); err != nil {
		fmt.Println(err)
		return
	}

	var pdf bytes.Buffer
	err = invoicepdf.Render(ctx, &pdf, inv, invoicepdf.Options{
		Vendor: invoicepdf.Party{
			Name:    "Example Events Ltd",
			Address: []string{"1 High Street", "Bristol BS1 1AA"},
			TaxIDs:  []string{"VAT GB123456789"},
		},
	})
	fmt.Println(err, bytes.HasPrefix(pdf.Bytes(), []byte("%PDF-")))
	// Output: <nil> true
}

func ExampleDownload() {
	store := cashiertest.NewMemoryStore()
	store.AddBillable(int64(1))
	billing, err := cashier.New[*User](cashier.Config{
		Secret:   "sk_test_123",
		Backends: cashiertest.NewFakeStripe().Backends(),
	}, store)
	if err != nil {
		fmt.Println(err)
		return
	}
	user := &User{ID: 1, Email: "ada@example.com"}
	opts := invoicepdf.Options{Vendor: invoicepdf.Party{Name: "Example Events Ltd"}}
	// signedIn stands in for the user that your session middleware loads.
	signedIn := func(*http.Request) *User { return user }

	mux := http.NewServeMux()
	mux.HandleFunc("GET /invoices/{id}", func(w http.ResponseWriter, r *http.Request) {
		inv, err := billing.For(signedIn(r)).FindInvoice(r.Context(), r.PathValue("id"))
		if err != nil || inv == nil {
			http.NotFound(w, r)
			return
		}
		if err := invoicepdf.Download(r.Context(), w, inv, "", opts); err != nil {
			http.Error(w, "The invoice is not available.", http.StatusBadGateway)
		}
	})

	// Make an invoice to download.
	ctx := context.Background()
	if _, err := billing.For(user).CreateAsStripeCustomer(ctx, nil); err != nil {
		fmt.Println(err)
		return
	}
	inv, err := billing.For(user).InvoiceFor(ctx, "Conference ticket", 49900, nil, cashier.Options{"collection_method": "send_invoice", "days_until_due": 14})
	if err != nil {
		fmt.Println(err)
		return
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/invoices/"+inv.Invoice.ID, nil))
	fmt.Println(rec.Code, rec.Header().Get("Content-Type"))
	// Output: 200 application/pdf
}
