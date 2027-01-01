package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/csvfile"
	"github.com/MicahParks/dbselect/internal/dumpfile"
	"github.com/MicahParks/dbselect/internal/infile"
	"github.com/MicahParks/dbselect/internal/openbook"
)

// kind is what a file is read as.
type kind int

const (
	kindCSV kind = iota
	kindJSON
	kindWorkbook
	kindDBF
)

// sniffed is how much of a file's start tells what it is.
const sniffed = 64 << 10

var (
	jsonNames = []string{".json", ".jsonl", ".ndjson", ".geojson"}
	bookNames = []string{".xlsx", ".xlsm", ".xltx", ".xltm", ".xlsb", ".xls", ".xlt", ".ods", ".ots"}
	dbfNames  = []string{".dbf"}

	// accessNames are Access's databases, and dumpNames what a dump or a backup may be named, which its start tells.
	accessNames = []string{".accdb", ".accde", ".accdr", ".accdt", ".mdb", ".mde", ".mdt"}
	dumpNames   = []string{".sql", ".dump", ".dmp", ".bak", ".backup", ".bacpac", ".tar", ".gz", ".tgz", ".zst", ".bz2", ".xz", ".lz4", ".zip"}
)

// layoutKind is the kind a file's layout is of, and whether it has one.
func layoutKind(file *dbselectv1.DataFile) (kind, bool) {
	switch {
	case file.HasJson():
		return kindJSON, true
	case file.HasWorkbook():
		return kindWorkbook, true
	case file.HasDbf():
		return kindDBF, true
	case file.HasCsv():
		return kindCSV, true
	}
	return kindCSV, false
}

// sniff tells a file by what it holds, and by its name only where that leaves a doubt.
func sniff(path string) (kind, error) {
	f, stat, err := infile.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	if stat.Size() == 0 {
		// The reader has its own words for it.
		return kindCSV, nil
	}
	head := make([]byte, min(sniffed, stat.Size()))
	if _, err := io.ReadFull(f, head); err != nil {
		return 0, err
	}
	name := strings.ToLower(filepath.Base(path))
	ext := filepath.Ext(name)
	switch {
	case strings.HasPrefix(name, "~$"):
		return 0, fmt.Errorf("it is Excel's lock file for %s", filepath.Base(path)[2:])
	case openbook.Is(head):
		return kindWorkbook, nil
	case slices.Contains([]string{".cdx", ".mdx", ".ndx", ".ntx", ".idx"}, ext) && bytes.IndexByte(head, 0) >= 0:
		return 0, fmt.Errorf("it is an index of %s, which is read without it", besides(path, ".dbf"))
	case ext == ".shp" || ext == ".shx":
		return 0, fmt.Errorf("it holds the shapes of a shapefile. Its table is %s", besides(path, ".dbf"))
	case ext == ".dbc" && bytes.IndexByte(head, 0) >= 0:
		return 0, errors.New("it is a Visual FoxPro database container. Open the .dbf files beside it")
	case ext == ".dbf":
		return kindDBF, nil
	case jsonLike(head, int64(len(head)) == stat.Size(), slices.Contains(jsonNames, ext)):
		return kindJSON, nil
	case slices.Contains(bookNames, ext) && bytes.IndexByte(head, 0) >= 0:
		return 0, errors.New("it is not a workbook: it does not begin as one")
	}
	return kindCSV, nil
}

// folderFiles is how many files a folder opens at most: each is held open.
const folderFiles = 500

// inFolders puts the data files directly in a folder in the folder's place, by their names. One without any, or with too
// many, is not opened, nor is a link in one: a folder from someone else would show by it any file of this computer.
func inFolders(files []*dbselectv1.DataFile) (out []*dbselectv1.DataFile, unopened []*dbselectv1.UnopenedFile) {
	known := slices.Concat([]string{".csv", ".tsv", ".tab", ".psv"}, jsonNames, bookNames, dbfNames)
	for _, file := range files {
		path := absolute(file.GetPath())
		if stat, err := os.Stat(path); err != nil || !stat.IsDir() || dumpfile.Is(path) {
			// openFile refuses a folder that is a dump, which opens alone.
			out = append(out, file)
			continue
		}
		entries, err := os.ReadDir(path)
		var found []*dbselectv1.DataFile
		type other struct{ path, what string }
		var passed []other
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, "~$") || strings.HasPrefix(name, ".") {
				continue
			}
			at := filepath.Join(path, name)
			if e.IsDir() || !slices.Contains(known, strings.ToLower(filepath.Ext(name))) {
				if what := alone(at, e); what != "" && len(passed) < folderFiles {
					passed = append(passed, other{at, what})
				}
				continue
			}
			if e.Type()&^fs.ModeIrregular != 0 {
				if len(unopened) < folderFiles {
					unopened = append(unopened, dbselectv1.UnopenedFile_builder{Path: &at, Reason: new(unfollowed(e.Type()))}.Build())
				}
				continue
			}
			found = append(found, dbselectv1.DataFile_builder{Path: &at}.Build())
		}
		why := ""
		switch {
		case err != nil:
			why = reason(err)
		case len(found) == 0 && len(passed) > 0:
			why = fmt.Sprintf("it is a folder with no data file directly in it. %s in it is %s: open it by itself", filepath.Base(passed[0].path), passed[0].what)
		case len(found) == 0:
			why = "it is a folder with no data file directly in it"
		case len(found) > folderFiles:
			why = fmt.Sprintf("it is a folder of %d data files, more than the %d that open together", len(found), folderFiles)
		}
		if why != "" {
			unopened = append(unopened, dbselectv1.UnopenedFile_builder{Path: new(file.GetPath()), Reason: &why}.Build())
			continue
		}
		out = append(out, found...)
		for _, p := range passed {
			unopened = append(unopened, dbselectv1.UnopenedFile_builder{Path: &p.path, Reason: new("it is " + p.what + ", which opens by itself and not with a folder's files")}.Build())
		}
	}
	return out, unopened
}

// alone says what a folder holds beside its data files where that is a database, which a person may take for opened with
// them. It is empty of anything else.
func alone(path string, e fs.DirEntry) string {
	ext := strings.ToLower(filepath.Ext(path))
	regular := e.Type().IsRegular()
	switch {
	case regular && slices.Contains(accessNames, ext):
		return "an Access database"
	case (e.IsDir() || regular && slices.Contains(dumpNames, ext)) && Driver{}.IsDump(path):
		return "a dump or a backup"
	}
	return ""
}

// unfollowed is why what is in a folder under a data file's name is not opened with the others.
func unfollowed(kind fs.FileMode) string {
	if kind&fs.ModeSymlink != 0 {
		return "it is a link, which is not followed from a folder: open it by itself"
	}
	return infile.ErrNotFile.Error()
}

// besides is the name of the file beside another with the same name but for its extension.
func besides(path, ext string) string {
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if strings.EqualFold(e.Name(), stem+ext) {
			return e.Name()
		}
	}
	return stem + ext
}

// openFile opens a file by what it is, a workbook by its password where it has one. named gives each table past the
// file's own a name no other has.
func openFile(file *dbselectv1.DataFile, password, name string, named func(name string) string) (opened, error) {
	k, given := layoutKind(file)
	if !given {
		if dumpfile.Is(file.GetPath()) {
			return nil, errors.New("is a database dump, which opens as a connection of its own")
		}
		var err error
		if k, err = sniff(file.GetPath()); err != nil {
			return nil, err
		}
	}
	if err := checkAdded(file.GetAdded(), k); err != nil {
		return nil, err
	}
	switch k {
	case kindJSON:
		return openJSONs(file.GetPath(), name, file.GetJson(), file.GetAdded(), named)
	case kindWorkbook:
		return openWorkbook(file, password, name, named)
	case kindDBF:
		return openDBF(file.GetPath(), name, file.GetDbf())
	default:
		return openCSV(file.GetPath(), name, file.GetCsv())
	}
}

func previewFile(ctx context.Context, file *dbselectv1.DataFile, password string, rows int) (*dbselectv1.FilePreview, error) {
	switch k, _ := layoutKind(file); k {
	case kindCSV:
		return previewCSV(ctx, file.GetPath(), file.GetCsv(), rows)
	case kindWorkbook:
		return previewSheet(ctx, file.GetPath(), password, file.GetWorkbook())
	case kindDBF:
		return previewDBF(ctx, file.GetPath(), file.GetDbf(), rows)
	}
	o, err := openFile(file, password, "preview", func(name string) string { return name })
	if err != nil {
		return nil, err
	}
	defer o.close()
	return o.tables()[0].(*csvTable).preview(ctx, rows)
}

// named otherwise is what a file's name says it is and it is not, empty where it is that.
func namedOtherwise(path string, k kind) string {
	ext := strings.ToLower(filepath.Ext(path))
	holds := map[kind]string{kindCSV: "text", kindJSON: "JSON", kindWorkbook: "a workbook", kindDBF: "a dBASE table"}
	says := map[kind][]string{kindJSON: jsonNames, kindWorkbook: bookNames, kindDBF: dbfNames}
	for other, names := range says {
		if other != k && slices.Contains(names, ext) {
			return ext + ", holds " + holds[k]
		}
	}
	if k != kindCSV && (ext == ".csv" || ext == ".tsv") {
		return ext + ", holds " + holds[k]
	}
	return ""
}

// foreignRow is a row of a format that is not CSV.
func (t *csvTable) foreignRow(r *csvfile.Row) *dbselectv1.Row {
	cells := make([]*dbselectv1.Cell, r.Len())
	for i := range cells {
		c, _ := r.Cell(i)
		switch {
		case !r.Has(i):
			cells[i] = dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build()
		case c.Text != nil:
			cells[i] = dbselectv1.Cell_builder{Text: new(string(c.Text))}.Build()
			if s, ok := t.format.(*sheet); ok {
				if shown := s.shown(c); shown != "" && shown != string(c.Text) {
					cells[i].SetShown(shown)
				}
			}
		case c.Note != "":
			cells[i] = dbselectv1.Cell_builder{IsNull: proto.Bool(true), Note: new(c.Note)}.Build()
		default:
			cells[i] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
		}
	}
	row := dbselectv1.Row_builder{Cells: cells, Number: proto.Uint64(uint64(r.Label))}
	if t.format.malformed(r) != "" {
		row.Problem = dbselectv1.RowProblem_ROW_PROBLEM_NOT_JSON.Enum()
		row.Cells = nil
	}
	return row.Build()
}

// issues are the rows the format has something to say of, the first of each kind.
func (t *csvTable) issues(ctx context.Context) ([]*dbselectv1.FileProblem, error) {
	var out []*dbselectv1.FileProblem
	columns, lines := t.file.Columns(), t.lines()
	for _, p := range t.file.Stats().Problems {
		id := t.format.issue(p.Kind)
		if id == "" {
			continue
		}
		problem := dbselectv1.FileProblem_builder{Issue: &id, Row: proto.Uint64(uint64(p.Label))}
		if p.Column >= 0 && p.Column < len(columns) {
			problem.Column = &columns[p.Column].Name
		}
		err := t.file.Page(ctx, p.Row, 1, func(r *csvfile.Row) error {
			text, all := r.Text(shownRow)
			if p.Column >= 0 {
				c, _ := r.Cell(p.Column)
				if text, all = c.Note, true; c.Text != nil {
					text, all = string(c.Text[:min(len(c.Text), shownRow)]), len(c.Text) <= shownRow
				}
			}
			problem.Text, problem.Truncated = new(strings.ToValidUTF8(text, "\uFFFD")), proto.Bool(!all)
			lines.at(r.Offset)
			return nil
		})
		if err != nil {
			return nil, err
		}
		out = append(out, problem.Build())
	}
	return out, lines.name(ctx, out)
}
