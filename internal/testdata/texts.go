package testdata

import (
	"slices"
	"strconv"
	"strings"
)

// textOrder are the generators of text with nothing to set, as a list of them has them.
var textOrder = []string{
	"first_name", "last_name", genFullName, genEmail, genUsername, "phone", "job_title", genPassword,
	"company", "department",
	"address", "address_unit", "city", "region", "region_code", "postal_code", "country", "country_code", "country_code3",
	"time_zone", "language", "locale", "currency",
	"product", "category", "sku", "color", "size",
	"url", "domain", "ipv4", "ipv6", "mac", "user_agent", "slug", "file_name", "mime_type", "token",
	"card_number", "card_brand", "ssn", "code",
}

var textLabels = map[string]string{
	"first_name": "First name", "last_name": "Last name", genFullName: "Full name", genEmail: "Email", genUsername: "Username",
	"phone": "Telephone number", "job_title": "Job title", genPassword: "Password hash", "company": "Company", "department": "Department",
	"address": "Street address", "address_unit": "Apartment or suite", "city": "City", "region": "State or region", "region_code": "State or region code",
	"postal_code": "Postal code", "country": "Country", "country_code": "Country code", "country_code3": "Country code of 3 letters",
	"time_zone": "Time zone", "language": "Language code", "locale": "Locale", "currency": "Currency code",
	"product": "Product", "category": "Category", "sku": "Stock number", "color": "Color", "size": "Clothing size",
	"url": "Web address", "domain": "Domain", "ipv4": "IP address", "ipv6": "IPv6 address", "mac": "MAC address", "user_agent": "User agent",
	"slug": "Slug", "file_name": "File name", "mime_type": "Media type", "token": "Random hexadecimal", "card_number": "Card number for tests",
	"card_brand": "Card network", "ssn": "Social security number, never issued", "code": "Letters",
}

// phrases are texts of one word from each list, with what joins them.
type phraseSet struct {
	parts [][]string
	joint string
	lower bool
}

func (p phraseSet) size() uint64 {
	n := uint64(1)
	for _, list := range p.parts {
		n = times(n, uint64(len(list)))
	}
	return n
}

func (p phraseSet) longest() int {
	n := 0
	for i, list := range p.parts {
		if i > 0 {
			n += len(p.joint)
		}
		most := 0
		for _, word := range list {
			most = max(most, len(word))
		}
		n += most
	}
	return n
}

func (p phraseSet) nth(buf []byte, k uint64) []byte {
	start := len(buf)
	var small [4]uint64
	at := small[:0]
	for i := len(p.parts) - 1; i >= 0; i-- {
		n := uint64(len(p.parts[i]))
		at = append(at, k%n)
		k /= n
	}
	for i, list := range p.parts {
		if i > 0 {
			buf = append(buf, p.joint...)
		}
		buf = append(buf, list[at[len(p.parts)-1-i]]...)
	}
	if p.lower {
		lowerASCII(buf[start:])
	}
	return buf
}

func lowerASCII(text []byte) {
	for i, c := range text {
		if c >= 'A' && c <= 'Z' {
			text[i] = c + 'a' - 'A'
		}
	}
}

// within is p with only what fits, first without its first lists, then without its long words; false where nothing
// does.
func (p phraseSet) within(least, most int) (phraseSet, bool) {
	fits := func(p phraseSet) bool { return most == 0 || p.longest() <= most }
	for len(p.parts) > 1 && !fits(p) {
		p.parts = p.parts[1:]
	}
	if len(p.parts) == 1 && (!fits(p) || least > 0) {
		var kept []string
		for _, word := range p.parts[0] {
			if len(word) >= least && (most == 0 || len(word) <= most) {
				kept = append(kept, word)
			}
		}
		p.parts = [][]string{kept}
		return p, len(kept) > 0
	}
	return p, true
}

func distinct(values []string) []string {
	seen := map[string]bool{}
	return slices.DeleteFunc(slices.Clone(values), func(v string) bool {
		again := seen[v]
		seen[v] = true
		return again
	})
}

// phraseOf is a generator whose values are its lists' alone.
func phraseOf(id string) (phraseSet, bool) {
	one := func(list []string) (phraseSet, bool) { return phraseSet{parts: [][]string{list}}, true }
	of := func(field func(p place) string) (phraseSet, bool) {
		out := make([]string, len(places))
		for i, p := range places {
			out[i] = field(p)
		}
		return one(distinct(out))
	}
	switch id {
	case "first_name":
		return one(firstNames)
	case "last_name":
		return one(lastNames)
	case "job_title":
		return one(jobTitles)
	case "department":
		return one(departments)
	case "company":
		joined := make([]string, 0, len(companyFirst)*len(companySecond)/4)
		for i, first := range companyFirst {
			for j := i % 4; j < len(companySecond); j += 4 {
				if !strings.EqualFold(first, companySecond[j]) {
					joined = append(joined, first+companySecond[j])
				}
			}
		}
		return phraseSet{parts: [][]string{joined, companyLast}, joint: " "}, true
	case "product":
		return phraseSet{parts: [][]string{productFirst, productSecond}, joint: " "}, true
	case "category":
		return one(categories)
	case "color":
		return one(colors)
	case "size":
		return one(sizes)
	case "user_agent":
		return one(userAgents)
	case "mime_type":
		return one(mimeTypes)
	case "locale":
		return one(locales)
	case "address_unit":
		numbers := make([]string, 40)
		for i := range numbers {
			numbers[i] = strconv.Itoa(i + 1)
		}
		return phraseSet{parts: [][]string{distinct(streetUnits), numbers}, joint: " "}, true
	case "slug":
		return phraseSet{parts: [][]string{plainWords, plainWords}, joint: "-"}, true
	case genTitle:
		return phraseSet{parts: [][]string{plainWords, plainWords}, joint: " "}, true
	case "card_number", "card_brand":
		out := make([]string, len(cards))
		for i, c := range cards {
			if out[i] = c.number; id == "card_brand" {
				out[i] = c.brand
			}
		}
		return one(distinct(out))
	case "city":
		return of(func(p place) string { return p.city })
	case "region":
		return of(func(p place) string { return p.region })
	case "region_code":
		return of(func(p place) string { return p.regionCode })
	case "country":
		return of(func(p place) string { return p.country })
	case "country_code":
		return of(func(p place) string { return p.code })
	case "country_code3":
		return of(func(p place) string { return p.code3 })
	case "time_zone":
		return of(func(p place) string { return p.zone })
	case "language":
		return of(func(p place) string { return p.language })
	case "currency":
		return of(func(p place) string { return p.currency })
	}
	return phraseSet{}, false
}

// placed is a part of the place a row's columns share, so its city is in its country.
var placed = map[string]func(buf []byte, p *place, postal *pattern, d *draws) []byte{
	"city":          func(buf []byte, p *place, _ *pattern, _ *draws) []byte { return append(buf, p.city...) },
	"region":        func(buf []byte, p *place, _ *pattern, _ *draws) []byte { return append(buf, p.region...) },
	"region_code":   func(buf []byte, p *place, _ *pattern, _ *draws) []byte { return append(buf, p.regionCode...) },
	"country":       func(buf []byte, p *place, _ *pattern, _ *draws) []byte { return append(buf, p.country...) },
	"country_code":  func(buf []byte, p *place, _ *pattern, _ *draws) []byte { return append(buf, p.code...) },
	"country_code3": func(buf []byte, p *place, _ *pattern, _ *draws) []byte { return append(buf, p.code3...) },
	"time_zone":     func(buf []byte, p *place, _ *pattern, _ *draws) []byte { return append(buf, p.zone...) },
	"language":      func(buf []byte, p *place, _ *pattern, _ *draws) []byte { return append(buf, p.language...) },
	"currency":      func(buf []byte, p *place, _ *pattern, _ *draws) []byte { return append(buf, p.currency...) },
	"postal_code": func(buf []byte, _ *place, postal *pattern, d *draws) []byte {
		return postal.draw(buf, d)
	},
}

var postals = func() []pattern {
	out := make([]pattern, len(places))
	for i, p := range places {
		read, err := readPattern(p.postal)
		if err != nil {
			panic(p.postal + ": " + err.Error())
		}
		out[i] = read
	}
	return out
}()

// patterns are the generators a regular expression writes. The addresses are those the internet's standards keep for
// documents and for measurements, the telephone numbers those North America keeps for fiction, and the social security
// numbers of an area that is never issued.
var patterns = map[string]string{
	"phone":       `(` + strings.Join(areaCodes, "|") + `)-555-01[0-9]{2}`,
	"ssn":         `666-(0[1-9]|[1-9][0-9])-[0-9]{3}[1-9]`,
	"sku":         `[A-Z]{3}-[0-9]{5}`,
	"ipv4":        `(192\.0\.2|198\.51\.100|203\.0\.113)\.([1-9]|[1-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-4])|198\.1[89]\.([1-9]|[1-9][0-9]|1[0-9]{2})\.([1-9]|[1-9][0-9]|1[0-9]{2})`,
	"ipv6":        `2001:db8(:[1-9a-f][0-9a-f]{3}){6}`,
	"mac":         `02:00:5e(:[0-9a-f]{2}){3}`,
	"postal_code": `[0-9]{5}`,
	"domain":      `(www|api|app|mail|shop|docs|blog|files)-[a-z]{4}\.example\.(com|org|net)`,
}
