package shellx

import "testing"

var sqlAllowed = []string{
	"SELECT 1",
	"select top 10 * from dbo.Txs where status = 'DELETE' order by id desc;",
	"WITH c AS (SELECT id FROM t) SELECT * FROM c",
	"SELECT [update], [insert into] FROM t",
	`SELECT "drop" FROM t`,
	"SELECT a -- DROP TABLE x\nFROM t",
	"SELECT a /* outer /* nested DELETE */ still comment */ FROM t",
	"SELECT o.[Open], o.[Close], Open_Price FROM px o",
	"SELECT Open, Close FROM prices",
	"SELECT * FROM t ORDER BY id OFFSET 10 ROWS FETCH NEXT 5 ROWS ONLY",
	"(SELECT 1) UNION ALL (SELECT 2)",
	"SELECT 'it''s; fine' AS x",
	"SELECT N'xp_cmdshell' AS s",
	"SELECT * FROM t WHERE id = ?",
	"SELECT COUNT(*) FROM sys.tables;;  ",
}

var sqlBlocked = []string{
	"", "   -- only a comment\n", "DELETE FROM t", "UPDATE t SET a=1", "INSERT INTO t VALUES (1)",
	"SELECT * INTO newt FROM t", "SELECT 1; DROP TABLE t", "SELECT 1 DROP TABLE t",
	"SELECT 1\nGO\nDELETE FROM t", "WITH c AS (SELECT 1 a) DELETE FROM c",
	"WITH c AS (SELECT * FROM t) UPDATE c SET a = 1",
	"MERGE t USING s ON 1=1 WHEN MATCHED THEN DELETE;", "TRUNCATE TABLE t", "CREATE TABLE x(a int)",
	"ALTER TABLE t ADD b int", "EXEC sp_who", "EXECUTE('DROP TABLE t')", "SELECT 1 EXEC xp_cmdshell 'dir'",
	"SELECT * FROM OPENROWSET('SQLNCLI','x','DELETE FROM t')", "SELECT * FROM OPENQUERY(lnk,'select 1')",
	"SELECT NEXT VALUE FOR dbo.seq", "SELECT 1 WAITFOR DELAY '00:01'", "DECLARE @a int SELECT 1",
	"SELECT 1 /* unterminated", "SELECT 'unterminated", "SELECT [x FROM t", "USE master SELECT 1",
	"GRANT SELECT ON t TO u", "BEGIN TRAN SELECT 1", "SELECT 1 SHUTDOWN", "select 1;delete t",
	"DBCC CHECKDB", "SELECT dbo.xp_foo()", "SELECT 1 ENABLE TRIGGER trg ON t", "RECEIVE * FROM q",
	"SET NOCOUNT ON SELECT 1", "SELECT 1 KILL 55",
}

func TestSQLGuardAllowed(t *testing.T) {
	for _, q := range sqlAllowed {
		if _, err := ValidateSelect(q); err != nil {
			t.Errorf("expected allowed: %q -> %v", q, err)
		}
	}
}

func TestSQLGuardBlocked(t *testing.T) {
	for _, q := range sqlBlocked {
		if _, err := ValidateSelect(q); err == nil {
			t.Errorf("expected blocked: %q", q)
		} else if !IsNotAllowed(err) {
			t.Errorf("expected QueryNotAllowed for %q, got %T: %v", q, err, err)
		}
	}
}

func TestSQLGuardTrailingSemicolons(t *testing.T) {
	got, err := ValidateSelect("SELECT 1 ;; \n")
	if err != nil {
		t.Fatal(err)
	}
	if got != "SELECT 1" {
		t.Fatalf("got %q", got)
	}
}
