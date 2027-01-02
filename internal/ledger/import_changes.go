package ledger

// ImportChanges exists for one outer transaction. It deliberately stays out of
// ImportResult, broker fingerprints, user receipts and the JSON representation.
type ImportChanges struct {
	Before     func([]Match) error
	Rows       []RowChange
	Masked     map[string]bool
	Archive    map[string]bool
	CheckSaved bool
	Finish     func() error
}

type RowChange struct {
	ID, From, To string
	// True only when the writer has an authoritative one-to-one execution
	// mapping. A manual row receiving its first broker key never qualifies.
	Proven bool
}

func (c *ImportChanges) Record(id, from, to string) {
	c.Rows = append(c.Rows, RowChange{ID: id, From: from, To: to})
}
