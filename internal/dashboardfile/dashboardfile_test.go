package dashboardfile

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func drawing(t *testing.T, width, height int) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func board(t *testing.T) Dashboard {
	t.Helper()
	zone := time.FixedZone("", -5*60*60)
	return Dashboard{
		Title:      "Sales & returns",
		Connection: "orders-prod",
		Tiles: []Tile{{
			Title:       "Revenue by region",
			Size:        "wide",
			State:       StateRead,
			SQL:         "SELECT region, revenue FROM ledger",
			Light:       drawing(t, 40, 30),
			Dark:        drawing(t, 40, 30),
			Description: "A bar chart of revenue by region",
			Columns:     []Column{{Name: "region"}, {Name: "revenue", Number: true}},
			Rows:        [][]Cell{{{Text: "North"}, {Text: "1200.50"}}, {{Text: "South"}, {Unset: "NULL"}}},
			RowCount:    2,
			Time:        time.Date(2026, 3, 4, 16, 5, 6, 0, zone),
		}},
	}
}

func written(t *testing.T, d Dashboard) string {
	t.Helper()
	var out bytes.Buffer
	if err := Write(&out, d); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestWrite(t *testing.T) {
	const hostile = `</td><script>alert(1)</script><img src=x onerror=alert(2)>"'`
	tests := map[string]struct {
		change func(*Dashboard)
		want   []string
		absent []string
	}{
		"a read chart has its picture in each scheme, its numbers, and when they were read": {
			want: []string{
				"<title>Sales &amp; returns · dashboard</title>",
				`media="screen and (prefers-color-scheme: dark)" srcset="data:image/png;base64,`,
				`src="data:image/png;base64,`,
				`alt="A bar chart of revenue by region"`,
				`<th scope="col" class="num">revenue</th>`,
				`<td class="num">1200.50</td>`,
				`<td class="none num">NULL</td>`,
				`<dd><time datetime="2026-03-04T16:05:06-05:00">4 Mar 2026, 16:05 UTC-5</time></dd>`,
				`Read <time datetime="2026-03-04T16:05:06-05:00">16:05:06</time>`,
			},
		},
		"the SQL and the connection are left out": {
			absent: []string{"SELECT", "ledger", "orders-prod"},
		},
		"the SQL and the connection are in it when asked for": {
			change: func(d *Dashboard) { d.IncludeSQL, d.IncludeConnection = true, true },
			want:   []string{"SELECT region, revenue FROM ledger", "orders-prod"},
		},
		"no value is markup": {
			change: func(d *Dashboard) {
				d.IncludeSQL, d.IncludeConnection = true, true
				d.Title, d.Connection = hostile, hostile
				tile := &d.Tiles[0]
				tile.Title, tile.SQL, tile.Description, tile.Notes = hostile, hostile, hostile, []string{hostile}
				tile.Columns[0].Name, tile.Rows[0][0].Text = hostile, hostile
			},
			want:   []string{"&lt;script&gt;alert(1)&lt;/script&gt;"},
			absent: []string{"<script", "<img src=x", `alt="</td>`},
		},
		"rows cut short say how many of how many": {
			change: func(d *Dashboard) { d.Tiles[0].RowCount = 1234567 },
			want:   []string{"Cut short: 2 of 1,234,567 rows"},
		},
		"rows that are whole say no such thing": {
			want:   []string{">2 rows<"},
			absent: []string{"Cut short", "no numbers"},
		},
		"a chart that failed says so, and shows nothing it was sent": {
			change: func(d *Dashboard) { d.Tiles[0].State = StateFailed },
			want:   []string{"Revenue by region", "statement failed", "Failed <time", "<strong>1 of 1 chart has no numbers.</strong> 1 failed."},
			absent: []string{"<picture", "<table", "North"},
		},
		"a chart still running says so": {
			change: func(d *Dashboard) { d.Tiles[0].State = StateWaiting },
			want:   []string{"was still running"},
			absent: []string{"<picture", "<table", "North"},
		},
		"a chart that was deleted says so": {
			change: func(d *Dashboard) { d.Tiles[0].State = StateGone },
			want:   []string{"was deleted"},
			absent: []string{"<picture", "<table"},
		},
		"a chart that could not be drawn keeps its numbers": {
			change: func(d *Dashboard) { d.Tiles[0].Light, d.Tiles[0].Dark = nil, nil },
			want:   []string{"could not be drawn", "North"},
			absent: []string{"<picture"},
		},
		"a statement of no rows says so": {
			change: func(d *Dashboard) {
				tile := &d.Tiles[0]
				tile.Light, tile.Dark, tile.Rows, tile.RowCount = nil, nil, nil, 0
			},
			want:   []string{"returned no rows"},
			absent: []string{"<table", "could not be drawn"},
		},
	}
	// Nothing loaded or run, and no style attribute, which a policy of hashed styles would refuse.
	outside := regexp.MustCompile(`(?i)https?:|//[a-z]|url\(|@import|<link|<script|<iframe|<\w+(\s[\w-]+="[^"]*")*\s(style|on\w+)=`)
	images := regexp.MustCompile(`data:image/png;base64,[^"]+`)
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			d := board(t)
			if tt.change != nil {
				tt.change(&d)
			}
			got := images.ReplaceAllString(written(t, d), "data:image/png;base64,…")
			for _, want := range tt.want {
				if want = strings.TrimSuffix(want, "…"); !strings.Contains(got, want) {
					t.Errorf("the file lacks %q:\n%s", want, got)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(got, absent) {
					t.Errorf("the file holds %q:\n%s", absent, got)
				}
			}
			if found := outside.FindString(got); found != "" {
				t.Errorf("the file holds %q", found)
			}
		})
	}
}

func TestWriteRefuses(t *testing.T) {
	tests := map[string]struct {
		change func(*testing.T, *Dashboard)
		want   string
	}{
		"no title": {
			change: func(_ *testing.T, d *Dashboard) { d.Title = "" },
			want:   "no title",
		},
		"a picture that is not a PNG": {
			change: func(_ *testing.T, d *Dashboard) { d.Tiles[0].Light = []byte("<svg onload=alert(1)>") },
			want:   "light picture is not a PNG",
		},
		"a picture in one scheme alone": {
			change: func(_ *testing.T, d *Dashboard) { d.Tiles[0].Dark = nil },
			want:   "dark picture is not a PNG",
		},
		"a picture too large to send": {
			change: func(_ *testing.T, d *Dashboard) {
				d.Tiles[0].Dark = append(d.Tiles[0].Dark, make([]byte, maxImage)...)
			},
			want: "over 16 MB",
		},
		"a picture of too many pixels": {
			change: func(t *testing.T, d *Dashboard) { d.Tiles[0].Light = drawing(t, maxSide+1, 1) },
			want:   "over 16384 pixels",
		},
		"a row of another width": {
			change: func(_ *testing.T, d *Dashboard) { d.Tiles[0].Rows[1] = d.Tiles[0].Rows[1][:1] },
			want:   "row 2 has 1 cells for 2 columns",
		},
		"rows read at no time": {
			change: func(_ *testing.T, d *Dashboard) { d.Tiles[0].Time = time.Time{} },
			want:   "when its rows were read",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			d := board(t)
			tt.change(t, &d)
			var out bytes.Buffer
			err := Write(&out, d)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Write = %v, want a refusal that says %q", err, tt.want)
			}
			if out.Len() > 0 {
				t.Errorf("a refused dashboard wrote %d bytes", out.Len())
			}
		})
	}
}

func TestMissing(t *testing.T) {
	tests := map[string]struct {
		states []State
		want   *absence
	}{
		"every chart read": {[]State{StateRead, StateRead}, nil},
		"one failed":       {[]State{StateRead, StateFailed}, &absence{"1 of 2 charts has", "1 failed"}},
		"two kinds":        {[]State{StateGone, StateGone, StateFailed}, &absence{"3 of 3 charts have", "1 failed and 2 were deleted"}},
		"one of each":      {[]State{StateGone, StateWaiting, StateFailed, StateRead}, &absence{"3 of 4 charts have", "1 failed, 1 was still running, and 1 was deleted"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tiles := make([]Tile, len(tt.states))
			for i, state := range tt.states {
				tiles[i].State = state
			}
			if got := missing(tiles); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("missing = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestClock(t *testing.T) {
	zone := func(minutes int) *time.Location { return time.FixedZone("", minutes*60) }
	latest := time.Date(2026, 3, 4, 16, 5, 6, 0, zone(-300))
	tests := map[string]struct {
		at   time.Time
		want string
	}{
		"the same day":                 {time.Date(2026, 3, 4, 9, 1, 2, 0, zone(-300)), "09:01:02"},
		"another day":                  {time.Date(2026, 3, 3, 23, 1, 2, 0, zone(-300)), "3 Mar 2026, 23:01:02 UTC-5"},
		"the same day in another zone": {time.Date(2026, 3, 4, 9, 1, 2, 0, zone(-240)), "4 Mar 2026, 09:01:02 UTC-4"},
		"a zone of half an hour":       {time.Date(2026, 3, 4, 9, 1, 2, 0, zone(330)), "4 Mar 2026, 09:01:02 UTC+05:30"},
		"no offset":                    {time.Date(2026, 3, 4, 9, 1, 2, 0, time.UTC), "4 Mar 2026, 09:01:02 UTC"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := clock(tt.at, latest); got != tt.want {
				t.Errorf("clock = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCounted(t *testing.T) {
	tests := map[string]struct {
		n    uint64
		want string
	}{
		"none":             {0, "0 rows"},
		"one":              {1, "1 row"},
		"under a thousand": {999, "999 rows"},
		"a thousand":       {1000, "1,000 rows"},
		"a million":        {1234567, "1,234,567 rows"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := counted(tt.n, "row"); got != tt.want {
				t.Errorf("counted(%d) = %q, want %q", tt.n, got, tt.want)
			}
		})
	}
}
