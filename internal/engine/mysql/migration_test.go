package mysql

import (
	"slices"
	"testing"
)

func TestStatement(t *testing.T) {
	for name, test := range map[string]struct{ sql, want string }{
		"a table":                       {"CREATE TABLE t (id int)", "CREATE TABLE t (id int);\n"},
		"a program of one statement":    {"CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW SET NEW.b = 1;", "CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW SET NEW.b = 1;\n"},
		"a program of several":          {"CREATE PROCEDURE p() BEGIN SELECT 1; END", "DELIMITER $$\nCREATE PROCEDURE p() BEGIN SELECT 1; END\n$$\nDELIMITER ;\n"},
		"one that holds the terminator": {"CREATE PROCEDURE p() BEGIN SELECT '$$ $1$'; END", "DELIMITER $2$\nCREATE PROCEDURE p() BEGIN SELECT '$$ $1$'; END\n$2$\nDELIMITER ;\n"},
		"a name that is a command":      {"CREATE PROCEDURE p() BEGIN SELECT 1 AS\ndelimiter, '\ndelimiter'; END", "DELIMITER $$\nCREATE PROCEDURE p() BEGIN SELECT 1 AS\n delimiter, '\ndelimiter'; END\n$$\nDELIMITER ;\n"},
		"a view with such a name":       {"CREATE VIEW v AS SELECT 1 AS\ndelimiter //\n2", "CREATE VIEW v AS SELECT 1 AS\n delimiter //\n2;\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := statement(test.sql); got != test.want {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestBodyIn(t *testing.T) {
	for name, test := range map[string]struct {
		created, shown, want string
		ok                   bool
	}{
		"a doubled quote":            {"CREATE DEFINER=`root`@`%` TRIGGER `t` BEFORE INSERT ON `a` FOR EACH ROW SET NEW.b = 'it''s'", "SET NEW.b = 'it's'", "SET NEW.b = 'it''s'", true},
		"right after an argument":    {"CREATE FUNCTION `f`() RETURNS int\nRETURN LENGTH('a\\'b')", "RETURN LENGTH('a'b')", "RETURN LENGTH('a\\'b')", true},
		"a name like the body":       {"CREATE TRIGGER `x SET NEW.b = ` BEFORE INSERT ON `a` FOR EACH ROW SET NEW.b = 'c''d'", "SET NEW.b = 'c'd'", "SET NEW.b = 'c''d'", true},
		"a body that is not in it":   {"CREATE TRIGGER `t` BEFORE INSERT ON `a` FOR EACH ROW SET NEW.b = 'c'", "SET NEW.z = 'c'", "", false},
		"a body that begins a quote": {"CREATE PROCEDURE `p`() 'a'", "'a'", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			if got, ok := bodyIn(test.created, test.shown); got != test.want || ok != test.ok {
				t.Errorf("got %q, %v, want %q, %v", got, ok, test.want, test.ok)
			}
		})
	}
}

func TestOptions(t *testing.T) {
	definition := "CREATE TABLE `t` (\n  `id` int NOT NULL\n) ENGINE=InnoDB AUTO_INCREMENT=5 DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin STATS_PERSISTENT=1 COMMENT='a ) ENGINE=x'\n/*!50100 PARTITION BY HASH (`id`)\nPARTITIONS 4 */"
	kept, others := options(definition)
	if want := []string{"ENGINE=InnoDB", "CHARSET=utf8mb4", "COLLATE=utf8mb4_bin"}; !slices.Equal(kept, want) {
		t.Errorf("kept %q, want %q", kept, want)
	}
	if want := []string{"STATS_PERSISTENT=1", "/*!50100 PARTITION BY HASH (`id`) PARTITIONS 4 */"}; !slices.Equal(others, want) {
		t.Errorf("others %q, want %q", others, want)
	}
}

func TestOneColumn(t *testing.T) {
	for name, test := range map[string]struct {
		definition string
		ok         bool
	}{
		"a type and a default":    {"varchar(20) CHARACTER SET utf8mb4 DEFAULT 'a, b'", true},
		"a type with a comma":     {"decimal(10,2) NOT NULL", true},
		"another column":          {"int, ADD COLUMN x int", false},
		"another statement":       {"int; DROP TABLE t", false},
		"a parenthesis too many":  {"int) ENGINE=x", false},
		"a comment that ends it":  {"int -- ", false},
		"a string left unclosed":  {"varchar(20) DEFAULT 'a", false},
		"what a version is asked": {"int /*!80023 INVISIBLE */", true},
	} {
		t.Run(name, func(t *testing.T) {
			if err := oneColumn(test.definition); (err == nil) != test.ok {
				t.Errorf("got %v", err)
			}
		})
	}
}
