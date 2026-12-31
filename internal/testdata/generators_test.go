package testdata

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// golden are the first rows of a generator of version 1, under one seed. A seed gives a customer the same rows in every
// release: a change to one of these needs a new version of its generator, and the old one kept.
var goldens = map[string][]string{
	"fixed":         {"7", "7", "7"},
	"list":          {"gold", "silver", "gold"},
	"number":        {"22.88", "90.37", "39.25"},
	"price":         {"2.25", "73.00", "6.25"},
	"sequence":      {"8.00", "9.00", "10.00"},
	"position":      {"9", "10", "11"},
	"boolean":       {"true", "false", "true"},
	"date":          {"2024-12-08", "2026-04-20", "2025-04-08"},
	"moment":        {"2024-12-08 13:29:37", "2026-04-20 21:46:33", "2025-04-08 11:47:27"},
	"time":          {"05:18:15", "21:39:57", "09:16:28"},
	"later":         {"2025-10-26", "2026-03-21", "2025-02-17"},
	"pattern":       {"FYX-5720", "XWC-3783", "KZE-3464"},
	"words":         {"The refund does not match the second approval.", "The first batch needs the wrong size for the third time. The", "The office was changed after the wrong size."},
	"title":         {"device modern", "timely storm", "grain center"},
	"column":        {"2020-02-02", "2020-02-02", "2020-02-02"},
	"uuid":          {"5cef75fa-964d-4686-b51b-dd1d161714cf", "0f38c887-3ac2-4ed7-8261-3cdd0a4931c0", "654ca6a0-dc01-4124-bf1a-bfce65b5e203"},
	"json":          {"{\"id\": 2, \"name\": \"device\", \"tags\": [\"velvet\", \"thunder\"], \"", "{\"id\": 3, \"name\": \"timely\", \"tags\": [\"system\", \"bright\"], \"a", "{\"id\": 4, \"name\": \"grain\", \"tags\": [\"winter\", \"crystal\"], \"a"},
	"bytes":         {"\\x5cef75fa964d1686389476abfa9b77e8", "\\x0f38c8873ac26ed7e71a5cc15a48ea6d", "\\x654ca6a0dc01112462ee0f2b65fcc893"},
	"latitude":      {"37.51", "55.98", "40.40"},
	"longitude":     {"-77.45", "-3.15", "-3.71"},
	"first_name":    {"Dina", "Stella", "Heidi"},
	"last_name":     {"Davies", "Vargas", "Hoffman"},
	"full_name":     {"Dina Weber", "Stella Tanaka", "Heidi Young"},
	"email":         {"dina.weber@example.net", "stella.tanaka@example.com", "heidi.young@example.com"},
	"username":      {"dina.weber", "stella.tanaka", "heidi.young"},
	"phone":         {"317-555-0157", "808-555-0103", "410-555-0134"},
	"job_title":     {"Database Administrator", "Teacher", "Financial Controller"},
	"password_hash": {"$2b$12$M62huOAbE7oQ18CBq42Fma.kpOutilHVbfWBGPqac9SHAtWKKqLX8", "$2b$12$31DVt3Uwwl51KnejFMV/D2OM8ch5ac48GG/D8Vq/aNxmSACWTAXF/", "$2b$12$W9JVZoYxxep6EeHQMe96hgKdKu8yFLi4XDn/5zEeGgvNwP2RsDThT"},
	"company":       {"Crescentside Freight", "Tidalyard Systems", "Forgeyard Energy"},
	"department":    {"Facilities", "Training", "Information Technology"},
	"address":       {"221 School Lane", "902 Summit Street", "387 Beech Drive"},
	"address_unit":  {"Apt 36", "Floor 25", "Suite 22"},
	"city":          {"Richmond", "Edinburgh", "Madrid"},
	"region":        {"Virginia", "Scotland", "Madrid"},
	"region_code":   {"VA", "SCT", "MD"},
	"postal_code":   {"23209", "EH9 8AC", "28029"},
	"country":       {"United States", "United Kingdom", "Spain"},
	"country_code":  {"US", "GB", "ES"},
	"country_code3": {"USA", "GBR", "ESP"},
	"time_zone":     {"America/New_York", "Europe/London", "Europe/Madrid"},
	"language":      {"en", "en", "es"},
	"locale":        {"en-GB", "sv-SE", "es-MX"},
	"currency":      {"USD", "GBP", "EUR"},
	"product":       {"Foldable Blender", "Vintage Toolbox", "Magnetic Hammer"},
	"category":      {"Camping", "Tools", "Games"},
	"sku":           {"FYX-57204", "XWC-37837", "KZE-34648"},
	"color":         {"crimson", "turquoise", "ivory"},
	"size":          {"S", "XXL", "M"},
	"url":           {"https://example.com/press/early", "https://example.net/products/index", "https://example.org/cart/clay"},
	"domain":        {"app-xotg.example.com", "files-wcjt.example.net", "mail-zejl.example.org"},
	"ipv4":          {"198.19.157.11", "198.19.48.86", "198.19.46.85"},
	"ipv6":          {"2001:db8:4fe8:c407:2fa4:ef10:bee1:a709", "2001:db8:ed15:ce5c:c9ed:3a89:2350:2e43", "2001:db8:6f25:7a6c:d8af:2824:48ff:9837"},
	"mac":           {"02:00:5e:3f:e8:c4", "02:00:5e:ed:15:be", "02:00:5e:6f:25:6a"},
	"user_agent":    {"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/", "curl/8.8.0", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, l"},
	"slug":          {"device-modern", "timely-storm", "grain-center"},
	"file_name":     {"device-modern.jpg", "timely-storm.txt", "grain-center.pdf"},
	"mime_type":     {"application/zip", "text/plain", "image/gif"},
	"token":         {"5cef75fa964d1686389476abfa9b77e8", "0f38c8873ac26ed7e71a5cc15a48ea6d", "654ca6a0dc01112462ee0f2b65fcc893"},
	"card_number":   {"4012888888881881", "36227206271667", "2223003122003222"},
	"card_brand":    {"Mastercard", "JCB", "American Express"},
	"ssn":           {"666-98-5721", "666-80-3784", "666-91-3464"},
	"code":          {"FY857204", "XW037837", "KZ134648"},
}

// one is a table with a column for a generator, of a type it suits.
var suits = map[Kind]string{
	KindText: "TEXT", KindNumber: "DECIMAL(12,2)", KindBoolean: "BOOLEAN", KindDate: "DATE", KindTime: "TIME", KindMoment: "DATETIME", KindUUID: "UUID", KindJSON: "JSON", KindBytes: "BLOB",
}

func settingsOf(info Info) Generator {
	g := Generator{ID: info.ID}
	switch info.Settings {
	case SettingsValue:
		g.Value = "7"
	case SettingsChoices:
		g.Choices = []Choice{{Value: "gold", Weight: 5}, {Value: "silver"}}
	case SettingsNumbers:
		g.From, g.To = "1", "99.99"
	case SettingsPattern:
		g.Pattern = "[A-Z]{3}-[0-9]{4}"
	case SettingsWords:
		g.MinWords, g.MaxWords = 6, 12
	case SettingsColumn:
		g.Table, g.Column = "t", "other"
	}
	if info.ID == genLater {
		g.Follows = []string{"other"}
	}
	return g
}

func TestGenerators(t *testing.T) {
	for _, info := range Generators {
		if info.ID == genDefault || info.ID == genNull || info.ID == genKey || info.ID == genOwn {
			continue
		}
		kind := info.Kinds[0]
		if info.ID == genList {
			kind = KindText
		}
		db := lite(t, "CREATE TABLE t (id INTEGER PRIMARY KEY, other DATE NOT NULL, value "+suits[kind]+" NOT NULL)", "INSERT INTO t VALUES (1, '2020-02-02', '7')")
		g := settingsOf(info)
		r := recipe(1000, "t")
		r.Tables[0].Columns = []ColumnSpec{{Column: "value", Generator: &g}}
		p := planOf(t, facts(t, db), r)
		if problems := p.Problems(); len(problems) > 0 {
			t.Errorf("%s: %q", info.ID, problems)
			continue
		}
		var samples []string
		for _, row := range p.Tables[0].Samples[:3] {
			samples = append(samples, fmt.Sprintf("%.60s", row[2]))
		}
		line := fmt.Sprintf("%s %d %q", info.ID, info.Version, samples)
		if want := goldens[info.ID]; !slices.Equal(want, samples) {
			t.Errorf("%s", strings.Replace(line, " 1 [", ": {", 1))
		}
	}
}

func TestShuffle(t *testing.T) {
	for _, n := range []uint64{1, 2, 3, 10, 63, 64, 65, 1000, 4097} {
		s := shuffleOf(streamOf("seed"), n)
		seen := make([]bool, n)
		for i := range n {
			at := s.at(i)
			if at >= n || seen[at] {
				t.Fatalf("%d of %d comes to %d", i, n, at)
			}
			seen[at] = true
		}
	}
	c := counterOf(streamOf("seed"))
	seen := map[uint64]bool{}
	for i := range uint64(20_000) {
		n := c.at(i)
		if seen[n] || digits(n) > max(digits(i), 3) {
			t.Fatalf("%d comes to %d", i, n)
		}
		seen[n] = true
	}
}

func TestPattern(t *testing.T) {
	for name, test := range map[string]struct {
		pattern string
		size    uint64
		longest int
	}{
		"letters and digits": {"[A-Z]{3}-[0-9]{4}", 26 * 26 * 26 * 10_000, 8},
		"either":             {"(cat|dog|bird)s?", 6, 5},
		"anchored":           {"^ab*$", 9, 9},
		"any":                {"..", 95 * 95, 2},
		"nested":             {"(a[01]|b){1,2}", 3 + 9, 4},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := readPattern(test.pattern)
			if err != nil {
				t.Fatal(err)
			}
			if p.size != test.size || p.longest != test.longest {
				t.Errorf("it writes %d texts of up to %d characters", p.size, p.longest)
			}
			whole := regexp.MustCompile("^(?:" + test.pattern + ")$")
			seen := map[string]bool{}
			for k := range min(p.size, 5000) {
				text := string(p.write(nil, k))
				if !whole.MatchString(text) || seen[text] {
					t.Fatalf("number %d is %q", k, text)
				}
				seen[text] = true
			}
		})
	}
	for _, bad := range []string{"(", "[z-a]", `\pZ{4}\x00`, strings.Repeat("a", 2000), "((a{100}){100}){100}"} {
		if _, err := readPattern(bad); err == nil {
			t.Errorf("%.20q is read", bad)
		}
	}
}

// TestSafe holds what must never be a person's to what is kept for fiction, documents, and tests.
func TestSafe(t *testing.T) {
	for id, safe := range map[string]string{
		genEmail:      `^[a-z0-9.-]+@(.+\.)?example\.(com|org|net)$`,
		"phone":       `^[2-9][0-9]{2}-555-01[0-9]{2}$`,
		"ssn":         `^666-`,
		"ipv4":        `^(192\.0\.2|198\.51\.100|203\.0\.113|198\.1[89]\.[0-9]+)\.[0-9]+$`,
		"ipv6":        `^2001:db8:`,
		"url":         `^https://([a-z]+\.)?example\.(com|org|net)/`,
		"domain":      `\.example\.(com|org|net)$`,
		"card_number": `^[0-9]{13,19}$`,
	} {
		db := lite(t, "CREATE TABLE t (id INTEGER PRIMARY KEY, value TEXT NOT NULL)")
		r := recipe(2000, "t")
		r.Tables[0].Columns = []ColumnSpec{{Column: "value", Generator: &Generator{ID: id}}}
		p := planOf(t, facts(t, db), r)
		want := regexp.MustCompile(safe)
		for row := range uint64(2000) {
			if v, _ := p.Tables[0].Columns[1].value(nil, row); !want.Match(v) {
				t.Errorf("%s gives %q", id, v)
				break
			}
		}
	}
	for _, c := range cards {
		sum := 0
		for i, r := range c.number {
			n := int(r - '0')
			if (len(c.number)-i)%2 == 0 {
				if n *= 2; n > 9 {
					n -= 9
				}
			}
			sum += n
		}
		if sum%10 != 0 {
			t.Errorf("%s is no card number", c.number)
		}
	}
}

func TestJSONOf(t *testing.T) {
	for check, want := range map[string]string{
		"json_valid(`doc`)":   "doc",
		`json_valid("doc")`:   "doc",
		"(isjson([doc])>(0))": "doc",
		"ISJSON(doc) = 1":     "doc",
		`"DOC" IS JSON`:       "DOC",
		"doc IS NOT NULL":     "",
		"json_valid(a) or b":  "",
	} {
		if got := jsonOf(check); got != want {
			t.Errorf("%s is of %q", check, got)
		}
	}
}
