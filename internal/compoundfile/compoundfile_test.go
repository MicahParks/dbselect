package compoundfile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"
)

// sample is a workbook that is encrypted, in sectors of 512 bytes.
func sample(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../xlsxfile/testdata/standard.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func read(raw []byte, name string) ([]byte, error) {
	file := bytes.NewReader(raw)
	box, err := Open(file, file.Size())
	if err != nil {
		return nil, err
	}
	s, err := box.Stream(name)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.NewSectionReader(s.Over(file), 0, s.Size))
}

func TestStream(t *testing.T) {
	whole, err := read(sample(t), "ENCRYPTEDPACKAGE")
	// It begins with how long what it encrypts is, which is rounded up to a block.
	if err != nil || len(whole) < 4096 || (binary.LittleEndian.Uint64(whole)+15)/16*16 != uint64(len(whole)-8) {
		t.Errorf("%d bytes, %v", len(whole), err)
	}
	// This one is below the cutoff, so it is among the small ones.
	if small, err := read(sample(t), "EncryptionInfo"); err != nil || len(small) >= 4096 || !bytes.Contains(small, []byte("M\x00i\x00c\x00r\x00o\x00s\x00o\x00f\x00t\x00")) {
		t.Errorf("%x, %v", small, err)
	}
	if _, err := read(sample(t), "Book"); !errors.Is(err, ErrNone) {
		t.Errorf("a stream that is not there: %v", err)
	}
}

func TestDamaged(t *testing.T) {
	const sector = 512
	u32 := func(raw []byte, at int) int { return int(binary.LittleEndian.Uint32(raw[at:])) }
	put := func(raw []byte, at, v int) { binary.LittleEndian.PutUint32(raw[at:], uint32(v)) }
	for name, change := range map[string]func(raw []byte, table, folder, book int) []byte{
		"the folder's chain is a ring": func(raw []byte, table, folder, _ int) []byte { put(raw, table+4*folder, folder); return raw },
		"a stream's chain is a ring": func(raw []byte, table, _, book int) []byte {
			put(raw, table+4*u32(raw, book+116), u32(raw, book+116))
			put(raw, book+120, len(raw))
			return raw
		},
		"a stream's chain leaves it":     func(raw []byte, table, _, book int) []byte { put(raw, table+4*u32(raw, book+116), 1<<20); return raw },
		"a stream is longer than it all": func(raw []byte, _, _, book int) []byte { put(raw, book+120, 1<<30); return raw },
		"the table's list is a ring": func(raw []byte, _, folder, _ int) []byte {
			put(raw, 68, folder)
			put(raw, (folder+2)*sector-4, folder)
			return raw
		},
		"the table is past the end": func(raw []byte, _, _, _ int) []byte { put(raw, 76, 1<<30); return raw },
		"cut short":                 func(raw []byte, _, _, _ int) []byte { return raw[:3*sector] },
	} {
		t.Run(name, func(t *testing.T) {
			raw := sample(t)
			folder := u32(raw, 48)
			book := bytes.Index(raw, []byte("E\x00n\x00c\x00r\x00y\x00p\x00t\x00e\x00d\x00P\x00"))
			raw = change(raw, (u32(raw, 76)+1)*sector, folder, book)
			if got, err := read(raw, "EncryptedPackage"); !errors.Is(err, ErrCorrupt) {
				t.Errorf("%d bytes, %v", len(got), err)
			}
		})
	}
}
