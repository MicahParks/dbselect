package mysql

import "testing"

func TestFloatText(t *testing.T) {
	for name, tt := range map[string]struct {
		value    float64
		decimals int
		bits     int
		want     string
	}{
		"whole":             {1500, -1, 64, "1500"},
		"a million":         {1e6, -1, 64, "1000000"},
		"a fraction":        {0.1, -1, 64, "0.1"},
		"small":             {0.00001, -1, 64, "0.00001"},
		"fourteen zeros":    {1e14, -1, 64, "100000000000000"},
		"fifteen":           {1e15, -1, 64, "1e15"},
		"large":             {-1.25e300, -1, 64, "-1.25e300"},
		"tiny":              {1.5e-20, -1, 64, "1.5e-20"},
		"zero":              {0, -1, 64, "0"},
		"FLOAT":             {float64(float32(3.14159274)), -1, 32, "3.14159"},
		"FLOAT, whole":      {float64(float32(16777216)), -1, 32, "16777200"},
		"DOUBLE(7,2)":       {3.1, 2, 64, "3.10"},
		"DOUBLE(7,0), half": {2.6, 0, 64, "3"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := floatText(tt.value, tt.decimals, tt.bits); got != tt.want {
				t.Errorf("floatText = %q, want %q", got, tt.want)
			}
		})
	}
}
