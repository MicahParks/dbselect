package nativetool

import "path/filepath"

// usualDirs are the glob patterns of the directories each OS's installers put the tools in, searched after PATH:
// an app opened from macOS's Dock has /usr/bin:/bin:/usr/sbin:/sbin for its PATH, and Windows' PostgreSQL and
// MySQL installers add nothing to it. getenv reads the environment: a home and Windows' program folders.
func usualDirs(goos string, getenv func(string) string) []string {
	home := getenv("HOME")
	switch goos {
	case "darwin":
		var dirs []string
		for _, brew := range []string{"/opt/homebrew", "/usr/local"} {
			dirs = append(dirs,
				brew+"/bin",
				// Homebrew's keg-only formulae, linked nowhere on PATH.
				brew+"/opt/libpq/bin",
				brew+"/opt/postgresql@*/bin",
				brew+"/opt/mysql-client/bin",
				brew+"/opt/mysql-client@*/bin",
				brew+"/opt/mysql@*/bin",
				brew+"/opt/mariadb@*/bin",
				brew+"/opt/sqlite/bin",
			)
		}
		return append(dirs,
			"/Applications/Postgres.app/Contents/Versions/*/bin",
			"/Library/PostgreSQL/*/bin",
			"/usr/local/mysql/bin",
			"/usr/local/mysql-*/bin",
			"/Library/Frameworks/Firebird.framework/Resources/bin",
			"/opt/oracle/instantclient_*",
			home+"/instantclient_*",
			home+"/Downloads/instantclient_*",
			home+"/.dotnet/tools",
			home+"/sqlpackage",
		)
	case "windows":
		var dirs []string
		for _, programs := range []string{getenv("ProgramFiles"), getenv("ProgramFiles(x86)")} {
			if programs == "" {
				continue
			}
			dirs = append(dirs,
				filepath.Join(programs, "PostgreSQL", "*", "bin"),
				filepath.Join(programs, "MySQL", "MySQL Server *", "bin"),
				filepath.Join(programs, "MySQL", "MySQL Workbench *"),
				filepath.Join(programs, "MariaDB *", "bin"),
				filepath.Join(programs, "MongoDB", "Tools", "*", "bin"),
				filepath.Join(programs, "MongoDB", "Server", "*", "bin"),
				filepath.Join(programs, "Firebird", "Firebird_*"),
				filepath.Join(programs, "Microsoft SQL Server", "*", "DAC", "bin"),
				filepath.Join(programs, "sqlite*"),
			)
		}
		if profile := getenv("USERPROFILE"); profile != "" {
			dirs = append(dirs, filepath.Join(profile, ".dotnet", "tools"))
		}
		return append(dirs, `C:\oracle\instantclient_*`, `C:\instantclient_*`, `C:\sqlite*`)
	}
	return []string{
		// Debian's and Ubuntu's postgresql-client-N, one directory a major version, of which PATH has one.
		"/usr/lib/postgresql/*/bin",
		// The PostgreSQL project's packages for Red Hat's family.
		"/usr/pgsql-*/bin",
		"/usr/local/pgsql/bin",
		"/usr/local/mysql/bin",
		"/opt/firebird/bin",
		"/usr/lib/oracle/*/client64/bin",
		"/opt/oracle/instantclient_*",
		"/opt/sqlpackage",
		home + "/.dotnet/tools",
		home + "/sqlpackage",
		"/home/linuxbrew/.linuxbrew/bin",
		"/home/linuxbrew/.linuxbrew/opt/libpq/bin",
		"/home/linuxbrew/.linuxbrew/opt/postgresql@*/bin",
	}
}
