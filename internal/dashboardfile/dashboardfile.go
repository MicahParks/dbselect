// Package dashboardfile writes a dashboard as one HTML file: each chart as a picture in both color schemes, with
// the numbers it draws and when they were read.
package dashboardfile

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"image/png"
	"io"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/htmldoc"
)

const (
	// maxImage is the largest picture of a chart taken, in bytes.
	maxImage = 16 << 20
	// maxSide is the most pixels a picture may be across or down.
	maxSide = 16384
)

// ErrInvalid marks a dashboard no file is written of; the error's text says why.
var ErrInvalid = errors.New("the dashboard cannot be exported")

var (
	//go:embed dashboard.css
	stylesheet string
	//go:embed dashboard.html
	body string

	page = template.Must(template.New("dashboard").Funcs(template.FuncMap{
		"number": number[int],
		"rows":   func(n uint64) string { return counted(n, "row") },
		"stamp":  func(t time.Time) string { return stamp(t, "15:04") },
		"iso":    func(t time.Time) string { return t.Format(time.RFC3339) },
	}).Parse(body))
)

// Dashboard is what one file holds. Connection and each tile's SQL are left out unless asked for.
type Dashboard struct {
	Title             string
	Connection        string
	IncludeConnection bool
	IncludeSQL        bool
	Tiles             []Tile
}

// State is what became of a tile's chart.
type State string

const (
	StateRead    State = "read"
	StateWaiting State = "waiting"
	StateFailed  State = "failed"
	StateGone    State = "gone"
)

// Tile is one chart. Everything after Time is a read one's alone.
type Tile struct {
	Title string
	// Size is small, wide, tall, or large.
	Size  string
	State State
	SQL   string
	// Time is when its rows were read, or when its statement failed.
	Time time.Time
	// Light and Dark are PNGs of the chart in each scheme, both empty where it could not be drawn.
	Light, Dark []byte
	Description string
	Notes       []string
	Columns     []Column
	Rows        [][]Cell
	// RowCount is every row the statement returned, the ones not in Rows included.
	RowCount uint64
}

type Column struct {
	Name   string
	Number bool
}

type Cell struct {
	Text string
	// Unset is what stands for a value that is not there: NULL, or absent for a field its document lacks.
	Unset string
}

type picture struct {
	Light         template.URL
	Dark          template.Srcset
	Width, Height int
}

type drawnTile struct {
	Tile
	Picture *picture
	// Clock is the tile's time as the file says it: with its date where that is not the file's own.
	Clock string
}

// Cut is whether the file holds fewer rows than the statement returned.
func (t drawnTile) Cut() bool { return t.RowCount > uint64(len(t.Rows)) }

// Broad is a tile of two columns, whose picture scrolls on a narrow screen, so the keyboard must reach it.
func (t drawnTile) Broad() bool { return t.Size == "wide" || t.Size == "large" }

// Write writes d as one HTML file.
func Write(w io.Writer, d Dashboard) error {
	if d.Title == "" {
		return fmt.Errorf("%w: it has no title", ErrInvalid)
	}
	if !d.IncludeConnection {
		d.Connection = ""
	}
	var latest time.Time
	for _, t := range d.Tiles {
		if t.State == StateRead && t.Time.After(latest) {
			latest = t.Time
		}
	}
	tiles := make([]drawnTile, len(d.Tiles))
	for i, t := range d.Tiles {
		drawn, err := draw(t)
		if err != nil {
			return fmt.Errorf("%w: chart %d, %q: %w", ErrInvalid, i+1, t.Title, err)
		}
		if !d.IncludeSQL {
			drawn.SQL = ""
		}
		drawn.Clock = clock(t.Time, latest)
		tiles[i] = drawn
	}
	var out bytes.Buffer
	err := page.Execute(&out, struct {
		Dashboard
		Tiles   []drawnTile
		Latest  time.Time
		Missing *absence
	}{d, tiles, latest, missing(d.Tiles)})
	if err != nil {
		return err
	}
	return htmldoc.Write(w, htmldoc.Page{Title: d.Title + " · dashboard", Body: template.HTML(out.String()), CSS: stylesheet})
}

// draw checks a tile and lets go of what its state does not show.
func draw(t Tile) (drawnTile, error) {
	if t.State != StateRead {
		return drawnTile{Tile: Tile{Title: t.Title, Size: t.Size, State: t.State, SQL: t.SQL, Time: t.Time}}, nil
	}
	if t.Time.IsZero() {
		return drawnTile{}, errors.New("nothing says when its rows were read")
	}
	for i, row := range t.Rows {
		if len(row) != len(t.Columns) {
			return drawnTile{}, fmt.Errorf("row %d has %d cells for %d columns", i+1, len(row), len(t.Columns))
		}
	}
	drawn := drawnTile{Tile: t}
	if len(t.Light) == 0 && len(t.Dark) == 0 {
		return drawn, nil
	}
	light, err := size(t.Light)
	if err != nil {
		return drawnTile{}, fmt.Errorf("its light picture %w", err)
	}
	if _, err := size(t.Dark); err != nil {
		return drawnTile{}, fmt.Errorf("its dark picture %w", err)
	}
	drawn.Picture = &picture{
		Light:  template.URL(dataURI(t.Light)),
		Dark:   template.Srcset(dataURI(t.Dark)),
		Width:  light.width,
		Height: light.height,
	}
	return drawn, nil
}

type pixels struct{ width, height int }

// size is a PNG's size, refusing anything else and one too large to send.
func size(data []byte) (pixels, error) {
	if len(data) > maxImage {
		return pixels{}, fmt.Errorf("is over %d MB", maxImage>>20)
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return pixels{}, errors.New("is not a PNG")
	}
	if config.Width > maxSide || config.Height > maxSide {
		return pixels{}, fmt.Errorf("is over %d pixels across or down", maxSide)
	}
	return pixels{config.Width, config.Height}, nil
}

func dataURI(data []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

// stamp is a moment with its date and its zone, by offset: the file is read in others, where an abbreviation is
// ambiguous.
func stamp(t time.Time, clock string) string {
	at := t.Format("2 Jan 2006, " + clock + " UTC")
	switch _, offset := t.Zone(); {
	case offset%3600 != 0:
		at += t.Format("-07:00")
	case offset != 0:
		at += fmt.Sprintf("%+d", offset/3600)
	}
	return at
}

// clock is a tile's moment, which the file's own latest one dates where they share a day and a zone.
func clock(t, latest time.Time) string {
	const day = "2006-01-02 -07:00"
	if t.Format(day) == latest.Format(day) {
		return t.Format("15:04:05")
	}
	return stamp(t, "15:04:05")
}

// absence is how many charts have no numbers, "2 of 6 charts have", and why.
type absence struct{ Without, Why string }

// missing is the charts without numbers, or nil where every one was read.
func missing(tiles []Tile) *absence {
	counts := map[State]int{}
	for _, t := range tiles {
		counts[t.State]++
	}
	be := func(n int, was, were string) string {
		if n == 1 {
			return "1 " + was
		}
		return number(n) + " " + were
	}
	var why []string
	if n := counts[StateFailed]; n > 0 {
		why = append(why, be(n, "failed", "failed"))
	}
	if n := counts[StateWaiting]; n > 0 {
		why = append(why, be(n, "was still running", "were still running"))
	}
	if n := counts[StateGone]; n > 0 {
		why = append(why, be(n, "was deleted", "were deleted"))
	}
	if len(why) == 0 {
		return nil
	}
	if last := len(why) - 1; last > 0 {
		why[last] = "and " + why[last]
	}
	sep := ", "
	if len(why) == 2 {
		sep = " "
	}
	of := "of " + counted(uint64(len(tiles)), "chart")
	return &absence{
		Without: be(len(tiles)-counts[StateRead], of+" has", of+" have"),
		Why:     strings.Join(why, sep),
	}
}

// number writes n with thousands separators.
func number[N int | uint64](n N) string {
	digits := fmt.Sprint(n)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// counted writes how many of a thing there are: 1 row, 10,000 rows.
func counted(n uint64, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return number(n) + " " + noun + "s"
}
