package mongodb

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func turn(i int, off bool) *dbselectv1.PipelineEdit {
	return dbselectv1.PipelineEdit_builder{Stage: proto.Uint32(uint32(i)), Off: proto.Bool(off)}.Build()
}

func moveTo(i, to int) *dbselectv1.PipelineEdit {
	return dbselectv1.PipelineEdit_builder{Stage: proto.Uint32(uint32(i)), MoveTo: proto.Uint32(uint32(to))}.Build()
}

func insertAt(i int, text string) *dbselectv1.PipelineEdit {
	return dbselectv1.PipelineEdit_builder{Stage: proto.Uint32(uint32(i)), Insert: proto.String(text)}.Build()
}

func duplicate(i int) *dbselectv1.PipelineEdit {
	return dbselectv1.PipelineEdit_builder{Stage: proto.Uint32(uint32(i)), Duplicate: proto.Bool(true)}.Build()
}

func removal(i int) *dbselectv1.PipelineEdit {
	return dbselectv1.PipelineEdit_builder{Stage: proto.Uint32(uint32(i)), Remove: proto.Bool(true)}.Build()
}

var allOn = dbselectv1.PipelineEdit_builder{AllOn: proto.Bool(true)}.Build()

const report = `// The month's orders.
use shop

db.orders.aggregate([ // by customer
  // Paid ones alone.
  {$match: {status: 'paid', at: {$gte: ISODate("2026-12-01")}}}, // since December
  // {$sort: {
  //   at: -1
  //
  // }},
  { "$group": {_id: "$customer", total: {$sum: "$total"}} },

  /* The best ten. */
  {$sort: {total: -1}},
  {$limit: 10}
], {allowDiskUse: true}).toArray();
db.customers.find({})
`

func TestReadPipeline(t *testing.T) {
	tests := map[string]struct {
		text string
		// slices are each stage's own text, "off: " before one turned off.
		slices     []string
		operators  []string
		collection string
		database   string
		rest       []string
		refusal    dbselectv1.PipelineRefusal
		fault      string
		// faultAt is the text the fault's place begins with.
		faultAt string
	}{
		"a report": {
			text: report,
			slices: []string{
				"// Paid ones alone.\n  {$match: {status: 'paid', at: {$gte: ISODate(\"2026-12-01\")}}}, // since December",
				"off: // {$sort: {\n  //   at: -1\n  //\n  // }},",
				`{ "$group": {_id: "$customer", total: {$sum: "$total"}} }`,
				"/* The best ten. */\n  {$sort: {total: -1}}",
				"{$limit: 10}",
			},
			operators:  []string{"$match", "$sort", "$group", "$sort", "$limit"},
			collection: "orders",
			rest:       []string{"options", ".toArray()"},
		},
		"one line":                      {text: `db.a.aggregate([{$match: {}}, /* b */ {$limit: 1} /* c */])`, slices: []string{"{$match: {}}", "/* b */ {$limit: 1} /* c */"}, operators: []string{"$match", "$limit"}, collection: "a"},
		"no stage":                      {text: `db.a.aggregate([])`, collection: "a"},
		"of the database":               {text: `db.aggregate([{$currentOp: {}}])`, slices: []string{"{$currentOp: {}}"}, operators: []string{"$currentOp"}},
		"another database":              {text: `db.getSiblingDB("b").getCollection('a b').aggregate([])`, collection: "a b", database: "b"},
		"a bracketed name":              {text: `db["a b"].aggregate([],)`, collection: "a b"},
		"a dotted name":                 {text: `db.fs.files.aggregate([]).explain()`, collection: "fs.files", rest: []string{".explain()"}},
		"an operator in escapes":        {text: `db.a.aggregate([{"\u0024out": "b"}])`, slices: []string{`{"\u0024out": "b"}`}, operators: []string{"$out"}, collection: "a"},
		"brackets in strings":           {text: `db.a.aggregate([{$match: {a: "}]", b: /[\]}]/}}, {$limit: 1}])`, slices: []string{`{$match: {a: "}]", b: /[\]}]/}}`, "{$limit: 1}"}, operators: []string{"$match", "$limit"}, collection: "a"},
		"two operators":                 {text: `db.a.aggregate([{$match: {}, $limit: 1}])`, slices: []string{"{$match: {}, $limit: 1}"}, operators: []string{""}, collection: "a"},
		"a number":                      {text: `db.a.aggregate([1])`, slices: []string{"1"}, operators: []string{""}, collection: "a"},
		"no dollar":                     {text: `db.a.aggregate([{match: {}}])`, slices: []string{"{match: {}}"}, operators: []string{""}, collection: "a"},
		"a comment that is no stage":    {text: "db.a.aggregate([\n  // {a: 1}\n  {$limit: 1}\n])", slices: []string{"// {a: 1}\n  {$limit: 1}"}, operators: []string{"$limit"}, collection: "a"},
		"two stages in a comment":       {text: "db.a.aggregate([\n  // {$limit: 1}, {$skip: 1}\n  {$limit: 1}\n])", slices: []string{"// {$limit: 1}, {$skip: 1}\n  {$limit: 1}"}, operators: []string{"$limit"}, collection: "a"},
		"a block comment's stage":       {text: "db.a.aggregate([\n  /* {$limit: 1}, */\n  {$limit: 1}\n])", slices: []string{"/* {$limit: 1}, */\n  {$limit: 1}"}, operators: []string{"$limit"}, collection: "a"},
		"a stage off beside another":    {text: "db.a.aggregate([\n  {$limit: 1}, // {$skip: 1}\n])", slices: []string{"{$limit: 1}, // {$skip: 1}"}, operators: []string{"$limit"}, collection: "a"},
		"marks without a space":         {text: "db.a.aggregate([\n  //{$match: {\n  //  a: 1}}\n  {$limit: 1}\n])", slices: []string{"off: //{$match: {\n  //  a: 1}}", "{$limit: 1}"}, operators: []string{"$match", "$limit"}, collection: "a"},
		"a mistake in the middle":       {text: "db.a.aggregate([{$match: {}}, {$sort: {a: -}}, {$limit: 1}])", slices: []string{"{$match: {}}", "{$sort: {a: -}}", "{$limit: 1}"}, operators: []string{"$match", "", "$limit"}, collection: "a", fault: "expected a number", faultAt: "}}, {$limit"},
		"a word for a value":            {text: "db.a.aggregate([{$match: {a: b}}, {$limit: 1}])", slices: []string{"{$match: {a: b}}", "{$limit: 1}"}, operators: []string{"", "$limit"}, collection: "a", fault: "b is not a value: a string is in quotes", faultAt: "b}}"},
		"a brace left open":             {text: "db.a.aggregate([{$match: {a: 1}, {$limit: 1}])", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_UNREADABLE, fault: "expected a key", faultAt: "{$limit"},
		"a string left open":            {text: "db.a.aggregate([\n{$match: {a: \"x}},\n {$limit: 1}])", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_UNREADABLE, fault: "a string is not closed on its line", faultAt: `"x}}`},
		"no comma":                      {text: "db.a.aggregate([{$match: {}} {$limit: 1}])", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_UNREADABLE, fault: "expected ',' between two stages", faultAt: "{$limit"},
		"two commas":                    {text: "db.a.aggregate([{$match: {}},, {$limit: 1}])", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_UNREADABLE, fault: "expected a stage before ','", faultAt: ", {$limit"},
		"a comment left open":           {text: "db.a.aggregate([{$match: {}}, /* {$limit: 1}])", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_UNREADABLE, fault: "a comment is not closed", faultAt: "/* {"},
		"an array left open":            {text: "db.a.aggregate([{$match: {}},", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_UNREADABLE, fault: "the pipeline's [ is not closed", faultAt: "[{$match"},
		"stages without an array":       {text: "db.a.aggregate({$match: {}})", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_UNREADABLE, fault: "aggregate takes its stages in one array: aggregate([…])", faultAt: "{$match"},
		"a mistake after the pipeline":  {text: "db.a.aggregate([], {a: })", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_UNREADABLE, fault: "expected a value", faultAt: "})"},
		"a find":                        {text: "db.a.find({})", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_OTHER, fault: "the statement at the cursor is find()", faultAt: "db.a"},
		"use":                           {text: "use a", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_OTHER, fault: "the statement at the cursor is use", faultAt: "use"},
		"a command":                     {text: "{ping: 1}", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_OTHER, fault: "the statement at the cursor is a command document", faultAt: "{ping"},
		"a half-typed name":             {text: "db.a", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_OTHER, fault: "the statement at the cursor is no aggregate", faultAt: "db.a"},
		"nothing":                       {text: " \n", refusal: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_EMPTY, fault: "there is no statement", faultAt: " \n"},
		"characters of several units 😀": {text: "db.a.aggregate([{$match: {a: \"😀é\"}}, {$sort: {b: }}])", slices: []string{"{$match: {a: \"😀é\"}}", "{$sort: {b: }}"}, operators: []string{"$match", ""}, collection: "a", fault: "expected a value", faultAt: "}}])"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cursor := 0
			if i := strings.Index(tc.text, "aggregate"); i >= 0 {
				cursor = len([]rune(tc.text[:i]))
			}
			got, _ := (&DB{}).ReadPipeline(tc.text, cursor)
			runes := []rune(tc.text)
			if got.GetRefusal() != tc.refusal {
				t.Fatalf("refusal %v (%s), want %v", got.GetRefusal(), got.GetFault().GetMessage(), tc.refusal)
			}
			fault := got.GetFault()
			var slicesOf, operators, rest []string
			for _, s := range got.GetStages() {
				text := string(runes[s.GetOffset() : s.GetOffset()+s.GetLength()])
				if s.GetOff() {
					text = "off: " + text
				}
				slicesOf, operators = append(slicesOf, text), append(operators, s.GetOperator())
				if s.HasFault() {
					fault = s.GetFault()
				}
			}
			for _, r := range got.GetRest() {
				rest = append(rest, r.GetName())
			}
			if !slices.Equal(slicesOf, tc.slices) {
				t.Errorf("stages\n%s\nwant\n%s", strings.Join(slicesOf, "\n---\n"), strings.Join(tc.slices, "\n---\n"))
			}
			if !slices.Equal(operators, tc.operators) || !slices.Equal(rest, tc.rest) || got.GetCollection() != tc.collection || got.GetDatabase() != tc.database {
				t.Errorf("operators %q rest %q collection %q database %q", operators, rest, got.GetCollection(), got.GetDatabase())
			}
			if fault.GetMessage() != tc.fault {
				t.Errorf("fault %q, want %q", fault.GetMessage(), tc.fault)
			}
			if tc.fault != "" && !strings.HasPrefix(string(runes[fault.GetOffset():]), tc.faultAt) {
				t.Errorf("fault at %q, want %q", string(runes[fault.GetOffset():]), tc.faultAt)
			}
		})
	}
}

func TestPipelinesOfAText(t *testing.T) {
	text := "db.a.aggregate([]);\ndb.b.find({})\ndb.getSiblingDB(\"c\").d.aggregate([{$match: ])\n"
	_, places := (&DB{}).ReadPipeline(text, 0)
	if len(places) != 2 || places[0].GetCollection() != "a" || places[0].GetLine() != 1 || places[1].GetCollection() != "d" || places[1].GetDatabase() != "c" || places[1].GetLine() != 3 {
		t.Fatalf("places %v", places)
	}
}

func TestEditPipeline(t *testing.T) {
	const block = "db.a.aggregate([\n  {$match: {a: 1}},\n  {$sort: {a: 1}}, // by a\n  {$limit: 1}\n])"
	tests := map[string]struct {
		text string
		edit *dbselectv1.PipelineEdit
		want string
		// refused is part of why the edit is refused.
		refused string
	}{
		"off the first":              {text: block, edit: turn(0, true), want: "db.a.aggregate([\n  // {$match: {a: 1}},\n  {$sort: {a: 1}}, // by a\n  {$limit: 1}\n])"},
		"off with its comment":       {text: block, edit: turn(1, true), want: "db.a.aggregate([\n  {$match: {a: 1}},\n  // {$sort: {a: 1}}, // by a\n  {$limit: 1}\n])"},
		"off the last":               {text: block, edit: turn(2, true), want: "db.a.aggregate([\n  {$match: {a: 1}},\n  {$sort: {a: 1}}, // by a\n  // {$limit: 1}\n])"},
		"off on one line":            {text: `db.a.aggregate([{$match: {}}, {$skip: 1}, {$limit: 1}])`, edit: turn(1, true), want: "db.a.aggregate([{$match: {}},\n  // {$skip: 1},\n  {$limit: 1}])"},
		"off the only one":           {text: `db.a.aggregate([{$match: {}}])`, edit: turn(0, true), want: "db.a.aggregate([\n  // {$match: {}}\n])"},
		"off between two that share": {text: "db.a.aggregate([{\n  $match: {\n\n    a: 1}\n}, {\n  $limit: 1\n}])", edit: turn(0, true), want: "db.a.aggregate([\n// {\n//   $match: {\n// \n//     a: 1}\n// },\n{\n  $limit: 1\n}])"},
		"on again":                   {text: "db.a.aggregate([\n  {$match: {a: 1}},\n  //{$sort: {\n  //   a: 1}} // by a\n  {$limit: 1}\n])", edit: turn(1, false), want: "db.a.aggregate([\n  {$match: {a: 1}},\n  {$sort: {\n    a: 1}}, // by a\n  {$limit: 1}\n])"},
		"on after a last one":        {text: "db.a.aggregate([\n  {$match: {}}\n  // {$limit: 1}\n])", edit: turn(1, false), want: "db.a.aggregate([\n  {$match: {}},\n  {$limit: 1}\n])"},
		"move down":                  {text: block, edit: moveTo(0, 1), want: "db.a.aggregate([\n  {$sort: {a: 1}}, // by a\n  {$match: {a: 1}},\n  {$limit: 1}\n])"},
		"move the last first":        {text: block, edit: moveTo(2, 0), want: "db.a.aggregate([\n  {$limit: 1},\n  {$match: {a: 1}},\n  {$sort: {a: 1}} // by a\n])"},
		"move on one line":           {text: "db.a.aggregate([{$match: {}}, {$limit: 1} // one\n])", edit: moveTo(1, 0), want: "db.a.aggregate([{$limit: 1}, // one\n  {$match: {}}\n])"},
		"move nowhere":               {text: block, edit: moveTo(1, 1), want: block},
		"insert the first":           {text: block, edit: insertAt(0, "{ $skip: 1 }"), want: "db.a.aggregate([\n  { $skip: 1 },\n  {$match: {a: 1}},\n  {$sort: {a: 1}}, // by a\n  {$limit: 1}\n])"},
		"insert the last":            {text: block, edit: insertAt(3, "{ $skip: 1 }"), want: "db.a.aggregate([\n  {$match: {a: 1}},\n  {$sort: {a: 1}}, // by a\n  {$limit: 1},\n  { $skip: 1 }\n])"},
		"insert after a last comma":  {text: "db.a.aggregate([\n  {$limit: 1},\n])", edit: insertAt(1, "{ $skip: 1 }"), want: "db.a.aggregate([\n  {$limit: 1},\n  { $skip: 1 },\n])"},
		"insert on one line":         {text: "db.a.aggregate([{$limit: 1}])", edit: insertAt(1, "{ $skip: 1 }"), want: "db.a.aggregate([{$limit: 1}, { $skip: 1 }])"},
		"insert into none":           {text: "  db.a.aggregate([])", edit: insertAt(0, "{ $skip: 1 }"), want: "  db.a.aggregate([\n    { $skip: 1 }\n  ])"},
		"insert after a note alone":  {text: "db.a.aggregate([ // soon\n])", edit: insertAt(0, "{ $skip: 1 }"), want: "db.a.aggregate([ // soon\n  { $skip: 1 }\n])"},
		"insert what is no stage":    {text: block, edit: insertAt(0, "{ $skip: 1 }, {$limit: 1}"), refused: "more of the text than its stage"},
		"duplicate":                  {text: block, edit: duplicate(2), want: "db.a.aggregate([\n  {$match: {a: 1}},\n  {$sort: {a: 1}}, // by a\n  {$limit: 1},\n  // {$limit: 1}\n])"},
		"remove the first":           {text: block, edit: removal(0), want: "db.a.aggregate([\n  {$sort: {a: 1}}, // by a\n  {$limit: 1}\n])"},
		"remove the last":            {text: block, edit: removal(2), want: "db.a.aggregate([\n  {$match: {a: 1}},\n  {$sort: {a: 1}} // by a\n])"},
		"remove the only one":        {text: "db.a.aggregate([\n  {$limit: 1}\n])", edit: removal(0), want: "db.a.aggregate([])"},
		"remove after a comment":     {text: "db.a.aggregate([{$limit: 1}, // one\n{$skip: 1}])", edit: removal(1), want: "db.a.aggregate([{$limit: 1} // one\n])"},
		"remove one that is broken":  {text: "db.a.aggregate([{$limit: 1}, {$skip: }])", edit: removal(1), want: "db.a.aggregate([{$limit: 1}])"},
		"every one on":               {text: "db.a.aggregate([\n  // {$match: {}},\n  {$skip: 1},\n  // {$limit: 1}\n])", edit: allOn, want: "db.a.aggregate([\n  {$match: {}},\n  {$skip: 1},\n  {$limit: 1}\n])"},
		"beside one that is broken":  {text: "db.a.aggregate([{$limit: 1}, {$skip: }])", edit: turn(0, true), refused: "stage 2 cannot be read"},
		"no such stage":              {text: block, edit: turn(3, true), refused: "no stage 4"},
		"off what is no stage":       {text: "db.a.aggregate([1])", edit: turn(0, true), refused: "could not be read back"},
		"a text that is no pipeline": {text: "db.a.find({})", edit: turn(0, true), refused: "find()"},
		"a text that cannot be read": {text: "db.a.aggregate([{$match: {}, {$limit: 1}])", edit: turn(0, true), refused: "expected a key"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := editPipeline(tc.text, 0, tc.edit)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("got %q, %v", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

// pieces a made pipeline is put together from: stages, and what may stand around them.
var (
	madeStages = []string{
		"{$match: {}}", `{ "$match": {a: "}, // ["} }`, "{$match: {a: /[/*]\\/\\//i}}", "{\n    $group: {\n\n      _id: '$a' // the key\n    }\n  }",
		"{$sort: {a: -1,},}", "{$match: {/* {$limit: 1}, */ a: 1}}", "{$project: {a: \"\\u0024\\\"\"}}", "{$out: 'b'}", "{\n$limit: 5}", "{$match: {u: 'http://b'}}",
		"{$match: {a: 'x\\\n y'}}",
	}
	madeGaps  = []string{"", " ", "\n", "\n  ", "\n\n  ", "\t", "\r\n  "}
	madeNotes = []string{"", "", "", "// a note, {b: 1}\n", "/* a, b */", "/* two\n lines */", "// {$limit: 3},\n", "\n  // {$skip: 1}\n", "\n  // {$group: {\n  //   _id: 1\n  // }}, // off\n"}
)

func madePipeline(r *rand.Rand) string {
	pick := func(of []string) string { return of[r.IntN(len(of))] }
	var b strings.Builder
	b.WriteString(pick([]string{"", "db.b.find({})\n", "// first\n"}) + "db.a.aggregate([")
	n := r.IntN(6)
	for i := range n {
		b.WriteString(pick(madeGaps) + pick(madeNotes) + pick(madeGaps))
		b.WriteString(pick(madeStages))
		b.WriteString(pick([]string{"", "", " ", "/* c */", "\n"}))
		if i < n-1 || r.IntN(2) == 0 {
			b.WriteString(",")
		}
	}
	b.WriteString(pick(madeGaps) + pick(madeNotes) + pick(madeGaps) + "]" + pick([]string{")", ", {let: {a: 1}})", ").toArray()"}) + pick([]string{"", ";", "\ndb.c.find({})"}))
	return b.String()
}

// checkEdits makes edits of a text that can be read, and holds each to what it may change.
func checkEdits(t *testing.T, text string, r *rand.Rand) (refusals int) {
	t.Helper()
	cursor := len([]rune(text[:strings.Index(text, "db.a")]))
	before, refused := readPipeline(text, cursor)
	if refused != nil {
		t.Fatalf("%q: %s", text, refused.fault.msg)
	}
	n := len(before.entries)
	slice := func(pl *pipeline, i int) string {
		return string(pl.runes[pl.entries[i].start:pl.entries[i].end])
	}
	// Only a comma beside a stage's braces is another's to change.
	bare := func(s string) string { return strings.ReplaceAll(s, ",", "") }
	edit := func(e *dbselectv1.PipelineEdit) *pipeline {
		t.Helper()
		got, err := editPipeline(text, cursor, e)
		if errors.Is(err, errReach) {
			refusals++
			return nil
		}
		if err != nil {
			t.Fatalf("%v of\n%s\n%v", e, text, err)
		}
		if _, err := parse(got[strings.Index(got, "db.a"):][:len(got)-strings.Index(got, "db.a")-len(got[strings.LastIndex(got, "]"):])] + "])"); err != nil {
			t.Fatalf("%v of\n%s\ngives\n%s\n%v", e, text, got, err)
		}
		after, refused := readPipeline(got, cursor)
		if refused != nil {
			t.Fatalf("%v of\n%s\ngives\n%s\n%s", e, text, got, refused.fault.msg)
		}
		if string(after.runes[:after.open]) != string(before.runes[:before.open]) || string(after.runes[after.shut:]) != string(before.runes[before.shut:]) {
			t.Fatalf("%v of\n%s\nreaches past the pipeline:\n%s", e, text, got)
		}
		return after
	}
	same := func(e *dbselectv1.PipelineEdit, after *pipeline, was, is int) {
		t.Helper()
		if after == nil {
			return
		}
		if a, b := slice(before, was), slice(after, is); bare(a) != bare(b) {
			t.Fatalf("%v of\n%s\nchanges stage %d from\n%s\nto\n%s\nin\n%s", e, text, was, a, b, string(after.runes))
		}
	}
	at := r.IntN(n + 1)
	e := insertAt(at, "{$skip: 7}")
	after := edit(e)
	for i := range n {
		if i < at {
			same(e, after, i, i)
		} else {
			same(e, after, i, i+1)
		}
	}
	if n == 0 {
		return refusals
	}
	i, to := r.IntN(n), r.IntN(n)
	e = moveTo(i, to)
	after = edit(e)
	order := make([]int, n)
	for k := range order {
		order[k] = k
	}
	for is, was := range slices.Insert(slices.Delete(order, i, i+1), to, i) {
		same(e, after, was, is)
	}
	e = removal(i)
	after = edit(e)
	for k := range n - 1 {
		same(e, after, k+min(1, max(0, k-i+1)), k)
	}
	if before.entries[i].operator == "" {
		return refusals
	}
	e = turn(i, !before.entries[i].off)
	after = edit(e)
	if after == nil {
		return refusals
	}
	for k := range n {
		if k != i {
			same(e, after, k, k)
		}
	}
	back, err := editPipeline(string(after.runes), cursor, turn(i, before.entries[i].off))
	if err != nil {
		t.Fatal(err)
	}
	if again, refused := readPipeline(back, cursor); refused != nil || !slices.Equal(again.shapes(), before.shapes()) {
		t.Fatalf("%v and back of\n%s\ngives\n%s", e, text, back)
	}
	if _, first := lineStart(before.runes, before.entries[i].from); first && !before.entries[i].off && back != text {
		// A stage with its lines to itself comes back as it was.
		if d, _ := newDraft(text, cursor); d.alone(max(before.entries[i].to, before.entries[i].comma+1)) && !strings.Contains(string(before.runes[before.entries[i].to:max(before.entries[i].to, before.entries[i].comma)]), "\n") {
			t.Fatalf("off and on of stage %d of\n%q\ngives\n%q", i, text, back)
		}
	}
	return refusals
}

func TestEditsKeepTheRest(t *testing.T) {
	const texts = 3_000
	refusals := 0
	for seed := range uint64(texts) {
		r := rand.New(rand.NewPCG(seed, 1))
		refusals += checkEdits(t, madePipeline(r), r)
	}
	if edits := 4 * texts; refusals > edits/50 {
		t.Errorf("%d of about %d edits were refused", refusals, edits)
	}
}

// FuzzPipeline holds a reading of any text to places within it, in order, and an edit to a text that reads as asked,
// or to a refusal.
func FuzzPipeline(f *testing.F) {
	f.Add(report, uint32(120), uint32(1), uint32(2), uint8(0))
	f.Add("db.a.aggregate([{$match: {a: \"}]\"}}, /* b */ {$limit: 1}])", uint32(0), uint32(0), uint32(1), uint8(1))
	for seed := range uint64(40) {
		r := rand.New(rand.NewPCG(seed, 2))
		f.Add(madePipeline(r), r.Uint32N(30), r.Uint32N(5), r.Uint32N(5), uint8(r.UintN(6)))
	}
	f.Fuzz(func(t *testing.T, text string, cursor, stage, to uint32, kind uint8) {
		if len(text) > 4000 {
			return
		}
		runes := []rune(text)
		got, _ := (&DB{}).ReadPipeline(text, int(cursor))
		at := got.GetStagesOffset()
		for _, s := range got.GetStages() {
			end := s.GetOffset() + s.GetLength()
			if s.GetOffset() < at || end > got.GetStagesOffset()+got.GetStagesLength() || s.GetBracesOffset() < s.GetOffset() || s.GetBracesOffset()+s.GetBracesLength() > end {
				t.Fatalf("a stage of %q is out of place: %v", text, s)
			}
			at = end
		}
		stage %= uint32(len(got.GetStages()) + 1)
		edits := []*dbselectv1.PipelineEdit{turn(int(stage), true), turn(int(stage), false), moveTo(int(stage), int(to)), insertAt(int(stage), "{$skip: 7}"), duplicate(int(stage)), removal(int(stage)), allOn}
		changed, err := editPipeline(text, int(cursor), edits[int(kind)%len(edits)])
		if err != nil {
			return
		}
		after, refused := readPipeline(changed, int(got.GetOffset()))
		if refused != nil {
			t.Fatalf("%q was changed to %q, which cannot be read: %s", text, changed, refused.fault.msg)
		}
		if open := int(got.GetStagesOffset()); string(after.runes[:open]) != string(runes[:open]) {
			t.Fatalf("%q was changed before its pipeline: %q", text, changed)
		}
	})
}

func TestWritesInto(t *testing.T) {
	tests := map[string]struct {
		stage  string
		into   string
		writes bool
	}{
		"$out":                       {stage: `{$out: "b"}`, into: "b", writes: true},
		"$out to another database":   {stage: `{$out: {db: "c", coll: "b"}}`, into: "b", writes: true},
		"$merge":                     {stage: `{$merge: "b"}`, into: "b", writes: true},
		"$merge into a document":     {stage: `{$merge: {into: {db: "c", coll: "b"}, on: "_id"}}`, into: "b", writes: true},
		"quoted":                     {stage: `{'$out': "b"}`, into: "b", writes: true},
		"escaped":                    {stage: `{"\u0024o\x75t": "b"}`, into: "b", writes: true},
		"after a comment":            {stage: `{/* {$match: {}} */ $merge /* , */ : "b"}`, into: "b", writes: true},
		"in $facet":                  {stage: `{$facet: {a: [{$match: {}}, {$out: "b"}]}}`, into: "b", writes: true},
		"in $lookup":                 {stage: `{$lookup: {from: "c", pipeline: [{$merge: "b"}], as: "d"}}`, into: "b", writes: true},
		"in $unionWith":              {stage: `{$unionWith: {coll: "c", pipeline: [{$out: "b"}]}}`, into: "b", writes: true},
		"in a $lookup of a $facet":   {stage: `{$facet: {a: [{$lookup: {from: "c", pipeline: [{$unionWith: {coll: "c", pipeline: [{$out: "b"}]}}], as: "d"}}]}}`, into: "b", writes: true},
		"beside another operator":    {stage: `{$match: {}, $out: "b"}`, into: "b", writes: true},
		"a value that names it":      {stage: `{$match: {a: "$out"}}`},
		"a comment that names it":    {stage: `{$match: {/* $out: "b" */}}`},
		"a field that is no command": {stage: `{$project: {out: 1, merge: "$merge"}}`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			text, err := (&parser{runes: []rune(tc.stage)}).value()
			if err != nil {
				t.Fatal(err)
			}
			read, err := values([]string{text})
			if err != nil {
				t.Fatal(err)
			}
			if into, writes := writesInto(read[0]); into != tc.into || writes != tc.writes {
				t.Errorf("got %q, %v", into, writes)
			}
		})
	}
}

// TestStageTemplates holds each operator's new stage to one the console reads as that operator.
func TestStageTemplates(t *testing.T) {
	for _, s := range stages {
		text := filled(s.template)
		got, err := editPipeline("db.a.aggregate([])", 0, insertAt(0, text))
		if err != nil {
			t.Errorf("%s: %q: %v", s.name, text, err)
			continue
		}
		pl, _ := readPipeline(got, 0)
		if pl.entries[0].operator != s.name {
			t.Errorf("%s: its new stage is read as %q", s.name, pl.entries[0].operator)
		}
	}
}

// filled is a template with each place holding its name, as the add list writes it.
func filled(template string) string {
	var b strings.Builder
	for {
		i := strings.Index(template, "${")
		if i < 0 {
			return b.String() + template
		}
		b.WriteString(template[:i])
		name, rest, _ := strings.Cut(template[i+2:], "}")
		b.WriteString(name)
		template = rest
	}
}

func TestCutOf(t *testing.T) {
	stage := func(name string) bson.RawValue {
		return bson.RawValue{Type: bson.TypeEmbeddedDocument, Value: docOf(bson.D{{Key: name, Value: bson.D{}}})}
	}
	tests := map[string]struct {
		stages  []string
		cut     int
		sampled bool
	}{
		"nothing":                   {sampled: true},
		"no match first":            {stages: []string{"$group", "$match"}, sampled: true},
		"matches first":             {stages: []string{"$match", "$match", "$group", "$match"}, cut: 2, sampled: true},
		"a search, then a match":    {stages: []string{"$search", "$match", "$limit"}, cut: 2, sampled: true},
		"a match, then a $geoNear":  {stages: []string{"$match", "$geoNear"}, cut: 1, sampled: true},
		"documents of its own":      {stages: []string{"$documents", "$match"}},
		"a stage of the collection": {stages: []string{"$collStats"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var pipeline bson.A
			for _, s := range tc.stages {
				pipeline = append(pipeline, stage(s))
			}
			if cut, sampled := cutOf(pipeline); cut != tc.cut || sampled != tc.sampled {
				t.Errorf("got %d, %v", cut, sampled)
			}
		})
	}
}
