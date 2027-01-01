package datacompare

// SetHeldRows has a compare of whole rows hold fewer rows, until undo.
func SetHeldRows(n int) (undo func()) {
	was := heldRows
	heldRows = n
	return func() { heldRows = was }
}
