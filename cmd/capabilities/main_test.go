package main

import (
	"bytes"
	"os"
	"testing"
)

// The committed table is the one the declarations write now.
func TestCommittedTable(t *testing.T) {
	committed, err := os.ReadFile("../../docs/capabilities.json")
	if err != nil {
		t.Fatal(err)
	}
	data, err := tableJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(committed, data) {
		t.Error("docs/capabilities.json is not what the engines declare: run just gen")
	}
}
