package bookfile

import "testing"

func TestShow(t *testing.T) {
	for _, c := range []struct {
		code   string
		number float64
		want   string
	}{
		{"0", 2.5, "3"}, {"0", 0, "0"}, {"0.00", 1.005, "1.01"}, {"0.00", -1.5, "-1.50"},
		{"#,##0", 1234567.5, "1,234,568"}, {"#,##0.00", 999.995, "1,000.00"}, {"#,##0", 0, "0"}, {"#", 0, ""},
		{"0%", 0.05, "5%"}, {"0.00%", 0.12345, "12.35%"}, {"0%", 0.285, "29%"},
		{"0.00E+00", 12345, "1.23E+04"}, {"0.00E+00", 0.00099999, "1.00E-03"}, {"##0.0E+0", 12345, "12.3E+3"}, {"0.00E+00", 0, "0.00E+00"},
		{"# ?/?", 1.5, "1 1/2"}, {"# ?/?", 0.25, "1/4"}, {"# ?/?", 3, "3"}, {"# ??/??", 3.0625, "3 1/16"}, {"# ?/8", 1.25, "1 2/8"}, {"?/?", 1.5, "3/2"},
		{"#,##0_);(#,##0)", -1234, "(1,234)"}, {"#,##0_);(#,##0)", 1234, "1,234"},
		{`_($* #,##0.00_);_($* (#,##0.00);_($* "-"??_);_(@_)`, 1234.5, "$ 1,234.50"}, {`_($* #,##0.00_);_($* (#,##0.00);_($* "-"??_);_(@_)`, 0, "$ -"},
		{`"$"#,##0.00`, -1234.5, "-$1,234.50"}, {`[$€-407]\ #,##0.00`, 12.5, "€ 12.50"}, {`#,##0.00\ [$kr-41D]`, 12.5, "12.50 kr"},
		{`[Red]0.0;[Blue]-0.0`, -2.25, "-2.3"}, {`0.0,,"M"`, 12_345_678, "12.3M"}, {"0,", 1500, "2"},
		{"000-00-0000", 123456789, "123-45-6789"}, {"(000) 000-0000", 5551234567, "(555) 123-4567"}, {"00000", 1234, "01234"},
		{`[<1]0.00;[>=1000]#,##0;0`, 0.5, "0.50"}, {`[<1]0.00;[>=1000]#,##0;0`, 5000, "5,000"}, {`[<1]0.00;[>=1000]#,##0;0`, 7, "7"},
		{`[=1]"yes";[=0]"no";0`, 1, "yes"}, {`[=1]"yes";[=0]"no";0`, 0, "no"}, {`0;0;"zero"`, 0, "zero"},
		{`General" kg"`, 12.5, "12.5 kg"}, {`General" kg"`, 1200, "1200 kg"}, {`General" kg"`, 0, "0 kg"}, {`General" kg"`, 1.0 / 3, "0.333333333 kg"},
		{"0.0##", 1.5, "1.5"}, {"0.???", 1.5, "1.5"},
		{"m/d/yyyy", 45352, "3/1/2024"}, {"d-mmm-yy", 45352, "1-Mar-24"}, {"dddd, mmmm dd, yyyy", 45352, "Friday, March 01, 2024"}, {"mmmmm", 45352, "M"},
		{"[$-F800]dddd, mmmm dd, yyyy", 45352, "Friday, March 01, 2024"}, {"[$-409]mmm-yy", 45352, "Mar-24"},
		{"h:mm AM/PM", 0.5, "12:00 PM"}, {"h:mm AM/PM", 45352.0, "12:00 AM"}, {"h:mm a/p", 0.75, "6:00 P"}, {"h:mm", 0.999999, "23:59"},
		{"h:mm:ss", 0.9999999, "0:00:00"}, {"mm:ss.0", 0.0001, "00:08.6"}, {"[h]:mm:ss", 1.5, "36:00:00"}, {"[mm]:ss", 0.1, "144:00"}, {"[h]:mm", 2958465.5, "71003172:00"},
		{"yyyy-mm-dd hh:mm", 45352.604166666664, "2024-03-01 14:30"}, {"d/m/yyyy", 60, "29/2/1900"}, {"dddd", 1, "Sunday"},
	} {
		if got, ok := show(c.code, c.number, false); !ok || got != c.want {
			t.Errorf("%v as %s is %q, %v, not %q", c.number, c.code, got, ok, c.want)
		}
	}
	if got, ok := show("m/d/yyyy", 0, true); !ok || got != "1/1/1904" {
		t.Errorf("the first day of 1904 is %q", got)
	}
	// A day after the last that Excel has, once it is rounded.
	for _, code := range []string{"yyyy-mm-dd hh:mm:ss", "s", "[ss]", "[m]:ss"} {
		if got, ok := show(code, 2958465+86_399_997.0/86_400_000, false); ok {
			t.Errorf("%s is shown as %q", code, got)
		}
	}
	// What is not known to be as Excel shows it is not shown.
	for _, code := range []string{"# ?/?", "0.00", "0"} {
		if got, ok := show(code, -0.0003, false); ok {
			t.Errorf("%s is shown as %q", code, got)
		}
	}
	for _, code := range []string{"[$-407]mmmm", "[$-1070000]d/mm/yyyy", "ggge", "0/0/0", "[<0]0", `"open`, "yyyy 0"} {
		if got, ok := show(code, 45352, false); ok {
			t.Errorf("%s is shown as %q", code, got)
		}
	}
}

func FuzzShow(f *testing.F) {
	for _, code := range builtinNumbers {
		f.Add(code, 1234.5)
	}
	for _, code := range builtin {
		f.Add(code, 45352.6)
	}
	f.Fuzz(func(t *testing.T, code string, n float64) {
		if len(code) <= longestCode {
			show(code, n, false)
			show(code, -n, true)
		}
	})
}
