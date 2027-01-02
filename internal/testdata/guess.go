package testdata

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// spelled is a name in lower case with a _ between its words: firstName, FirstName, and FIRST_NAME are first_name.
func spelled(name string) string {
	var out []rune
	runes := []rune(name)
	for i, r := range runes {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			if len(out) > 0 && out[len(out)-1] != '_' {
				out = append(out, '_')
			}
			continue
		case unicode.IsUpper(r) && i > 0 && len(out) > 0 && out[len(out)-1] != '_' &&
			(unicode.IsLower(runes[i-1]) || i+1 < len(runes) && unicode.IsLower(runes[i+1]) && unicode.IsUpper(runes[i-1])):
			out = append(out, '_')
		}
		out = append(out, unicode.ToLower(r))
	}
	return strings.Trim(string(out), "_")
}

// hint is what a column's name says of its values.
type hint struct {
	name *regexp.Regexp
	// table is what the table's name must say too, and most the longest text the column holds.
	table *regexp.Regexp
	most  int
	kinds []Kind
	make  Generator
	null  int
}

func like(pattern string) *regexp.Regexp { return regexp.MustCompile(pattern) }

func oneOfThese(values ...string) Generator {
	g := Generator{ID: genList}
	for _, v := range values {
		value, weight, _ := strings.Cut(v, ":")
		n, _ := strconv.ParseUint(weight, 10, 32)
		g.Choices = append(g.Choices, Choice{Value: value, Weight: uint32(max(n, 1))})
	}
	return g
}

func between(id, from, to string) Generator {
	return Generator{ID: id, From: from, To: to, Spread: SpreadEven}
}

func often(from, to string) Generator {
	return Generator{ID: genNumber, From: from, To: to, Spread: SpreadSkewed}
}

func worded(least, most uint32) Generator {
	return Generator{ID: genWords, MinWords: least, MaxWords: most}
}

func matching(pattern string) Generator { return Generator{ID: genPattern, Pattern: pattern} }

func only(id string) Generator { return Generator{ID: id} }

var (
	people    = like(`(^|_)(user|customer|employee|people|person|actor|author|contact|member|patient|student|teacher|staff|driver|subscriber|player|guest|profile|artist|lead|recipient|manager|agent|rep|visitor|buyer|passenger|instructor|doctor|nurse|worker|child|friend)s?(_|$)`)
	firms     = like(`(^|_)(compan(y|ies)|supplier|vendor|shipper|organi[sz]ation|org|client|account|tenant|publisher|brand|manufacturer|merchant|partner|employer|business|workspace|team|carrier|agency)(e?s)?(_|$)`)
	goods     = like(`(^|_)(product|item|good|part|sku|article|material|inventory|dish|variant)s?(_|$)`)
	groups    = like(`(^|_)(categor(y|ies)|genre|tag|topic|collection|group|segment|classification)s?(_|$)`)
	orders    = like(`(^|_)(order|shipment|delivery|deliveries|purchase|cart|checkout)s?(_|$)`)
	addresses = like(`(^|_)(address(es)?|location|store|warehouse|office|site|branch)(e?s)?(_|$)`)

	texts   = []Kind{KindText}
	numbers = []Kind{KindNumber}
	flags   = []Kind{KindBoolean, KindNumber}
	dates   = []Kind{KindDate, KindMoment}
	coords  = []Kind{KindNumber, KindText}
)

// hints are read in their order: the first that fits is the guess.
var hints = []hint{
	{name: like(`e_?mail`), kinds: texts, make: only(genEmail)},
	{name: like(`(^|_)ip(v4)?(_?addr(ess)?)?$|remote_addr`), kinds: texts, make: only("ipv4")},
	{name: like(`ipv6`), kinds: texts, make: only("ipv6")},
	{name: like(`(^|_)mac(_?addr(ess)?)?$`), kinds: texts, make: only("mac")},
	{name: like(`user_?agent`), kinds: texts, make: only("user_agent")},
	{name: like(`(first|given|fore)_?names?$|^f_?name$`), kinds: texts, make: only("first_name")},
	{name: like(`(last|family)_?name$|surname|^l_?name$`), kinds: texts, make: only("last_name")},
	{name: like(`middle_?name|middle_?initial`), kinds: texts, make: only("first_name"), null: 60},
	{name: like(`(user|login|nick|screen)_?name|^(login|handle|username|nick)$`), kinds: texts, make: only(genUsername)},
	{name: like(`passw|(^|_)pwd($|_)`), kinds: texts, make: only(genPassword)},
	{name: like(`compan(y|ies)|organi[sz]ation|employer`), kinds: texts, make: only("company")},
	{name: like(`(ship|sold|bill(ed)?|deliver(ed)?|contact|customer|employee|full|display|person|author|owner|driver|patient|teacher|student|recipient|cardholder|holder|manager|assignee|reviewer|reporter)_?(to_?)?name$|^(author|assignee|recipient|contact|reviewer|owner)$`), kinds: texts, make: only(genFullName)},
	{name: like(`(^|_)ext(ension)?$`), kinds: texts, make: matching(`[1-9][0-9]{2}`)},
	{name: like(`phone|mobile|(^|_)(cell|fax|tel)($|_)`), kinds: texts, make: only("phone")},
	{name: like(`^prefix$`), table: people, kinds: texts, make: oneOfThese("Mr.", "Ms.", "Mx.", "Dr.")},
	{name: like(`courtesy|salutation|honorific|^name_prefix$`), kinds: texts, make: oneOfThese("Mr.", "Ms.", "Mx.", "Dr.")},
	{name: like(`job|occupation|profession|contact_title|position_title|^role_title$`), kinds: texts, make: only("job_title")},
	{name: like(`^title$`), table: people, kinds: texts, make: only("job_title")},
	{name: like(`dep(artmen)?t(_?name)?$`), kinds: texts, make: only("department")},
	{name: like(`(address|addr|street|line)_?(line_?)?[23]$|(^|_)(apartment|apt|suite|unit_number|floor)$`), kinds: texts, make: only("address_unit"), null: 60},
	{name: like(`address|(^|_)(street|addr)(_|$)|(^|_)line_?1$`), kinds: texts, make: only("address")},
	{name: like(`(^|_)(city|town|locality|municipality)(_?name)?$`), kinds: texts, make: only("city")},
	{name: like(`(zip|post(al)?)_?(code)?$|postcode`), kinds: texts, make: only("postal_code")},
	{name: like(`country_?(code|iso)|(^|_)country$|nationality|iso_?(2|code)$`), most: 2, kinds: texts, make: only("country_code")},
	{name: like(`country_?(code|iso)|(^|_)country$|nationality|iso_?3$`), most: 3, kinds: texts, make: only("country_code3")},
	{name: like(`country_?code`), kinds: texts, make: only("country_code")},
	{name: like(`country(_?name)?$|nationality`), kinds: texts, make: only("country")},
	{name: like(`(^|_)(state|province|region|county)(_?code)?$`), table: like(`^addressed_`), most: 3, kinds: texts, make: only("region_code")},
	{name: like(`(state|province|region)_(code|abbr(eviation)?)$`), kinds: texts, make: only("region_code")},
	{name: like(`(^|_)(province|region|county|district)(_?(name|description))?$`), kinds: texts, make: only("region")},
	{name: like(`(^|_)state(_?name)?$`), table: like(`^addressed_`), kinds: texts, make: only("region")},
	{name: like(`territory(_?(name|description))?$`), kinds: texts, make: only("city")},
	{name: like(`(^|_)lat(itude)?$`), kinds: coords, make: only("latitude")},
	{name: like(`(^|_)(lon|lng|long|longitude)$`), kinds: coords, make: only("longitude")},
	{name: like(`time_?zone|(^|_)tz$`), kinds: texts, make: only("time_zone")},
	{name: like(`locale`), kinds: texts, make: only("locale")},
	{name: like(`(^|_)lang(uage)?(_?code)?$`), kinds: texts, make: only("language")},
	{name: like(`currency|(^|_)iso_4217$`), kinds: texts, make: only("currency")},
	{name: like(`mime|(content|media)_?type`), kinds: texts, make: only("mime_type")},
	{name: like(`file_?name|(^|_)(file|attachment|filename)$`), kinds: texts, make: only("file_name")},
	{name: like(`ur[il]$|website|home_?page|(^|_)(link|href|webhook|avatar|image|photo|picture|thumbnail|logo|icon)(_path)?$|_path$|^path$`), kinds: texts, make: only("url")},
	{name: like(`domain|host_?name|(^|_)host$|(^|_)server$`), kinds: texts, make: only("domain")},
	{name: like(`slug|permalink`), kinds: texts, make: only("slug")},
	{name: like(`colou?r`), kinds: texts, make: only("color")},
	{name: like(`(^|_)sku$|(product|item|part|stock)_?(code|number|no)$`), kinds: texts, make: only("sku")},
	{name: like(`(card|cc)_?(number|no|num)$|^credit_card$`), kinds: texts, make: only("card_number")},
	{name: like(`(card|cc)_?(type|brand|network)`), kinds: texts, make: only("card_brand")},
	{name: like(`last_?(4|four)`), kinds: texts, make: matching(`[0-9]{4}`)},
	{name: like(`(^|_)(cvv|cvc)$`), kinds: texts, make: matching(`[0-9]{3}`)},
	{name: like(`(^|_)ssn$|social_security`), kinds: texts, make: only("ssn")},
	{name: like(`(^|_)iban$`), kinds: texts, make: matching(`GB00TEST[0-9]{14}`)},
	{name: like(`token|secret|api_?key|(^|_)(hash|checksum|digest|signature|salt|nonce|fingerprint|etag)$|session_?(id|key)$|sha_?(1|256)|md5`), kinds: texts, make: only("token")},
	{name: like(`gender|(^|_)sex$`), most: 1, kinds: texts, make: oneOfThese("F:10", "M:10", "X:1")},
	{name: like(`gender|(^|_)sex$`), kinds: texts, make: oneOfThese("female:10", "male:10", "nonbinary:1")},
	{name: like(`(^|_)actor$|(created|updated|changed|modified|performed|uploaded)_by$`), kinds: texts, make: only(genUsername)},
	{name: like(`(^|_)(action|operation|event(_?(type|name))?)$`), kinds: texts, make: oneOfThese("created:4", "updated:6", "deleted:1")},
	{name: like(`status|(^|_)(state|stage)$`), table: orders, kinds: texts, make: oneOfThese("pending:3", "paid:2", "shipped:3", "delivered:10", "cancelled:1")},
	{name: like(`payment_?(method|type)|pay_?method`), kinds: texts, make: oneOfThese("card:6", "transfer:2", "cash:1")},
	{name: like(`status|(^|_)(state|stage)$`), kinds: texts, make: oneOfThese("active:8", "pending:2", "closed:1")},
	{name: like(`priority|severity|urgency`), kinds: texts, make: oneOfThese("low:3", "medium:4", "high:2")},
	{name: like(`(^|_)(plan|tier)(_?name)?$`), kinds: texts, make: oneOfThese("free:6", "team:3", "business:1")},
	{name: like(`(^|_)role(_?name)?$`), kinds: texts, make: oneOfThese("member:8", "editor:3", "admin:1")},
	{name: like(`(^|_)(level|log_level)$`), kinds: texts, make: oneOfThese("info:8", "warning:3", "error:1")},
	{name: like(`quantity_per_unit`), kinds: texts, make: matching(`(6|10|12|20|24|36|48) (boxes|bottles|jars|bags|cans|packs)`)},
	{name: like(`(^|_)size$`), kinds: texts, make: only("size")},
	{name: like(`(product|item)_?name$`), kinds: texts, make: only("product")},
	{name: like(`(categor(y|ies)|genre)(_?name)?$|(^|_)(type|kind)$`), kinds: texts, make: only("category")},
	{name: like(`description|summary|comment|(^|_)(notes?|remarks?|reason|details?|review|feedback|abstract|excerpt)$`), kinds: texts, make: worded(6, 20)},
	{name: like(`(^|_)(body|content|text|message|bio|biography|about|article|html|markdown|fulltext|payload|query|sql)$`), kinds: texts, make: worded(20, 60)},
	{name: like(`title|subject|headline|heading|caption|(^|_)label$`), kinds: texts, make: only(genTitle)},
	{name: like(`(^|_)name$|_name$`), table: people, kinds: texts, make: only(genFullName)},
	{name: like(`(^|_)name$|_name$`), table: firms, kinds: texts, make: only("company")},
	{name: like(`(^|_)name$|_name$`), table: goods, kinds: texts, make: only("product")},
	{name: like(`(^|_)name$|_name$`), table: groups, kinds: texts, make: only("category")},
	{name: like(`(^|_)name$`), table: like(`department`), kinds: texts, make: only("department")},
	{name: like(`(^|_)name$`), table: like(`countr(y|ies)`), kinds: texts, make: only("country")},
	{name: like(`(^|_)name$`), table: like(`cit(y|ies)|store|warehouse|location|office`), kinds: texts, make: only("city")},
	{name: like(`(^|_)name$`), table: like(`region|state|province`), kinds: texts, make: only("region")},
	{name: like(`(^|_)name$|_name$`), kinds: texts, make: only(genTitle)},
	{name: like(`(^|_)(uu|gu)id$`), kinds: texts, make: only(genUUID)},

	{name: like(`^(is|has|can|was|should|allow|enable)_|_flag$|^(active|enabled|deleted|archived|verified|published|discontinued|paid|visible|public|private|locked|featured|default|completed|done|activebool)$`), kinds: flags, make: only(genBoolean)},
	{name: like(`(^|_)(quantity|qty)$`), kinds: numbers, make: often("1", "10")},
	{name: like(`(price|amount|cost|total|value|fee|tax|freight|charge|balance|budget|revenue|salary|wage|credit|payment|duration)_?(in_)?(cents|minor|pence)$|_cents$`), kinds: numbers, make: often("100", "50000")},
	{name: like(`salary|wage|annual_income|compensation`), kinds: numbers, make: between(genNumber, "30000", "150000")},
	{name: like(`replacement_cost`), kinds: numbers, make: between(genPrice, "9.99", "29.99")},
	{name: like(`discount|(tax|vat|interest|commission|conversion|exchange)_?rate|ratio|probability|confidence|fraction|weighting`), kinds: numbers, make: between(genNumber, "0", "0.5")},
	{name: like(`percent|pct|progress|completion`), kinds: numbers, make: between(genNumber, "0", "100")},
	{name: like(`(^|_)(rental_rate|hourly_rate|daily_rate|rate|fee|tax|freight|shipping|postage|tip|surcharge)$`), kinds: numbers, make: between(genPrice, "0.99", "49.99")},
	{name: like(`price|(^|_)(cost|msrp|fare)$|unit_cost`), kinds: numbers, make: between(genPrice, "1", "499.99")},
	{name: like(`amount|total|subtotal|balance|budget|revenue|payment|credit|debit|charge|spend|(^|_)(value|sum|income|profit)$`), kinds: numbers, make: between(genPrice, "5", "1999.99")},
	{name: like(`rating|stars`), kinds: numbers, make: between(genNumber, "1", "5")},
	{name: like(`score|points|grade`), kinds: numbers, make: between(genNumber, "0", "100")},
	{name: like(`(^|_)age$`), kinds: numbers, make: between(genNumber, "18", "90")},
	{name: like(`(^|_)year$|_year$|^year_`), kinds: numbers, make: between(genNumber, "1990", "{year}")},
	{name: like(`(^|_)month$`), kinds: numbers, make: between(genNumber, "1", "12")},
	{name: like(`(^|_)day$|day_of_month`), kinds: numbers, make: between(genNumber, "1", "28")},
	{name: like(`(^|_)hour$`), kinds: numbers, make: between(genNumber, "0", "23")},
	{name: like(`(^|_)(length|duration|runtime|minutes)$`), kinds: numbers, make: between(genNumber, "10", "180")},
	{name: like(`(rental|trial|grace)_duration|_days$|(^|_)days$`), kinds: numbers, make: between(genNumber, "1", "30")},
	{name: like(`reorder_?level`), kinds: numbers, make: between(genNumber, "0", "30")},
	{name: like(`port$`), kinds: numbers, make: between(genNumber, "1024", "65535")},
	{name: like(`version|revision|attempts?|retries`), kinds: numbers, make: often("1", "10")},
	{name: like(`(^|_)(position|ordinal|rank|seq|sequence|sort_?order|line_?(no|num|number)|display_order)$`), kinds: numbers, make: between(genNumber, "1", "100")},
	{name: like(`stock|on_order|inventory|units|(^|_)(count|num|views|likes|visits|clicks|hits)($|_)|_count$`), kinds: numbers, make: often("0", "500")},
	{name: like(`size|bytes`), kinds: numbers, make: often("100", "5000000")},
	{name: like(`weight|height|width|depth`), kinds: numbers, make: between(genNumber, "1", "200")},

	{name: like(`birth|(^|_)dob$`), kinds: dates, make: Generator{ID: genDate, From: "{born}", To: "{grown}", Spread: SpreadEven}},
	{name: like(`hire|joined`), kinds: dates, make: Generator{ID: genDate, LastDays: 3650, Spread: SpreadEven}},
	{name: like(`deleted|cancell?ed|archived|revoked|banned|suspended|locked`), kinds: dates, make: only(genLater), null: 90},
	{name: like(`updated|modified|changed|last_|finish|(^|_)end(s|ed|ing)?($|_)|closed|completed|resolved|shipped|deliver|returned|return_date|paid|payment_date|confirmed|published|approved|processed|read_at|seen|accepted|activated`), kinds: dates, make: only(genLater)},
	{name: like(`expir|due|valid_(to|until)|required|renew|next_|scheduled`), kinds: dates, make: only(genLater)},
}

var starts = like(`created|start|begin|began|order_date|ordered|placed|opened|issued|rental_date|hire|valid_from|requested|submitted|registered|signed_up|joined|sent|queued|(^|_)(date|time)$`)

var ahead = like(`expir|due|valid_(to|until)|renew|next_|scheduled`)

const (
	usualDays = 730
	usualNull = 10
	// perParentRows stand for a count by a parent's rows, which is not known until every column has its generator.
	perParentRows = 1_000_000
)

// guess is the generator a column's type, keys, checks, and name say, and how much of it is NULL.
func (t *Table) guess(c *Column, today int64) (Generator, uint32) {
	null := uint32(0)
	if c.Nullable {
		null = usualNull
	}
	g, percent := t.named(c, today)
	if percent > 0 && c.Nullable {
		null = uint32(percent)
	}
	if len(c.keys) > 0 {
		g = Generator{ID: genKey, Parents: ParentsBoth, Spread: SpreadEven}
	}
	switch g.ID {
	case genEmail, genUsername, genFullName, "first_name", "last_name", genTitle, "product", "company", genBoolean, genPassword, "city", "country",
		genDefault, genNull:
		null = 0
	}
	if c.Key || c.Unique && t.oneNull {
		null = 0
	}
	return g, null
}

// scarce reports values too few for a column that holds none twice.
func (t *Table) scarce(c *Column, m made) bool {
	if !c.Unique && (!c.Key || len(t.facts.rel.GetPrimaryKey()) != 1) || m.apart || m.values == nil {
		return false
	}
	rows := uint64(usualRows)
	switch {
	case t.spec.PerParent != nil:
		rows = perParentRows
	case t.spec.Rows != nil:
		rows = *t.spec.Rows
	}
	return m.values.size() < t.Held+rows
}

func (t *Table) named(c *Column, today int64) (Generator, int) {
	name, table := spelled(c.Name), spelled(t.Name)
	switch {
	case c.typed.Labels != nil:
		return oneOfThese(c.typed.Labels...), 0
	case c.ruled.in != nil:
		return oneOfThese(c.ruled.in...), 0
	case c.owned || c.Key && c.Kind == KindNumber && c.places == 0 && len(t.facts.rel.GetPrimaryKey()) == 1:
		return Generator{ID: genSequence, Step: "1"}, 0
	case t.counted(c):
		return only(genPosition), 0
	case c.ruled.json && c.Kind == KindText:
		return only(genJSON), 0
	}
	if slices.ContainsFunc(t.Columns, func(other *Column) bool { return placeName.MatchString(spelled(other.Name)) }) || addresses.MatchString(table) {
		table = "addressed_" + table
	}
	for _, h := range hints {
		if !h.name.MatchString(name) || !slices.Contains(h.kinds, c.Kind) || h.table != nil && !h.table.MatchString(table) {
			continue
		}
		if h.most > 0 && (c.most == 0 || c.most > h.most) {
			continue
		}
		g := h.make
		switch {
		case g.ID == genBoolean && c.Kind == KindNumber && (c.places > 0 || c.typed.Bits > 16):
			continue
		case g.ID == genPrice && c.places == 0:
			g = Generator{ID: genNumber, From: whole(g.From), To: whole(g.To), Spread: SpreadSkewed}
		case g.ID == genNumber && c.places == 0 && strings.Contains(g.To, "."):
			g.To = "10"
		case g.ID == genLater:
			if other := t.before(c); other != "" {
				g.Follows = []string{other}
			} else if g = (Generator{ID: genMoment, LastDays: usualDays, Spread: SpreadEven}); ahead.MatchString(name) {
				g = between(genMoment, string(appendDay(nil, today)), string(appendDay(nil, today+365)))
			}
		}
		g.From, g.To = placeholders(g.From, today), placeholders(g.To, today)
		c.clamp(t, &g)
		if g.ID == genMoment && c.Kind == KindDate {
			g.ID = genDate
		}
		if m, p := t.build(c, g); p != nil || t.scarce(c, m) {
			continue
		}
		return g, h.null
	}
	g := t.byKind(c)
	c.clamp(t, &g)
	if m, p := t.build(c, g); c.Kind == KindNumber && c.ruled.from == nil && c.ruled.to == nil && p == nil && t.scarce(c, m) {
		g = Generator{ID: genSequence, Step: "1"}
	}
	return g, 0
}

func whole(number string) string {
	text, _, _ := strings.Cut(number, ".")
	return text
}

var placeName = like(`(^|_)(city|town|zip|postal|postcode|country|street)`)

func placeholders(text string, today int64) string {
	at := time.Unix(today*day, 0).UTC()
	switch text {
	case "{year}":
		return strconv.Itoa(at.Year())
	case "{born}":
		return at.AddDate(-80, 0, 0).Format(dayText)
	case "{grown}":
		return at.AddDate(-18, 0, 0).Format(dayText)
	}
	return text
}

// before is the column of a row whose moment another comes after.
func (t *Table) before(c *Column) string {
	if steps.MatchString(spelled(c.Name)) {
		// What is shipped is delivered after that, not only after it was ordered.
		for i := slices.Index(t.Columns, c) - 1; i >= 0; i-- {
			if other := t.Columns[i]; other.dated() && other.DatabaseFills == "" && steps.MatchString(spelled(other.Name)) {
				return other.Name
			}
		}
	}
	for _, other := range t.Columns {
		if name := spelled(other.Name); other != c && other.dated() && other.DatabaseFills == "" && starts.MatchString(name) &&
			!laters.MatchString(name) {
			return other.Name
		}
	}
	return ""
}

// steps are what comes one after another in a row, in the order its columns have.
var steps = like(`paid|packed|shipped|dispatched|deliver|return(ed|_date)|finish|completed|resolved|closed|refunded|(^|_)end(ed)?($|_)`)

var laters = like(`updated|modified|end|expir|due|return|ship|deliver|deleted|cancel|last_|paid|payment|required`)

func (c *Column) dated() bool { return c.Kind == KindDate || c.Kind == KindMoment }

// counted is a number that counts a row among those of its parent: the other half of a key of two.
func (t *Table) counted(c *Column) bool {
	if c.Kind != KindNumber || c.places > 0 || len(c.keys) > 0 {
		return false
	}
	return slices.ContainsFunc(t.facts.uniques, func(key []string) bool {
		if len(key) < 2 || !slices.Contains(key, c.Name) {
			return false
		}
		rest := slices.DeleteFunc(slices.Clone(key), func(name string) bool { return name == c.Name })
		return slices.ContainsFunc(t.links, func(l *link) bool { return slices.Equal(l.names, rest) })
	})
}

// byKind is what a column's type alone says.
func (t *Table) byKind(c *Column) Generator {
	switch c.Kind {
	case KindBoolean:
		return only(genBoolean)
	case KindDate:
		return Generator{ID: genDate, LastDays: usualDays, Spread: SpreadEven}
	case KindMoment:
		return Generator{ID: genMoment, LastDays: usualDays, Spread: SpreadEven}
	case KindTime:
		return only(genTime)
	case KindUUID:
		return only(genUUID)
	case KindJSON:
		return only(genJSON)
	case KindBytes:
		return only(genBytes)
	case KindOwn:
		if _, p := t.build(c, only(genOwn)); p != nil {
			return c.left()
		}
		return only(genOwn)
	case KindNumber:
		if strings.EqualFold(c.declared, "tinyint(1)") {
			return only(genBoolean)
		}
		g := between(genNumber, "1", "1000")
		if low, high := c.low(), c.high(); high < 1000 || low > 1 {
			g.From, g.To = strconv.FormatInt(max(low, min(1, high)), 10), strconv.FormatInt(min(high, max(low, 1)+999), 10)
		}
		return g
	}
	switch {
	case c.most == 36:
		return only(genUUID)
	case c.most > 0 && c.most < 12, c.Key, c.Unique:
		return only("code")
	case c.most == 0 || c.most > 300:
		return worded(6, 20)
	}
	return worded(2, 6)
}

// left is what a column of a type no generator makes is left to: its default, or NULL. One that holds no value twice is
// not left to a default, which may be the same in every row.
func (c *Column) left() Generator {
	switch {
	case c.HasDefault && !c.Unique && !c.Key:
		return only(genDefault)
	case c.Nullable && !c.Key && (!c.Unique || !c.table.oneNull):
		return only(genNull)
	}
	return only(genOwn)
}
