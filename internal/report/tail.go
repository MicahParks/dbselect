package report

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const maxLog = 256 << 10

// spelled are the attributes whose values the app spells itself, kept in the scrubbed log as they are: names of
// its own enumerations, and counts, flags, durations, and days. Every other attribute is its key alone.
var spelled = map[string]bool{
	"engine": true, "kind": true, "state": true, "method": true, "tool": true, "access": true,
	"failed": true, "saved": true, "readOnly": true, "aiLogin": true, "secrets": true, "settings": true, "charts": true,
	"licenseKey": true, "seats": true, "rows": true, "columns": true, "statements": true, "connections": true,
	"holders": true, "count": true, "duration": true, "wait": true, "updateEnd": true, "released": true, "end": true,
	"day": true, "crashReports": true, "usageAnalytics": true,
}

// Tailer is a slog.Handler that passes every record on unchanged and keeps a scrubbed copy of it: the time, the
// level, the message, the attributes the app spells itself, every other attribute's key alone, and an error's Go
// type alone. Never a connection's name, host, or user, the licensee, a path, or an error's text, which can
// quote a value.
type Tailer struct {
	next   slog.Handler
	attrs  string
	prefix string
	core   *tailCore
}

type tailCore struct {
	mu   sync.Mutex
	ring []string
	file *os.File
	size int64
}

// Tail passes every record to next and keeps its scrubbed line: the last 100 in memory, and this run's log file
// once Open names it.
func Tail(next slog.Handler) *Tailer {
	return &Tailer{next: next, core: &tailCore{}}
}

// Enabled is next's levels, and Info and above, which the scrubbed log keeps whatever next does.
func (t *Tailer) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelInfo || t.next.Enabled(ctx, level)
}

func (t *Tailer) Handle(ctx context.Context, rec slog.Record) error {
	var err error
	if t.next.Enabled(ctx, rec.Level) {
		err = t.next.Handle(ctx, rec)
	}
	if rec.Level < slog.LevelInfo {
		return err
	}
	var line strings.Builder
	line.WriteString(rec.Time.UTC().Format(time.RFC3339))
	line.WriteByte(' ')
	line.WriteString(rec.Level.String())
	line.WriteByte(' ')
	line.WriteString(rec.Message)
	line.WriteString(t.attrs)
	rec.Attrs(func(a slog.Attr) bool {
		scrubbed(&line, t.prefix, a)
		return true
	})
	t.core.add(clip(line.String()))
	return err
}

func (t *Tailer) WithAttrs(attrs []slog.Attr) slog.Handler {
	var line strings.Builder
	for _, a := range attrs {
		scrubbed(&line, t.prefix, a)
	}
	return &Tailer{next: t.next.WithAttrs(attrs), attrs: t.attrs + line.String(), prefix: t.prefix, core: t.core}
}

func (t *Tailer) WithGroup(name string) slog.Handler {
	if name == "" {
		return t
	}
	return &Tailer{next: t.next.WithGroup(name), attrs: t.attrs, prefix: t.prefix + name + ".", core: t.core}
}

// Lines are the last 100 scrubbed lines, oldest first.
func (t *Tailer) Lines() []string {
	t.core.mu.Lock()
	defer t.core.mu.Unlock()
	return slices.Clone(t.core.ring)
}

// keep makes current the last run's log as previous, then writes this run's to current, the lines kept so far
// first.
func (t *Tailer) keep(current, previous string) error {
	c := t.core
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.Rename(current, previous); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("keep the last run's log: %w", err)
	}
	f, err := os.OpenFile(current, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("begin this run's log: %w", err)
	}
	if c.file != nil {
		_ = c.file.Close()
	}
	c.file, c.size = f, 0
	for _, line := range c.ring {
		c.write(line)
	}
	return nil
}

func (c *tailCore) add(line string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ring = append(c.ring, line)
	if len(c.ring) > maxLines {
		c.ring = slices.Delete(c.ring, 0, len(c.ring)-maxLines)
	}
	if c.file != nil {
		c.write(line)
	}
}

// write appends a line to the file, which keeps its newer half once it reaches 256 KiB. c.mu is held.
func (c *tailCore) write(line string) {
	if c.size+int64(len(line))+1 > maxLog {
		c.halve()
	}
	n, _ := c.file.WriteString(line + "\n")
	c.size += int64(n)
}

// halve writes the file's newer half over it, in place: Windows lets nothing replace a file that is open. c.mu is held.
func (c *tailCore) halve() {
	data := make([]byte, c.size)
	n, _ := c.file.ReadAt(data, 0)
	half := data[n/2 : n]
	if at := bytes.IndexByte(half, '\n'); at >= 0 {
		half = half[at+1:]
	}
	if _, err := c.file.WriteAt(half, 0); err != nil {
		return
	}
	size := int64(len(half))
	if c.file.Truncate(size) != nil {
		return
	}
	if _, err := c.file.Seek(size, io.SeekStart); err == nil {
		c.size = size
	}
}

// scrubbed writes an attribute as the scrubbed log keeps it.
func scrubbed(line *strings.Builder, prefix string, a slog.Attr) {
	v := a.Value.Resolve()
	if a.Key == "" && v.Kind() != slog.KindGroup {
		return
	}
	if v.Kind() == slog.KindGroup {
		group := prefix
		if a.Key != "" {
			group += a.Key + "."
		}
		for _, inner := range v.Group() {
			scrubbed(line, group, inner)
		}
		return
	}
	line.WriteByte(' ')
	line.WriteString(prefix + a.Key)
	line.WriteByte('=')
	if err, ok := v.Any().(error); ok && v.Kind() == slog.KindAny {
		fmt.Fprintf(line, "%T", err)
		return
	}
	if !spelled[prefix+a.Key] {
		line.WriteString("…")
		return
	}
	switch v.Kind() {
	case slog.KindString:
		s := v.String()
		if s == "" || strings.ContainsAny(s, " =\"\n") {
			s = strconv.Quote(s)
		}
		line.WriteString(s)
	case slog.KindInt64, slog.KindUint64, slog.KindFloat64, slog.KindBool, slog.KindDuration, slog.KindTime:
		line.WriteString(v.String())
	default:
		line.WriteString("…")
	}
}

// clip keeps a line to 500 bytes, cut on a character's edge.
func clip(line string) string {
	if len(line) <= maxLine {
		return line
	}
	cut := maxLine
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut]
}
