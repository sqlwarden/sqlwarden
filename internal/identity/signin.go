package identity

import (
	"context"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/password"
)

// Credentials are the primary credentials a user enters. Password is plaintext
// and must not be logged.
type Credentials struct {
	Email    string
	Password string
}

// Subject is an account whose primary credential has been verified.
type Subject struct {
	Account database.Account
}

// Method verifies a primary credential. Begin authenticates the credential and
// Complete describes the credential of the resulting sign-in session.
type Method interface {
	// Name returns the stable method name recorded in the sign-in session.
	Name() string
	// Begin verifies c. A rejection is a CredentialError that does not reveal
	// whether the account exists.
	Begin(ctx context.Context, c Credentials) (Subject, error)
	// Complete describes the credential of the sign-in session that s is about to
	// start.
	Complete(ctx context.Context, s Subject) (access.CredentialInfo, error)
}

// Factor is an additional proof that a sign-in must present after its primary
// credential.
type Factor interface {
	// Kind returns the stable identifier of the factor.
	Kind() string
	// Challenge starts the factor for s, for example by sending a code.
	Challenge(ctx context.Context, s Subject) error
	// Verify returns nil only when response satisfies the challenge for s.
	Verify(ctx context.Context, s Subject, response string) error
}

// FactorPolicy returns the additional factors a sign-in must satisfy.
type FactorPolicy interface {
	// Required returns the factors s must satisfy in this request. None means
	// that the primary credential is enough.
	Required(ctx context.Context, s Subject, attrs access.RequestAttributes) []Factor
}

// SignInPolicy decides whether a verified subject may start a sign-in session.
type SignInPolicy interface {
	// Evaluate decides whether s may start a sign-in session. An error refuses the
	// sign-in.
	Evaluate(ctx context.Context, s Subject, attrs access.RequestAttributes) (access.Decision, error)
}

// SignInStrategy composes the method, factors, and policy a profile offers.
type SignInStrategy interface {
	// Enabled reports whether the profile offers sign-in. The other methods
	// matter only when it does.
	Enabled() bool
	// Method returns the method that verifies the primary credential.
	Method() Method
	// Factors returns the policy that selects additional factors.
	Factors() FactorPolicy
	// Policy returns the policy that has the final say on a verified sign-in.
	Policy() SignInPolicy
}

// AccountLookup finds the account that a sign-in names.
type AccountLookup interface {
	// GetAccountByEmail returns the account, or false when no account has the
	// email.
	GetAccountByEmail(ctx context.Context, email string) (database.Account, bool, error)
}

// dummyHash lets an unknown email cost the same as a known one.
var dummyHash = mustHash("sqlwarden-timing-equalizer")

func mustHash(s string) string {
	h, err := password.Hash(s)
	if err != nil {
		panic(err)
	}
	return h
}

type passwordMethod struct {
	accounts AccountLookup
	now      func() time.Time
}

// NewPasswordMethod returns a method that verifies an email and password. An
// unknown email costs as much time as a wrong password, so timing does not
// reveal accounts.
func NewPasswordMethod(accounts AccountLookup) Method {
	return passwordMethod{accounts: accounts, now: time.Now}
}

// Name implements [Method].
func (passwordMethod) Name() string { return MethodPassword }

// Begin implements [Method].
func (m passwordMethod) Begin(ctx context.Context, c Credentials) (Subject, error) {
	email := strings.TrimSpace(c.Email)
	if email == "" || c.Password == "" {
		return Subject{}, &CredentialError{Reason: "credentials_required"}
	}
	account, found, err := m.accounts.GetAccountByEmail(ctx, email)
	if err != nil {
		return Subject{}, err
	}
	hash := dummyHash
	if found && account.Password != nil {
		hash = *account.Password
	}
	matches, err := password.Matches(c.Password, hash)
	if err != nil {
		return Subject{}, err
	}
	if !found || account.Password == nil || !account.IsActive || !matches {
		return Subject{}, &CredentialError{Reason: "invalid_credentials"}
	}
	return Subject{Account: account}, nil
}

// Complete implements [Method].
func (m passwordMethod) Complete(context.Context, Subject) (access.CredentialInfo, error) {
	return access.CredentialInfo{
		Kind: access.CredentialSession, Method: MethodPassword,
		Assurance: access.AAL1, AuthTime: m.now(),
	}, nil
}

type noFactors struct{}

// Required implements [FactorPolicy].
func (noFactors) Required(context.Context, Subject, access.RequestAttributes) []Factor { return nil }

type allowAll struct{}

// Evaluate implements [SignInPolicy].
func (allowAll) Evaluate(context.Context, Subject, access.RequestAttributes) (access.Decision, error) {
	return access.Allow(), nil
}

// The policies of a sign-in that needs only its primary credential.
var (
	NoFactors      FactorPolicy = noFactors{}
	AllowAllSignIn SignInPolicy = allowAll{}
)

type signIn struct {
	method Method
}

// PasswordSignIn returns a strategy that signs in with an email and password,
// without additional factors.
func PasswordSignIn(accounts AccountLookup) SignInStrategy {
	return signIn{method: NewPasswordMethod(accounts)}
}

// Enabled implements [SignInStrategy].
func (s signIn) Enabled() bool { return s.method != nil }

// Method implements [SignInStrategy].
func (s signIn) Method() Method { return s.method }

// Factors implements [SignInStrategy].
func (signIn) Factors() FactorPolicy { return NoFactors }

// Policy implements [SignInStrategy].
func (signIn) Policy() SignInPolicy { return AllowAllSignIn }

// SignInUnavailable is the strategy of a profile that offers no sign-in.
var SignInUnavailable SignInStrategy = signIn{}
