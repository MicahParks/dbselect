package accesstest

import (
	"bytes"
	"strings"

	"github.com/MicahParks/dbselect/internal/accessfile"
)

// Photo and Note are the files attached to a product of Shop.
var (
	Photo = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0, 1, 2, 3, 254, 255}, 9000)...)
	Note  = []byte(strings.Repeat("Water once a week.\r\n", 400))
)

// Story is a long text of Shop, of more than a page.
var Story = strings.Repeat("Grown from seed in the north greenhouse, café side. ", 300)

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

// Shop is a small database with one of everything its version of Access has.
func Shop(version accessfile.Version) DB {
	const (
		long, text, memo = accessfile.Long, accessfile.ShortText, accessfile.LongText
	)
	db := DB{Version: version, Forms: 3, Reports: 2, Macros: 1, Modules: 1}
	customers := Table{Name: "Customers", Indexes: []accessfile.Index{key(0), index("Email", true, 2)}, Props: map[string]any{"Description": "Who buys"}, Columns: []Column{
		{Name: "CustomerID", Type: long, Auto: true},
		{Name: "Full Name", Type: text, Size: 80, Props: map[string]any{"Required": true, "Description": "As on the invoice"}},
		{Name: "Email", Type: text, Size: 120},
		{Name: "Member", Type: accessfile.Boolean, Props: map[string]any{"DefaultValue": "No"}},
		{Name: "Joined", Type: accessfile.DateTime, Props: map[string]any{"DefaultValue": "Date()"}},
		{Name: "Opens", Type: accessfile.DateTime},
		{Name: "Web", Type: memo, Hyperlink: true},
	}, Rows: [][]any{
		{1, "Ada Ferreira", "ada@example.com", true, "2019-03-01", "1899-12-30 08:30:00", "Ada's shop#https://example.com/ada##"},
		{2, "Bo Lindström", "bo@example.com", false, "2021-11-20", "1899-12-30 09:00:00", nil},
		{3, "Chen Wei", nil, true, "1899-12-29 06:00:00", nil, "#https://example.com/chen#"},
	}}
	products := Table{Name: "Products", Indexes: []accessfile.Index{key(0)}, Columns: []Column{
		{Name: "SKU", Type: text, Size: 12},
		{Name: "Title", Type: text, Size: 60, Props: map[string]any{"Required": true}},
		{Name: "Price", Type: accessfile.Currency, Props: map[string]any{"ValidationRule": ">=0", "ValidationText": "A price is not below zero"}},
		{Name: "Weight", Type: accessfile.Double},
		{Name: "Ratio", Type: accessfile.Single},
		{Name: "Stock", Type: accessfile.Integer},
		{Name: "Grade", Type: accessfile.Byte},
		{Name: "Code", Type: accessfile.GUID},
		{Name: "Story", Type: memo},
		{Name: "Scan", Type: accessfile.OLE},
		{Name: "Tag", Type: accessfile.Binary, Size: 16},
	}, Rows: [][]any{
		{"FERN-1", "Boston fern", "12.5000", 1.25, 0.1, 40, 1, "3f2504e0-4f89-11d3-9a0c-0305e82c3301", Story, []byte{0x15, 0x1c, 1, 2, 3}, []byte{1, 2}},
		{"CACTUS-2", "Barrel cactus", "7.0100", 0.4, 2.5, -1, 255, nil, "Prickly.", bytes.Repeat([]byte{7}, 9000), nil},
		{"MOSS-3", "Sheet moss", "922337203685477.5807", nil, nil, nil, nil, nil, "", nil, nil},
	}}
	orders := Table{Name: "Orders", Indexes: []accessfile.Index{key(0), index("CustomerID", false, 1)}, Columns: []Column{
		{Name: "OrderID", Type: long, Auto: true},
		{Name: "CustomerID", Type: long, Props: map[string]any{"Required": true}},
		{Name: "SKU", Type: text, Size: 12},
		{Name: "Quantity", Type: long, Props: map[string]any{"DefaultValue": "1"}},
		{Name: "Placed", Type: accessfile.DateTime},
	}, Rows: [][]any{
		{1, 1, "FERN-1", 2, "2024-02-29 13:45:10"},
		{2, 1, "CACTUS-2", 1, "2024-03-01"},
		{4, 3, "FERN-1", 12, nil},
	}}
	if version > accessfile.Access97 {
		products.Columns = append(products.Columns, Column{Name: "Duty", Type: accessfile.Decimal, Precision: 28, Scale: 6})
		for i, v := range []any{"0.125000", "-12345678901234567890.123456", nil} {
			products.Rows[i] = append(products.Rows[i], v)
		}
		customers.Rows = append(customers.Rows, []any{4, "山田 花子", "hanako@example.com", false, nil, nil, nil})
	}
	if version >= accessfile.Access2010 {
		products.Columns = append(products.Columns, Column{Name: "Gross", Type: accessfile.Double, Calculated: true, Props: map[string]any{"ResultType": int(accessfile.Double), "Expression": "[Weight]*1.1"}})
		for i, v := range []any{1.375, 0.44, nil} {
			products.Rows[i] = append(products.Rows[i], v)
		}
	}
	if version >= accessfile.Access2007 {
		products.Columns = append(products.Columns,
			Column{Name: "Files", Type: accessfile.Complex, Auto: true, Role: accessfile.Attachments},
			Column{Name: "Colors", Type: accessfile.Complex, Auto: true, Role: accessfile.Values, Of: text},
			Column{Name: "VersionHistory_F5F8918F-0A3F-4DA9-AE71-184EE5012880", Type: accessfile.Complex, Auto: true, Role: accessfile.History})
		for i, v := range [][]any{
			{[]File{{Name: "fern.png", Kind: "png", Data: Photo}, {Name: "care.txt", Kind: "txt", Data: Note, Packed: true}}, []any{"green", "silver"}, []Past{{"New", "2020-01-01 10:00:00"}, {"Sells well", "2021-06-01"}}},
			{[]File{{Name: "empty.txt", Kind: "txt", Data: []byte{}}}, []any{"green"}, nil},
			{nil, nil, nil},
		} {
			products.Rows[i] = append(products.Rows[i], v...)
		}
	}
	if version >= accessfile.Access2016 {
		orders.Columns = append(orders.Columns, Column{Name: "Tracking", Type: accessfile.BigInteger})
		for i, v := range []any{9007199254740993, -1, nil} {
			orders.Rows[i] = append(orders.Rows[i], v)
		}
	}
	if version >= accessfile.Access2019 {
		orders.Columns = append(orders.Columns, Column{Name: "Shipped", Type: accessfile.DateTimeExtended})
		for i, v := range []any{"2024-03-02 07:08:09.1234567", "0001-01-01 00:00:00", nil} {
			orders.Rows[i] = append(orders.Rows[i], v)
		}
	}
	db.Tables = []Table{customers, products, orders, {Name: "Empty", Columns: []Column{{Name: "ID", Type: long}}}, {Name: "Old prices", Hidden: true, Columns: []Column{{Name: "SKU", Type: text}, {Name: "Price", Type: accessfile.Currency}}, Rows: [][]any{{"FERN-1", "9.9900"}}}}
	db.Relationships = []accessfile.Relationship{
		{Name: "CustomersOrders", From: "Customers", To: "Orders", FromColumns: []string{"CustomerID"}, ToColumns: []string{"CustomerID"}, Enforced: true, CascadeDelete: true},
		{Name: "ProductsOrders", From: "Products", To: "Orders", FromColumns: []string{"SKU"}, ToColumns: []string{"SKU"}},
	}
	db.Queries = []Query{Select("Order list", "Orders", "OrderID", "Placed"), Select("~sq_fMain", "Orders", "OrderID")}
	db.Linked = []accessfile.Linked{
		{Name: "Invoices", Table: "dbo.Invoices", Connect: "ODBC;DRIVER=SQL Server;SERVER=books;UID=reader;PWD=hunter2;DATABASE=books", ODBC: true},
		{Name: "Suppliers", Table: "Suppliers", File: `C:\Data\suppliers.mdb`},
	}
	return db
}
