package dumpfile

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

// packedRows are how many rows of numbered the command lines of bzip2 and xz packed: in one block or in many, and as
// two files one after the other, those of xz with other settings each and zeros between.
var packedRows = map[string]int{"rows.sql.bz2": 12_000, "two.sql.bz2": 4000, "blocks.sql.xz": 4000, "one.sql.xz": 12_000, "two.sql.xz": 4000}

func packedRow(t testing.TB, name string) ([]byte, packing) {
	content, err := os.ReadFile(filepath.Join("testdata", "packed", name))
	if err != nil {
		t.Fatal(err)
	}
	return content, packingOf(content)
}

func TestPackedByTools(t *testing.T) {
	closePoints(t)
	for name, count := range packedRows {
		t.Run(name, func(t *testing.T) {
			want := numbered(count)
			content, how := packedRow(t, name)
			rng := rand.New(rand.NewPCG(1, 4))
			got, points, err := samePlaces(t, content, how, rng)
			if err != nil || !bytes.Equal(got, want) || points == 0 {
				t.Fatalf("%d bytes of %d, %d points: %v", len(got), len(want), points, err)
			}
			for range 30 {
				cut := content[:rng.IntN(len(content))]
				if got, _, err := samePlaces(t, cut, how, rng); err == nil && len(got) == len(want) || !bytes.HasPrefix(want, got) {
					t.Fatalf("cut to %d: %d bytes of %d: %v", len(cut), len(got), len(want), err)
				}
				wrong := bytes.Clone(content)
				wrong[rng.IntN(len(wrong))] ^= 1 << rng.IntN(8)
				if got, _, err := samePlaces(t, wrong, how, rng); !bytes.Equal(got, want) && err == nil {
					t.Fatal("a file with one bit wrong reads as another text")
				}
			}
			d := dumpOf(t, name, content)
			if s := ended(t, d); s.State != Whole {
				t.Fatalf("the state is %d: %v", s.State, s.Err)
			}
			pageOf(t, d.Tables()[0], 3000, 1000)
			samePages(t, d.Tables()[0], 300)
		})
	}
}

// FuzzPacked reads what is no file of a tool's, which ends the same way from every point.
func FuzzPacked(f *testing.F) {
	closePoints(f)
	for name := range packedRows {
		content, _ := packedRow(f, name)
		f.Add(content)
	}
	for _, c := range packings {
		f.Add(c.pack(f, rowsText(3, 20_000), 33))
	}
	f.Fuzz(func(t *testing.T, content []byte) {
		how := packingOf(content)
		if how == unpacked {
			how = zlibbed
		}
		free := freeUnpacked
		freeUnpacked = 64 << 20
		defer func() { freeUnpacked = free }()
		if _, _, err := samePlaces(t, content, how, rand.New(rand.NewPCG(1, 5))); errors.Is(err, errPoint) {
			t.Fatal(err)
		}
	})
}
