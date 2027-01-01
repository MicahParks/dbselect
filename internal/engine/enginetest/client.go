package enginetest

import (
	"context"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/snapshot"
)

// Client runs a file in a database's own command-line client: what it says, and an error where it ends as having failed.
type Client func(t *testing.T, text string) (said string, err error)

// Within is the client that the container of the server at raw has: a shell's script, run with the file as its $file
// and the URL's parts as its $username, $password, $database, and $service. It skips where no container is the server's.
func Within(t *testing.T, raw string, env []string, script string) Client {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "docker", "ps", "--filter", "publish="+u.Port(), "--format", "{{.Names}}").Output()
	container, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if err != nil || container == "" {
		t.Skipf("no container publishes port %s, whose client the test runs: %v", u.Port(), err)
	}
	password, _ := u.User.Password()
	path := strings.TrimPrefix(u.Path, "/")
	args := []string{"exec", "-i"}
	for _, set := range append(slices.Clone(env), "username="+u.User.Username(), "password="+password, "database="+u.Query().Get("database")+path, "service="+path) {
		args = append(args, "-e", set)
	}
	// The file has its own directory, which goes with it.
	args = append(args, container, "bash", "-c", `dir=$(mktemp -d) && file=$dir/migration.sql && trap 'rm -rf "$dir"' EXIT && cat > "$file" && `+script)
	return func(t *testing.T, text string) (string, error) {
		t.Helper()
		cmd := exec.CommandContext(context.WithoutCancel(t.Context()), "docker", args...)
		cmd.Stdin = strings.NewReader(text)
		said, err := cmd.CombinedOutput()
		return string(said), err
	}
}

// Misread are lines that one client or another takes for its own: they end a statement, run a command or another file,
// are a variable, or are not sent as they stand.
var Misread = []string{
	"/", "  /", ".", ";", "a;", "#host echo", "@none", "  @@none", "&x &&y", "a hyphen -", "-- a hyphen -", "----", "REM none", "EXIT",
	"GO", "go 2", "  GO", ":r none.sql", ":setvar x y", "!!echo", ":!!echo", "$(PATH) and $(none)", "quit", "reset", "ed", "list",
	`\q`, `\! echo`, `\i none`, ":x :'x' :\"USER\" :{?x}", `\gexec`, `\;`, "$$", "$1$", "$a$",
	"DELIMITER //", "delimiter", "delimiter ;", "system echo", "source none", "use none", "# none", "--none",
	".quit", ".shell echo", "  .read none", "end", "END;", "COMMIT;", "ROLLBACK", "", "   ", "trailing  ", "\ttab", "é ß 漢字", "it's `a` [b] \"c\"",
}

// Commented is Misread as a comment or a string holds it, in quotes, and Program is it as a program does: in a comment
// and with a line longer than some clients read.
func Commented() string { return strings.ReplaceAll(strings.Join(Misread, "\n"), "'", "''") }

func Program() string {
	return "/* " + strings.Join(Misread, "\n") + "\nends in \\\n" + strings.Repeat("long ", 1100) + "\n*/\n"
}

// Named is a query's list of a column by names that a client takes for its own, each on a line of its own, and by more.
func Named(column string, more ...string) string {
	var out []string
	for _, name := range append([]string{"quit", "reset", "ed", "list", "source", "help"}, more...) {
		out = append(out, column+" AS\n"+name+"\n")
	}
	return strings.Join(out, ", ")
}

// Refusal is a migration that the database refuses half way, run in its own client.
type Refusal struct {
	Migrating
	Old, New []string
	// Break makes the file one that is refused, where its statements are not what is refused.
	Break func(up string) string
	// Says is in what the client says of it.
	Says string
	// Whole is a database that keeps nothing of a file that is refused.
	Whole bool
}

// Refuse runs the up of a migration that is refused. The client must say so, and no table and no column may be gone: a
// file drops them last.
func (r Refusal) Refuse(t *testing.T) {
	t.Cleanup(func() { Try(t, r.DB, schemaIn(r.Drop, r.Schema)...) })
	becomes, was := r.place(t, r.New), r.place(t, r.Old)
	_, up, _ := written(t, r.Driver, r.DB, becomes, was)
	if r.Break != nil {
		whole := up
		if up = r.Break(up); up == whole {
			t.Fatalf("nothing to break in:\n%s", up)
		}
	}
	said, err := r.Client(t, up)
	// A client may break a long line between words.
	if err == nil || !strings.Contains(strings.Join(strings.Fields(said), " "), r.Says) {
		t.Errorf("the client ends with %v, saying %s, want %q in:\n%s", err, said, r.Says, up)
	}
	_, left := TakeSnapshot(t, r.DB, r.Schema)
	if r.Whole {
		if lines := unlike(t, was, left, r.Alike); len(lines) > 0 {
			t.Errorf("some of the file stays: %s\n%s\n%s", strings.Join(lines, "\n"), said, up)
		}
	}
	columns := func(f *snapshot.File) map[string]bool {
		out := map[string]bool{}
		for _, table := range f.Tables {
			for _, c := range table.Columns {
				out[table.Name+"."+c.Name] = true
			}
		}
		return out
	}
	there := columns(left)
	for column := range columns(was) {
		if !there[column] {
			t.Errorf("%s is gone, though what comes before was refused: %s\n%s", column, said, up)
		}
	}
}

// Asked is a migration whose files are run in the database's own client, and what a query has after each: after the
// down it is not asked where Down is empty. A compare finds each side as it was, though a file may move white space.
type Asked struct {
	Migrating
	Old, New        []string
	Query, Up, Down string
}

func (a Asked) Ask(t *testing.T) {
	t.Cleanup(func() { Try(t, a.DB, schemaIn(a.Drop, a.Schema)...) })
	becomes, was := a.place(t, a.New), a.place(t, a.Old)
	_, up, down := written(t, a.Driver, a.DB, becomes, was)
	for _, file := range []struct {
		text, want string
		side       *snapshot.File
	}{{up, a.Up, becomes}, {down, a.Down, was}} {
		if said, err := a.Client(t, file.text); err != nil {
			t.Fatalf("%v: %s in:\n%s", err, said, file.text)
		}
		if _, left := TakeSnapshot(t, a.DB, a.Schema); len(differs(t, a.DB, file.side, left)) > 0 {
			t.Errorf("a compare finds %q after:\n%s", differs(t, a.DB, file.side, left), file.text)
		}
		if file.want == "" {
			continue
		}
		console, err := a.DB.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := Value(t, console, schemaIn([]string{a.Query}, a.Schema)[0])
		console.Close()
		if got != file.want {
			t.Errorf("got %s, want %s after:\n%s", got, file.want, file.text)
		}
	}
}
