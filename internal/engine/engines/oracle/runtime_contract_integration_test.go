//go:build integration

package oracle

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/executiontest"
)

const (
	// busyQuery keeps a server process working and returns no row meanwhile.
	busyQuery = "SELECT COUNT(*) AS n FROM (SELECT LEVEL FROM DUAL CONNECT BY LEVEL <= 100000) a, (SELECT LEVEL FROM DUAL CONNECT BY LEVEL <= 100000) b"
	// busyPages returns three rows at once and then keeps working.
	busyPages = "SELECT LEVEL AS n FROM DUAL CONNECT BY LEVEL <= 3 UNION ALL " + busyQuery
	manyRows  = "SELECT RPAD('x', 1000, 'x') AS pad FROM (SELECT LEVEL FROM DUAL CONNECT BY LEVEL <= 100000) a, (SELECT LEVEL FROM DUAL CONNECT BY LEVEL <= 100000) b"
)

// contractProvider resolves every connection id to its own account on the test
// server, creating it on first use.
type contractProvider struct {
	admin  *sql.DB
	prefix string
	ssh    *credentials.SSHConfig
	tls    *engine.TLSConfig

	mu       sync.Mutex
	accounts map[string]string
}

func newContractProvider(t *testing.T, transport string) *contractProvider {
	t.Helper()
	admin, err := sql.Open("oracle", testSysDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	p := &contractProvider{admin: admin, prefix: fmt.Sprintf("C%s%d", transport, time.Now().UnixNano()), accounts: map[string]string{}}
	switch transport {
	case "SSH":
		p.ssh = startSSHServer(t)
	case "TLS":
		p.tls = &engine.TLSConfig{Mode: engine.TLSModeRequire}
	}
	return p
}

// account returns the database user of a connection id, or "" before its first
// use.
func (p *contractProvider) account(connectionID string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accounts[connectionID]
}

func (p *contractProvider) Resolve(ctx context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	name, ok := p.accounts[ref.ConnectionID]
	if !ok {
		name = p.prefix + "_" + strconv.Itoa(len(p.accounts))
		for _, statement := range []string{
			"CREATE USER " + name + " IDENTIFIED BY warden QUOTA UNLIMITED ON users",
			"GRANT CREATE SESSION, CREATE TABLE, CREATE SEQUENCE TO " + name,
		} {
			if _, err := p.admin.ExecContext(ctx, statement); err != nil {
				return credentials.Credentials{}, err
			}
		}
		p.accounts[ref.ConnectionID] = name
	}
	target, err := url.Parse(testDSN)
	if err != nil {
		return credentials.Credentials{}, err
	}
	target.User = url.UserPassword(name, "warden")
	// go-ora otherwise opens a query with 25 rows, and busyPages has only three.
	target.RawQuery = "PREFETCH_ROWS=2"
	if p.tls != nil {
		target.Host = net.JoinHostPort(target.Hostname(), testTLSPort)
	}
	return credentials.Credentials{Driver: "oracle", DSN: target.String(), SSH: p.ssh, TLS: p.tls}, nil
}

func (p *contractProvider) runningStatements(t testing.TB, scope execution.Scope) int {
	t.Helper()
	return runningStatements(t, p.admin, p.account(scope.ConnectionID))
}

// runningStatements counts the calls that the server itself is working on.
func runningStatements(t testing.TB, admin *sql.DB, user string) (n int) {
	t.Helper()
	if err := admin.QueryRow("SELECT COUNT(*) FROM v$session WHERE username = :1 AND status = 'ACTIVE'", user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func explainPlan(t *testing.T, query string) explain.Plan {
	t.Helper()
	plan, err := (&oracleDriver{}).Explain(query, explain.ModePlain)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestLocalRuntimeContract(t *testing.T) {
	for _, transport := range []string{"TCP", "SSH", "TLS"} {
		t.Run(transport, func(t *testing.T) {
			provider := newContractProvider(t, transport)
			executiontest.RunRuntimeContract(t, func(t testing.TB) execution.Runtime {
				rt := execution.NewLocal(execution.LocalConfig{Credentials: provider, Policy: cancelTestPolicy{}, IdleTimeout: time.Hour})
				t.Cleanup(rt.Shutdown)
				return rt
			}, executiontest.Fixture{
				Scope:      cancelTestScope,
				WidgetsDDL: "CREATE TABLE widgets (id NUMBER GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name VARCHAR2(4000))",
				SlowQuery:  busyQuery,
				SlowPages:  busyPages,
				ManyRows:   manyRows,
				// No LockingReads: the suite expects that a cancel ends the wait
				// for a lock, which Oracle does not do. See
				// TestOracleCancelledLockingReadLosesTheConnection.
				RootFolder:        "schemas",
				StreamHeader:      "ID,NAME",
				Explain:           explainPlan(t, "SELECT 1 FROM DUAL"),
				RunningStatements: provider.runningStatements,
			})
		})
	}
}

// startSSHServer runs a bastion that forwards to any address.
func startSSHServer(t testing.TB) *credentials.SSHConfig {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go forwardSSH(client, config)
		}
	}()
	addr := listener.Addr().(*net.TCPAddr)
	return &credentials.SSHConfig{
		Host: addr.IP.String(), Port: addr.Port, User: "warden", AuthMethod: credentials.SSHAuthPassword, Password: "warden",
		Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
	}
}

func forwardSSH(client net.Conn, config *ssh.ServerConfig) {
	_, channels, requests, err := ssh.NewServerConn(client, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for opening := range channels {
		var to struct {
			Host   string
			Port   uint32
			Origin string
			From   uint32
		}
		if err := ssh.Unmarshal(opening.ExtraData(), &to); err != nil {
			_ = opening.Reject(ssh.ConnectionFailed, "bad address")
			continue
		}
		target, err := net.Dial("tcp", net.JoinHostPort(to.Host, strconv.Itoa(int(to.Port))))
		if err != nil {
			_ = opening.Reject(ssh.ConnectionFailed, "unreachable")
			continue
		}
		channel, channelRequests, err := opening.Accept()
		if err != nil {
			_ = target.Close()
			continue
		}
		go ssh.DiscardRequests(channelRequests)
		go func() { _, _ = io.Copy(channel, target); _ = channel.Close() }()
		go func() { _, _ = io.Copy(target, channel); _ = target.Close() }()
	}
}
