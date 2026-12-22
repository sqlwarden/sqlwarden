package credentials

import (
	"maps"
	"testing"

	"github.com/sqlwarden/internal/engine"
	_ "github.com/sqlwarden/internal/engine/engines/cockroachdb"
	_ "github.com/sqlwarden/internal/engine/engines/mariadb"
	_ "github.com/sqlwarden/internal/engine/engines/mysql"
	_ "github.com/sqlwarden/internal/engine/engines/neon"
	_ "github.com/sqlwarden/internal/engine/engines/oracle"
	_ "github.com/sqlwarden/internal/engine/engines/postgres"
	_ "github.com/sqlwarden/internal/engine/engines/sqlite"
	_ "github.com/sqlwarden/internal/engine/engines/sqlserver"
	_ "github.com/sqlwarden/internal/engine/engines/supabase"
	_ "github.com/sqlwarden/internal/engine/engines/tidb"
	_ "github.com/sqlwarden/internal/engine/engines/yugabyte"
)

// v095Case is one connection string the v0.9.5 form could store. The form
// built the string from fields, with no TLS or option parameters; those lived
// in separate documents.
type v095Case struct {
	name    string
	driver  string
	dsn     string
	params  engine.Params
	secrets engine.Secrets
}

func pgCase(name, driver, dsn, host, port, database, user, password string) v095Case {
	secrets := engine.Secrets{}
	if password != "" {
		secrets["password"] = password
	}
	return v095Case{name, driver, dsn, engine.Params{
		"host": host, "port": port, "database": database, "username": user,
	}, secrets}
}

func v095Corpus() []v095Case {
	cases := append(v095PostgresFamilyCases(), v095MySQLFamilyCases()...)

	ss := func(name, dsn, host, port, database, user, password string) v095Case {
		secrets := engine.Secrets{}
		if password != "" {
			secrets["password"] = password
		}
		return v095Case{"sqlserver/" + name, "sqlserver", dsn, engine.Params{
			"host": host, "port": port, "database": database, "username": user,
		}, secrets}
	}
	cases = append(cases,
		ss("password and database", "sqlserver://sa:fake-pw@db.example.test:1433?database=appdb", "db.example.test", "1433", "appdb", "sa", "fake-pw"),
		ss("no password", "sqlserver://sa@db.example.test:1433?database=appdb", "db.example.test", "1433", "appdb", "sa", ""),
		ss("empty database", "sqlserver://sa:fake-pw@db.example.test:1433", "db.example.test", "1433", "", "sa", "fake-pw"),
		ss("escaped userinfo and database", "sqlserver://s%40a:p%40ss%3Aw%2Frd%3F%23%25%20%26%3D%2B@db.example.test:1433?database=app%20db%26x%3Dy%23",
			"db.example.test", "1433", "app db&x=y#", "s@a", "p@ss:w/rd?#% &=+"),
		ss("ipv6 host", "sqlserver://sa:fake-pw@[::1]:1433?database=appdb", "::1", "1433", "appdb", "sa", "fake-pw"),
		ss("custom port", "sqlserver://sa:fake-pw@db.example.test:14330?database=appdb", "db.example.test", "14330", "appdb", "sa", "fake-pw"),
	)

	or := func(name, dsn, host, port, service, user, password string) v095Case {
		secrets := engine.Secrets{}
		if password != "" {
			secrets["password"] = password
		}
		return v095Case{"oracle/" + name, "oracle", dsn, engine.Params{
			"host": host, "port": port, "serviceName": service, "username": user,
		}, secrets}
	}
	cases = append(cases,
		or("password", "oracle://system:fake-pw@db.example.test:1521/ORCLPDB1", "db.example.test", "1521", "ORCLPDB1", "system", "fake-pw"),
		or("no password", "oracle://system@db.example.test:1521/ORCLPDB1", "db.example.test", "1521", "ORCLPDB1", "system", ""),
		or("dotted service name", "oracle://system:fake-pw@db.example.test:1521/svc.example.test", "db.example.test", "1521", "svc.example.test", "system", "fake-pw"),
		or("escaped userinfo", "oracle://sys%40x:p%40ss%3Aw%2Frd%3F%23%25%20%26%3D%2B@db.example.test:1521/XE", "db.example.test", "1521", "XE", "sys@x", "p@ss:w/rd?#% &=+"),
		or("ipv6 host", "oracle://system:fake-pw@[::1]:1521/XE", "::1", "1521", "XE", "system", "fake-pw"),
		or("custom port", "oracle://system:fake-pw@db.example.test:1522/XE", "db.example.test", "1522", "XE", "system", "fake-pw"),
	)

	sq := func(name, dsn, path string) v095Case {
		return v095Case{"sqlite/" + name, "sqlite", dsn, engine.Params{"path": path}, engine.Secrets{}}
	}
	cases = append(cases,
		sq("absolute", "file:/var/lib/app.db", "/var/lib/app.db"),
		sq("relative", "file:app.db", "app.db"),
		sq("relative dot", "file:./data/app.db", "./data/app.db"),
		sq("home relative", "file:~/data/app.db", "~/data/app.db"),
		sq("memory", "file::memory:", ":memory:"),
		sq("spaces", "file:/var/lib/my app.db", "/var/lib/my app.db"),
		sq("windows drive", `file:C:\data\app.db`, `C:\data\app.db`),
		sq("windows drive slashes", "file:C:/data/app.db", "C:/data/app.db"),
		sq("unreserved punctuation", "file:/var/lib/app-v2_final.1~x.db", "/var/lib/app-v2_final.1~x.db"),
		sq("percent sign", "file:/var/lib/100%.db", "/var/lib/100%.db"),
		sq("percent before non-hex", "file:/var/lib/50%zz.db", "/var/lib/50%zz.db"),
		sq("trailing percent", "file:/var/lib/data.db%", "/var/lib/data.db%"),
		sq("percent escape is decoded as SQLite did", "file:/var/lib/a%20b.db", "/var/lib/a b.db"),
		sq("non-ascii", "file:/var/lib/données.db", "/var/lib/données.db"),
	)
	return cases
}

func v095PostgresFamilyCases() []v095Case {
	var cases []v095Case
	for _, d := range []struct {
		driver, port     string
		optionalDatabase bool
	}{
		{"postgres", "5432", true},
		{"cockroachdb", "26257", true},
		{"yugabyte", "5433", true},
		{"neon", "5432", false},
		{"supabase", "5432", false},
	} {
		p, n := d.port, d.driver+"/"
		if d.optionalDatabase {
			cases = append(cases, pgCase(n+"empty database", d.driver, "postgresql://app:fake-pw@db.example.test:"+p+"/", "db.example.test", p, "", "app", "fake-pw"))
		}
		cases = append(cases,
			pgCase(n+"password", d.driver, "postgresql://app:fake-pw@db.example.test:"+p+"/appdb", "db.example.test", p, "appdb", "app", "fake-pw"),
			pgCase(n+"no password", d.driver, "postgresql://app@db.example.test:"+p+"/appdb", "db.example.test", p, "appdb", "app", ""),
			pgCase(n+"escaped userinfo", d.driver, "postgresql://ap%40p%3Au%2Fs:p%40ss%3Aw%2Frd%3F%23%25%20%26%3D%2B@db.example.test:"+p+"/appdb",
				"db.example.test", p, "appdb", "ap@p:u/s", "p@ss:w/rd?#% &=+"),
			pgCase(n+"unreserved punctuation unescaped", d.driver, "postgresql://app_user.x:p!w'(a)*~-_.@db.example.test:"+p+"/appdb",
				"db.example.test", p, "appdb", "app_user.x", "p!w'(a)*~-_."),
			pgCase(n+"ipv4 host", d.driver, "postgresql://app:fake-pw@10.0.0.7:"+p+"/appdb", "10.0.0.7", p, "appdb", "app", "fake-pw"),
			pgCase(n+"ipv6 host", d.driver, "postgresql://app:fake-pw@[::1]:"+p+"/appdb", "::1", p, "appdb", "app", "fake-pw"),
			pgCase(n+"custom port", d.driver, "postgresql://app:fake-pw@db.example.test:6543/appdb", "db.example.test", "6543", "appdb", "app", "fake-pw"),
			pgCase(n+"database with dash and dot", d.driver, "postgresql://app@db.example.test:"+p+"/app-db.v2", "db.example.test", p, "app-db.v2", "app", ""),
		)
	}
	return cases
}

func v095MySQLFamilyCases() []v095Case {
	var cases []v095Case
	for _, driver := range []string{"mysql", "mariadb", "tidb"} {
		n := driver + "/"
		my := func(name, dsn, host, port, database, user, password string) v095Case {
			secrets := engine.Secrets{}
			if password != "" {
				secrets["password"] = password
			}
			return v095Case{n + name, driver, dsn, engine.Params{
				"host": host, "port": port, "database": database, "username": user,
			}, secrets}
		}
		cases = append(cases,
			my("password", "app:fake-pw@tcp(db.example.test:3306)/appdb", "db.example.test", "3306", "appdb", "app", "fake-pw"),
			my("no password", "app@tcp(db.example.test:3306)/appdb", "db.example.test", "3306", "appdb", "app", ""),
			my("empty database", "app:fake-pw@tcp(db.example.test:3306)/", "db.example.test", "3306", "", "app", "fake-pw"),
			my("empty database no password", "app@tcp(db.example.test:3306)/", "db.example.test", "3306", "", "app", ""),
			my("raw special password", "app:p@ss:w/rd#%&=+ !'*@tcp(db.example.test:3306)/appdb", "db.example.test", "3306", "appdb", "app", "p@ss:w/rd#%&=+ !'*"),
			my("raw question mark password", "app:p?ss@tcp(db.example.test:3306)/appdb", "db.example.test", "3306", "appdb", "app", "p?ss"),
			my("raw paren password", "app:p)ss(x@tcp(db.example.test:3306)/appdb", "db.example.test", "3306", "appdb", "app", "p)ss(x"),
			my("ipv4 host", "app:fake-pw@tcp(10.0.0.7:4000)/appdb", "10.0.0.7", "4000", "appdb", "app", "fake-pw"),
			my("database with dash and dot", "app@tcp(db.example.test:3306)/app-db.v2", "db.example.test", "3306", "app-db.v2", "app", ""),
		)
	}
	return cases
}

func TestV095UIConnectionStringsConvert(t *testing.T) {
	for _, tc := range v095Corpus() {
		t.Run(tc.name, func(t *testing.T) {
			spec, ok := engine.ConnectionSpecFor(tc.driver)
			if !ok {
				t.Fatalf("no connection spec for %s", tc.driver)
			}
			params, secrets, err := spec.ParseDSN(tc.dsn)
			if err != nil {
				t.Fatalf("ParseDSN: %v", err)
			}
			if !maps.Equal(params, tc.params) {
				t.Errorf("params = %v, want %v", params, tc.params)
			}
			if !maps.Equal(secrets, tc.secrets) {
				t.Error("secrets differ from the expected values")
			}

			rebuilt, err := spec.BuildDSN(params, secrets)
			if err != nil {
				t.Fatalf("BuildDSN: %v", err)
			}
			again, againSecrets, err := spec.ParseDSN(rebuilt)
			if err != nil {
				t.Fatalf("ParseDSN of rebuilt DSN: %v", err)
			}
			if !maps.Equal(again, params) || !maps.Equal(againSecrets, secrets) {
				t.Errorf("rebuilt DSN %q did not round-trip: params %v", rebuilt, again)
			}
		})
	}
}
