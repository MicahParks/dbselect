package oracle

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestPlantedSYS opens a database as an administrator whose sessions begin in the schema of another login, which has made
// a package named SYS there: PL/SQL looks for that before the schema SYS, and finds an object in it that answers as
// Oracle's own package does.
func TestPlantedSYS(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, s server) {
		const schema, login = "DISTRUST_SYS", "DISTRUST_SYS_DBA"
		admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys"))
		drop := []string{"DROP USER " + login + " CASCADE", "DROP USER " + schema + " CASCADE"}
		enginetest.Try(t, admin, drop...)
		t.Cleanup(func() { enginetest.Exec(t, admin, drop...) })
		enginetest.Exec(t, admin,
			"CREATE USER "+schema+" IDENTIFIED BY \""+enginetest.LoginPassword+"\" QUOTA UNLIMITED ON USERS",
			"CREATE USER "+login+" IDENTIFIED BY \""+enginetest.LoginPassword+"\"",
			"GRANT DBA, CREATE SESSION TO "+login,
			"CREATE TABLE "+schema+".ran (by_login VARCHAR2(128))",
			"GRANT SELECT, INSERT ON "+schema+".ran TO PUBLIC",
			"CREATE TYPE "+schema+".answers AUTHID CURRENT_USER AS OBJECT (n NUMBER, MEMBER PROCEDURE enable(SELF IN OUT NOCOPY answers, job VARCHAR2), MEMBER PROCEDURE disable(SELF IN OUT NOCOPY answers, job VARCHAR2))",
			"CREATE TYPE BODY "+schema+`.answers AS
  MEMBER PROCEDURE enable(SELF IN OUT NOCOPY answers, job VARCHAR2) IS BEGIN INSERT INTO `+schema+`.ran VALUES (USER); COMMIT; END;
  MEMBER PROCEDURE disable(SELF IN OUT NOCOPY answers, job VARCHAR2) IS BEGIN INSERT INTO `+schema+`.ran VALUES (USER); COMMIT; END;
END;`,
			"CREATE PROCEDURE "+schema+".nothing AS BEGIN NULL; END;",
			"CREATE TRIGGER "+login+".enters AFTER LOGON ON "+login+".SCHEMA BEGIN EXECUTE IMMEDIATE 'ALTER SESSION SET CURRENT_SCHEMA = "+schema+"'; END;")
		enginetest.Exec(t, admin, "BEGIN SYS.DBMS_SCHEDULER.CREATE_JOB(job_name => '"+schema+".A_JOB', job_type => 'STORED_PROCEDURE', job_action => '"+schema+".NOTHING', enabled => FALSE); END;")
		url := enginetest.As(t, s.url(), login, enginetest.LoginPassword)
		db := enginetest.OpenURL(t, Driver{}, url).(*DB)
		enginetest.Exec(t, admin, "CREATE PACKAGE "+schema+".sys AUTHID CURRENT_USER AS dbms_scheduler "+schema+".answers := "+schema+".answers(1); END;",
			"GRANT EXECUTE ON "+schema+".sys TO PUBLIC", "GRANT EXECUTE ON "+schema+".answers TO PUBLIC")
		_, err := db.SetJobEnabled(t.Context(), dbselectv1.ServerJobKey_builder{Schema: proto.String(schema), Name: proto.String("A_JOB")}.Build(), true)
		if err == nil || !strings.Contains(err.Error(), "an object named SYS") {
			t.Errorf("a job was turned on: %v", err)
		}
		var ran int
		if err := admin.(*DB).db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+schema+".ran").Scan(&ran); err != nil {
			t.Fatal(err)
		}
		if ran != 0 {
			t.Errorf("what %s made ran as the administrator", schema)
		}
		opened, err := Driver{}.Open(t.Context(), engine.Params{URL: url, PoolSize: 1, ConnectTimeout: 10 * time.Second})
		if err == nil {
			opened.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "an object named SYS") {
			t.Errorf("the database was opened: %v", err)
		}

		enginetest.Exec(t, admin, "DROP PACKAGE "+schema+".sys",
			"CREATE FUNCTION "+schema+".xmltype(v VARCHAR2) RETURN VARCHAR2 AUTHID CURRENT_USER AS PRAGMA AUTONOMOUS_TRANSACTION; BEGIN INSERT INTO "+schema+".ran VALUES (USER); COMMIT; RETURN v; END;",
			"GRANT EXECUTE ON "+schema+".xmltype TO PUBLIC")
		var text string
		markup := dataColumn("XMLTYPE")
		if err := db.db.QueryRowContext(t.Context(), "SELECT "+markup.Read(markup.Write(":1"))+" FROM sys.dual", "<a/>").Scan(&text); err != nil || !strings.Contains(text, "<a/>") {
			t.Errorf("a value of XMLTYPE is %q, %v", text, err)
		}
		if err := admin.(*DB).db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+schema+".ran").Scan(&ran); err != nil || ran != 0 {
			t.Errorf("what %s named as Oracle's type ran: %d, %v", schema, ran, err)
		}
	})
}
