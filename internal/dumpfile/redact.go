package dumpfile

import (
	"bytes"
	"regexp"
	"strings"
)

// Hidden stands where a dump holds a secret.
const Hidden = "•••• hidden"

var (
	// secretNames are what a value beside them is not to be shown by.
	secretNames = regexp.MustCompile(`(?i)pass|pwd|secret|token|credential|private|api_?key|access_?key|auth`)
	// inString is a secret within a string, as a connection's is, and in a routine's body.
	inString = regexp.MustCompile(`(?i)((?:password|passwd|pwd|secret|passfile|sslpassword|api_?key|access_?key|token)\s*(?::=|=>|=|:)\s*)(''[^']*''|'[^']*'|"[^"]*"|[^\s'",;&)]+)|([a-z][a-z0-9+.-]*://[^\s/:@']+:)([^\s/@']+)(@)`)
	named    = regexp.MustCompile(`(?i)((?:password|passwd|identified\s+by|secret)\s+(?:is\s+|to\s+)?)('(?:[^'\\]|\\.|'')*')`)
)

// secretive is a statement whose strings may each be a secret: what makes an account, or signs in to another server.
func secretive(w words) bool {
	first := w.next()
	switch {
	case first.is("CHANGE"):
		return true
	case first.is("GRANT"), first.is("SET"):
		return bytes.Contains(bytes.ToUpper(w.text), []byte("IDENTIFIED")) || bytes.Contains(bytes.ToUpper(w.text), []byte("PASSWORD"))
	case !first.is("CREATE") && !first.is("ALTER"):
		return false
	}
	for range 4 {
		switch t := w.next(); {
		case t.is("ROLE"), t.is("USER"), t.is("GROUP"), t.is("SUBSCRIPTION"), t.is("SERVER"):
			return true
		case t.is("FOREIGN"):
			return w.next().is("DATA")
		case t.is("OR"), t.is("REPLACE"), t.is("IF"), t.is("NOT"), t.is("EXISTS"):
		default:
			return false
		}
	}
	return false
}

// plainOptions are what a server's or a role's strings may be shown by.
var plainOptions = map[string]bool{
	"HOST": true, "PORT": true, "DBNAME": true, "DATABASE": true, "USER": true, "USERNAME": true, "UNTIL": true, "TYPE": true, "VERSION": true,
	"SCHEMA_NAME": true, "TABLE_NAME": true, "FILENAME": true, "FORMAT": true, "OWNER": true, "SOCKET": true, "SLOT_NAME": true,
}

// redact is a statement as it may be shown, and whether a secret was in it.
func redact(text []byte, d dialect, escapes bool) ([]byte, bool) {
	hidden := false
	w := words{text: text, dialect: d, escapes: escapes}
	if secretive(w) {
		var out bytes.Buffer
		at := 0
		before := token{}
		for t := w.next(); t.kind != noToken; t = w.next() {
			// A hash may stand in no quotes: IDENTIFIED WITH … AS 0x….
			hash := t.kind == wordToken && (strings.HasPrefix(t.text, "0x") || strings.HasPrefix(t.text, "0X"))
			if t.kind == stringToken || hash {
				host := before.mark("@") || t.from > 0 && text[t.from-1] == '@'
				if !plainOptions[strings.ToUpper(before.text)] && t.text != "" && !host && !before.is("USER") {
					out.Write(text[at:t.from])
					out.WriteString("'" + Hidden + "'")
					at, hidden = t.to, true
				}
			}
			before = t
		}
		out.Write(text[at:])
		text = out.Bytes()
	}
	if secretNames.Match(text) || bytes.Contains(text, []byte("://")) {
		cleared := inString.ReplaceAll(text, []byte("${1}${3}"+Hidden+"${5}"))
		cleared = named.ReplaceAll(cleared, []byte("${1}'"+Hidden+"'"))
		if !bytes.Equal(cleared, text) {
			text, hidden = cleared, true
		}
	}
	return text, hidden
}

// hiddenColumns are the columns of MySQL's own tables, which --all-databases dumps, that hold accounts' passwords.
func hiddenColumn(database, table, column string) bool {
	if !strings.EqualFold(database, "mysql") {
		return false
	}
	switch strings.ToLower(table) {
	case "user", "global_priv", "servers", "slave_master_info", "replication_asynchronous_connection_failover", "password_history", "proxies_priv", "component":
		switch strings.ToLower(column) {
		case "authentication_string", "password", "priv", "user_password", "user_attributes", "auth_string":
			return true
		}
	}
	return false
}
