// Command accessdb writes the Microsoft Access database that the documentation's pictures open: the equipment register
// an office has kept in Access for years. It takes the path to write, and a password to encrypt the file with.
package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/accessfile/accesstest"
)

const (
	date    = "2006-01-02"
	staff   = 24
	devices = 140
)

var (
	firsts = []string{"Dana", "Marcus", "Priya", "Tobias", "Nadia", "Chiara", "Wei", "Viktor", "Lena", "Ravi", "Imogen", "Samir"}
	lasts  = []string{"Whitlock", "Oyelaran", "Raman", "Engel", "Devereux", "Adeyemi", "Mbeki", "Thackeray", "Okafor", "Keane"}
	items  = []struct {
		name, category, price string
	}{
		{"ThinkPad T14", "Laptop", "1489.0000"},
		{"MacBook Pro 14", "Laptop", "2199.0000"},
		{"Dell U2724D", "Monitor", "429.9000"},
		{"iPhone 16", "Phone", "799.0000"},
		{"Logitech MX Keys", "Keyboard", "109.5000"},
		{"Herman Miller Aeron", "Chair", "1345.0000"},
		{"Pixel 9", "Phone", "749.0000"},
	}
	offices = [][]any{
		{"LON", "London", "4 Cutler's Yard", "2016-05-09"},
		{"DUB", "Dublin", "18 Fleet Row", "2019-02-18"},
		{"FRA", "Frankfurt", "Mainkai 31", "2021-09-01"},
		{"ASH", "Ashburn", "2200 Loudoun Way", "2023-04-03"},
	}
)

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 || len(os.Args) > 3 {
		log.Fatal("accessdb takes a path, and a password if the file is to have one")
	}
	db := register()
	if len(os.Args) == 3 {
		db.Encryption, db.Password = accesstest.Agile, os.Args[2]
	}
	if err := accesstest.Write(os.Args[1], db); err != nil {
		log.Fatal(err)
	}
}

func key(columns ...int) accessfile.Index {
	i := accessfile.Index{Name: "PrimaryKey", Primary: true, Unique: true, Required: true}
	for _, c := range columns {
		i.Columns = append(i.Columns, accessfile.IndexColumn{Column: c})
	}
	return i
}

func index(name string, unique bool, column int) accessfile.Index {
	return accessfile.Index{Name: name, Unique: unique, Columns: []accessfile.IndexColumn{{Column: column}}}
}

func day(year, n int) string {
	return time.Date(year, 1, 1+n, 0, 0, 0, 0, time.UTC).Format(date)
}

// photo is as large as a phone's picture made small, and no picture: only its size is shown.
func photo(n int) []byte {
	return append([]byte("\xff\xd8\xff\xe0"), bytes.Repeat([]byte{byte(n), 17, 91, 203}, 9000+n*731%21000)...)
}

// receipt is what photo is to a picture.
func receipt(n int) []byte {
	return append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte{byte(n), 32, 91, 47}, 7000+n*911%15000)...)
}

func register() accesstest.DB {
	const long, text = accessfile.Long, accessfile.ShortText
	required := map[string]any{"Required": true}

	people := accesstest.Table{Name: "Staff", Indexes: []accessfile.Index{key(0), index("Email", true, 2)}, Columns: []accesstest.Column{
		{Name: "StaffID", Type: long, Auto: true},
		{Name: "FullName", Type: text, Size: 80, Props: required},
		{Name: "Email", Type: text, Size: 120},
		{Name: "Office", Type: text, Size: 3},
		{Name: "Started", Type: accessfile.DateTime, Props: map[string]any{"DefaultValue": "Date()"}},
	}}
	for i := range staff {
		first, last := firsts[i%len(firsts)], lasts[i*7%len(lasts)]
		people.Rows = append(people.Rows, []any{
			i + 1, first + " " + last, strings.ToLower(first+"."+last) + "@acme.example.com", offices[i*5%len(offices)][0], day(2016+i%9, i*37%360),
		})
	}

	equipment := accesstest.Table{Name: "Equipment", Indexes: []accessfile.Index{key(0), index("Category", false, 2)}, Columns: []accesstest.Column{
		{Name: "Tag", Type: text, Size: 8},
		{Name: "Item", Type: text, Size: 60, Props: required},
		{Name: "Category", Type: text, Size: 20},
		{Name: "Serial", Type: text, Size: 20},
		{Name: "Bought", Type: accessfile.DateTime},
		{Name: "Price", Type: accessfile.Currency, Props: map[string]any{"ValidationRule": ">=0", "ValidationText": "A price is not below zero"}},
		{Name: "Office", Type: text, Size: 3},
		{Name: "Insured", Type: accessfile.Boolean, Props: map[string]any{"DefaultValue": "Yes"}},
		{Name: "Photos", Type: accessfile.Complex, Auto: true, Role: accessfile.Attachments},
	}}
	loans := accesstest.Table{Name: "Loans", Indexes: []accessfile.Index{key(0), index("Tag", false, 1)}, Columns: []accesstest.Column{
		{Name: "LoanID", Type: long, Auto: true},
		{Name: "Tag", Type: text, Size: 8, Props: required},
		{Name: "StaffID", Type: long, Props: required},
		{Name: "LentOn", Type: accessfile.DateTime, Props: map[string]any{"DefaultValue": "Date()"}},
		{Name: "DueBack", Type: accessfile.DateTime},
		{Name: "ReturnedOn", Type: accessfile.DateTime},
	}}
	for i := range devices {
		item, tag := items[i*5%len(items)], fmt.Sprintf("EQ-%04d", i+1)
		photos := []accesstest.File{}
		if i%3 != 2 {
			photos = append(photos, accesstest.File{Name: strings.ToLower(tag) + "-front.jpg", Kind: "jpg", Data: photo(i)})
		}
		if i%4 == 0 {
			photos = append(photos, accesstest.File{Name: strings.ToLower(tag) + "-receipt.pdf", Kind: "pdf", Data: receipt(i)})
		}
		equipment.Rows = append(equipment.Rows, []any{
			tag, item.name, item.category, fmt.Sprintf("%X", 0x5C10A000+i*48611), day(2019+i%7, i*53%360), item.price, offices[i*3%len(offices)][0], i%6 != 0, photos,
		})
		var returned any
		if i%5 != 0 {
			returned = day(2026, 120+i*7%170)
		}
		loans.Rows = append(loans.Rows, []any{i + 1, tag, 1 + i*11%staff, day(2026, i*3%110), day(2026, 200+i*3%90), returned})
	}

	return accesstest.DB{
		Version: accessfile.Access2010,
		Tables: []accesstest.Table{equipment, loans, {
			Name: "Offices", Indexes: []accessfile.Index{key(0)}, Rows: offices, Columns: []accesstest.Column{
				{Name: "Code", Type: text, Size: 3},
				{Name: "City", Type: text, Size: 40, Props: required},
				{Name: "Address", Type: text, Size: 120},
				{Name: "Opened", Type: accessfile.DateTime},
			},
		}, people},
		Relationships: []accessfile.Relationship{
			{Name: "EquipmentLoans", From: "Equipment", To: "Loans", FromColumns: []string{"Tag"}, ToColumns: []string{"Tag"}, Enforced: true},
			{Name: "StaffLoans", From: "Staff", To: "Loans", FromColumns: []string{"StaffID"}, ToColumns: []string{"StaffID"}, Enforced: true},
			{Name: "OfficesEquipment", From: "Offices", To: "Equipment", FromColumns: []string{"Code"}, ToColumns: []string{"Office"}},
		},
		Queries: []accesstest.Query{
			accesstest.Select("Laptops by office", "Equipment", "Office", "Tag", "Item"),
			accesstest.Select("Overdue loans", "Loans", "Tag", "StaffID", "DueBack"),
		},
		Linked: []accessfile.Linked{{Name: "Suppliers", Table: "Suppliers", File: `\\files\office\purchasing.accdb`}},
		Forms:  6, Reports: 4, Macros: 2, Modules: 1,
	}
}
