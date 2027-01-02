package bakfile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

const testBlock = 4096

// uncompressed is a backup's file as it would be had it not been compressed.
func uncompressed(t testing.TB, path string) []byte {
	d, whole := openWhole(t, path)
	part := d.Set.part
	label, err := part.container.label(d.media[0].mediaFile)
	if err != nil {
		t.Fatal(err)
	}
	padded := func(b []byte) []byte {
		return append(bytes.Clone(b), make([]byte, (testBlock-len(b)%testBlock)%testBlock)...)
	}
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mark := file[testBlock:][:testBlock]
	out := append(padded(label), mark...)
	out = append(out, padded(whole[part][:part.tape.end])...)
	return fileOf(t, append(append(out, mark...), mark...))
}

// fileOf is files of one backup each as one of them all, whose end says where each is.
func fileOf(t testing.TB, files ...[]byte) []byte {
	var out []byte
	var marks []int64
	for i, b := range files {
		// Its label and the filemark after it are the first file's.
		from := 0
		if i > 0 {
			from = 2 * testBlock
		}
		for at := from; at < len(b); at += testBlock {
			if isFilemark(b[at:]) {
				marks = append(marks, int64(len(out)+at-from))
			}
		}
		out = append(out, b[from:]...)
	}
	end := out[marks[len(marks)-1]:]
	marks = marks[:len(marks)-1]
	clear(end[tapeHeader:])
	binary.LittleEndian.PutUint32(end[52:], 256)
	binary.LittleEndian.PutUint32(end[56:], uint32(len(marks)))
	binary.LittleEndian.PutUint32(end[60:], 64)
	for i, mark := range marks {
		binary.LittleEndian.PutUint64(end[64+8*(len(marks)-1-i):], uint64(mark))
	}
	return out
}

func openBytes(t testing.TB, b []byte, o Options) (*Database, error) {
	path := filepath.Join(t.TempDir(), "sets.bak")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Open(t.Context(), []string{path}, o)
	if err == nil {
		t.Cleanup(d.Close)
	}
	return d, err
}

// TestOneOfSeveralDamaged changes a byte in many places of a file of two backups, in each of them in turn. Either the
// damage is none that opening it meets, or the other one opens, and the damaged one is named.
func TestOneOfSeveralDamaged(t *testing.T) {
	read := func(path string) []byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for name, whole := range map[string][]byte{
		"compressed":   fileOf(t, read(columnsBackup), read(shopBackup)),
		"uncompressed": fileOf(t, uncompressed(t, columnsBackup), uncompressed(t, shopBackup)),
	} {
		t.Run(name, func(t *testing.T) {
			d, err := openBytes(t, whole, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if len(d.Sets) != 2 || d.Sets[0].Database == d.Sets[1].Database || d.Sets[0].Damaged || d.Sets[1].Damaged {
				t.Fatalf("they are %+v, %+v", d.Sets[0], d.Sets[1])
			}
			latest := d.Chosen
			spans := [][2]int{{2 * testBlock, 0}, {0, len(whole)}}
			for at := 2 * testBlock; at < len(whole); at += testBlock {
				if isFilemark(whole[at:]) {
					if spans[0][1] == 0 {
						spans[0][1] = at
					} else if spans[1][0] == 0 {
						spans[1][0] = at + testBlock
					} else {
						spans[1][1] = at
						break
					}
				}
			}
			named := 0
			for i, span := range spans {
				met := 0
				step := (span[1] - span[0]) / 60
				for n, at := 0, span[0]; at < span[1]; n, at = n+1, at+step {
					// The first places are in what the set says of itself.
					place := at
					if n < 40 {
						place = span[0] + n*7
					}
					b := bytes.Clone(whole)
					b[place] ^= 0x41
					d, err := openBytes(t, b, Options{})
					if err != nil {
						t.Fatalf("with byte %d of backup %d changed: %v", place, i+1, err)
					}
					// They are in the order they were taken.
					own := slices.IndexFunc(d.Sets, func(s *Set) bool { return s.Position == i+1 })
					damaged, other := d.Sets[own], d.Sets[1-own]
					if other.Damaged || other.Refused() != "" {
						t.Fatalf("with byte %d of backup %d changed the other is refused: %s", place, i+1, other.Refused())
					}
					if !damaged.Damaged {
						if d.Chosen != latest {
							t.Fatalf("with byte %d of backup %d changed set %d opens, and none is named", place, i+1, d.Chosen)
						}
						continue
					}
					if d.Chosen != 2-own || damaged.Refused() == "" || d.Cut() {
						t.Fatalf("with byte %d of backup %d changed set %d opens, cut %v: %s", place, i+1, d.Chosen, d.Cut(), damaged.Refused())
					}
					met++
					if damaged.Database != "" {
						named++
					}
					if _, err := openBytes(t, b, Options{Set: own + 1}); !errors.As(err, new(*DamageError)) {
						t.Fatalf("asked for by its place, the damaged one says %v", err)
					}
				}
				if met == 0 {
					t.Errorf("no damage of backup %d is met", i+1)
				}
			}
			if named == 0 {
				t.Error("no damaged backup is named by its database")
			}
		})
	}
}

// TestLatestNotDamaged holds that what is based on a damaged backup is not opened, and that one of a file's sets that is
// refused gives way to those that are not.
func TestLatestNotDamaged(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	why := damaged("a block")
	set := func(kind Kind, id, base byte, broken error) *backup {
		b := &backup{Set: &Set{Kind: kind, id: GUID{id}, base: GUID{base}, Started: at.Add(time.Duration(id) * time.Hour), Families: 1, broken: broken}}
		b.stripes = []*Set{b.Set}
		return b
	}
	for name, c := range map[string]struct {
		sets []*backup
		want byte
		err  error
	}{
		"the latest damaged":                  {sets: []*backup{set(Full, 1, 0, nil), set(Full, 2, 0, why)}, want: 1},
		"the first damaged":                   {sets: []*backup{set(Full, 1, 0, why), set(Full, 2, 0, nil)}, want: 2},
		"a differential of a damaged one":     {sets: []*backup{set(Full, 1, 0, nil), set(Full, 2, 0, why), set(Differential, 3, 2, nil)}, want: 1},
		"a damaged differential":              {sets: []*backup{set(Full, 1, 0, nil), set(Differential, 2, 1, nil), set(Differential, 3, 1, why)}, want: 2},
		"only a differential of it":           {sets: []*backup{set(Full, 1, 0, why), set(Differential, 2, 1, nil)}, err: why},
		"a log after a damaged one":           {sets: []*backup{set(Full, 1, 0, why), set(Log, 2, 0, nil)}, err: why},
		"a damaged log after one that is not": {sets: []*backup{set(Full, 1, 0, nil), set(Log, 2, 0, why)}, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := choose(c.sets, 0)
			if err != c.err || err == nil && got.id != (GUID{c.want}) {
				t.Errorf("it is %v: %v", got, err)
			}
		})
	}
}

// TestStripesOneDamaged holds that a striped backup one of whose files is damaged is one backup, and is not read.
func TestStripesOneDamaged(t *testing.T) {
	media, id := GUID{9}, GUID{1}
	whole := &Set{media: media, id: id, Position: 1, Family: 2, Families: 2, Database: "shop"}
	lost := &Set{media: media, Position: 1, Family: 1, Families: 2, broken: damaged("a block")}
	b := &backup{Set: lost, stripes: []*Set{lost}}
	if !b.same(whole) || !(&backup{Set: whole, stripes: []*Set{whole}}).same(lost) {
		t.Error("its files are two backups")
	}
	if b.same(&Set{media: media, id: id, Position: 2}) || b.same(&Set{media: GUID{8}, id: id, Position: 1}) {
		t.Error("another backup's file is taken for one of its own")
	}
}
