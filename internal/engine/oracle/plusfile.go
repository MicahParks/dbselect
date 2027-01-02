package oracle

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// plusSettings are what SQL*Plus needs set to read a file as it is written, and to stop at what the database refuses:
// unset, it takes an ampersand for a variable, ends a statement at an empty line, and goes on after an error.
var plusSettings = []string{"SET DEFINE OFF", "SET SQLBLANKLINES ON", "WHENEVER SQLERROR EXIT FAILURE"}

const (
	// plusLine is the longest line every SQL*Plus reads, in bytes: one past it is left out of its statement.
	plusLine = 2499
	// plusText is the longest text an expression of PL/SQL is made to hold, in bytes: one may be 32,767.
	plusText = 30000
)

// plusStatement is a statement as a file for SQL*Plus has it.
func plusStatement(sql string) string {
	sql = strings.TrimSpace(sql)
	// A PL/SQL unit's semicolons are its own, and a slash on a line of its own ends it.
	blocks, err := sqlsplit.Split(sql+";\nSELECT 1 FROM sys.dual", sqlsplit.Oracle)
	program := err == nil && len(blocks) == 1
	if !program {
		sql = strings.TrimRight(sql, "; \t\n")
	}
	switch {
	case plusMisreads(sql, program):
		return asText(sql, program) + "\n/\n"
	case program:
		return sql + "\n/\n"
	}
	return engine.Terminated(sql)
}

// trailing is white space at a line's end, which SQL*Plus drops.
var trailing = regexp.MustCompile(`[ \t\r]\n`)

// plusMisreads reports a statement that SQL*Plus would not send as it is. It reads one by its lines, those of a comment
// or a string too: it runs a line that begins with a number sign or an at sign as a command of its own, ends the
// statement at a slash or a point alone and, but in a program, at a semicolon that ends a line, and may join a line that
// ends in a hyphen to the next.
func plusMisreads(sql string, program bool) bool {
	for i, line := range strings.Split(sql, "\n") {
		text := strings.TrimSpace(line)
		switch {
		case len(line) > plusLine:
			return true
		case strings.HasSuffix(text, "-") && (i == 0 || !strings.HasPrefix(text, "--")):
			return true
		case i == 0:
		case text == "/" || text == "." || strings.HasPrefix(text, "#") || strings.HasPrefix(text, "@"):
			return true
		}
		if !program && strings.HasSuffix(text, ";") {
			return true
		}
	}
	return slices.ContainsFunc(sqlsplit.Tokens(sql, sqlsplit.Oracle), func(t sqlsplit.Token) bool {
		return (t.Kind == sqlsplit.Literal || t.Kind == sqlsplit.Quoted) && trailing.MatchString(t.Text)
	})
}

// asText is a block that runs a statement from its text, a literal for each of its lines: no line of the block begins or
// ends as the statement's do. A program that does not compile is made all the same, as by the statement itself.
func asText(sql string, program bool) string {
	// Each of texts is an expression, a line for each of its literals.
	var texts []string
	var parts []string
	size := 0
	add := func(text string, after ...string) {
		if size+len(text)+len(after) > plusText {
			texts, parts, size = append(texts, strings.Join(parts, " ||\n")), nil, 0
		}
		parts = append(parts, strings.Join(append([]string{engine.Literal(text)}, after...), " || "))
		size += len(text) + len(after)
	}
	lines := strings.Split(sql, "\n")
	for i, line := range lines {
		for len(line) > lineBytes {
			part := upTo(line, lineBytes)
			add(part)
			line = line[len(part):]
		}
		var after []string
		if text, ok := strings.CutSuffix(line, "\r"); ok {
			line, after = text, append(after, "CHR(13)")
		}
		if i < len(lines)-1 {
			after = append(after, "CHR(10)")
		}
		add(line, after...)
	}
	texts = append(texts, strings.Join(parts, " ||\n"))

	var declared, body, caught string
	if kind, _, _ := unitOf(sql, ""); program && kind != "" {
		declared = "  uncompiled EXCEPTION;\n  PRAGMA EXCEPTION_INIT(uncompiled, -24344);\n"
		caught = "EXCEPTION WHEN uncompiled THEN NULL;\n"
	}
	if len(texts) == 1 {
		body = "EXECUTE IMMEDIATE\n" + texts[0] + ";\n"
	} else {
		declared += "  statement CLOB;\n"
		for _, text := range texts {
			body += "statement := statement || (\n" + text + ");\n"
		}
		body += "EXECUTE IMMEDIATE statement;\n"
	}
	if declared != "" {
		declared = "DECLARE\n" + declared
	}
	return declared + "BEGIN\n" + body + caught + "END;"
}

// unitOf is the program a statement makes, in schema where it names none: its type in ALL_OBJECTS, its owner, and its
// name. The type is empty where it makes none.
func unitOf(sql, schema string) (kind, owner, name string) {
	lead, rest := sqlsplit.CutLead(sql, sqlsplit.Oracle, "CREATE", "OR", "REPLACE", "EDITIONABLE", "NONEDITIONABLE")
	words := append(sqlsplit.Words(rest, sqlsplit.Oracle, 2), "", "")
	kind = strings.ToUpper(words[0])
	if len(lead) == 0 || lead[0] != "CREATE" || !slices.Contains([]string{"PROCEDURE", "FUNCTION", "PACKAGE", "TYPE", "TRIGGER"}, kind) {
		return "", "", ""
	}
	// None of these words is reserved, so a unit may be named by one.
	_, rest, _ = sqlsplit.CutWord(rest, sqlsplit.Oracle, kind)
	if (kind == "PACKAGE" || kind == "TYPE") && strings.EqualFold(words[1], "BODY") {
		kind += " BODY"
		_, rest, _ = sqlsplit.CutWord(rest, sqlsplit.Oracle, "BODY")
	}
	_, rest = sqlsplit.CutLead(rest, sqlsplit.Oracle, "IF", "NOT", "EXISTS")
	parts, _ := sqlsplit.CutName(rest, sqlsplit.Oracle)
	if len(parts) == 0 {
		return "", "", ""
	}
	names := make([]string, len(parts))
	for i, p := range parts {
		if names[i] = p.Text; !p.Quoted {
			names[i] = strings.ToUpper(p.Text)
		}
	}
	if len(names) > 1 {
		schema = names[0]
	}
	return kind, schema, names[len(names)-1]
}

// checked is a file's statements and the checks no refusal makes. The programs the file made must compile before the
// first statement after the last of them, which is where columns, tables, and programs begin to be dropped, and again at
// the end, for what the drops broke. A file that is not ASCII begins with whether the client reads it as it is.
func checked(schema string, stmts []engine.Statement) []engine.Statement {
	var made []string
	last := -1
	for i, st := range stmts {
		if kind, owner, name := unitOf(st.SQL, schema); kind != "" {
			made, last = append(made, "("+engine.Literal(owner)+", "+engine.Literal(kind)+", "+engine.Literal(name)+")"), i
		} else if last == i-1 && last >= 0 && strings.Contains(st.SQL, uncompiled) {
			// It is the check a trigger has of its own.
			last = i
		}
	}
	out := slices.Clone(stmts)
	if len(made) > 0 {
		check := engine.DDL(compiles(made))
		out = slices.Insert(out, last+1, check)
		if last < len(stmts)-1 {
			out = append(out, check)
		}
	}
	if slices.ContainsFunc(stmts, func(st engine.Statement) bool {
		return strings.ContainsFunc(st.SQL, func(r rune) bool { return r > unicode.MaxASCII })
	}) {
		out = slices.Insert(out, 0, engine.DDL(readsUTF8))
	}
	return out
}

const readsUTF8 = `BEGIN
  IF LENGTH('é') != 1 THEN
    RAISE_APPLICATION_ERROR(-20000, 'This file is UTF-8, and the client does not read it so: set NLS_LANG to .AL32UTF8 first.');
  END IF;
END;`

// compiles is a block that refuses where one of the programs, each an owner, a type, and a name, does not compile.
func compiles(programs []string) string {
	var in []string
	// A list holds no more than 1,000.
	for some := range slices.Chunk(programs, 1000) {
		in = append(in, "(owner, object_type, object_name) IN (\n    "+strings.Join(some, ",\n    ")+")")
	}
	invalid := "FROM sys.all_objects WHERE status = 'INVALID' AND (" + strings.Join(in, " OR ") + ")"
	return `DECLARE
  broken NUMBER;
  first VARCHAR2(400);
BEGIN
  FOR p IN (SELECT owner, object_type, object_name ` + invalid + `) LOOP
    BEGIN
      EXECUTE IMMEDIATE 'ALTER ' || REPLACE(p.object_type, ' BODY') || ' "' || p.owner || '"."' || p.object_name || '" COMPILE' ||
        CASE WHEN p.object_type LIKE '% BODY' THEN ' BODY' END;
    EXCEPTION WHEN OTHERS THEN NULL;
    END;
  END LOOP;
  SELECT COUNT(*), MIN(object_type || ' ' || owner || '.' || object_name) INTO broken, first ` + invalid + `;
  IF broken > 0 THEN
    RAISE_APPLICATION_ERROR(-20000, 'Of what this file made, ' || broken || ' did not compile, such as ' || first || ': ALL_ERRORS says why.');
  END IF;
END;`
}
