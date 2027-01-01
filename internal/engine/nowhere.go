package engine

import (
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// NoWhere is an UPDATE or a DELETE whose own level has no WHERE.
type NoWhere struct {
	Verb dbselectv1.RowWrite
	// Table is the table it names, as written, or the alias it names in a table's place. Empty is one that names
	// none: a query written where the table goes.
	Table string
	// EveryRow is one that nothing else narrows either: no join, no second table, no LIMIT or TOP, no partition.
	EveryRow bool
	// Statement is the statement that holds it, where a run was judged, Parameters its placeholders' names, and Repeat
	// how many times it runs, as in WritesNeedConfirming.
	Statement  sqlsplit.Statement
	Parameters []string
	Repeat     int
}

var (
	// definitions begin a statement that runs none of the SQL it holds.
	definitions = []string{"CREATE", "ALTER", "RECREATE", "DROP", "GRANT", "REVOKE", "COMMENT", "PREPARE"}
	// verbs begin a query or a write of rows.
	verbs = []string{"SELECT", "INSERT", "UPDATE", "DELETE", "MERGE", "REPLACE", "VALUES", "TABLE"}
	// blockLeads stand before a statement of a PL/SQL block or a Firebird module.
	blockLeads = []string{"BEGIN", "THEN", "ELSE", "LOOP", "DO"}
	// batchNever stand before the word UPDATE or DELETE where it begins no T-SQL statement: a key's or a trigger's
	// ON DELETE and FOR UPDATE, a MERGE's THEN DELETE, and a permission.
	batchNever = []string{"ON", "FOR", "AFTER", "OF", "OR", "THEN", "GRANT", "DENY", "REVOKE"}
	// batchStarts begin a T-SQL statement, which needs no semicolon before it.
	batchStarts = []string{
		"SELECT", "INSERT", "UPDATE", "DELETE", "MERGE", "EXEC", "EXECUTE", "DECLARE", "IF", "ELSE", "WHILE", "BEGIN",
		"END", "COMMIT", "ROLLBACK", "SAVE", "PRINT", "RETURN", "CREATE", "ALTER", "DROP", "TRUNCATE", "USE", "OPEN",
		"FETCH", "CLOSE", "DEALLOCATE", "WAITFOR", "THROW", "RAISERROR", "GOTO", "GRANT", "REVOKE", "DENY",
	}
	// modifiers stand between UPDATE or DELETE and the table.
	modifiers = []string{"FROM", "ONLY", "LOW_PRIORITY", "QUICK", "IGNORE"}
	// narrows are words that hold a write without a WHERE to some of its table's rows.
	narrows = []string{"JOIN", "APPLY", "USING", "LIMIT", "TOP", "FETCH", "ROWS", "PARTITION", "PORTION", "HISTORY"}
)

// WithoutWhere are the UPDATEs and DELETEs sql runs that have no WHERE of their own level, by the words outside
// quotes and comments in syntax: the statement itself, one in its WITH, and each of a T-SQL batch's or a block's. A
// WHERE inside a subquery is the subquery's. A definition and an EXPLAIN without ANALYZE run none.
func WithoutWhere(sql string, syntax sqlsplit.Syntax) []NoWhere {
	s := scan{tokens: sqlsplit.Tokens(sql, syntax), batch: syntax.GoBatches}
	lead := s.word(0)
	switch {
	case s.batch && (lead == "CREATE" || lead == "ALTER") && s.program():
		return nil
	case !s.batch && slices.Contains(definitions, lead):
		return nil
	case lead == "EXPLAIN" && !slices.ContainsFunc(measured, s.has):
		return nil
	}
	s.block = syntax.SlashUnits && (lead == "BEGIN" || lead == "DECLARE") || syntax.PSQL && lead == "EXECUTE" && s.word(1) == "BLOCK"
	runes := []rune(sql)
	var out []NoWhere
	for i := range s.tokens {
		if !s.starts(i) {
			continue
		}
		if found, bounded := s.write(i, runes); !bounded {
			out = append(out, found)
		}
	}
	return out
}

// scan reads one statement's tokens, or a T-SQL batch's.
type scan struct {
	tokens []sqlsplit.Token
	batch  bool
	block  bool
}

// word is the bare word at i in upper case, empty for any other token and past either end.
func (s scan) word(i int) string {
	if i < 0 || i >= len(s.tokens) || s.tokens[i].Kind != sqlsplit.Word {
		return ""
	}
	return strings.ToUpper(s.tokens[i].Text)
}

func (s scan) mark(i int) string {
	if i < 0 || i >= len(s.tokens) || s.tokens[i].Kind != sqlsplit.Mark {
		return ""
	}
	return s.tokens[i].Text
}

func (s scan) has(word string) bool {
	for i := range s.tokens {
		if s.word(i) == word {
			return true
		}
	}
	return false
}

// program reports a batch that defines a program, whose statements are the definition's.
func (s scan) program() bool {
	for i := 1; i < 4; i++ {
		switch s.word(i) {
		case "PROC", "PROCEDURE", "FUNCTION", "TRIGGER", "VIEW":
			return true
		}
	}
	return false
}

// starts reports an UPDATE or a DELETE at i that begins a statement, and is not a column's name, a lock, a key's
// rule, or a branch of an upsert or a MERGE.
func (s scan) starts(i int) bool {
	verb := s.word(i)
	if verb != "UPDATE" && verb != "DELETE" || i+1 == len(s.tokens) {
		return false
	}
	switch next := s.tokens[i+1]; next.Kind {
	case sqlsplit.Quoted:
	case sqlsplit.Word:
		if slices.Contains([]string{"SET", "WHERE", "STATISTICS", "OF", "ON", "AS"}, s.word(i+1)) {
			return false
		}
	default:
		if next.Text != "(" || i > 0 {
			return false
		}
	}
	switch {
	case i == 0, s.mark(i-1) == "(", s.mark(i-1) == ";":
		return true
	case s.block:
		return slices.Contains(blockLeads, s.word(i-1)) || s.mark(i-1) == ">"
	case s.batch:
		return s.tokens[i].Depth == 0 && s.mark(i-1) != "," && s.mark(i-1) != "." && !slices.Contains(batchNever, s.word(i-1))
	}
	// The verb of a WITH or of an EXPLAIN ANALYZE is the first one at its level.
	first := i
	for j := i - 1; j >= 0 && s.tokens[j].Depth >= s.tokens[i].Depth; j-- {
		if s.tokens[j].Depth > s.tokens[i].Depth {
			continue
		}
		if slices.Contains(verbs, s.word(j)) {
			return false
		}
		first = j
	}
	switch s.word(first) {
	case "WITH":
		return s.mark(i-1) == ")"
	case "EXPLAIN", "ANALYZE", "DESCRIBE", "DESC":
		return true
	}
	return false
}

// write reads the UPDATE or DELETE at i to the end of its level, and reports a WHERE there.
func (s scan) write(i int, sql []rune) (found NoWhere, bounded bool) {
	depth := s.tokens[i].Depth
	found = NoWhere{Verb: dbselectv1.RowWrite_ROW_WRITE_DELETE, EveryRow: true}
	if s.word(i) == "UPDATE" {
		found.Verb = dbselectv1.RowWrite_ROW_WRITE_UPDATE
	}
	name := s.name(i + 1)
	if name < len(s.tokens) && s.tokens[name].Kind != sqlsplit.Mark {
		end := name
		for s.mark(end+1) == "." && end+2 < len(s.tokens) {
			end += 2
		}
		found.Table = string(sql[s.tokens[name].Offset:s.tokens[end].End])
	} else {
		found.EveryRow = false
	}
	cases, set := 0, false
	for j := i + 1; j < len(s.tokens); j++ {
		t := s.tokens[j]
		if t.Depth < depth || t.Depth == depth && t.Text == ";" {
			break
		}
		if t.Depth > depth {
			continue
		}
		word := s.word(j)
		if cases == 0 && s.batch && (slices.Contains(batchStarts, word) || word == "SET" && (set || s.word(i) == "DELETE")) {
			break
		}
		switch {
		case word == "WHERE":
			return found, true
		case word == "CASE":
			cases++
		case word == "END" && cases > 0:
			cases--
		case word == "SET":
			set = true
		case slices.Contains(narrows, word), word == "FROM" && j > name, t.Text == "," && !set:
			found.EveryRow = false
		}
	}
	return found, false
}

// name is the index of the table's name from i on, past the words that may stand before it.
func (s scan) name(i int) int {
	for i < len(s.tokens) {
		switch word := s.word(i); {
		case slices.Contains(modifiers, word):
			i++
		case word == "OR":
			i += 2
		case word == "TOP":
			i++
			if s.mark(i) != "(" {
				i++
				continue
			}
			for depth := s.tokens[i].Depth; i < len(s.tokens) && (s.mark(i) != ")" || s.tokens[i].Depth != depth); {
				i++
			}
			i++
			if s.word(i) == "PERCENT" {
				i++
			}
		default:
			return i
		}
	}
	return i
}
