package mysql

import (
	"strings"
	"testing"
)

// TestGrantWrites reads lines of SHOW GRANTS as MySQL, MariaDB, and TiDB write them. One that cannot be read whole may
// give anything.
func TestGrantWrites(t *testing.T) {
	tests := map[string]struct {
		line string
		// want is part of what the grant does beside reading, empty for nothing.
		want string
	}{
		"nothing":                      {line: "GRANT USAGE ON *.* TO `ai`@`%`"},
		"nothing, with its password":   {line: "GRANT USAGE ON *.* TO `ai`@`%` IDENTIFIED BY PASSWORD '*6BB4837EB74329105EE4568DDA7DC67ED2CA2AD9'"},
		"a limit":                      {line: "GRANT USAGE ON *.* TO `ai`@`%` WITH MAX_USER_CONNECTIONS 5"},
		"the login script's":           {line: "GRANT SELECT, SHOW VIEW ON `shop`.* TO `ai`@`%`"},
		"the login script's, TiDB":     {line: "GRANT SELECT,SHOW VIEW ON `shop`.* TO 'ai'@'%'"},
		"double quotes":                {line: `GRANT SELECT ON "shop".* TO "ai"@"%"`},
		"the server":                   {line: "GRANT SELECT, PROCESS, SHOW DATABASES, REPLICATION CLIENT, SHOW VIEW ON *.* TO `ai`@`%`"},
		"MariaDB's monitors":           {line: "GRANT SELECT, BINLOG MONITOR, SLAVE MONITOR, SHOW CREATE ROUTINE ON *.* TO `ai`@`%`"},
		"a dynamic read":               {line: "GRANT SHOW_ROUTINE ON *.* TO `ai`@`%`"},
		"columns":                      {line: "GRANT SELECT (`id`, `INSERT`) ON `shop`.`orders` TO `ai`@`%`"},
		"a role":                       {line: "GRANT `readers`@`%` TO `ai`@`%`"},
		"a role named for a privilege": {line: "GRANT `INSERT` TO `ai`@`%`"},
		"a role by default":            {line: "SET DEFAULT ROLE `writers` FOR `ai`@`%`"},
		"a schema left out":            {line: "REVOKE INSERT ON `shop`.* FROM `ai`@`%`"},
		"everything":                   {line: "GRANT ALL PRIVILEGES ON *.* TO `ai`@`%`", want: "ALL PRIVILEGES on *.*"},
		"a write among reads":          {line: "GRANT SELECT, INSERT, SHOW VIEW ON `shop`.* TO `ai`@`%`", want: "INSERT on `shop`.*"},
		"a write in lower case":        {line: "grant select, insert on `shop`.* to `ai`@`%`", want: "INSERT on `shop`.*"},
		"a column":                     {line: "GRANT SELECT (`id`), UPDATE (`id`, `total`) ON `shop`.`orders` TO `ai`@`%`", want: "UPDATE on `shop`.`orders`"},
		"a file":                       {line: "GRANT FILE ON *.* TO `ai`@`%`", want: "FILE on *.*"},
		"a procedure":                  {line: "GRANT EXECUTE ON PROCEDURE `shop`.`pay` TO `ai`@`%`", want: "EXECUTE on PROCEDURE `shop`.`pay`"},
		"a package":                    {line: "GRANT EXECUTE ON PACKAGE BODY `shop`.`pay` TO `ai`@`%`", want: "EXECUTE on PACKAGE BODY `shop`.`pay`"},
		"a lock":                       {line: "GRANT SELECT, LOCK TABLES ON `shop`.* TO `ai`@`%`", want: "LOCK TABLES"},
		"a setting of the server's":    {line: "GRANT SYSTEM_VARIABLES_ADMIN ON *.* TO `ai`@`%`", want: "SYSTEM_VARIABLES_ADMIN"},
		"a privilege of later":         {line: "GRANT SELECT, TELEPORT ON *.* TO `ai`@`%`", want: "TELEPORT on *.*"},
		"reads to give":                {line: "GRANT SELECT ON `shop`.* TO `ai`@`%` WITH GRANT OPTION", want: "may give its privileges on `shop`.*"},
		"reads to give, and a limit":   {line: "GRANT SELECT ON *.* TO `ai`@`%` WITH MAX_QUERIES_PER_HOUR 5 GRANT OPTION", want: "may give its privileges"},
		"a role to give":               {line: "GRANT `readers`@`%` TO `ai`@`%` WITH ADMIN OPTION", want: "may give its role"},
		"another login":                {line: "GRANT PROXY ON ``@`` TO `ai`@`%` WITH GRANT OPTION", want: "act as another login"},
		"another login, in one quote":  {line: "GRANT PROXY ON 'root'@'localhost' TO 'ai'@'%'", want: "act as another login"},
		"a write to PUBLIC":            {line: "GRANT INSERT ON `shop`.* TO PUBLIC", want: "INSERT on `shop`.*, which this server gives every login"},
		"a table named for an end":     {line: "GRANT DELETE ON `shop`.`x TO y` TO `ai`@`%`", want: "DELETE on `shop`.`x TO y`"},
		"a schema with a quote":        {line: "GRANT DELETE ON `a``b`.* TO `ai`@`%`", want: "DELETE on `a``b`.*"},
		"nothing at all":               {line: "", want: "can't read"},
		"another statement":            {line: "ALTER USER `ai`@`%` ACCOUNT LOCK", want: "can't read"},
		"a quote with no end":          {line: "GRANT SELECT ON `shop.* TO ai", want: "can't read"},
		"no holder":                    {line: "GRANT SELECT ON `shop`.*", want: "can't read"},
		"nothing given":                {line: "GRANT ON `shop`.* TO `ai`@`%`", want: "can't read"},
		"a thing of another shape":     {line: "GRANT SELECT ON RESOURCE `pool` TO `ai`@`%`", want: "can't read"},
		"a name among privileges":      {line: "GRANT `SELECT` ON `shop`.* TO `ai`@`%`", want: "can't read"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := ""
			g, err := parseGrant(tt.line)
			switch {
			case err != nil:
				got = err.Error()
			case g != nil:
				got = g.writes()
			}
			if (got == "") != (tt.want == "") || !strings.Contains(got, tt.want) {
				t.Errorf("%s: %q, want %q", tt.line, got, tt.want)
			}
			if strings.Contains(got, "*6BB") || strings.Contains(got, "`ai`") {
				t.Errorf("it tells the login or its password: %s", got)
			}
		})
	}
}

// TestGrantNames is which database a grant is on: its very name leaves out what the server gives every login there, and
// a pattern does not.
func TestGrantNames(t *testing.T) {
	tests := map[string]struct {
		line, database string
		covers, names  bool
	}{
		"its name":              {line: "GRANT SELECT ON `shop`.* TO `ai`@`%`", database: "shop", covers: true, names: true},
		"another case":          {line: "GRANT SELECT ON `shop`.* TO `ai`@`%`", database: "Shop", names: true},
		"another":               {line: "GRANT SELECT ON `shop`.* TO `ai`@`%`", database: "shops"},
		"an underscore escaped": {line: "GRANT SELECT ON `web\\_shop`.* TO `ai`@`%`", database: "web_shop", covers: true, names: true},
		"an underscore":         {line: "GRANT SELECT ON `web_shop`.* TO `ai`@`%`", database: "webXshop", names: true},
		"a pattern":             {line: "GRANT SELECT ON `shop%`.* TO `ai`@`%`", database: "shop_eu", names: true},
		"a table":               {line: "GRANT SELECT ON `shop`.`orders` TO `ai`@`%`", database: "shop", names: true},
		"the server":            {line: "GRANT SELECT ON *.* TO `ai`@`%`", database: "shop"},
		"a role":                {line: "GRANT `shop`@`%` TO `ai`@`%`", database: "shop"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			g, err := parseGrant(tt.line)
			if err != nil {
				t.Fatal(err)
			}
			if covers, names := g.covers(tt.database), g.names(tt.database); covers != tt.covers || names != tt.names {
				t.Errorf("%s in %s: covers %t, names %t", tt.line, tt.database, covers, names)
			}
		})
	}
}
