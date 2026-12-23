package credentials

import (
	"context"
	"errors"
	"log/slog"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/engine"
)

// ErrNotFound reports that no connection matches the ref, including refs whose
// workspace or organization does not own the connection.
var ErrNotFound = errors.New("credentials: connection not found")

// ErrNeedsReentry reports a connection still stored in the legacy format
// because startup conversion could not read it. It cannot be resolved until
// its settings are entered again.
var ErrNeedsReentry = errors.New("credentials: connection settings must be re-entered")

// ErrSerialization is returned when Credentials is marshaled; secrets must
// never enter transport payloads.
var ErrSerialization = errors.New("credentials: refusing to serialize credentials")

// SSHConfig is the decoded SSH tunnel material for a connection.
type SSHConfig = connection.SSHConfig

// SSHAuthMethod selects how the tunnel authenticates to the bastion.
type SSHAuthMethod = connection.SSHAuthMethod

// The supported bastion authentication methods.
const (
	SSHAuthPassword   = connection.SSHAuthPassword
	SSHAuthPrivateKey = connection.SSHAuthPrivateKey
)

// ConnectionRef identifies a connection by its owning hierarchy. IDs are
// strings so providers stay independent of the application database's keys.
type ConnectionRef struct {
	OrgID        string
	WorkspaceID  string
	ConnectionID string
}

// Credentials is everything needed to open a database session.
type Credentials struct {
	Driver       string
	DefaultScope string
	// DSN is the finished legacy connection string, ready to hand to the
	// driver, with any password already embedded.
	DSN string
	SSH *SSHConfig
	// TLS holds client key material; Credentials redacts it like every other
	// secret field.
	TLS *engine.TLSConfig
}

const redacted = "credentials.Credentials{[redacted]}"

// MarshalJSON always fails so decoded secrets cannot be serialized.
func (Credentials) MarshalJSON() ([]byte, error) { return nil, ErrSerialization }

// String redacts secrets from fmt verbs such as %v and %+v.
func (Credentials) String() string { return redacted }

// GoString redacts secrets from the %#v verb.
func (c Credentials) GoString() string { return c.String() }

// LogValue redacts secrets from structured logs.
func (c Credentials) LogValue() slog.Value { return slog.StringValue(c.String()) }

// Resolver resolves the credentials for a connection. Runtimes need only this
// narrower surface.
type Resolver interface {
	// Resolve returns the credentials with plaintext secrets, which callers
	// must not log. It returns ErrNotFound when ref does not name a connection.
	Resolve(ctx context.Context, ref ConnectionRef) (Credentials, error)
}

// Provider resolves credentials and exposes secret metadata and explicit
// reveal operations.
type Provider interface {
	Resolver
	// Reveal returns the plaintext of one secret, or ErrNotRevealable when the
	// provider cannot return it. Callers authorize and audit the reveal.
	Reveal(ctx context.Context, ref ConnectionRef, name SecretName) (string, error)
	// Describe returns the state of the connection's secrets without their
	// values.
	Describe(ctx context.Context, ref ConnectionRef) (map[SecretName]SecretState, error)
}

// OrgRef identifies an organization for a reveal policy decision.
type OrgRef struct {
	OrgID string
}

// RevealPolicy decides whether the product profile permits revealing stored
// connection secrets. Authorization remains the caller's responsibility.
type RevealPolicy interface {
	// Allowed reports whether principal may reveal stored secrets in org.
	// Callers must treat an error as a refusal.
	Allowed(ctx context.Context, org OrgRef, principal access.Principal) (bool, error)
}
