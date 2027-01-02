// Package dumpfile reads a database's dump as what it is, a file: the tables pg_dump, pg_dumpall, mysqldump, and
// mariadb-dump wrote, their rows, and the text of all else. Nothing in a dump is run, and nothing of it is written
// anywhere. What is not understood is listed, never left out unsaid.
//
// A dump is not trusted: each length in it is held to a limit, and memory does not grow with the file. What is kept
// of it is its definitions, and the places its rows are at, so that rows are read again from the file.
package dumpfile

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MicahParks/dbselect/internal/crash"
)

// State is how far a dump is read, and how it ends.
type State int

const (
	Reading State = iota
	Stopped
	// Whole ends as its tool ends a dump, Cut before that, and Damaged can't be read past a place.
	Whole
	Cut
	Damaged
	// Unmarked is one whose tool marks no end.
	Unmarked
)

// RefusedError is a file that is not opened, and why, without its path.
type RefusedError struct{ Why string }

func (e *RefusedError) Error() string { return e.Why }

func refuse(format string, args ...any) error { return &RefusedError{fmt.Sprintf(format, args...)} }

// ErrStopped is a table that the read had not come to when it was stopped.
var ErrStopped = errors.New("the read of the dump was stopped before this table was read whole: read the rest to use it")

// Dump is an open dump. Any number of calls may read it at once.
type Dump struct {
	source *source
	sql    dialect
	how    packing
	custom bool
	ctx    context.Context
	stop   context.CancelFunc
	reads  crash.WaitGroup
	// done is how much of the file the read through it has read.
	done atomic.Int64
	// members are the files of a folder or a tar, whose list is the source or in it, and total their size.
	members *members
	total   int64

	mu sync.Mutex
	// news is closed, and made again, when something a call may wait for has happened.
	news    chan struct{}
	waiting int
	paused  bool
	// readers are the reads through the dump and its tables, and resting how many of them stand still, as paused asks.
	readers, resting int
	closed           bool

	state State
	err   error
	facts Facts
	// marked is a dump of a tool that marks its end, and ended that the mark was met.
	marked, ended bool
	cluster       bool
	endLine       int64
	current       *Table
	// awaited is the table whose rows a comment says are next, until another comment is met.
	awaited *Table

	tables     []*Table
	byName     map[string]*Table
	objects    map[string]*Object
	listed     []*Object
	types      map[string]userType
	counts     [itemKinds]int64
	items      [itemKinds][]Item
	held       int
	taken      int
	indexes    int
	statements int64

	parked []*Rows
	// room is what the points of compressed streams share.
	room *room
}

// Facts are what a dump says of itself, each empty where it does not.
type Facts struct {
	MadeBy, Server, Database, MadeAt string
	Format, Compression, Encoding    string
	MySQL, MariaDB                   bool
	// Lists is an archive that says where each table is.
	Lists                   bool
	StructureOnly, DataOnly bool
}

const sniffed = 64 << 10

// start is a file's first bytes, unpacked, and how they are packed.
func start(path string) (raw, text []byte, how packing, err error) {
	s, err := openSource(path)
	if err != nil {
		return nil, nil, "", err
	}
	defer s.file.Close()
	raw = make([]byte, sniffed)
	n, err := io.ReadFull(s.section(0, nil), raw)
	if raw = raw[:n]; err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, nil, "", err
	}
	if how = packingOf(raw); how == unpacked {
		return raw, raw, how, nil
	}
	r, err := unpack(s.section(0, nil), how, nil, nil)
	if err != nil {
		return raw, nil, how, err
	}
	defer r.Close()
	text = make([]byte, sniffed)
	n, err = io.ReadFull(r, text)
	if n > 0 || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}
	return raw, text[:n], how, err
}

var (
	ofPostgres = regexp.MustCompile(`(?m)^-- PostgreSQL database (cluster )?dump\r?$|^-- Dumped (from database|by pg_dump) version`)
	ofMySQL    = regexp.MustCompile(`(?m)^-- (MySQL|MariaDB) dump |^-- phpMyAdmin SQL Dump|^/\*!?M?!999999\\- |^/\*!40\d{3} SET |^(CREATE TABLE|INSERT INTO|DROP TABLE IF EXISTS|LOCK TABLES) .{0,40}` + "`")
	ofScript   = regexp.MustCompile(`(?mi)^\s*(CREATE\s+(UNLOGGED\s+)?TABLE|INSERT\s+INTO|COPY\s+\S+.*\sFROM\s+stdin)\s*`)
)

// inTar reports a tar as pg_dump writes it, its list the first file.
func inTar(raw []byte) bool {
	return len(raw) > 262 && string(raw[257:262]) == "ustar" && bytes.HasPrefix(raw, []byte(listName+"\x00"))
}

// otherFormat names a file that is a dump of a kind that is not read, by its first bytes.
func otherFormat(path string, raw []byte) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case ext == ".tar" && len(raw) > 262 && string(raw[257:262]) == "ustar" && !inTar(raw):
		return "is a tar archive that pg_dump did not write: unpack it first"
	case bytes.HasPrefix(raw, []byte{0x6d, 0xe2, 0x99, 0x81}):
		return "is a mongodump archive"
	case ext == ".bacpac":
		return "is a SQL Server .bacpac"
	case bytes.HasPrefix(raw, []byte("Salted__")), bytes.HasPrefix(raw, []byte("age-encryption.org")), bytes.HasPrefix(raw, []byte("-----BEGIN PGP MESSAGE")), ext == ".gpg", ext == ".age":
		return "is encrypted"
	case ext == ".dmp" && (bytes.Contains(raw[:min(len(raw), 4096)], []byte("SYS_EXPORT_")) || bytes.Contains(raw[:min(len(raw), 256)], []byte("EXPORT:V"))) || bytes.Contains(raw[:min(len(raw), 4096)], []byte("\"SYS_EXPORT_")):
		return "is an Oracle Data Pump file, which dbSelect does not read yet"
	}
	return ""
}

// folder is what kind of a dump a folder is, empty where it is none.
func folder(path string) string {
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(path, name))
		return err == nil
	}
	switch {
	case has("@.json"):
		return "is a MySQL Shell dump, which dbSelect does not read yet"
	case has("metadata"):
		return "is a mydumper dump, which dbSelect does not read yet"
	}
	return ""
}

// hasList reports a folder that pg_dump wrote. Other programs too may name a file of theirs as it names its list.
func hasList(path string) bool {
	info, err := os.Lstat(filepath.Join(path, listName))
	if err != nil {
		return false
	}
	if !info.Mode().IsRegular() {
		return true
	}
	f, err := os.Open(filepath.Join(path, listName))
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(archiveMagic))
	n, _ := io.ReadFull(f, head)
	return strings.HasPrefix(archiveMagic, string(head[:n]))
}

// Is reports a file that reads as a dump, though Open may refuse it by name.
func Is(path string) bool {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return hasList(path) || folder(path) != ""
	}
	raw, text, how, err := start(path)
	if raw == nil {
		return false
	}
	if otherFormat(path, raw) != "" || inTar(raw) || bytes.HasPrefix(raw, []byte(archiveMagic)) {
		return true
	}
	if err != nil {
		// A packed file that can't be unpacked: its name alone says what it was.
		return strings.Contains(strings.ToLower(filepath.Base(path)), ".sql")
	}
	name := strings.ToLower(filepath.Base(path))
	if how != unpacked {
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	return ofPostgres.Match(text) || ofMySQL.Match(text) || strings.HasSuffix(name, ".sql")
}

// Open opens a dump and begins to read it. It returns once its list of tables, or its first bytes, are read.
func Open(path string) (*Dump, error) {
	var beside *members
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		if !hasList(path) {
			return nil, refuse("%s", cmp.Or(folder(path), "is a folder that is no dump"))
		}
		path = filepath.Join(path, listName)
	}
	if filepath.Base(path) == listName {
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return nil, refuse("holds toc.dat, which is a link or no file: dbSelect reads only the files pg_dump wrote there")
		}
		beside = &members{format: "directory archive", folder: filepath.Dir(path), named: map[string]bool{}}
	}
	raw, text, how, err := start(path)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, refuse("it is empty")
	}
	if why := otherFormat(path, raw); why != "" {
		return nil, refuse("%s", why)
	}
	isTar := inTar(raw)
	custom := isTar || bytes.HasPrefix(raw, []byte(archiveMagic))
	if !custom {
		switch {
		case bytes.HasPrefix(text, []byte(archiveMagic)):
			return nil, refuse("is a pg_dump archive compressed again: unpack it first")
		case len(text) > 262 && string(text[257:262]) == "ustar":
			return nil, refuse("is a tar archive: unpack it first")
		case bytes.HasPrefix(text, []byte(oldLZ4Magic)):
			return nil, refuse("is packed in LZ4's legacy format, which dbSelect does not read: unpack it first")
		case bytes.HasPrefix(text, []byte{0xff, 0xfe}), bytes.HasPrefix(text, []byte{0xfe, 0xff}):
			return nil, refuse("is UTF-16 text, as PowerShell's > writes it: dbSelect reads a dump as its tool wrote it")
		case !ofPostgres.Match(text) && !ofMySQL.Match(text) && !ofScript.Match(text):
			if bytes.IndexByte(text, 0) < 0 && len(raw) < sniffed {
				return nil, refuse("holds no table: it reads as a script. Open it in a query tab")
			}
			return nil, refuse("does not read as a dump of PostgreSQL, MySQL, or MariaDB")
		}
	}
	s, err := openSource(path)
	if err != nil {
		return nil, err
	}
	d := &Dump{
		source: s, how: how, custom: custom, news: make(chan struct{}), room: newRoom(),
		byName: map[string]*Table{}, objects: map[string]*Object{}, types: map[string]userType{},
	}
	d.ctx, d.stop = context.WithCancel(context.Background())
	d.facts.Compression = string(how)
	if custom {
		// A custom archive may be called toc.dat too: its header says what it is.
		if len(raw) > formatAt && raw[formatAt] == besideFormat {
			d.members = beside
		}
		if isTar {
			d.members, err = openTar(s)
		}
	}
	if err != nil {
		d.stop()
		_ = s.file.Close()
		return nil, err
	}
	if custom {
		err = d.openArchive()
	} else {
		if !ofPostgres.Match(text) && ofMySQL.Match(text) {
			d.sql = mysql
		}
		d.cluster = bytes.Contains(text, []byte("-- PostgreSQL database cluster dump"))
		d.facts.Format, d.facts.Encoding = "plain SQL", "UTF-8"
		stream := newWhole(s, how, d.room, &d.done)
		d.background(func() error { return d.through(stream, text) })
	}
	if err != nil {
		d.stop()
		_ = s.file.Close()
		return nil, err
	}
	return d, nil
}

// locked runs f under the lock, which a panic of f lets go of.
func (d *Dump) locked(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f()
}

func (d *Dump) background(read func() error) {
	d.readers++
	d.reads.Go(func() {
		var err error
		defer func() { d.finish(err) }()
		defer crash.Reported(&err)
		err = read()
	})
}

// Close ends every read, and closes the file.
func (d *Dump) Close() {
	d.stop()
	d.mu.Lock()
	d.closed = true
	d.wake()
	parked := d.parked
	d.parked = nil
	d.mu.Unlock()
	for _, r := range parked {
		r.end()
	}
	d.reads.Wait()
	d.room.close()
	_ = d.source.file.Close()
}

// wake has each call that waits look again. It is called under the lock.
func (d *Dump) wake() {
	if d.waiting > 0 {
		close(d.news)
		d.news = make(chan struct{})
		d.waiting = 0
	}
}

// wait returns once ready does with true or an error, which it is asked for under the lock.
func (d *Dump) wait(ctx context.Context, ready func() (bool, error)) error {
	for {
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return errClosed
		}
		ok, err := ready()
		if ok || err != nil {
			d.mu.Unlock()
			return err
		}
		d.waiting++
		news := d.news
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-news:
		}
	}
}

// stopWait is how long SetReading waits for the read to stand still.
const stopWait = 5 * time.Second

// SetReading stops the read through the file, or goes on with it. Stopped, it finds nothing more once this returns.
func (d *Dump) SetReading(reading bool) {
	d.mu.Lock()
	if d.state != Reading && d.state != Stopped {
		d.mu.Unlock()
		return
	}
	d.paused = !reading
	if reading {
		d.state = Reading
	}
	d.wake()
	d.mu.Unlock()
	if reading {
		return
	}
	soon, cancel := context.WithTimeout(d.ctx, stopWait)
	defer cancel()
	_ = d.wait(soon, func() (bool, error) { return d.resting >= d.readers || !d.paused || d.state != Reading, nil })
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.paused && d.state == Reading {
		d.state = Stopped
		d.wake()
	}
}

// unlessStopped waits while the read is stopped.
func (d *Dump) unlessStopped() error {
	still := false
	return d.wait(d.ctx, func() (bool, error) { return d.goesOn(&still), nil })
}

// goesOn reports a reader that is not to stand still, which it keeps count of by still. It is called under the lock.
func (d *Dump) goesOn(still *bool) bool {
	if *still != d.paused {
		*still = d.paused
		if d.paused {
			d.resting++
		} else {
			d.resting--
		}
		d.wake()
	}
	return !d.paused
}

// cutShort turns a dump taken for whole into one that is not, by a table that is not. It is called under the lock.
func (d *Dump) cutShort() {
	if d.state == Whole && slices.ContainsFunc(d.tables, func(t *Table) bool { return t.short || t.missing }) {
		d.state = Cut
	}
}

// finish says how the read ended.
func (d *Dump) finish(err error) {
	changed := d.source.changed()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.readers--
	d.reading(nil)
	switch {
	case d.closed || errors.Is(err, context.Canceled):
		return
	case changed != nil:
		d.state, d.err = Damaged, changed
	case errors.Is(err, errUnfinished):
		d.state = Cut
	case err != nil:
		d.state, d.err = Damaged, err
	case d.marked && !d.ended:
		d.state = Cut
	case d.marked:
		d.state = Whole
	case d.statements == 0 && len(d.tables) == 0:
		// A tool's first line, and not all of it.
		d.state = Cut
	default:
		d.state = Unmarked
	}
	if d.facts.Lists && d.state == Whole {
		d.cutShort()
		d.wake()
		return
	}
	any := slices.ContainsFunc(d.tables, func(t *Table) bool { return t.reached })
	broken := d.state == Cut || d.state == Damaged
	for _, t := range d.tables {
		if t.lazy {
			// Its own block says how it ends.
			continue
		}
		switch {
		case t.settled:
		case !broken:
			t.settled = true
		case t.started || t == d.current:
			t.short = true
		case t == d.awaited:
			t.missing = true
		case t.reached:
			t.settled = true
		default:
			t.missing = !t.empty()
		}
		if !t.reached && !t.missing && !t.empty() {
			t.none = true
		}
		t.finished = true
	}
	d.facts.StructureOnly = !any && len(d.tables) > 0 && !broken
	if !d.facts.Lists {
		for _, t := range d.tables {
			if t.none && any {
				d.note(NoRows, t.Line, t.Name, nil)
			}
		}
	}
	d.wake()
}
