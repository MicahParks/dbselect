package engine

import "slices"

// KeyOrder is the places of tables in the order their rows are written: each table after those its foreign keys
// reference. A cycle is broken at the table that waits for the fewest.
func KeyOrder(tables []*DataTable) []int {
	placed := make([]bool, len(tables))
	out := make([]int, 0, len(tables))
	for len(out) < len(tables) {
		next, fewest := -1, 0
		for i, t := range tables {
			if placed[i] {
				continue
			}
			waits := map[int]bool{}
			for _, fk := range t.ForeignKeys {
				if to := keyedTo(tables, fk); to >= 0 && to != i && !placed[to] {
					waits[to] = true
				}
			}
			if next < 0 || len(waits) < fewest {
				next, fewest = i, len(waits)
			}
		}
		placed[next] = true
		out = append(out, next)
	}
	return out
}

// LateKeys are each table's foreign keys that reference a table written with it or after it in order: a row's
// columns of one are set once every row is there.
func LateKeys(tables []*DataTable, order []int) [][]DataForeignKey {
	at := make([]int, len(tables))
	for i, place := range order {
		at[place] = i
	}
	out := make([][]DataForeignKey, len(tables))
	for i, t := range tables {
		for _, fk := range t.ForeignKeys {
			if to := keyedTo(tables, fk); to >= 0 && at[to] >= at[i] {
				out[i] = append(out[i], fk)
			}
		}
	}
	return out
}

func keyedTo(tables []*DataTable, fk DataForeignKey) int {
	return slices.IndexFunc(tables, func(t *DataTable) bool { return t.Schema == fk.RefSchema && t.Name == fk.RefTable })
}
