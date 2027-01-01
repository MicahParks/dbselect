package dumpfile

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

// packedRows are how many rows of numbered the command lines of bzip2 and xz packed: in one block or in many, and as
// two files one after the other, those of xz with other settings each and zeros between. parts is 40 files, and in the
// last of them, as in two others, the mark of the end begins at a whole byte.
var packedRows = map[string]int{"rows.sql.bz2": 12_000, "two.sql.bz2": 4000, "parts.sql.bz2": 4000, "blocks.sql.xz": 4000, "one.sql.xz": 12_000, "two.sql.xz": 4000}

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

// A bit that is wrong anywhere in a file of bzip2's or xz's is told of: what it is in may be lost with no word else.
func TestEveryBit(t *testing.T) {
	small, err := hex.DecodeString(
		"fd377a585a0000016922de3604c0130f2101160000000000000000006ef9ffe901000e696420310a696420320a696420330a0000bc8d" +
			"4aef00012b0fd35549c69042990d010000000001595afd377a585a00000ae1fb0ca102c017112101160035dc9dade00010000f5d0034" +
			"9900023f896ab14a9e64b09e34000000518c37ad3ffb2c4c9ed2585c006805759fbb7a772ec5823651b460cacf10781102c015112101" +
			"16003e7d55e001001020370a696420380a696420390a6964203100000000a59587ee55e9b810878a594294a53f36982d6c9049313131" +
			"86d0a4053fa8dce402c006022101160059e05742010001300a0000009a271f2a916b0b6ee6cecb2426f0b3206ef074578be55d9bc94f" +
			"6f3fe3ab86aa000343114111320246c0b4bdb6e9df1c02000000000a595a")
	if err != nil {
		t.Fatal(err)
	}
	content, _ := packedRow(t, "parts.sql.bz2")
	second := bytes.Index(content[1:], []byte("BZh")) + 1
	for name, content := range map[string][]byte{"xz": small, "bzip2": content[:second]} {
		t.Run(name, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(1, 6))
			want, _, err := samePlaces(t, content, packingOf(content), rng)
			if err != nil || len(want) < 30 {
				t.Fatalf("%q: %v", want, err)
			}
			for bit := range 8 * len(content) {
				wrong := bytes.Clone(content)
				wrong[bit/8] ^= 1 << (bit % 8)
				how := packingOf(wrong)
				if how == unpacked {
					continue
				}
				got, _, err := samePlaces(t, wrong, how, rng)
				if err == nil && (how == xzed || !bytes.Equal(got, want)) {
					t.Fatalf("bit %d of byte %d is wrong, and it reads as %d bytes of %d", bit%8, bit/8, len(got), len(want))
				}
			}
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
