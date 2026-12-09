package sqldb

import "testing"

func TestCharAt(t *testing.T) {
	query := "SELECT 'é',\n  nope\nFROM t"
	tests := map[string]struct {
		line, column int
		want         uint32
	}{
		"the first character":           {line: 1, column: 1, want: 1},
		"past a character of two bytes": {line: 1, column: 11, want: 11},
		"on the second line":            {line: 2, column: 3, want: 15},
		"the end of the last line":      {line: 3, column: 7, want: 26},
		"no line":                       {line: 0, column: 3, want: 0},
		"no column":                     {line: 2, column: 0, want: 0},
		"a line the statement lacks":    {line: 4, column: 1, want: 0},
		"a column the line lacks":       {line: 2, column: 8, want: 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := charAt(query, tt.line, tt.column); got != tt.want {
				t.Errorf("charAt(%d, %d) = %d, want %d", tt.line, tt.column, got, tt.want)
			}
		})
	}
}
