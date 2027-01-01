package sqlserver

import "testing"

func TestSent(t *testing.T) {
	tests := map[string]struct {
		column columnType
		// want is what each text is sent as, "" where it is refused.
		want map[string]string
	}{
		"datetime": {columnType{name: "datetime"}, map[string]string{
			"2026-03-04 12:00:00":     "2026-03-04T12:00:00",
			"2026-03-04 12:00:00.123": "2026-03-04T12:00:00.123",
			"2026-03-04T12:00:00":     "2026-03-04T12:00:00",
			"2026-03-04":              "20260304",
			"2026-3-4":                "20260304",
			"2026/03/04 9:05":         "20260304 9:05",
			" 2026.03.04 12:00 PM ":   "20260304 12:00 PM",
			"20260304 12:00":          "20260304 12:00",
			"04/03/2026":              "04/03/2026",
			"4 March 2026":            "4 March 2026",
			"":                        "",
			"12:30":                   "",
			"9 pm":                    "",
		}},
		"smalldatetime": {columnType{name: "smalldatetime"}, map[string]string{"2026-03-04 12:00:00": "2026-03-04T12:00:00"}},
		"datetime2":     {columnType{name: "datetime2"}, map[string]string{"2026-03-04 12:00:00": "2026-03-04 12:00:00", " ": "", "12:30": ""}},
		"date":          {columnType{name: "date"}, map[string]string{"2026-03-04": "2026-03-04", "": ""}},
		"time":          {columnType{name: "time"}, map[string]string{"12:30": "12:30", "9 PM": "9 PM", "": "", "2026-03-04": ""}},
		"int":           {columnType{name: "int"}, map[string]string{"5": "5", "-5": "-5", "n/a": "n/a", "": "", "-": "", "+": "", " ": ""}},
		"float":         {columnType{name: "float"}, map[string]string{"1e5": "1e5", "": ""}},
		"bit":           {columnType{name: "bit"}, map[string]string{"1": "1", "0": "0", "True": "True", "2": "", "-1": "", "": ""}},
		"money": {columnType{name: "money"}, map[string]string{
			"1.5": "1.5", "$1,234.50": "$1,234.50", "1,234,567": "1,234,567", "-1,234.5": "-1,234.5",
			"1,5": "", "1,23": "", "1,234": "", "1,2,3": "", "1.234,50": "", "$": "", "": "",
		}},
		"uniqueidentifier": {columnType{name: "uniqueidentifier"}, map[string]string{
			"6f9619ff-8b86-d011-b42d-00c04fc964ff":   "6f9619ff-8b86-d011-b42d-00c04fc964ff",
			"{6F9619FF-8B86-D011-B42D-00C04FC964FF}": "{6F9619FF-8B86-D011-B42D-00C04FC964FF}",
			"6f9619ff-8b86-d011-b42d-00c04fc964ff00": "",
		}},
		"varchar, Latin":            {columnType{name: "varchar", codePage: 1252}, map[string]string{"café €5 \u0081": "café €5 \u0081", "Łódź": "", "日本": "", "👍": ""}},
		"varchar, Japanese":         {columnType{name: "varchar", codePage: 932}, map[string]string{"日本 abc": "日本 abc", "café": "", "한국": "", "👍": ""}},
		"varchar, UTF-8":            {columnType{name: "varchar", codePage: 65001}, nil},
		"varchar, blanks":           {columnType{name: "varchar", codePage: 1252, length: 4}, map[string]string{"café": "café", "caf ": "caf ", "café ": "", "long text": "long text"}},
		"varchar, Japanese blanks":  {columnType{name: "varchar", codePage: 932, length: 4}, map[string]string{"日ｶ ": "日ｶ ", "日本 ": ""}},
		"varchar, Taiwanese blanks": {columnType{name: "varchar", codePage: 950, length: 4}, map[string]string{"中a ": "中a ", "中文 ": ""}},
		"varchar, UTF-8 blanks":     {columnType{name: "varchar", codePage: 65001, length: 4}, map[string]string{"日 ": "日 ", "é a ": ""}},
		"nvarchar, blanks":          {columnType{name: "nvarchar", length: 6}, map[string]string{"👍 ": "👍 ", "👍  ": ""}},
		"char, blanks":              {columnType{name: "char", codePage: 1252, length: 2}, map[string]string{"ab  ": "ab  "}},
		"nvarchar":                  {columnType{name: "nvarchar"}, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			sent := sentTo(tt.column)
			if sent == nil {
				if tt.want != nil {
					t.Fatal("the text is sent as it is")
				}
				return
			}
			for text, want := range tt.want {
				got, err := sent(text)
				if err != nil && want != "" || err == nil && (want == "" || got != want) {
					t.Errorf("%q is sent as %q, %v, want %q", text, got, err, want)
				}
			}
		})
	}
}
