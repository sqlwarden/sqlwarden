// Package catalog manages connections, workspaces, environments and workspace
// membership. Every service method authorizes the principal itself.
package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/revocation"
	schemaapp "github.com/sqlwarden/internal/schema"
	"github.com/sqlwarden/internal/settings"
	"golang.org/x/crypto/ssh"
)

const connectionTestTimeout = 10 * time.Second

var allSecretNames = [...]credentials.SecretName{
	credentials.SecretPassword,
	credentials.SecretSSHPassword,
	credentials.SecretSSHPrivateKey,
	credentials.SecretSSHPassphrase,
	credentials.SecretTLSClientKey,
}

// ConnRef identifies a connection and the routed hierarchy used to reach it.
// When EnvironmentID is set, the connection must also sit in that environment.
type ConnRef = access.ConnRef

// ScopePath addresses a database, schema, or other scope in a connection's
// metadata tree, such as its default scope.
type ScopePath = metadata.ScopePath

// TLSConfig is a connection's TLS configuration without its private key, which
// is a secret.
type TLSConfig struct {
	Mode          string `json:"mode"`
	ServerName    string `json:"server_name,omitempty"`
	CAPEM         string `json:"ca_pem,omitempty"`
	ClientCertPEM string `json:"client_cert_pem,omitempty"`
}

func (c TLSConfig) empty() bool {
	return strings.TrimSpace(c.Mode) == "" && c.ServerName == "" && c.CAPEM == "" && c.ClientCertPEM == ""
}

// SSHConfig is a connection's SSH tunnel configuration without its password,
// private key and passphrase, which are secrets. InsecureSkipHostKey accepts
// any host key.
type SSHConfig struct {
	Enabled             bool   `json:"enabled"`
	Host                string `json:"host,omitempty"`
	Port                int    `json:"port,omitempty"`
	User                string `json:"user,omitempty"`
	AuthMethod          string `json:"auth_method,omitempty"`
	KnownHostsEntry     string `json:"known_hosts_entry,omitempty"`
	Fingerprint         string `json:"fingerprint,omitempty"`
	InsecureSkipHostKey bool   `json:"insecure_skip_host_key,omitempty"`
}

func (c SSHConfig) empty() bool {
	return !c.Enabled && c.Host == "" && c.Port == 0 && c.User == "" && c.AuthMethod == "" &&
		c.KnownHostsEntry == "" && c.Fingerprint == "" && !c.InsecureSkipHostKey
}

// SecretView describes a connection secret without its value. Revealable
// reports whether the caller may read the value with RevealSecret.
type SecretView struct {
	Set        bool   `json:"set"`
	Source     string `json:"source,omitempty"`
	Revealable bool   `json:"revealable"`
}

// ConnectionView is a connection as the caller sees it. It never contains
// secret values.
//
// Version names the state of the settings and secrets the view was read from.
// Pass it as UpdateInput.ExpectedVersion to refuse saving over a newer state.
type ConnectionView struct {
	ID                   int64                                 `json:"id"`
	Version              string                                `json:"version"`
	WorkspaceID          int64                                 `json:"workspace_id"`
	EnvironmentID        int64                                 `json:"environment_id"`
	Name                 string                                `json:"name"`
	Driver               string                                `json:"driver"`
	Params               engine.Params                         `json:"params"`
	TLSConfig            *TLSConfig                            `json:"tls_config,omitempty"`
	SSHConfig            *SSHConfig                            `json:"ssh_config,omitempty"`
	Secrets              map[credentials.SecretName]SecretView `json:"secrets"`
	AccessMode           string                                `json:"access_mode"`
	SchemaSnapshotPolicy string                                `json:"schema_snapshot_policy"`
	DefaultScope         metadata.ScopePath                    `json:"default_scope,omitempty"`
	ShowSystemSchemas    bool                                  `json:"show_system_schemas"`
	ShowAllDatabases     bool                                  `json:"show_all_databases"`
	NeedsReentry         bool                                  `json:"needs_reentry"`
	CreatedAt            time.Time                             `json:"created_at"`
	UpdatedAt            time.Time                             `json:"updated_at"`
}

// CreateInput describes a new connection. EnvironmentID places the connection,
// and nil selects the default environment. AuthorizationEnvironmentID is the
// environment on which the caller must hold the create permission, and nil
// checks the workspace.
type CreateInput struct {
	OrgID                      int64
	WorkspaceID                int64
	EnvironmentID              *int64
	AuthorizationEnvironmentID *int64
	Name                       string
	Driver                     string
	Params                     engine.Params
	TLSConfig                  *TLSConfig
	SSHConfig                  *SSHConfig
	Secrets                    map[credentials.SecretName]*string
	AccessMode                 string
	DefaultScope               metadata.ScopePath
	ShowSystemSchemas          bool
	ShowAllDatabases           bool
}

// UpdateInput changes the fields that are not nil. Force applies a change of
// the target although database sessions use it, and closes them.
//
// ExpectedVersion is the ConnectionView.Version the caller edited. When it is
// set and the connection has changed since, the update is refused with
// ErrConnectionChanged; Force does not bypass that.
type UpdateInput struct {
	Ref                  ConnRef
	ExpectedVersion      *string
	Name                 *string
	Params               engine.Params
	TLSConfig            *TLSConfig
	SSHConfig            *SSHConfig
	Secrets              map[credentials.SecretName]*string
	AccessMode           *string
	SchemaSnapshotPolicy *string
	DefaultScope         *metadata.ScopePath
	ShowSystemSchemas    *bool
	ShowAllDatabases     *bool
	Force                bool
}

// TestInput describes a connection to probe without saving it. ConnectionID
// names a saved connection whose stored secrets the probe may reuse.
// AuthorizationEnvironmentID has the meaning it has in CreateInput.
type TestInput struct {
	OrgID                      int64
	WorkspaceID                int64
	EnvironmentID              *int64
	AuthorizationEnvironmentID *int64
	ConnectionID               *int64
	Driver                     string
	Params                     engine.Params
	TLSConfig                  *TLSConfig
	SSHConfig                  *SSHConfig
	Secrets                    map[credentials.SecretName]*string
	ParentScope                metadata.ScopePath
}

// TestResult is the outcome of a probe. OK is false when the target could not
// be reached; Error then holds a message without secret values.
type TestResult struct {
	OK                  bool                     `json:"ok"`
	LatencyMS           int64                    `json:"latency_ms"`
	Error               string                   `json:"error,omitempty"`
	ScopeDiscovery      *metadata.ScopeDiscovery `json:"scope_discovery,omitempty"`
	ScopeDiscoveryError string                   `json:"scope_discovery_error,omitempty"`

	// Stage and ErrorCategory describe a failed probe for logs and status
	// mapping; they are never serialized.
	Stage         string `json:"-"`
	ErrorCategory string `json:"-"`
}

// Stages at which a connection probe can fail.
const (
	TestStageDriverInit = "driver_init"
	TestStageSSHTunnel  = "ssh_tunnel"
	TestStageConnect    = "connect"
)

// ConnectFailureCategory names why a connection attempt failed, for logs that
// must not carry the error text: drivers echo hosts, DSNs and secrets in it.
func ConnectFailureCategory(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, settings.ErrTargetDenied):
		return "policy_denied"
	case errors.Is(err, engine.ErrUnknownEngine):
		return "unsupported_driver"
	default:
		return "target_unreachable"
	}
}

// redactSecrets removes the DSN and every supplied secret value from driver
// error text before it is returned to the caller, including the URL-escaped,
// quote-escaped and newline-collapsed forms drivers commonly echo.
func redactSecrets(text, dsn string, secrets map[string]string) string {
	seen := map[string]struct{}{}
	var values []string
	add := func(v string) {
		if v == "" {
			return
		}
		if _, dup := seen[v]; dup {
			return
		}
		seen[v] = struct{}{}
		values = append(values, v)
	}
	for _, raw := range append([]string{dsn}, mapValues(secrets)...) {
		add(raw)
		add(url.QueryEscape(raw))
		add(strings.ReplaceAll(url.QueryEscape(raw), "+", "%20"))
		add(url.PathEscape(raw))
		quoted := strconv.Quote(raw)
		add(quoted[1 : len(quoted)-1])
		add(strings.Join(strings.Fields(raw), " "))
		add(strings.Join(strings.Fields(raw), ""))
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, v := range values {
		text = strings.ReplaceAll(text, v, "[redacted]")
	}
	return text
}

// RedactConnectionError removes resolved connection material from an error
// returned while opening a stored connection.
func RedactConnectionError(text string, creds credentials.Credentials) string {
	secrets := map[string]string{}
	if spec, ok := engine.ConnectionSpecFor(creds.Driver); ok {
		if _, parsed, err := spec.ParseDSN(creds.DSN); err == nil {
			for name, value := range parsed {
				secrets[name] = value
			}
		}
	}
	if creds.TLS != nil {
		secrets[string(credentials.SecretTLSClientKey)] = creds.TLS.ClientKeyPEM
	}
	if creds.SSH != nil {
		secrets[string(credentials.SecretSSHPassword)] = creds.SSH.Password
		secrets[string(credentials.SecretSSHPrivateKey)] = creds.SSH.PrivateKeyPEM
		secrets[string(credentials.SecretSSHPassphrase)] = creds.SSH.Passphrase
	}
	return redactSecrets(text, creds.DSN, secrets)
}

// ConnectErrorRedactor removes a connection's resolved secret values from a
// connect failure message. Callers report driver errors without ever holding
// the secrets themselves. The principal must be able to connect to the
// connection; otherwise the redactor would let any caller test guessed
// secrets against a connection it cannot reach.
type ConnectErrorRedactor interface {
	// RedactConnectError returns message without the secret values of the
	// connection. On an error the caller must not show message.
	RedactConnectError(ctx context.Context, p access.Principal, ref ConnRef, message string) (string, error)
}

// ConnectionAuthorizer resolves a routed connection and authorizes the
// principal against it. *access.Requirer implements it.
type ConnectionAuthorizer interface {
	// Connection returns the connection and its workspace when p holds at least
	// one of anyOf on it.
	Connection(ctx context.Context, p access.Principal, ref access.ConnRef, anyOf ...string) (access.Connection, access.Workspace, error)
}

// connectErrorPermissions are the permissions that open a database session,
// matching the query service's connect gate.
var connectErrorPermissions = []string{access.PermConnExecute, access.PermConnDQL, access.PermConnDML, access.PermConnDDL}

// NewConnectErrorRedactor returns the redactor that authorizes through
// authorizer and resolves secrets through resolver.
func NewConnectErrorRedactor(resolver credentials.Resolver, authorizer ConnectionAuthorizer) ConnectErrorRedactor {
	return connectErrorRedactor{resolver: resolver, authorizer: authorizer}
}

type connectErrorRedactor struct {
	resolver   credentials.Resolver
	authorizer ConnectionAuthorizer
}

// RedactConnectError implements [ConnectErrorRedactor].
func (r connectErrorRedactor) RedactConnectError(ctx context.Context, p access.Principal, ref ConnRef, message string) (string, error) {
	conn, _, err := r.authorizer.Connection(ctx, p, ref, connectErrorPermissions...)
	if err != nil {
		return "", err
	}
	resolved, err := r.resolver.Resolve(ctx, credentials.ConnectionRef{
		OrgID:        strconv.FormatInt(ref.OrgID, 10),
		WorkspaceID:  strconv.FormatInt(conn.WorkspaceID, 10),
		ConnectionID: strconv.FormatInt(conn.ID, 10),
	})
	if err != nil {
		return "", err
	}
	return RedactConnectionError(message, resolved), nil
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// Audit actions of connection management.
const (
	ActionConnectionCreated = "connection.created"
	ActionConnectionUpdated = "connection.updated"
	ActionConnectionDeleted = "connection.deleted"
)

// Store is the connection metadata the service reads and writes.
type Store interface {
	// GetOrg returns the organization, or false when it does not exist.
	GetOrg(ctx context.Context, id int64) (database.Organization, bool, error)
	// IsOrgMember reports whether the account belongs to the organization.
	IsOrgMember(ctx context.Context, orgID, accountID int64) (bool, error)
	// IsEffectiveWorkspaceMember reports whether the account belongs to the
	// workspace directly or through a team.
	IsEffectiveWorkspaceMember(ctx context.Context, orgID, workspaceID, accountID int64) (bool, error)
	// GetWorkspace returns the workspace, or false when it does not exist.
	GetWorkspace(ctx context.Context, id int64) (database.Workspace, bool, error)
	// GetEnvironment returns the environment, or false when it does not exist.
	GetEnvironment(ctx context.Context, id int64) (database.Environment, bool, error)
	// GetConnection returns the connection, or false when it does not exist.
	GetConnection(ctx context.Context, id int64) (database.Connection, bool, error)
	// ListConnectionSecretValues returns the source and ciphertext of every
	// secret, keyed by secret name.
	ListConnectionSecretValues(ctx context.Context, connectionID int64) (sources, ciphertexts map[string]string, err error)
	// CreateConnection inserts the connection and runs fn in the same
	// transaction; nothing is stored when fn fails.
	CreateConnection(ctx context.Context, in database.NewConnection, fn func(ctx context.Context, tx database.ConnectionTx, conn database.Connection) error) (database.Connection, error)
	// UpdateConnectionLocked runs fn in one transaction holding the
	// connection's row lock, with the row read under that lock.
	UpdateConnectionLocked(ctx context.Context, id int64, fn func(ctx context.Context, tx database.ConnectionTx, current database.Connection, found bool) error) error
	// DeleteConnection deletes the connection. A missing connection is not an
	// error.
	DeleteConnection(ctx context.Context, id int64) error
	// DeleteSchemaCache drops the stored schema snapshots of the connection.
	DeleteSchemaCache(ctx context.Context, connectionID int64) error
}

// TargetPolicy decides which targets connections may point to.
type TargetPolicy interface {
	// Check returns an error when the instance does not allow connecting to
	// dsn. The dsn may contain secrets and must not be logged.
	Check(ctx context.Context, driver, dsn string) error
}

// SessionRevoker closes database sessions after access to them changed.
// Implementations queue a retry when revocation fails.
type SessionRevoker interface {
	revocation.Revoker
	// CountForConnection returns the number of database sessions on the
	// connection.
	CountForConnection(ctx context.Context, connectionID string) (int, error)
}

// SchemaCache drops a connection's in-memory schema state in this process and
// announces the drop to the others.
type SchemaCache interface {
	// PurgeConnection drops all cached schema state of the connection.
	PurgeConnection(connectionID int64)
}

// AncestryInvalidator drops cached resource ancestry, which would otherwise
// keep authorizing a deleted resource.
type AncestryInvalidator interface {
	// InvalidateAncestry drops the cached ancestry of one resource. Descendants
	// need their own call.
	InvalidateAncestry(resourceType string, resourceID int64)
}

// PolicyCache drops cached policy after workspace bindings or memberships
// change.
type PolicyCache interface {
	// InvalidateOrgPolicy drops the cached roles and bindings of the
	// organization.
	InvalidateOrgPolicy(orgID int64)
	// InvalidatePrincipals drops the cached memberships of the account in the
	// organization.
	InvalidatePrincipals(orgID, accountID int64)
}

// Deps are the ports of a Service.
type Deps struct {
	Store Store
	// Workspaces stores workspaces, environments, and workspace membership.
	Workspaces   WorkspaceStore
	Cache        PolicyCache
	Credentials  credentials.Provider
	Writer       credentials.Writer
	RevealPolicy credentials.RevealPolicy
	Audit        audit.Writer
	Logger       *slog.Logger
	TargetPolicy TargetPolicy
	Prober       execution.Prober
	// ProbeLimits bounds the result size of a connection test probe. When
	// nil, probes run without limits.
	ProbeLimits ProbeLimits
	Revoker     SessionRevoker
	// Schema, when set, is purged after an update that changes what the
	// connection's schema reflects and after a delete.
	Schema     SchemaCache
	Ancestry   AncestryInvalidator
	SpecLookup credentials.SpecLookup
	Requirer   *access.Requirer
}

// ProbeLimits resolves the result limits that apply in a workspace.
type ProbeLimits interface {
	// ForWorkspace returns the limits in effect for the organization of ws.
	ForWorkspace(ctx context.Context, ws access.Workspace) (execution.Limits, error)
}

// Service implements the catalog use cases. It is safe for concurrent use.
type Service struct {
	deps Deps
}

// New returns a Service. A nil Logger discards logs and a nil SpecLookup uses
// the registered engines.
func New(deps Deps) *Service {
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.NewTextHandler(discardWriter{}, nil))
	}
	if deps.SpecLookup == nil {
		deps.SpecLookup = engine.ConnectionSpecFor
	}
	return &Service{deps: deps}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

// Create stores a connection with its secrets in one transaction after checking
// the target policy. It does not connect to the target.
func (s *Service) Create(ctx context.Context, p access.Principal, in CreateInput) (ConnectionView, error) {
	ctx = access.BeginOperation(ctx)
	ws, err := s.authorizeCreate(ctx, p, in.OrgID, in.WorkspaceID, in.AuthorizationEnvironmentID)
	if err != nil {
		return ConnectionView{}, err
	}
	if in.EnvironmentID != nil {
		if err := s.requireEnvironmentOwnership(ctx, in.WorkspaceID, *in.EnvironmentID); err != nil {
			return ConnectionView{}, err
		}
	}
	if err := normalizeCreateInput(&in); err != nil {
		return ConnectionView{}, err
	}
	params, spec, err := s.validateParams(in.Driver, in.Params)
	if err != nil {
		return ConnectionView{}, err
	}
	plainSecrets, err := inputSecretValues(in.Secrets)
	if err != nil {
		return ConnectionView{}, err
	}
	if err := validateTLS(in.Driver, in.TLSConfig, plainSecrets); err != nil {
		return ConnectionView{}, err
	}
	if err := validateSSH(in.Driver, in.SSHConfig, plainSecrets); err != nil {
		return ConnectionView{}, err
	}
	dsn, err := spec.BuildDSN(params, engine.Secrets(plainSecrets))
	if err != nil {
		return ConnectionView{}, validationError("params", "Connection parameters are invalid.")
	}
	if s.deps.TargetPolicy != nil {
		if err := s.deps.TargetPolicy.Check(ctx, in.Driver, dsn); err != nil {
			return ConnectionView{}, err
		}
	}

	showSystemSchemas := in.ShowSystemSchemas && driverSupportsSystemSchemas(in.Driver)
	set, _ := engine.Describe(in.Driver)
	showAllDatabases := resolveShowAllDatabases(set.Tree, in.DefaultScope, in.ShowAllDatabases)
	tlsRaw, sshRaw, err := encodeConfigs(in.TLSConfig, in.SSHConfig)
	if err != nil {
		return ConnectionView{}, err
	}
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return ConnectionView{}, errors.New("catalog: encode connection parameters")
	}
	writer, err := s.transactionalWriter(in.Secrets)
	if err != nil {
		return ConnectionView{}, err
	}
	conn, err := s.deps.Store.CreateConnection(ctx, database.NewConnection{
		WorkspaceID: ws.ID, EnvironmentID: in.EnvironmentID, Name: in.Name, Driver: in.Driver, AccessMode: in.AccessMode,
		DefaultScope: in.DefaultScope, ShowSystemSchemas: showSystemSchemas, ShowAllDatabases: showAllDatabases,
		Params: paramsRaw, TLSConfig: tlsRaw, SSHConfig: sshRaw,
	}, func(ctx context.Context, tx database.ConnectionTx, conn database.Connection) error {
		ref := ConnRef{OrgID: in.OrgID, WorkspaceID: in.WorkspaceID, EnvironmentID: in.EnvironmentID, ConnectionID: conn.ID}
		return writeSecrets(ctx, writer, tx, credentialsRef(ref), in.Secrets)
	})
	if err != nil {
		return ConnectionView{}, err
	}
	ref := ConnRef{OrgID: in.OrgID, WorkspaceID: in.WorkspaceID, EnvironmentID: in.EnvironmentID, ConnectionID: conn.ID}
	s.emitConnectionEvent(ctx, p, ref.OrgID, ActionConnectionCreated, conn, nil)
	s.deps.Logger.Info("connection created", "connection_id", conn.ID, "workspace_id", conn.WorkspaceID, "driver", conn.Driver, "access_mode", conn.AccessMode)
	view, err := s.connectionView(ctx, p, ref, ws, conn)
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "created connection could not be read back", "connection_id", conn.ID, "error", err)
		return ConnectionView{}, err
	}
	return view, nil
}

func normalizeCreateInput(in *CreateInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Driver = strings.TrimSpace(in.Driver)
	if in.Name == "" {
		return validationError("name", "Name is required.")
	}
	if in.Driver == "" {
		return validationError("driver", "Database type is required.")
	}
	if in.AccessMode == "" {
		in.AccessMode = "open"
	}
	if in.AccessMode != "open" && in.AccessMode != "restricted" {
		return validationError("access_mode", "Access mode must be open or restricted.")
	}
	return nil
}

// Get returns the connection when p may read it. Secrets are described, never
// returned.
func (s *Service) Get(ctx context.Context, p access.Principal, ref ConnRef) (ConnectionView, error) {
	ctx = access.BeginOperation(ctx)
	conn, ws, err := s.loadConnection(ctx, p, ref, access.PermConnRead)
	if err != nil {
		return ConnectionView{}, err
	}
	return s.connectionView(ctx, p, ref, ws, conn)
}

// updateAttempts bounds how often Update replans after the connection changed
// between planning and taking its row lock.
const updateAttempts = 3

// errConnectionMoved reports, inside the update transaction, that the row or
// secrets read under the lock differ from the state the update was planned on.
var errConnectionMoved = errors.New("catalog: connection changed while the update was planned")

// UpdateResult is the outcome of Update. Connection is the connection as saved,
// with the version a next update can expect, or nil when the principal may
// update the connection but not read it. Revocation reports the database
// sessions the update closed.
type UpdateResult struct {
	Connection *ConnectionView
	Revocation revocation.Status
}

// Update changes the connection's settings. A change that moves the target or
// its scope while database sessions are open or being opened requires in.Force,
// and then closes them. Sessions that began to open after that check are closed
// too.
//
// The update is planned from a snapshot of the row and its secrets, because
// planning consults authorization, the credential provider and the session
// runtime, which cannot run inside the metadata transaction. The writes then
// run in one transaction under the connection row lock, and only when the row
// and secrets read under that lock still equal the snapshot; otherwise the
// update is planned again from the newer state. in.ExpectedVersion is compared
// with each snapshot, so it holds for the state the update commits on.
func (s *Service) Update(ctx context.Context, p access.Principal, in UpdateInput) (UpdateResult, error) {
	ctx = access.BeginOperation(ctx)
	ref := in.Ref

	var none UpdateResult
	conn, ws, err := s.loadConnection(ctx, p, ref, access.PermConnUpdate)
	if err != nil {
		return none, err
	}
	if err := normalizeUpdateInput(&in); err != nil {
		return none, err
	}
	writer, err := s.transactionalWriter(in.Secrets)
	if err != nil {
		return none, err
	}

	readable := s.deps.Requirer.Can(ctx, p, ref.OrgID, ws.OwnerType, "connection", conn.ID, access.PermConnRead)
	saved, err := s.saveUpdate(ctx, p, ws, conn, writer, in)
	if err != nil {
		return none, err
	}
	conn, plan := saved.before, saved.plan

	if conn.HasLegacyColumns() && in.Params != nil {
		s.deps.Logger.Info("legacy connection re-entered", "connection_id", conn.ID)
	}
	var result UpdateResult
	if s.updateEndsSessions(ctx, conn.ID, plan) {
		result.Revocation = revocation.Revoke(ctx, s.deps.Revoker, s.deps.Logger, revocation.Connection(conn.ID))
	}
	s.emitConnectionEvent(ctx, p, ref.OrgID, ActionConnectionUpdated, conn, changedUpdateFields(in))
	if plan.targetChanged || plan.snapshotsDisabled {
		if err := s.purgeSchema(ctx, conn.ID); err != nil {
			return none, err
		}
	}
	s.deps.Logger.Info("connection updated", "connection_id", conn.ID, "target_changed", plan.targetChanged, "scope_changed", plan.scopeChanged, "sessions_revoked", result.Revocation.Revoked, "session_revocation_pending", result.Revocation.Pending)
	if !readable {
		return result, nil
	}
	view, err := s.storedConnectionView(ctx, saved.gate, saved.after)
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "updated connection could not be read back", "connection_id", conn.ID, "error", err)
		return none, err
	}
	result.Connection = &view
	return result, nil
}

// updateEndsSessions reports whether the committed update leaves database
// sessions that no longer match the connection. The gate in planUpdate counted
// them before the commit, so an update that moved the target counts again: a
// session that began to open in between can still use the old settings.
func (s *Service) updateEndsSessions(ctx context.Context, connectionID int64, plan connectionUpdate) bool {
	if plan.dropSessions || plan.restricted {
		return true
	}
	if s.deps.Revoker == nil || (!plan.targetChanged && !plan.scopeChanged) {
		return false
	}
	active, err := s.deps.Revoker.CountForConnection(context.WithoutCancel(ctx), strconv.FormatInt(connectionID, 10))
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "database sessions could not be counted after a connection update; ending them", "connection_id", connectionID, "error", err)
		return true
	}
	return active > 0
}

// savedUpdate is a committed update: the row it was planned on, the connection
// it left, and the gate that decided on revealing secrets while planning.
type savedUpdate struct {
	before database.Connection
	after  storedConnection
	plan   connectionUpdate
	gate   *revealGate
}

// saveUpdate plans and commits the update, planning again when the connection
// changed in between. conn is the row the first plan starts from.
func (s *Service) saveUpdate(ctx context.Context, p access.Principal, ws access.Workspace, conn database.Connection, writer credentials.TransactionalWriter, in UpdateInput) (savedUpdate, error) {
	ref := in.Ref

	var none savedUpdate
	var after storedConnection
	for attempt := 1; ; attempt++ {
		sources, ciphertexts, err := s.deps.Store.ListConnectionSecretValues(ctx, conn.ID)
		if err != nil {
			return none, err
		}
		// Checked before planning: settings the caller took from an older state
		// would otherwise be refused for a misleading reason.
		if err := checkExpectedVersion(in.ExpectedVersion, conn, sources, ciphertexts); err != nil {
			return none, err
		}
		gate := &revealGate{service: s, principal: p, ref: ref, ownerType: ws.OwnerType}
		plan, err := s.planUpdate(ctx, gate, conn, in)
		if err != nil {
			return none, err
		}
		err = s.deps.Store.UpdateConnectionLocked(ctx, conn.ID, func(ctx context.Context, tx database.ConnectionTx, current database.Connection, found bool) error {
			if !found || current.WorkspaceID != ws.ID {
				return ErrNotFound
			}
			currentSources, currentCiphertexts, err := tx.ListConnectionSecretValues(ctx, conn.ID)
			if err != nil {
				return err
			}
			if !sameConnectionState(conn, current) || !maps.Equal(sources, currentSources) || !maps.Equal(ciphertexts, currentCiphertexts) {
				return errConnectionMoved
			}
			if err := s.applyUpdate(ctx, tx, writer, ref, conn, plan, in); err != nil {
				return err
			}
			after, err = readStoredConnection(ctx, tx, conn.ID)
			return err
		})
		if !errors.Is(err, errConnectionMoved) {
			if err != nil {
				return none, err
			}
			return savedUpdate{before: conn, after: after, plan: plan, gate: gate}, nil
		}
		if attempt == updateAttempts {
			s.deps.Logger.WarnContext(ctx, "connection update gave up after concurrent changes", "connection_id", conn.ID, "attempts", attempt)
			return none, ErrConnectionChanged
		}
		s.deps.Logger.InfoContext(ctx, "connection changed during update; replanning", "connection_id", conn.ID, "attempt", attempt)
		reloaded, found, err := s.deps.Store.GetConnection(ctx, conn.ID)
		if err != nil {
			return none, err
		}
		if !found || reloaded.WorkspaceID != ws.ID {
			return none, ErrNotFound
		}
		conn = reloaded
	}
}

func normalizeUpdateInput(in *UpdateInput) error {
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return validationError("name", "Name must not be empty.")
		}
		in.Name = &name
	}
	if in.AccessMode != nil && *in.AccessMode != "open" && *in.AccessMode != "restricted" {
		return validationError("access_mode", "Access mode must be open or restricted.")
	}
	if in.SchemaSnapshotPolicy != nil && *in.SchemaSnapshotPolicy != database.SchemaSnapshotPolicyInherit && *in.SchemaSnapshotPolicy != database.SchemaSnapshotPolicyDisabled {
		return validationError("schema_snapshot_policy", "Schema snapshot policy must be inherit or disabled.")
	}
	if in.Name == nil && in.Params == nil && in.TLSConfig == nil && in.SSHConfig == nil && in.Secrets == nil && in.AccessMode == nil && in.SchemaSnapshotPolicy == nil && in.DefaultScope == nil && in.ShowSystemSchemas == nil && in.ShowAllDatabases == nil {
		return validationError("request", "At least one setting is required.")
	}
	return nil
}

// connectionUpdate is the outcome of planning an update against one state of
// the connection.
type connectionUpdate struct {
	name              string
	accessMode        string
	snapshotPolicy    string
	defaultScope      metadata.ScopePath
	showSystemSchemas bool
	showAllDatabases  bool
	params            json.RawMessage
	tlsConfig         json.RawMessage
	sshConfig         json.RawMessage

	targetChanged     bool
	scopeChanged      bool
	dropSessions      bool
	restricted        bool
	snapshotsDisabled bool
}

// planUpdate validates in against conn and decides what the update writes and
// which database sessions it invalidates. It writes nothing.
func (s *Service) planUpdate(ctx context.Context, gate *revealGate, conn database.Connection, in UpdateInput) (connectionUpdate, error) {
	var none connectionUpdate
	target, err := s.planTarget(ctx, gate, conn, in)
	if err != nil {
		return none, err
	}
	plan := planSettings(conn, in)
	plan.targetChanged = target.changed
	if plan.targetChanged || plan.scopeChanged {
		if s.deps.Revoker != nil {
			active, err := s.deps.Revoker.CountForConnection(ctx, strconv.FormatInt(conn.ID, 10))
			if err != nil {
				return none, err
			}
			if active > 0 && !in.Force {
				return none, ErrActiveSessions
			}
			plan.dropSessions = active > 0 && in.Force
		}
	}
	plan.params, err = json.Marshal(target.params)
	if err != nil {
		return none, errors.New("catalog: encode connection parameters")
	}
	plan.tlsConfig, plan.sshConfig, err = encodeConfigs(target.tls, target.ssh)
	if err != nil {
		return none, err
	}
	return plan, nil
}

// targetUpdate is the target configuration an update leaves the connection
// with. changed reports whether database sessions no longer match it.
type targetUpdate struct {
	params  engine.Params
	tls     *TLSConfig
	ssh     *SSHConfig
	changed bool
}

// planTarget validates the parameters, transport configuration and secrets the
// update leaves the connection with, and refuses to point a stored secret at a
// target the principal could not have revealed it to.
func (s *Service) planTarget(ctx context.Context, gate *revealGate, conn database.Connection, in UpdateInput) (targetUpdate, error) {
	ref := gate.ref
	var none targetUpdate
	currentParams, currentTLS, currentSSH, err := decodeConfigs(conn)
	if err != nil {
		return none, err
	}
	next := targetUpdate{params: currentParams, tls: currentTLS, ssh: currentSSH}
	if in.Params != nil {
		next.params = in.Params
	}
	if in.TLSConfig != nil {
		next.tls = in.TLSConfig
	}
	if in.SSHConfig != nil {
		next.ssh = in.SSHConfig
	}
	var spec engine.ConnectionSpec
	next.params, spec, err = s.validateParams(conn.Driver, next.params)
	if err != nil {
		return none, err
	}
	plainChanges, err := inputSecretValues(in.Secrets)
	if err != nil {
		return none, err
	}
	// The checks below share one read of the secret states. A secret written
	// while they run makes the update plan again, so they need no newer read.
	states := sync.OnceValues(func() (secretStates, error) { return s.describeSecrets(ctx, ref) })
	if err := rejectReferenceSecretChanges(states, in.Secrets); err != nil {
		return none, err
	}
	baseline := currentParams
	if normalized, _, err := s.validateParams(conn.Driver, currentParams); err == nil {
		baseline = normalized
	}
	currentTarget := canonicalConnectionTarget(baseline, currentTLS, currentSSH)
	nextTarget := canonicalConnectionTarget(next.params, next.tls, next.ssh)
	if connectionTargetChanged(spec, currentTarget, nextTarget) {
		if err := requireSecretsResupplied(ctx, states, in.Secrets, gate); err != nil {
			return none, err
		}
	}
	if err := s.validateUpdatedTransport(ctx, ref, states, conn.Driver, next, in, plainChanges); err != nil {
		return none, err
	}
	dsn, err := spec.BuildDSN(next.params, engine.Secrets(plainChanges))
	if err != nil {
		return none, validationError("params", "Connection parameters are invalid.")
	}
	if s.deps.TargetPolicy != nil {
		if err := s.deps.TargetPolicy.Check(ctx, conn.Driver, dsn); err != nil {
			return none, err
		}
	}
	paramsChanged := in.Params != nil && !equalParams(currentTarget.Params, nextTarget.Params)
	// A rotated TLS or SSH secret changes how database sessions reach the target
	// even when the stored configuration is identical, so it is gated like a move.
	next.changed = paramsChanged || currentTarget.TLS != nextTarget.TLS || currentTarget.SSH != nextTarget.SSH ||
		secretChanged(in.Secrets, credentials.SecretPassword) || tlsSecretChanged(in.Secrets) || sshSecretChanged(in.Secrets)
	return next, nil
}

// validateUpdatedTransport checks the TLS and SSH configuration the update
// touches against the secrets it leaves in place. Stored secrets are opened
// only when one of them is touched.
func (s *Service) validateUpdatedTransport(ctx context.Context, ref ConnRef, states secretStatesReader, driver string, next targetUpdate, in UpdateInput, plainChanges map[string]string) error {
	tlsInputsChanged := in.TLSConfig != nil || tlsSecretChanged(in.Secrets)
	sshInputsChanged := in.SSHConfig != nil || sshSecretChanged(in.Secrets)
	if !tlsInputsChanged && !sshInputsChanged {
		return nil
	}
	secrets, err := s.mergeStoredSecrets(ctx, ref, states, in.Secrets, plainChanges)
	if err != nil {
		return err
	}
	if tlsInputsChanged {
		if err := validateTLS(driver, next.tls, secrets); err != nil {
			return err
		}
	}
	if sshInputsChanged {
		return validateSSH(driver, next.ssh, secrets)
	}
	return nil
}

// planSettings resolves the settings outside the connection target.
func planSettings(conn database.Connection, in UpdateInput) connectionUpdate {
	plan := connectionUpdate{
		name: conn.Name, accessMode: conn.AccessMode, snapshotPolicy: conn.SchemaSnapshotPolicy, defaultScope: conn.DefaultScope,
		showSystemSchemas: conn.ShowSystemSchemas, showAllDatabases: conn.ShowAllDatabases,
	}
	if in.Name != nil {
		plan.name = *in.Name
	}
	if in.AccessMode != nil {
		plan.accessMode = *in.AccessMode
	}
	if plan.snapshotPolicy == "" {
		plan.snapshotPolicy = database.SchemaSnapshotPolicyInherit
	}
	if in.SchemaSnapshotPolicy != nil {
		plan.snapshotPolicy = *in.SchemaSnapshotPolicy
	}
	if in.DefaultScope != nil {
		plan.defaultScope = *in.DefaultScope
	}
	if in.ShowSystemSchemas != nil {
		plan.showSystemSchemas = *in.ShowSystemSchemas
	}
	plan.showSystemSchemas = plan.showSystemSchemas && driverSupportsSystemSchemas(conn.Driver)
	if in.ShowAllDatabases != nil {
		plan.showAllDatabases = *in.ShowAllDatabases
	}
	set, _ := engine.Describe(conn.Driver)
	plan.showAllDatabases = resolveShowAllDatabases(set.Tree, plan.defaultScope, plan.showAllDatabases)

	plan.scopeChanged = plan.defaultScope != conn.DefaultScope
	// Restricting an open connection withdraws access from every workspace
	// member who is not a connection member, so its database sessions are closed
	// and members reconnect.
	plan.restricted = conn.AccessMode != "restricted" && plan.accessMode == "restricted"
	plan.snapshotsDisabled = conn.SchemaSnapshotPolicy != database.SchemaSnapshotPolicyDisabled && plan.snapshotPolicy == database.SchemaSnapshotPolicyDisabled
	return plan
}

// applyUpdate writes a planned update through tx.
func (s *Service) applyUpdate(ctx context.Context, tx database.ConnectionTx, writer credentials.TransactionalWriter, ref ConnRef, conn database.Connection, plan connectionUpdate, in UpdateInput) error {
	if err := tx.UpdateConnectionWithScopeAndPolicy(ctx, conn.ID, plan.name, plan.accessMode, plan.snapshotPolicy, plan.defaultScope, plan.showSystemSchemas, plan.showAllDatabases); err != nil {
		return err
	}
	if err := tx.UpdateConnectionStructured(ctx, conn.ID, plan.params, plan.tlsConfig, plan.sshConfig); err != nil {
		return err
	}
	if err := writeSecrets(ctx, writer, tx, credentialsRef(ref), in.Secrets); err != nil {
		return err
	}
	// A row startup could not convert keeps its legacy columns until the
	// connection settings are supplied again; only then is it usable.
	if conn.HasLegacyColumns() && in.Params != nil {
		return tx.ClearLegacyConnectionColumns(ctx, conn.ID)
	}
	return nil
}

// sameConnectionState reports whether two reads of a connection row carry the
// same settings, ignoring timestamps.
func sameConnectionState(a, b database.Connection) bool {
	return a.ID == b.ID && a.WorkspaceID == b.WorkspaceID && a.EnvironmentID == b.EnvironmentID &&
		a.Name == b.Name && a.Driver == b.Driver && a.AccessMode == b.AccessMode &&
		a.SchemaSnapshotPolicy == b.SchemaSnapshotPolicy && a.DefaultScope == b.DefaultScope &&
		a.ShowSystemSchemas == b.ShowSystemSchemas && a.ShowAllDatabases == b.ShowAllDatabases &&
		bytes.Equal(a.Params, b.Params) && bytes.Equal(a.TLSConfig, b.TLSConfig) && bytes.Equal(a.SSHConfig, b.SSHConfig) &&
		a.DSNEncrypted == b.DSNEncrypted && a.TLSConfigEncrypted == b.TLSConfigEncrypted && a.SSHConfigEncrypted == b.SSHConfigEncrypted
}

// changedUpdateFields names the settings an update touches, never their values.
func changedUpdateFields(in UpdateInput) []string {
	var fields []string
	for _, f := range []struct {
		name    string
		changed bool
	}{
		{"name", in.Name != nil},
		{"params", in.Params != nil},
		{"tls_config", in.TLSConfig != nil},
		{"ssh_config", in.SSHConfig != nil},
		{"secrets", in.Secrets != nil},
		{"access_mode", in.AccessMode != nil},
		{"schema_snapshot_policy", in.SchemaSnapshotPolicy != nil},
		{"default_scope", in.DefaultScope != nil},
		{"show_system_schemas", in.ShowSystemSchemas != nil},
		{"show_all_databases", in.ShowAllDatabases != nil},
	} {
		if f.changed {
			fields = append(fields, f.name)
		}
	}
	return fields
}

// emitConnectionEvent records a success event on a best-effort basis; a failed
// audit write must not undo or fail a change that already committed. Metadata
// carries identifiers and the engine only, never parameters, DSNs or secrets.
func (s *Service) emitConnectionEvent(ctx context.Context, p access.Principal, orgID int64, action string, conn database.Connection, changed []string) {
	if s.deps.Audit == nil {
		return
	}
	meta := map[string]string{
		"workspace_id":   strconv.FormatInt(conn.WorkspaceID, 10),
		"environment_id": strconv.FormatInt(conn.EnvironmentID, 10),
		"engine":         conn.Driver,
	}
	if len(changed) > 0 {
		meta["changed"] = strings.Join(changed, ",")
	}
	err := audit.Emit(ctx, s.deps.Audit, audit.Event{
		OrgID:      &orgID,
		Actor:      audit.ActorFromPrincipal(p),
		Action:     action,
		Resource:   "connection",
		ResourceID: strconv.FormatInt(conn.ID, 10),
		Outcome:    audit.OutcomeSuccess,
		Metadata:   audit.WithRequestMetadata(p, meta),
	})
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "connection audit failed", "action", action, "org_id", orgID, "connection_id", conn.ID, "error", err)
	}
}

// purgeSchema drops the connection's stored and in-memory schema state. It
// runs only after the change committed, so a rejected update leaves a schema
// that still matches the unchanged target. The in-memory purge runs even when
// the stored purge fails, so this process stops serving it either way.
func (s *Service) purgeSchema(ctx context.Context, connectionID int64) error {
	err := s.deps.Store.DeleteSchemaCache(context.WithoutCancel(ctx), connectionID)
	if s.deps.Schema != nil {
		s.deps.Schema.PurgeConnection(connectionID)
	}
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "connection schema cache purge failed", "connection_id", connectionID, "error", err)
	}
	return err
}

// Delete deletes the connection and closes its database sessions; the returned
// status reports that revocation.
func (s *Service) Delete(ctx context.Context, p access.Principal, ref ConnRef) (revocation.Status, error) {
	conn, _, err := s.loadConnection(ctx, p, ref, access.PermConnDelete)
	if err != nil {
		return revocation.Status{}, err
	}
	if err := s.deps.Store.DeleteConnection(ctx, conn.ID); err != nil {
		return revocation.Status{}, err
	}
	if s.deps.Ancestry != nil {
		s.deps.Ancestry.InvalidateAncestry("connection", conn.ID)
	}
	status := revocation.Revoke(ctx, s.deps.Revoker, s.deps.Logger, revocation.Connection(conn.ID))
	if s.deps.Schema != nil {
		s.deps.Schema.PurgeConnection(conn.ID)
	}
	s.emitConnectionEvent(ctx, p, ref.OrgID, ActionConnectionDeleted, conn, nil)
	s.deps.Logger.Info("connection deleted", "connection_id", conn.ID, "workspace_id", conn.WorkspaceID, "driver", conn.Driver, "sessions_revoked", status.Revoked, "session_revocation_pending", status.Pending)
	return status, nil
}

// Test probes the connection settings in the input without saving them. A
// failure to reach the target is reported in the result, not as an error.
func (s *Service) Test(ctx context.Context, p access.Principal, in TestInput) (TestResult, error) {
	ctx = access.BeginOperation(ctx)
	ws, err := s.authorizeCreate(ctx, p, in.OrgID, in.WorkspaceID, in.AuthorizationEnvironmentID)
	if err != nil {
		return TestResult{}, err
	}
	if in.EnvironmentID != nil {
		if err := s.requireEnvironmentOwnership(ctx, in.WorkspaceID, *in.EnvironmentID); err != nil {
			return TestResult{}, err
		}
	}
	var stored *storedTestConnection
	if in.ConnectionID != nil {
		ref := ConnRef{OrgID: in.OrgID, WorkspaceID: in.WorkspaceID, EnvironmentID: in.EnvironmentID, ConnectionID: *in.ConnectionID}
		conn, ws, err := s.loadConnection(ctx, p, ref, access.PermConnRead)
		if err != nil {
			return TestResult{}, err
		}
		stored = &storedTestConnection{ref: ref, conn: conn, ownerType: ws.OwnerType}
		if in.Driver == "" {
			in.Driver = conn.Driver
		}
	}
	if driver := strings.TrimSpace(in.Driver); driver != "" {
		if _, found := s.deps.SpecLookup(driver); !found {
			if _, initErr := engine.New(driver); initErr != nil {
				return TestResult{Stage: TestStageDriverInit, ErrorCategory: ConnectFailureCategory(initErr), Error: initErr.Error()}, nil
			}
		}
	}
	creds, plainSecrets, err := s.testCredentials(ctx, p, in, stored)
	if err != nil {
		return TestResult{}, err
	}
	if s.deps.Prober == nil {
		return TestResult{}, errors.New("catalog: connection prober is not configured")
	}
	var limits execution.Limits
	if s.deps.ProbeLimits != nil {
		if limits, err = s.deps.ProbeLimits.ForWorkspace(ctx, ws); err != nil {
			return TestResult{}, err
		}
	}
	scope := execution.Scope{OrgID: strconv.FormatInt(in.OrgID, 10), WorkspaceID: strconv.FormatInt(in.WorkspaceID, 10), AccountID: strconv.FormatInt(p.Subject.ID, 10)}
	return s.probe(ctx, scope, creds, limits, in.ParentScope, plainSecrets)
}

// storedTestConnection is the saved connection a test may reuse secrets from.
type storedTestConnection struct {
	ref       ConnRef
	conn      database.Connection
	ownerType string
}

// testCredentials validates the tested settings against the engine spec and
// the target policy. It also returns the plain secret values, which the caller
// needs to redact errors.
func (s *Service) testCredentials(ctx context.Context, p access.Principal, in TestInput, stored *storedTestConnection) (credentials.Credentials, map[string]string, error) {
	params, spec, err := s.validateParams(in.Driver, in.Params)
	if err != nil {
		return credentials.Credentials{}, nil, err
	}
	plainSecrets, err := inputSecretValues(in.Secrets)
	if err != nil {
		return credentials.Credentials{}, nil, err
	}
	if stored != nil {
		gate := &revealGate{service: s, principal: p, ref: stored.ref, ownerType: stored.ownerType}
		if err := s.fillStoredSecretsForTest(ctx, stored.ref, stored.conn, in, params, spec, plainSecrets, gate); err != nil {
			return credentials.Credentials{}, nil, err
		}
	}
	if err := validateTLS(in.Driver, in.TLSConfig, plainSecrets); err != nil {
		return credentials.Credentials{}, nil, err
	}
	if err := validateSSH(in.Driver, in.SSHConfig, plainSecrets); err != nil {
		return credentials.Credentials{}, nil, err
	}
	dsn, err := spec.BuildDSN(params, engine.Secrets(plainSecrets))
	if err != nil {
		return credentials.Credentials{}, nil, validationError("params", "Connection parameters are invalid.")
	}
	if s.deps.TargetPolicy != nil {
		if err := s.deps.TargetPolicy.Check(ctx, in.Driver, dsn); err != nil {
			return credentials.Credentials{}, nil, err
		}
	}
	return credentials.Credentials{Driver: in.Driver, DSN: dsn, TLS: tlsToEngine(in.TLSConfig, plainSecrets), SSH: sshToEngine(in.SSHConfig, plainSecrets)}, plainSecrets, nil
}

// probe opens the target once and lists its scopes. Error text in the result
// has the DSN and secrets removed.
func (s *Service) probe(ctx context.Context, scope execution.Scope, creds credentials.Credentials, limits execution.Limits, parent metadata.ScopePath, secrets map[string]string) (TestResult, error) {
	ctx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()
	start := time.Now()
	result := TestResult{OK: true}
	err := s.deps.Prober.Probe(ctx, scope, creds, limits, func(inspector metadata.SchemaInspector) error {
		result.LatencyMS = time.Since(start).Milliseconds()
		discovery, discoveryErr := schemaapp.DiscoverScopes(ctx, inspector.Tree(), schemaapp.LiveFromInspector(inspector), parent)
		if discoveryErr != nil {
			result.ScopeDiscoveryError = redactSecrets(discoveryErr.Error(), creds.DSN, secrets)
		} else {
			result.ScopeDiscovery = &discovery
		}
		return nil
	})
	if err == nil {
		return result, nil
	}
	result.LatencyMS = time.Since(start).Milliseconds()
	if errors.Is(err, execution.ErrSchemaUnsupported) {
		return result, nil
	}
	result.OK = false
	var (
		connectErr *execution.ConnectError
		tunnelErr  *execution.TunnelError
	)
	switch {
	case errors.As(err, &tunnelErr):
		result.Stage = TestStageSSHTunnel
		result.ErrorCategory = ConnectFailureCategory(tunnelErr.Err)
		result.Error = "SSH tunnel: " + redactSecrets(tunnelErr.Err.Error(), creds.DSN, secrets)
	case errors.As(err, &connectErr):
		result.Stage = TestStageConnect
		result.ErrorCategory = ConnectFailureCategory(err)
		result.Error = redactSecrets(err.Error(), creds.DSN, secrets)
	default:
		return TestResult{}, err
	}
	return result, nil
}

// fillStoredSecretsForTest reuses stored secrets the caller did not supply, but
// only when the tested target is identical to the stored one. Otherwise a caller
// holding conn:read could steer a stored secret to a host of their choosing,
// bypassing the reveal permission, policy and audit trail.
func (s *Service) fillStoredSecretsForTest(ctx context.Context, ref ConnRef, conn database.Connection, in TestInput, params engine.Params, spec engine.ConnectionSpec, plain map[string]string, gate *revealGate) error {
	states, err := s.describeSecrets(ctx, ref)
	if err != nil {
		return err
	}
	sameTarget := s.sameStoredTarget(conn, in, params, spec)
	for _, name := range allSecretNames {
		if _, supplied := in.Secrets[name]; supplied || !states[name].Set {
			continue
		}
		field := "secrets." + string(name)
		if states[name].Source != credentials.SourceStored {
			return validationError(field, "This secret is managed by reference; enter it to test the connection.")
		}
		if !sameTarget {
			revealable, err := gate.revealable(ctx, states[name])
			if err != nil {
				return err
			}
			if !revealable {
				return validationError(field, "The connection target changed; re-enter this secret to test it.")
			}
		}
	}
	for _, name := range allSecretNames {
		if _, supplied := in.Secrets[name]; supplied || !states[name].Set {
			continue
		}
		value, err := s.deps.Credentials.Reveal(ctx, credentialsRef(ref), name)
		if err != nil {
			return normalizeCredentialError(err)
		}
		if !sameTarget {
			if err := s.emitSecretRevealedAudit(ctx, gate.principal, ref, name, "test"); err != nil {
				return err
			}
		}
		plain[string(name)] = value
	}
	return nil
}

func (s *Service) sameStoredTarget(conn database.Connection, in TestInput, params engine.Params, spec engine.ConnectionSpec) bool {
	if in.Driver != conn.Driver {
		return false
	}
	storedParams, storedTLS, storedSSH, err := decodeConfigs(conn)
	if err != nil {
		return false
	}
	storedParams, _, err = s.validateParams(conn.Driver, storedParams)
	if err != nil {
		return false
	}
	stored := canonicalConnectionTarget(storedParams, storedTLS, storedSSH)
	incoming := canonicalConnectionTarget(params, in.TLSConfig, in.SSHConfig)
	return !connectionTargetChanged(spec, stored, incoming)
}

type connectionTarget struct {
	Params engine.Params
	TLS    TLSConfig
	SSH    SSHConfig
}

func canonicalConnectionTarget(params engine.Params, tlsConfig *TLSConfig, sshConfig *SSHConfig) connectionTarget {
	normalizedParams := make(engine.Params, len(params))
	for key, value := range params {
		normalizedParams[key] = strings.TrimSpace(value)
	}
	tlsValue := tlsOrEmpty(tlsConfig)
	if tlsValue.Mode == "" {
		tlsValue.Mode = string(engine.TLSModeDisable)
	}
	tlsValue.ServerName = strings.TrimSpace(tlsValue.ServerName)
	sshValue := sshOrEmpty(sshConfig)
	sshValue.Host = strings.TrimSpace(sshValue.Host)
	sshValue.User = strings.TrimSpace(sshValue.User)
	sshValue.AuthMethod = strings.TrimSpace(sshValue.AuthMethod)
	if sshValue.Port == 0 {
		sshValue.Port = 22
	}
	if sshValue.AuthMethod == "" {
		sshValue.AuthMethod = string(credentials.SSHAuthPassword)
	}
	return connectionTarget{Params: normalizedParams, TLS: tlsValue, SSH: sshValue}
}

// databaseParamKey names the params field that selects a database on the same
// server; changing it does not move where stored secrets are sent.
const databaseParamKey = "database"

func networkParamsChanged(spec engine.ConnectionSpec, current, next engine.Params) bool {
	nonNetwork := map[string]bool{}
	for _, field := range spec.Fields() {
		if field.NonNetwork {
			nonNetwork[field.Key] = true
		}
	}
	if len(nonNetwork) == 0 {
		nonNetwork[databaseParamKey] = true
	}
	for _, params := range []engine.Params{current, next} {
		for key := range params {
			if !nonNetwork[key] && current[key] != next[key] {
				return true
			}
		}
	}
	return false
}

func connectionTargetChanged(spec engine.ConnectionSpec, current, next connectionTarget) bool {
	return networkParamsChanged(spec, current.Params, next.Params) || current.TLS != next.TLS || current.SSH != next.SSH
}

// requireSecretsResupplied rejects an update that moves the network target
// while leaving a stored secret untouched. Otherwise a caller holding
// conn:update but not conn:reveal_secret could repoint the connection at a
// host they control and receive the stored credential.
func requireSecretsResupplied(ctx context.Context, read secretStatesReader, changes map[credentials.SecretName]*string, gate *revealGate) error {
	states, err := read()
	if err != nil {
		return err
	}
	for _, name := range allSecretNames {
		if _, supplied := changes[name]; supplied {
			continue
		}
		state := states[name]
		if !state.Set {
			continue
		}
		if state.Source == credentials.SourceReference {
			return validationError("secrets."+string(name), "This secret is managed by reference; its connection target cannot be changed.")
		}
		revealable, err := gate.revealable(ctx, state)
		if err != nil {
			return err
		}
		if !revealable {
			return validationError("secrets."+string(name), "The connection target changed; re-enter this secret or clear it.")
		}
	}
	return nil
}

func tlsOrEmpty(c *TLSConfig) TLSConfig {
	if c == nil || c.empty() {
		return TLSConfig{}
	}
	value := *c
	value.Mode = strings.TrimSpace(value.Mode)
	return value
}

func sshOrEmpty(c *SSHConfig) SSHConfig {
	if c == nil || c.empty() {
		return SSHConfig{}
	}
	return *c
}

func (s *Service) authorizeCreate(ctx context.Context, p access.Principal, orgID, workspaceID int64, environmentID *int64) (access.Workspace, error) {
	ws, err := s.loadWorkspace(ctx, p, orgID, workspaceID)
	if err != nil {
		return access.Workspace{}, err
	}
	resourceType, resourceID := "workspace", workspaceID
	if environmentID != nil {
		if err := s.requireEnvironmentOwnership(ctx, workspaceID, *environmentID); err != nil {
			return access.Workspace{}, err
		}
		resourceType, resourceID = "environment", *environmentID
	}
	if err := s.deps.Requirer.Authorize(ctx, p, orgID, ws.OwnerType, resourceType, resourceID, access.PermConnCreate); err != nil {
		return access.Workspace{}, err
	}
	return ws, nil
}

func (s *Service) loadWorkspace(ctx context.Context, p access.Principal, orgID, workspaceID int64) (access.Workspace, error) {
	return s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, "")
}

func (s *Service) requireEnvironmentOwnership(ctx context.Context, workspaceID, environmentID int64) error {
	_, err := s.loadEnvironment(ctx, workspaceID, environmentID)
	return err
}

// loadConnection authorizes through the Requirer, then reads the full row
// because the Requirer returns only the facts it authorizes on.
func (s *Service) loadConnection(ctx context.Context, p access.Principal, ref ConnRef, permission string) (database.Connection, access.Workspace, error) {
	authorized, ws, err := s.deps.Requirer.Connection(ctx, p, ref, permission)
	if err != nil {
		return database.Connection{}, access.Workspace{}, err
	}
	conn, found, err := s.deps.Store.GetConnection(ctx, authorized.ID)
	if err != nil {
		return database.Connection{}, access.Workspace{}, err
	}
	if !found || conn.WorkspaceID != ws.ID {
		return database.Connection{}, access.Workspace{}, ErrNotFound
	}
	return conn, ws, nil
}

func (s *Service) validateParams(driver string, params engine.Params) (engine.Params, engine.ConnectionSpec, error) {
	spec, ok := s.deps.SpecLookup(strings.TrimSpace(driver))
	if !ok || spec == nil {
		return nil, nil, validationError("driver", "This database type is not supported.")
	}
	normalized := make(engine.Params, len(params))
	for key, value := range params {
		normalized[key] = strings.TrimSpace(value)
	}
	fields := spec.Fields()
	for key := range normalized {
		if !slices.ContainsFunc(fields, func(field engine.FieldSpec) bool { return !field.Secret && field.Key == key }) {
			return nil, nil, validationError("params", "Connection parameters contain an unknown field.")
		}
	}
	for _, field := range fields {
		if field.Secret {
			continue
		}
		if normalized[field.Key] == "" && field.Default != "" {
			normalized[field.Key] = field.Default
		}
		value := normalized[field.Key]
		if field.Required && value == "" {
			return nil, nil, validationError("params."+field.Key, field.Label+" is required.")
		}
		if value == "" {
			continue
		}
		switch field.Type {
		case engine.FieldTypeInt:
			if _, err := strconv.Atoi(value); err != nil {
				return nil, nil, validationError("params."+field.Key, field.Label+" must be an integer.")
			}
		case engine.FieldTypeBool:
			if _, err := strconv.ParseBool(value); err != nil {
				return nil, nil, validationError("params."+field.Key, field.Label+" must be true or false.")
			}
		case engine.FieldTypeEnum:
			if !slices.Contains(field.Options, value) {
				return nil, nil, validationError("params."+field.Key, field.Label+" has an unsupported value.")
			}
		}
	}
	return normalized, spec, nil
}

// transactionalWriter returns the credential writer for changes, or nil when
// there are none. Secrets are written only by a writer that can join the
// metadata transaction, so a failed write never leaves a connection with half
// of its configuration applied.
func (s *Service) transactionalWriter(changes map[credentials.SecretName]*string) (credentials.TransactionalWriter, error) {
	if len(changes) == 0 {
		return nil, nil
	}
	if s.deps.Writer == nil {
		return nil, errors.New("catalog: credential writer is not configured")
	}
	writer, ok := s.deps.Writer.(credentials.TransactionalWriter)
	if !ok {
		return nil, errors.New("catalog: credential writer cannot join the connection transaction")
	}
	return writer, nil
}

// writeSecrets applies changes through writer bound to tx.
func writeSecrets(ctx context.Context, writer credentials.TransactionalWriter, tx database.ConnectionTx, ref credentials.ConnectionRef, changes map[credentials.SecretName]*string) error {
	if len(changes) == 0 {
		return nil
	}
	bound := writer.WithStore(tx)
	for _, name := range allSecretNames {
		value, present := changes[name]
		if !present {
			continue
		}
		if value == nil {
			if err := bound.Clear(ctx, ref, name); err != nil {
				return normalizeCredentialError(err)
			}
			continue
		}
		if err := bound.Set(ctx, ref, name, *value); err != nil {
			return normalizeCredentialError(err)
		}
	}
	return nil
}

type secretStates = map[credentials.SecretName]credentials.SecretState

// secretStatesReader returns a connection's secret states, reading them on the
// first call.
type secretStatesReader = func() (secretStates, error)

// describeSecrets reports which secrets the connection has and where they come
// from, without opening any value.
func (s *Service) describeSecrets(ctx context.Context, ref ConnRef) (secretStates, error) {
	if s.deps.Credentials == nil {
		return nil, errors.New("catalog: credential provider is not configured")
	}
	states, err := s.deps.Credentials.Describe(ctx, credentialsRef(ref))
	if err != nil {
		return nil, normalizeCredentialError(err)
	}
	return states, nil
}

// rejectReferenceSecretChanges keeps externally managed secrets immutable so a
// failed update can never lose a reference binding that cannot be restored.
func rejectReferenceSecretChanges(read secretStatesReader, changes map[credentials.SecretName]*string) error {
	if len(changes) == 0 {
		return nil
	}
	states, err := read()
	if err != nil {
		return err
	}
	for _, name := range allSecretNames {
		if _, changed := changes[name]; !changed {
			continue
		}
		if state := states[name]; state.Set && state.Source == credentials.SourceReference {
			return validationError("secrets."+string(name), "This secret is managed externally and cannot be changed here.")
		}
	}
	return nil
}

const referenceSecretMarker = "\x00managed-by-reference"

func (s *Service) mergeStoredSecrets(ctx context.Context, ref ConnRef, read secretStatesReader, changes map[credentials.SecretName]*string, supplied map[string]string) (map[string]string, error) {
	merged := make(map[string]string, len(allSecretNames))
	for name, value := range supplied {
		merged[name] = value
	}
	states, err := read()
	if err != nil {
		return nil, err
	}
	for _, name := range allSecretNames {
		if _, changed := changes[name]; changed {
			continue
		}
		state := states[name]
		if !state.Set {
			continue
		}
		if state.Source == credentials.SourceReference {
			merged[string(name)] = referenceSecretMarker
			continue
		}
		value, err := s.deps.Credentials.Reveal(ctx, credentialsRef(ref), name)
		if err != nil {
			return nil, normalizeCredentialError(err)
		}
		merged[string(name)] = value
	}
	return merged, nil
}

// storedConnection is a connection row with the stored form of its secrets,
// which together give its version.
type storedConnection struct {
	conn        database.Connection
	sources     map[string]string
	ciphertexts map[string]string
}

// readStoredConnection reads the connection through tx, so it returns what the
// transaction is about to commit.
func readStoredConnection(ctx context.Context, tx database.ConnectionTx, id int64) (storedConnection, error) {
	conn, found, err := tx.GetConnection(ctx, id)
	if err != nil {
		return storedConnection{}, err
	}
	if !found {
		return storedConnection{}, ErrNotFound
	}
	sources, ciphertexts, err := tx.ListConnectionSecretValues(ctx, id)
	if err != nil {
		return storedConnection{}, err
	}
	return storedConnection{conn: conn, sources: sources, ciphertexts: ciphertexts}, nil
}

func (s *Service) connectionView(ctx context.Context, p access.Principal, ref ConnRef, ws access.Workspace, conn database.Connection) (ConnectionView, error) {
	sources, ciphertexts, err := s.deps.Store.ListConnectionSecretValues(ctx, conn.ID)
	if err != nil {
		return ConnectionView{}, err
	}
	gate := &revealGate{service: s, principal: p, ref: ref, ownerType: ws.OwnerType}
	return s.storedConnectionView(ctx, gate, storedConnection{conn: conn, sources: sources, ciphertexts: ciphertexts})
}

// storedConnectionView describes stored to the gate's principal, who may read
// it. The secret states are read after stored was, so a secret written in between makes
// the version outdated, never newer than what the view shows.
func (s *Service) storedConnectionView(ctx context.Context, gate *revealGate, stored storedConnection) (ConnectionView, error) {
	conn := stored.conn
	params, tlsConfig, sshConfig, err := decodeConfigs(conn)
	if err != nil {
		return ConnectionView{}, err
	}
	version, err := connectionVersion(conn, stored.sources, stored.ciphertexts)
	if err != nil {
		return ConnectionView{}, err
	}
	states, err := s.describeSecrets(ctx, gate.ref)
	if err != nil {
		return ConnectionView{}, err
	}
	secretViews := make(map[credentials.SecretName]SecretView, len(allSecretNames))
	for _, name := range allSecretNames {
		state := states[name]
		revealable, err := gate.revealable(ctx, state)
		if err != nil {
			return ConnectionView{}, err
		}
		secretViews[name] = SecretView{Set: state.Set, Source: string(state.Source), Revealable: revealable}
	}
	return ConnectionView{
		ID: conn.ID, Version: version, WorkspaceID: conn.WorkspaceID, EnvironmentID: conn.EnvironmentID,
		Name: conn.Name, Driver: conn.Driver, Params: params, TLSConfig: tlsConfig, SSHConfig: sshConfig,
		Secrets: secretViews, AccessMode: conn.AccessMode, SchemaSnapshotPolicy: conn.SchemaSnapshotPolicy,
		DefaultScope: conn.DefaultScope, ShowSystemSchemas: conn.ShowSystemSchemas, ShowAllDatabases: conn.ShowAllDatabases,
		NeedsReentry: conn.HasLegacyColumns(), CreatedAt: conn.CreatedAt, UpdatedAt: conn.UpdatedAt,
	}, nil
}

func credentialsRef(ref ConnRef) credentials.ConnectionRef {
	return credentials.ConnectionRef{OrgID: strconv.FormatInt(ref.OrgID, 10), WorkspaceID: strconv.FormatInt(ref.WorkspaceID, 10), ConnectionID: strconv.FormatInt(ref.ConnectionID, 10)}
}

func normalizeCredentialError(err error) error {
	if errors.Is(err, credentials.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

func inputSecretValues(changes map[credentials.SecretName]*string) (map[string]string, error) {
	values := make(map[string]string, len(changes))
	for name, value := range changes {
		if !slices.Contains(allSecretNames[:], name) {
			return nil, validationError("secrets", "Secret name is not supported.")
		}
		if value != nil {
			if *value == "" {
				return nil, validationError("secrets."+string(name), "Secret values must not be empty; omit the secret to keep it or use null to clear it.")
			}
			values[string(name)] = *value
		}
	}
	return values, nil
}

func secretChanged(changes map[credentials.SecretName]*string, name credentials.SecretName) bool {
	_, ok := changes[name]
	return ok
}

func tlsSecretChanged(changes map[credentials.SecretName]*string) bool {
	return secretChanged(changes, credentials.SecretTLSClientKey)
}

func sshSecretChanged(changes map[credentials.SecretName]*string) bool {
	return secretChanged(changes, credentials.SecretSSHPassword) || secretChanged(changes, credentials.SecretSSHPrivateKey) || secretChanged(changes, credentials.SecretSSHPassphrase)
}

func equalParams(a, b engine.Params) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}

func decodeConfigs(conn database.Connection) (engine.Params, *TLSConfig, *SSHConfig, error) {
	params := engine.Params{}
	if len(conn.Params) != 0 {
		if err := json.Unmarshal(conn.Params, &params); err != nil {
			return nil, nil, nil, fmt.Errorf("catalog: connection %d parameters are malformed", conn.ID)
		}
	}
	var tlsConfig *TLSConfig
	if len(conn.TLSConfig) != 0 {
		var value TLSConfig
		if err := json.Unmarshal(conn.TLSConfig, &value); err != nil {
			return nil, nil, nil, fmt.Errorf("catalog: connection %d tls config is malformed", conn.ID)
		}
		tlsConfig = &value
	}
	var sshConfig *SSHConfig
	if len(conn.SSHConfig) != 0 {
		var value SSHConfig
		if err := json.Unmarshal(conn.SSHConfig, &value); err != nil {
			return nil, nil, nil, fmt.Errorf("catalog: connection %d ssh config is malformed", conn.ID)
		}
		sshConfig = &value
	}
	return params, tlsConfig, sshConfig, nil
}

func encodeConfigs(tlsConfig *TLSConfig, sshConfig *SSHConfig) (json.RawMessage, json.RawMessage, error) {
	var tlsRaw, sshRaw json.RawMessage
	var err error
	if tlsConfig != nil && !tlsConfig.empty() {
		tlsRaw, err = json.Marshal(tlsConfig)
		if err != nil {
			return nil, nil, errors.New("catalog: encode tls config")
		}
	}
	if sshConfig != nil && !sshConfig.empty() {
		sshRaw, err = json.Marshal(sshConfig)
		if err != nil {
			return nil, nil, errors.New("catalog: encode ssh config")
		}
	}
	return tlsRaw, sshRaw, nil
}

func validateTLS(driver string, config *TLSConfig, secrets map[string]string) error {
	if config == nil || config.empty() {
		return nil
	}
	d, err := engine.New(driver)
	if err != nil {
		return validationError("driver", "This database type is not supported.")
	}
	capability, ok := d.(engine.TLSCapable)
	if !ok {
		return validationError("tls_config", "This database does not support TLS configuration.")
	}
	spec := capability.TLSSpec()
	mode := engine.TLSMode(config.Mode)
	if !engine.ValidTLSMode(mode) || !slices.Contains(spec.Modes, mode) {
		return validationError("tls_config.mode", "Unsupported TLS verification mode.")
	}
	if config.ClientCertPEM == "" && secrets[string(credentials.SecretTLSClientKey)] != "" {
		return validationError("tls_config", "A client key requires a client certificate.")
	}
	return nil
}

func validateSSH(driver string, config *SSHConfig, secrets map[string]string) error {
	if config == nil || config.empty() || !config.Enabled {
		return nil
	}
	d, err := engine.New(driver)
	if err != nil {
		return validationError("driver", "This database type is not supported.")
	}
	capability, ok := d.(engine.SSHTunnelCapable)
	if !ok || !capability.SupportsSSHTunnel() {
		return validationError("ssh_config", "This database does not support SSH tunneling.")
	}
	if strings.TrimSpace(config.Host) == "" {
		return validationError("ssh_config.host", "SSH host is required.")
	}
	if strings.TrimSpace(config.User) == "" {
		return validationError("ssh_config.user", "SSH user is required.")
	}
	if config.Port != 0 && (config.Port < 1 || config.Port > 65535) {
		return validationError("ssh_config.port", "SSH port must be between 1 and 65535.")
	}
	switch credentials.SSHAuthMethod(config.AuthMethod) {
	case credentials.SSHAuthPassword:
		if secrets[string(credentials.SecretSSHPassword)] == "" {
			return validationError("secrets.ssh_password", "SSH password is required for password authentication.")
		}
	case credentials.SSHAuthPrivateKey:
		privateKey := secrets[string(credentials.SecretSSHPrivateKey)]
		if privateKey == "" {
			return validationError("secrets.ssh_private_key", "SSH private key is required for key authentication.")
		}
		if privateKey == referenceSecretMarker {
			break
		}
		passphrase := secrets[string(credentials.SecretSSHPassphrase)]
		if passphrase == referenceSecretMarker {
			break
		}
		var parseErr error
		if passphrase != "" {
			_, parseErr = ssh.ParsePrivateKeyWithPassphrase([]byte(privateKey), []byte(passphrase))
		} else {
			_, parseErr = ssh.ParsePrivateKey([]byte(privateKey))
		}
		if parseErr != nil {
			return validationError("secrets.ssh_private_key", "SSH private key could not be parsed (check the passphrase).")
		}
	default:
		return validationError("ssh_config.auth_method", "SSH auth method must be password or private_key.")
	}
	if !config.InsecureSkipHostKey {
		switch {
		case config.KnownHostsEntry != "":
			if _, _, _, _, _, err := ssh.ParseKnownHosts([]byte(config.KnownHostsEntry)); err != nil {
				return validationError("ssh_config.known_hosts_entry", "known_hosts entry could not be parsed.")
			}
		case config.Fingerprint != "":
			if !strings.HasPrefix(config.Fingerprint, "SHA256:") {
				return validationError("ssh_config.fingerprint", "Host key fingerprint must be in SHA256:... form.")
			}
		default:
			return validationError("ssh_config", "Provide a known_hosts entry or SHA256 fingerprint, or explicitly disable host key verification.")
		}
	}
	return nil
}

func tlsToEngine(config *TLSConfig, secrets map[string]string) *engine.TLSConfig {
	if config == nil || config.empty() {
		return nil
	}
	return &engine.TLSConfig{Mode: engine.TLSMode(config.Mode), ServerName: config.ServerName, CAPEM: config.CAPEM, ClientCertPEM: config.ClientCertPEM, ClientKeyPEM: secrets[string(credentials.SecretTLSClientKey)]}
}

func sshToEngine(config *SSHConfig, secrets map[string]string) *credentials.SSHConfig {
	if config == nil || !config.Enabled {
		return nil
	}
	return &credentials.SSHConfig{Host: config.Host, Port: config.Port, User: config.User, AuthMethod: credentials.SSHAuthMethod(config.AuthMethod), Password: secrets[string(credentials.SecretSSHPassword)], PrivateKeyPEM: secrets[string(credentials.SecretSSHPrivateKey)], Passphrase: secrets[string(credentials.SecretSSHPassphrase)], KnownHostsEntry: config.KnownHostsEntry, Fingerprint: config.Fingerprint, InsecureSkipHostKey: config.InsecureSkipHostKey}
}

func driverSupportsSystemSchemas(driverName string) bool {
	set, ok := engine.Describe(driverName)
	return ok && set.Tree != nil && set.Tree.SystemObjects
}

func resolveShowAllDatabases(tree *metadata.Tree, defaultScope metadata.ScopePath, requested bool) bool {
	if tree == nil || tree.DatabaseKind() == "" {
		return false
	}
	if defaultScope.Name(tree.DatabaseKind()) == "" {
		return true
	}
	return requested
}
