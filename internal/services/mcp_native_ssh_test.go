package services

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mysqlconfig "github.com/go-sql-driver/mysql"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
	"github.com/testcontainers/testcontainers-go"
	tcmssql "github.com/testcontainers/testcontainers-go/modules/mssql"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	"golang.org/x/crypto/ssh"
)

func TestMCPNativeSSHPostgres(t *testing.T) {
	f, bastion := nativeSSHTarget(t, "postgres", "pgx", startTarget(t))
	id := f.refs["x"].ConnectionID
	checkNativeAdmission(t, f, id)
	bastion.assertForwarded(t, 0)
	c, _ := checkNativeTarget(t, f, "SELECT 47 AS native_ssh", "native_ssh", "SELECT pg_backend_pid()")
	checkNativeSSHStatementBoundary(t, f, c)
	checkNativeByteLimit(t, f, id)
	bastion.await(t, 0)
	checkNativeDisable(t, f)
	bastion.await(t, 0)
	checkNativeSSHCancel(t, f, bastion)
}

func TestMCPNativeSSHMySQL(t *testing.T) {
	target, err := tcmysql.Run(t.Context(), "mysql:8.0.36")
	testcontainers.CleanupContainer(t, target)
	mustFor(t)(err)
	dsn, err := target.ConnectionString(t.Context(), "multiStatements=true")
	mustFor(t)(err)
	f, bastion := nativeSSHTarget(t, "mysql", "mysql", dsn)
	c, _ := checkNativeTarget(t, f, "SELECT 47 AS native_ssh", "native_ssh", "SELECT CONNECTION_ID()")
	checkNativeMySQLAdmission(t, f, c, 1064)
	checkNativeMySQLRows(t, f, c)
	checkNativeMySQLCancellation(t, f)
	bastion.await(t, 0)
}

func TestMCPNativeSSHMariaDB(t *testing.T) {
	f, bastion := nativeSSHTarget(t, "mariadb", "mysql", startMariaDB(t))
	checkNativeTarget(t, f, "SELECT 47 AS native_ssh", "native_ssh", "SELECT CONNECTION_ID()")
	bastion.await(t, 0)
}

func TestMCPNativeSSHTiDB(t *testing.T) {
	dsn := startAutoCommitTarget(t, "pingcap/tidb:v7.5.1", "4000/tcp", "mysql", "root@tcp(%s)/test", nil)
	f, bastion := nativeSSHTarget(t, "tidb", "mysql", dsn)
	checkNativeTarget(t, f, "SELECT 47 AS native_ssh", "native_ssh", "SELECT CONNECTION_ID()")
	bastion.await(t, 0)
}

func TestMCPNativeSSHCockroachDB(t *testing.T) {
	f, bastion := nativeSSHTarget(t, "cockroachdb", "pgx", startCockroachDB(t))
	c, _ := checkNativeTarget(t, f, "SELECT 47 AS native_ssh", "native_ssh", "SELECT current_setting('session_id')", true)
	assertNativeSyntaxError(t, c, nativeOneShot(f, "SELECT 1; SELECT 2"), "prepared statement had 2 statements")
	bastion.await(t, 0)
}

func TestMCPNativeSSHYugabyteDB(t *testing.T) {
	dsn := startAutoCommitTarget(t, "yugabytedb/yugabyte:2024.2.11.0-b36", "5433/tcp", "pgx", "postgres://yugabyte:yugabyte@%s/yugabyte?sslmode=disable", []string{"bin/yugabyted", "start", "--background=false"})
	f, bastion := nativeSSHTarget(t, "yugabyte", "pgx", dsn)
	c, id := checkNativeTarget(t, f, "SELECT 47 AS native_ssh", "native_ssh", "SELECT pg_backend_pid()")
	assertNativeSyntaxError(t, c, nativeOneShot(f, "SELECT 1; SELECT 2"), "multiple")
	awaitNativeYSQLBackend(t, f, id.Integer)
	bastion.await(t, 0)
}

func TestMCPNativeSSHSQLServer(t *testing.T) {
	target, err := tcmssql.Run(t.Context(), "mcr.microsoft.com/mssql/server:2022-latest", tcmssql.WithAcceptEULA(), tcmssql.WithPassword("Warden!Test123"), testcontainers.WithEnv(map[string]string{"MSSQL_MEMORY_LIMIT_MB": "2048"}))
	testcontainers.CleanupContainer(t, target)
	mustFor(t)(err)
	dsn, err := target.ConnectionString(t.Context())
	mustFor(t)(err)
	f, bastion := nativeSSHTarget(t, "sqlserver", "sqlserver", dsn)
	var version string
	mustFor(t)(f.admin.QueryRowContext(t.Context(), "SELECT CONVERT(varchar(30), SERVERPROPERTY('ProductVersion'))").Scan(&version))
	t.Logf("Target SQL Server %s", version)
	c := sessionClient(t, f, mcpVersions[0])
	checkSQLServerOneShot(t, f, c)
	bastion.await(t, 0)
	checkSQLServerNativeAffinity(t, f, c)
	bastion.await(t, 0)
	checkSQLServerNativeClose(t, f, c)
	bastion.await(t, 0)
	checkSQLServerNativeCancel(t, f)
	bastion.await(t, 0)
}

func TestMCPNativeSSHRejectsWrongHostKey(t *testing.T) {
	decoy := nativeSSHListen(t)
	b := startNativeTestBastion(t, decoy.Addr().String(), decoy.Addr().String())
	for _, tc := range []struct{ name, pin, diagnostic string }{
		{"wrong pin", "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32)), "host key does not match pinned fingerprint"},
		{"verification disabled", "", "host key verification material required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := b.config
			cfg.Fingerprint = tc.pin
			cfg.InsecureSkipHostKey = true
			runtime, req := nativeSSHRuntime(t, decoy.Addr().String(), cfg)
			_, err := runtime.Open(t.Context(), req)
			var tunnelErr *execution.TunnelError
			if !errors.As(err, &tunnelErr) || !strings.Contains(tunnelErr.Error(), tc.diagnostic) {
				t.Fatalf("expected a host-key verification failure, got %v", err)
			}
			b.assertForwarded(t, 0)
		})
	}
}

func TestMCPNativeSSHOpeningCancellation(t *testing.T) {
	decoy, stalled := nativeSSHListen(t), nativeSSHListen(t)
	b := startNativeTestBastion(t, decoy.Addr().String(), stalled.Addr().String())
	runtime, req := nativeSSHRuntime(t, decoy.Addr().String(), b.config)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := runtime.Open(ctx, req)
		result <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for b.forwarded.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("database handshake did not reach the bastion")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("opening ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("opening still waiting for database handshake")
	}
	b.await(t, 0)
	b.assertForwarded(t, 1)
}

func nativeSSHRuntime(t *testing.T, endpoint string, cfg connection.SSHConfig) (*execution.LocalRuntime, execution.OpenRequest) {
	t.Helper()
	p := tunnelTargetCredentials{credentials.Credentials{Driver: "postgres", DSN: "postgres://fixture:fixture@" + endpoint + "/fixture?sslmode=disable", SSH: &cfg}}
	r := execution.NewLocal(execution.LocalConfig{Credentials: p, Policy: anyTarget{}, IdleTimeout: time.Hour})
	t.Cleanup(r.Shutdown)
	return r, execution.OpenRequest{
		Scope:       execution.Scope{OrgID: "1", WorkspaceID: "1", ConnectionID: "1", AccountID: "1", GrantID: "1"},
		Ephemeral:   true,
		AgentNative: true,
		AgentLimits: execution.AgentSessionLimits{PerGrant: 1, PerAccount: 1, PerConnection: 1},
	}
}

func checkNativeSSHStatementBoundary(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	args := nativeOneShot(f, "SELECT 1")
	args["confirm_execute"] = false
	refuseCall(t, c, "execute_native", args, "confirmation_required")
	refuseCall(t, c, "execute_native", nativeOneShot(f, "COPY edits TO STDOUT"), "native_unavailable")
	assertNativeSyntaxError(t, c, nativeOneShot(f, "SELECT 1; SELECT 2"), "multiple")
}

func checkNativeSSHCancel(t *testing.T, f *targetFixture, bastion *nativeTestBastion) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	done := make(chan error, 1)
	go func() {
		out, err := f.svc.Query.ExecuteNative(ctx, p, query.NativeInput{ConnectionID: f.refs["x"].ConnectionID, SQL: "SELECT pg_sleep(15) /* native_ssh_cancel */", ConfirmExecute: true})
		if out.Outcome != "unknown" {
			err = errors.New("interrupted statement did not return unknown outcome")
		}
		done <- err
	}()
	f.awaitRunning(t, "/* native_ssh_cancel */", 1)
	bastion.await(t, 1)
	before := bastion.forwarded.Load()
	// Do not let the cancellation request reach the target. Cleanup must
	// still disconnect the private tunnel without a database response.
	bastion.refuseForward.Store(true)
	defer bastion.refuseForward.Store(false)
	cancel()
	awaitNativeUnknown(t, done)
	bastion.await(t, 0)
	bastion.assertForwarded(t, before)
}

type tunnelTargetCredentials struct{ target credentials.Credentials }

func (p tunnelTargetCredentials) Resolve(context.Context, credentials.ConnectionRef) (credentials.Credentials, error) {
	return p.target, nil
}

func nativeSSHTarget(t *testing.T, id, driver, dsn string) (*targetFixture, *nativeTestBastion) {
	t.Helper()
	// Reserve an address that cannot reach the database without the bastion.
	// The observer uses the separate real endpoint.
	decoy := nativeSSHListen(t)
	address := decoy.Addr().String()
	var endpoint, tunnelDSN string
	if driver == "mysql" {
		cfg, err := mysqlconfig.ParseDSN(dsn)
		mustFor(t)(err)
		endpoint, cfg.Addr = cfg.Addr, address
		tunnelDSN = cfg.FormatDSN()
	} else {
		u, err := url.Parse(dsn)
		mustFor(t)(err)
		endpoint, u.Host = u.Host, address
		tunnelDSN = u.String()
	}
	b := startNativeTestBastion(t, address, endpoint)
	var direct atomic.Int32
	go func() {
		for {
			conn, err := decoy.Accept()
			if err != nil {
				return
			}
			direct.Add(1)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		if got := direct.Load(); got != 0 {
			t.Errorf("database dialed %d times outside the bastion", got)
		}
	})
	config := b.config
	provider := tunnelTargetCredentials{credentials.Credentials{Driver: id, DSN: tunnelDSN, SSH: &config}}
	f := newActionFixtureAs(t, newTestDeps(t), provider, driver, dsn)
	f.useDriver(t, id)
	if driver == "mysql" || driver == "pgx" {
		logNativeVersion(t, f, id)
	}
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	return f, b
}

type nativeTestBastion struct {
	config        connection.SSHConfig
	active        atomic.Int32
	forwarded     atomic.Int32
	refuseForward atomic.Bool
}

func nativeSSHListen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	mustFor(t)(err)
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func startNativeTestBastion(t *testing.T, address, endpoint string) *nativeTestBastion {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	mustFor(t)(err)
	signer, err := ssh.NewSignerFromKey(key)
	mustFor(t)(err)
	cfg := &ssh.ServerConfig{PasswordCallback: func(m ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if m.User() != "fixture" || string(pass) != "fixture" {
			return nil, errors.New("invalid fixture credentials")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	ln := nativeSSHListen(t)
	addr := ln.Addr().(*net.TCPAddr)
	b := &nativeTestBastion{config: connection.SSHConfig{Host: addr.IP.String(), Port: addr.Port, User: "fixture", AuthMethod: connection.SSHAuthPassword, Password: "fixture", Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())}}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go b.serve(c, cfg, address, endpoint)
		}
	}()
	return b
}

func (b *nativeTestBastion) serve(c net.Conn, cfg *ssh.ServerConfig, address, endpoint string) {
	defer func() { _ = c.Close() }()
	s, channels, requests, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer func() { _ = s.Close() }()
	b.active.Add(1)
	defer b.active.Add(-1)
	go ssh.DiscardRequests(requests)
	for ch := range channels {
		var p struct {
			Host       string
			Port       uint32
			Origin     string
			OriginPort uint32
		}
		if ch.ChannelType() != "direct-tcpip" || ssh.Unmarshal(ch.ExtraData(), &p) != nil || net.JoinHostPort(p.Host, strconv.Itoa(int(p.Port))) != address {
			_ = ch.Reject(ssh.Prohibited, "unexpected fixture target")
			continue
		}
		if b.refuseForward.Load() {
			_ = ch.Reject(ssh.ConnectionFailed, "fixture forwarding unavailable")
			continue
		}
		go b.forward(ch, endpoint)
	}
}

func (b *nativeTestBastion) forward(ch ssh.NewChannel, endpoint string) {
	target, err := net.DialTimeout("tcp", endpoint, 3*time.Second)
	if err != nil {
		_ = ch.Reject(ssh.ConnectionFailed, "fixture target unavailable")
		return
	}
	defer func() { _ = target.Close() }()
	channel, requests, err := ch.Accept()
	if err != nil {
		return
	}
	defer func() { _ = channel.Close() }()
	b.forwarded.Add(1)
	go ssh.DiscardRequests(requests)
	done := make(chan struct{})
	go func() { _, _ = io.Copy(channel, target); _ = channel.Close(); close(done) }()
	_, _ = io.Copy(target, channel)
	_ = target.Close()
	<-done
}

func (b *nativeTestBastion) assertForwarded(t *testing.T, want int32) {
	t.Helper()
	if got := b.forwarded.Load(); got != want {
		t.Fatalf("bastion forwarded %d channels, want %d", got, want)
	}
}

func (b *nativeTestBastion) await(t *testing.T, active int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for b.active.Load() != active {
		if time.Now().After(deadline) {
			t.Fatalf("bastion has %d SSH sessions, want %d", b.active.Load(), active)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if b.forwarded.Load() == 0 {
		t.Fatal("no database connection passed through the bastion")
	}
}
