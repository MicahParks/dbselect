package mysql

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestParseTrigger(t *testing.T) {
	ansi := syntaxOfMode("ANSI_QUOTES")
	for name, test := range map[string]struct {
		text    string
		syntax  sqlsplit.Syntax
		making  string
		trying  string
		fires   string
		definer bool
		refused bool
	}{
		"plain": {
			text: "CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW SET NEW.b = 1", syntax: sqlsplit.MySQL,
			making: "CREATE TRIGGER `s`.`t` BEFORE INSERT ON `s`.`a` FOR EACH ROW SET NEW.b = 1",
			trying: "CREATE TRIGGER `s`.`x` BEFORE INSERT ON `s`.`a` FOR EACH ROW IF FALSE THEN SET NEW.b = 1\n;END IF",
			fires:  "BEFORE INSERT",
		},
		"all there is": {
			text:    "/* why */ create or replace definer = `a b`@`%` trigger if not exists `s`.`t``x` after update on `o`.`a` for each row follows `u` begin end",
			syntax:  sqlsplit.MySQL,
			making:  "/* why */ create definer = `a b`@`%` TRIGGER `s`.`t``x` after update ON `o`.`a` for each row FOLLOWS `u` begin end",
			trying:  "CREATE definer = `a b`@`%` TRIGGER `s`.`x` after update ON `o`.`a` for each row FOLLOWS `u` IF FALSE THEN begin end\n;END IF",
			fires:   "AFTER UPDATE",
			definer: true,
		},
		"a comment at its end": {
			text: "CREATE TRIGGER t AFTER DELETE ON a FOR EACH ROW SET @x = 1 -- last", syntax: sqlsplit.MySQL,
			making: "CREATE TRIGGER `s`.`t` AFTER DELETE ON `s`.`a` FOR EACH ROW SET @x = 1 -- last",
			trying: "CREATE TRIGGER `s`.`x` AFTER DELETE ON `s`.`a` FOR EACH ROW IF FALSE THEN SET @x = 1 -- last\n;END IF",
			fires:  "AFTER DELETE",
		},
		"a label called follows": {
			text: "CREATE TRIGGER t AFTER DELETE ON a FOR EACH ROW follows: BEGIN END", syntax: sqlsplit.MySQL,
			making: "CREATE TRIGGER `s`.`t` AFTER DELETE ON `s`.`a` FOR EACH ROW follows: BEGIN END",
			trying: "CREATE TRIGGER `s`.`x` AFTER DELETE ON `s`.`a` FOR EACH ROW IF FALSE THEN follows: BEGIN END\n;END IF",
			fires:  "AFTER DELETE",
		},
		"names in double quotes": {
			text: `CREATE TRIGGER "on" AFTER DELETE ON "a b" FOR EACH ROW SET @x = 1`, syntax: ansi,
			making: "CREATE TRIGGER `s`.`on` AFTER DELETE ON `s`.`a b` FOR EACH ROW SET @x = 1",
			trying: "CREATE TRIGGER `s`.`x` AFTER DELETE ON `s`.`a b` FOR EACH ROW IF FALSE THEN SET @x = 1\n;END IF",
			fires:  "AFTER DELETE",
		},
		"a definer the server alone reads": {
			text: "CREATE /*!50017 DEFINER=`a`@`%`*/ TRIGGER t AFTER DELETE ON a FOR EACH ROW SET @x = 1", syntax: sqlsplit.MySQL,
			making:  "CREATE /*!50017 DEFINER=`a`@`%`*/ TRIGGER `s`.`t` AFTER DELETE ON `s`.`a` FOR EACH ROW SET @x = 1",
			trying:  "CREATE /*!50017 DEFINER=`a`@`%`*/ TRIGGER `s`.`x` AFTER DELETE ON `s`.`a` FOR EACH ROW IF FALSE THEN SET @x = 1\n;END IF",
			fires:   "AFTER DELETE",
			definer: true,
		},
		"no body":            {text: "CREATE TRIGGER t AFTER DELETE ON a FOR EACH ROW", syntax: sqlsplit.MySQL, refused: true},
		"another statement":  {text: "DROP TRIGGER t", syntax: sqlsplit.MySQL, refused: true},
		"words before it":    {text: "SET @x = 1 CREATE TRIGGER t AFTER DELETE ON a FOR EACH ROW SET @x = 1", syntax: sqlsplit.MySQL, refused: true},
		"no row":             {text: "CREATE TRIGGER t AFTER DELETE ON a FOR EACH STATEMENT SET @x = 1", syntax: sqlsplit.MySQL, refused: true},
		"a name of three":    {text: "CREATE TRIGGER a.b.c AFTER DELETE ON a FOR EACH ROW SET @x = 1", syntax: sqlsplit.MySQL, refused: true},
		"nothing but spaces": {text: " \n", syntax: sqlsplit.MySQL, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := parseTrigger(test.text, test.syntax)
			if (err != nil) != test.refused {
				t.Fatalf("%v", err)
			}
			if test.refused {
				return
			}
			if got := p.making("", "s"); got != test.making {
				t.Errorf("made as %q, want %q", got, test.making)
			}
			if got := p.trying("s", "x"); got != test.trying {
				t.Errorf("tried as %q, want %q", got, test.trying)
			}
			if p.fires(test.syntax) != test.fires || p.saysDefiner(test.syntax) != test.definer {
				t.Errorf("fires %q, and says its definer: %t", p.fires(test.syntax), p.saysDefiner(test.syntax))
			}
		})
	}
}

func TestPlace(t *testing.T) {
	made := []madeTrigger{
		{name: "before", fires: "BEFORE INSERT"}, {name: "one", fires: "AFTER INSERT"}, {name: newTrial(), fires: "AFTER INSERT"},
		{name: "two", fires: "AFTER INSERT"}, {name: "three", fires: "AFTER INSERT"}, {name: "alone", fires: "AFTER UPDATE"},
	}
	for name, test := range map[string]struct {
		of, gone, want string
	}{
		"between two":            {"two", "", "FOLLOWS `one`"},
		"the one before is gone": {"two", "one", "PRECEDES `three`"},
		"the first":              {"one", "", "PRECEDES `two`"},
		"the last":               {"three", "", "FOLLOWS `two`"},
		"alone":                  {"alone", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			at := 0
			for i, m := range made {
				if m.name == test.of {
					at = i
				}
			}
			if got := place(made, at, func(other string) bool { return other != test.gone }); got != test.want {
				t.Errorf("%q, want %q", got, test.want)
			}
		})
	}
}

func TestUnended(t *testing.T) {
	for name, test := range map[string][2]string{
		"no end":                        {"SELECT 1", "SELECT 1"},
		"one":                           {"SELECT 1;", "SELECT 1"},
		"a comment after it":            {"SELECT 1; -- done", "SELECT 1 -- done"},
		"in a text":                     {"SELECT ';'", "SELECT ';'"},
		"a body's own":                  {"BEGIN SELECT 1; END", "BEGIN SELECT 1; END"},
		"letters of more than one byte": {"SELECT 'é漢';", "SELECT 'é漢'"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := unended(test[0]); got != test[1] {
				t.Errorf("%q, want %q", got, test[1])
			}
		})
	}
}

func TestAccountOf(t *testing.T) {
	for definer, want := range map[string]string{"app@%": "'app'@'%'", "a@b@10.%": "'a@b'@'10.%'", "o'b@h": "'o''b'@'h'", "role@": "", "nobody": ""} {
		if got, ok := accountOf(definer); got != want || ok != (want != "") {
			t.Errorf("%s: %q, want %q", definer, got, want)
		}
	}
}
