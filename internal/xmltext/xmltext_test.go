package xmltext

import "testing"

// TestKeepBlank holds the same cases as the page's own.
func TestKeepBlank(t *testing.T) {
	for name, c := range map[string]struct{ text, want string }{
		"a space":                 {`<a> </a>`, `<a>&#32;</a>`},
		"a tab and line breaks":   {"<a><b x=\"1>2\" y='/'>\t\r\n\n</b></a>", `<a><b x="1>2" y='/'>&#9;&#10;&#10;</b></a>`},
		"one after another":       {`<a> </a><b> </b>`, `<a>&#32;</a><b>&#32;</b>`},
		"white space around tags": {"<a>\n  <b/>\n  <c>x </c>\n</a>", "<a>\n  <b/>\n  <c>x </c>\n</a>"},
		"an empty element":        {`<a><b/> </a>`, `<a><b/> </a>`},
		"in a comment":            {`<a><!--<b> </b>--><b> </b></a>`, `<a><!--<b> </b>--><b>&#32;</b></a>`},
		"in CDATA":                {`<a><![CDATA[<b> </b>]]></a>`, `<a><![CDATA[<b> </b>]]></a>`},
		"in an instruction":       {`<?p <b> </b>?><b>x</b>`, `<?p <b> </b>?><b>x</b>`},
		"no XML":                  {`1 < 2 > </`, `1 < 2 > </`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := KeepBlank(c.text); got != c.want {
				t.Errorf("%q is %q, and not %q", c.text, got, c.want)
			}
		})
	}
}
