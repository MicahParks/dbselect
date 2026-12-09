package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// CheckOptions holds a table's create options to those its engine declares: each names a declared option once,
// with a value of the option's kind, while the option is shown. Then the choices in effect hold the table to theirs:
// a primary key where one is required, and no column default where none is taken.
func CheckOptions(declared []*dbselectv1.CreateOption, table *dbselectv1.TableSpec) error {
	byID := optionsByID(declared)
	set := make(map[string]*dbselectv1.CreateOptionValue, len(table.GetOptions()))
	for _, v := range table.GetOptions() {
		o, ok := byID[v.GetOptionId()]
		if !ok {
			return fmt.Errorf("this database's tables take no option %q", v.GetOptionId())
		}
		if _, twice := set[o.GetId()]; twice {
			return fmt.Errorf("%s is given twice", o.GetLabel())
		}
		if err := checkValue(o, v, table); err != nil {
			return err
		}
		set[o.GetId()] = v
	}
	shown := shownOptions(declared, set)
	for _, v := range table.GetOptions() {
		if o := byID[v.GetOptionId()]; !shown[o.GetId()] {
			return fmt.Errorf("%s applies only where %s", o.GetLabel(), conditionText(byID, o.GetShownWhen()))
		}
	}
	for _, o := range declared {
		c := chosen(o, set[o.GetId()])
		if c == nil || !shown[o.GetId()] {
			continue
		}
		if c.GetKeyRequired() && len(table.GetPrimaryKey()) == 0 {
			return fmt.Errorf("%s %s needs a primary key", o.GetLabel(), c.GetLabel())
		}
		if !c.GetNoColumnDefaults() {
			continue
		}
		for _, column := range table.GetColumns() {
			if strings.TrimSpace(column.GetDefaultValue()) != "" {
				return fmt.Errorf("%s %s takes no column default, and %s has one", o.GetLabel(), c.GetLabel(), column.GetName())
			}
		}
	}
	return nil
}

// OptionValue is the value a table gives a declared option, or the option's default where it gives none: the first
// choice, empty text, or no columns. It is nil for an option not declared.
func OptionValue(declared []*dbselectv1.CreateOption, table *dbselectv1.TableSpec, id string) *dbselectv1.CreateOptionValue {
	for _, v := range table.GetOptions() {
		if v.GetOptionId() == id {
			return v
		}
	}
	o, ok := optionsByID(declared)[id]
	if !ok {
		return nil
	}
	value := dbselectv1.CreateOptionValue_builder{OptionId: proto.String(id)}
	switch o.WhichKind() {
	case dbselectv1.CreateOption_Choice_case:
		value.Choice = proto.String(chosen(o, nil).GetId())
	case dbselectv1.CreateOption_Text_case:
		value.Text = proto.String("")
	case dbselectv1.CreateOption_Columns_case:
		value.Columns = &dbselectv1.ColumnList{}
	}
	return value.Build()
}

func optionsByID(declared []*dbselectv1.CreateOption) map[string]*dbselectv1.CreateOption {
	byID := make(map[string]*dbselectv1.CreateOption, len(declared))
	for _, o := range declared {
		byID[o.GetId()] = o
	}
	return byID
}

func checkValue(o *dbselectv1.CreateOption, v *dbselectv1.CreateOptionValue, table *dbselectv1.TableSpec) error {
	switch o.WhichKind() {
	case dbselectv1.CreateOption_Choice_case:
		if v.WhichValue() != dbselectv1.CreateOptionValue_Choice_case {
			return fmt.Errorf("%s takes one of its choices", o.GetLabel())
		}
		if choiceOf(o, v.GetChoice()) == nil {
			return fmt.Errorf("%q is not a choice of %s", v.GetChoice(), o.GetLabel())
		}
	case dbselectv1.CreateOption_Text_case:
		if v.WhichValue() != dbselectv1.CreateOptionValue_Text_case {
			return fmt.Errorf("%s takes text", o.GetLabel())
		}
	case dbselectv1.CreateOption_Columns_case:
		if v.WhichValue() != dbselectv1.CreateOptionValue_Columns_case {
			return fmt.Errorf("%s takes columns of the table", o.GetLabel())
		}
		names := v.GetColumns().GetNames()
		if most := o.GetColumns().GetMax(); most > 0 && len(names) > int(most) {
			return fmt.Errorf("%s takes at most %s", o.GetLabel(), columnCount(most))
		}
		for i, name := range names {
			if !slices.ContainsFunc(table.GetColumns(), func(c *dbselectv1.ColumnSpec) bool { return c.GetName() == name }) {
				return fmt.Errorf("%s names %s, which is not a column of the table", o.GetLabel(), name)
			}
			if slices.Contains(names[:i], name) {
				return fmt.Errorf("%s names %s twice", o.GetLabel(), name)
			}
		}
	default:
		return fmt.Errorf("%s is declared with no kind", o.GetLabel())
	}
	return nil
}

func columnCount(n uint32) string {
	if n == 1 {
		return "one column"
	}
	return fmt.Sprintf("%d columns", n)
}

func choiceOf(o *dbselectv1.CreateOption, id string) *dbselectv1.Choice {
	for _, c := range o.GetChoice().GetChoices() {
		if c.GetId() == id {
			return c
		}
	}
	return nil
}

// chosen is a choice option's choice in effect: the one set, else its first. It is nil for another kind.
func chosen(o *dbselectv1.CreateOption, v *dbselectv1.CreateOptionValue) *dbselectv1.Choice {
	if o.WhichKind() != dbselectv1.CreateOption_Choice_case {
		return nil
	}
	if v.HasChoice() {
		return choiceOf(o, v.GetChoice())
	}
	if choices := o.GetChoice().GetChoices(); len(choices) > 0 {
		return choices[0]
	}
	return nil
}

// shownOptions are the options whose condition holds, in declaration order: a condition names an earlier option,
// and an option hidden hides those that name it.
func shownOptions(declared []*dbselectv1.CreateOption, set map[string]*dbselectv1.CreateOptionValue) map[string]bool {
	byID := optionsByID(declared)
	shown := make(map[string]bool, len(declared))
	for _, o := range declared {
		if !o.HasShownWhen() {
			shown[o.GetId()] = true
			continue
		}
		when := o.GetShownWhen()
		on, ok := byID[when.GetOptionId()]
		shown[o.GetId()] = ok && shown[on.GetId()] && slices.Contains(when.GetChoiceIds(), chosen(on, set[on.GetId()]).GetId())
	}
	return shown
}

func conditionText(byID map[string]*dbselectv1.CreateOption, when *dbselectv1.OptionCondition) string {
	on := byID[when.GetOptionId()]
	labels := make([]string, 0, len(when.GetChoiceIds()))
	for _, id := range when.GetChoiceIds() {
		labels = append(labels, choiceOf(on, id).GetLabel())
	}
	return on.GetLabel() + " is " + strings.Join(labels, " or ")
}

// checkCreateOptions holds an engine's create options to what the dialog and CheckOptions take: each with an id of
// its own, a label, and a kind; each choice option with choices, each with an id of its own and a label; and each
// condition on an earlier choice option, naming choices it has.
func checkCreateOptions(t Traits) error {
	var errs []error
	seen := make(map[string]*dbselectv1.CreateOption, len(t.CreateOptions))
	for _, o := range t.CreateOptions {
		name := fmt.Sprintf("%s: create option %q", t.Engine, o.GetId())
		switch {
		case o.GetId() == "":
			errs = append(errs, fmt.Errorf("%s: a create option has no id", t.Engine))
		case seen[o.GetId()] != nil:
			errs = append(errs, fmt.Errorf("%s is declared twice", name))
		case o.GetLabel() == "":
			errs = append(errs, fmt.Errorf("%s has no label", name))
		case o.WhichKind() == dbselectv1.CreateOption_Kind_not_set_case:
			errs = append(errs, fmt.Errorf("%s has no kind", name))
		}
		if o.WhichKind() == dbselectv1.CreateOption_Choice_case {
			errs = append(errs, checkChoices(name, o.GetChoice().GetChoices()))
		}
		if o.HasShownWhen() {
			when := o.GetShownWhen()
			on := seen[when.GetOptionId()]
			switch {
			case on == nil || on.WhichKind() != dbselectv1.CreateOption_Choice_case:
				errs = append(errs, fmt.Errorf("%s is shown when %q, which is not a choice option declared before it", name, when.GetOptionId()))
			case len(when.GetChoiceIds()) == 0:
				errs = append(errs, fmt.Errorf("%s is shown for no choice", name))
			default:
				for _, id := range when.GetChoiceIds() {
					if choiceOf(on, id) == nil {
						errs = append(errs, fmt.Errorf("%s is shown when %q is %q, which is not one of its choices", name, on.GetId(), id))
					}
				}
			}
		}
		if seen[o.GetId()] == nil {
			seen[o.GetId()] = o
		}
	}
	if len(t.CreateOptions) > 0 && !supported(declared(t, dbselectv1.Capability_CAPABILITY_CREATE_TABLE).Level) {
		errs = append(errs, fmt.Errorf("%s: create options are declared, and CAPABILITY_CREATE_TABLE is not", t.Engine))
	}
	return errors.Join(errs...)
}

func checkChoices(name string, choices []*dbselectv1.Choice) error {
	if len(choices) == 0 {
		return fmt.Errorf("%s has no choices", name)
	}
	var errs []error
	ids := make(map[string]bool, len(choices))
	for _, c := range choices {
		switch {
		case c.GetId() == "":
			errs = append(errs, fmt.Errorf("%s has a choice with no id", name))
		case ids[c.GetId()]:
			errs = append(errs, fmt.Errorf("%s has the choice %q twice", name, c.GetId()))
		case c.GetLabel() == "":
			errs = append(errs, fmt.Errorf("%s has the choice %q with no label", name, c.GetId()))
		}
		ids[c.GetId()] = true
	}
	return errors.Join(errs...)
}
