package cashier

// BillableModel is the type constraint for the model that pays, for example a
// user or a team. A pointer to your struct satisfies it when the struct embeds
// [Billable], which supplies BillableFields, and defines BillableKey.
type BillableModel interface {
	// BillableKey returns the value that identifies the model's row in your
	// [Store], as an int64 or a string.
	BillableKey() any

	// BillableFields returns the model's embedded [Billable] columns. Embedding
	// [Billable] provides this method.
	BillableFields() *Billable
}
