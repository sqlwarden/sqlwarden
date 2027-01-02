package identity

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/password"
	"github.com/sqlwarden/internal/platform/invalidate"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/token"
	"github.com/sqlwarden/internal/validator"
)

// RefreshTokenTTL is the lifetime of a sign-in session and each refresh token
// issued for it.
const RefreshTokenTTL = 7 * 24 * time.Hour

// Errors the service returns for callers to match with errors.Is.
var (
	ErrForbidden  = access.ErrForbidden
	ErrNotFound   = access.ErrNotFound
	ErrValidation = errors.New("identity: validation failed")
	// ErrSetupIncomplete rejects registration before the instance has an
	// administrator.
	ErrSetupIncomplete = errors.New("identity: instance setup is not complete")
	// ErrSignInUnavailable reports that the profile offers no sign-in.
	ErrSignInUnavailable = errors.New("identity: sign-in is unavailable")
	// ErrInvalidRefreshToken rejects a refresh or its sign-in session. Callers
	// see one error whatever the cause; RefreshRejection carries the cause.
	ErrInvalidRefreshToken = errors.New("identity: invalid refresh token")
)

// ValidationError carries field-safe validation messages. Values supplied by
// callers are never copied into these messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return ErrValidation.Error() }
func (e *ValidationError) Unwrap() error { return ErrValidation }

// RefreshRejection is an ErrInvalidRefreshToken with a cause for logs. Reason
// is empty when there is nothing worth logging, such as an unknown token.
type RefreshRejection struct {
	Reason        string
	AccountID     int64
	AuthSessionID string
}

func (e *RefreshRejection) Error() string { return ErrInvalidRefreshToken.Error() }
func (e *RefreshRejection) Unwrap() error { return ErrInvalidRefreshToken }

// Deps are the ports and settings of a Service.
type Deps struct {
	Store Store
	// SignIn is the profile's sign-in strategy. It defaults to
	// SignInUnavailable.
	SignIn SignInStrategy
	// Setup is the profile's first-run setup strategy. It defaults to
	// FormSetup. FirstRun writes the setup records and Cache drops the new
	// organization's cached policy.
	Setup    SetupStrategy
	FirstRun FirstRunStore
	Cache    PolicyCache
	Requirer *access.Requirer
	Revoker  revocation.Revoker
	Tokens   TokenPolicy
	// Secret signs access tokens.
	Secret string
	// Invalidator receives instance administrator changes. Nil skips publishing.
	Invalidator invalidate.Invalidator
	// Audit defaults to audit.Discard, Logger to a discarding logger and Now
	// to time.Now.
	Audit  audit.Writer
	Logger *slog.Logger
	Now    func() time.Time
}

// Service owns accounts, sign-in, sign-in sessions, instance
// administration, and first-run setup. Methods that take a principal authorize
// it themselves; Register, Login, Refresh, Logout, SignInEnabled,
// StartSession, Setup and SetupStatus are entry points that run before a
// caller is authenticated.
type Service struct {
	store    Store
	signIn   SignInStrategy
	setup    SetupStrategy
	firstRun FirstRunStore
	cache    PolicyCache
	requirer *access.Requirer
	revoker  revocation.Revoker
	tokens   TokenPolicy
	secret   string
	inval    invalidate.Invalidator
	audit    audit.Writer
	logger   *slog.Logger
	now      func() time.Time
}

// New returns a Service and fills in the optional dependencies that are nil.
func New(deps Deps) *Service {
	if deps.SignIn == nil {
		deps.SignIn = SignInUnavailable
	}
	if deps.Setup == nil {
		deps.Setup = FormSetup
	}
	if deps.Audit == nil {
		deps.Audit = audit.Discard
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Service{
		store:    deps.Store,
		signIn:   deps.SignIn,
		setup:    deps.Setup,
		firstRun: deps.FirstRun,
		cache:    deps.Cache,
		requirer: deps.Requirer,
		revoker:  deps.Revoker,
		tokens:   deps.Tokens,
		secret:   deps.Secret,
		inval:    deps.Invalidator,
		audit:    deps.Audit,
		logger:   deps.Logger,
		now:      deps.Now,
	}
}

// Issued is a newly started sign-in session: the access token, and the raw
// refresh token the caller hands to the client as a cookie for RefreshTTL.
type Issued struct {
	AccountID     int64
	AuthSessionID string
	AccessToken   string
	RefreshToken  string
	RefreshTTL    time.Duration
}

// RegisterInput is a self-service registration. Password is plaintext and must
// not be logged.
type RegisterInput struct {
	Email    string
	Name     string
	Password string
}

// Register creates a password account. Self-registration opens only after
// instance setup has created an administrator.
func (s *Service) Register(ctx context.Context, in RegisterInput) (database.Account, error) {
	var v validator.Validator
	v.CheckField(in.Email != "", "email", "Email is required.")
	v.CheckField(validator.IsEmail(in.Email), "email", "Enter a valid email address.")
	v.CheckField(in.Name != "", "name", "Name is required.")
	v.CheckField(len(in.Password) >= 8, "password", "Password must be at least 8 characters.")
	if v.HasErrors() {
		return database.Account{}, &ValidationError{Fields: v.FieldErrors}
	}

	configured, err := s.store.HasAnyInstanceAdmin(ctx)
	if err != nil {
		return database.Account{}, err
	}
	if !configured {
		return database.Account{}, ErrSetupIncomplete
	}

	emailTaken := &ValidationError{Fields: map[string]string{"email": "An account with this email already exists."}}
	_, exists, err := s.store.GetAccountByEmail(ctx, in.Email)
	if err != nil {
		return database.Account{}, err
	}
	if exists {
		return database.Account{}, emailTaken
	}
	hashed, err := password.Hash(in.Password)
	if err != nil {
		return database.Account{}, err
	}
	account, err := s.store.InsertAccount(ctx, in.Email, in.Name, &hashed)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return database.Account{}, emailTaken
		}
		return database.Account{}, err
	}
	return account, nil
}

// SignInEnabled reports whether the profile offers sign-in at all.
func (s *Service) SignInEnabled() bool {
	return s.signIn.Enabled()
}

// LoginInput is a password sign-in. Password is plaintext and must not be
// logged.
type LoginInput struct {
	Email    string
	Password string
}

// Login verifies credentials through the sign-in strategy and starts a
// sign-in session. A rejected sign-in returns a *CredentialError whose reason
// does not reveal whether the account exists. Every attempt past input
// validation records exactly one sign-in audit event.
func (s *Service) Login(ctx context.Context, in LoginInput, attrs access.RequestAttributes) (Issued, error) {
	if !s.signIn.Enabled() {
		return Issued{}, ErrSignInUnavailable
	}
	var v validator.Validator
	v.CheckField(in.Email != "", "email", "Email is required.")
	v.CheckField(in.Password != "", "password", "Password is required.")
	if v.HasErrors() {
		return Issued{}, &ValidationError{Fields: v.FieldErrors}
	}

	method := s.signIn.Method()
	reject := func(reason string) error {
		s.emitSignIn(ctx, attrs, audit.Event{Actor: audit.AnonymousActor(method.Name()), Outcome: audit.OutcomeFailure, DecisionReason: reason})
		return &CredentialError{Reason: reason}
	}

	subject, err := method.Begin(ctx, Credentials(in))
	var credErr *CredentialError
	if errors.As(err, &credErr) {
		return Issued{}, reject(credErr.Reason)
	}
	if err != nil {
		return Issued{}, err
	}
	if factors := s.signIn.Factors().Required(ctx, subject, attrs); len(factors) > 0 {
		return Issued{}, reject("factor_required")
	}
	decision, err := s.signIn.Policy().Evaluate(ctx, subject, attrs)
	if err != nil {
		return Issued{}, err
	}
	if decision.Effect != access.EffectAllow {
		reason := decision.Reason
		if reason == "" {
			reason = "sign_in_policy_denied"
		}
		return Issued{}, reject(reason)
	}
	credential, err := method.Complete(ctx, subject)
	if err != nil {
		return Issued{}, err
	}

	issued, err := s.issue(ctx, subject.Account, database.SessionAuth{Method: credential.Method, Assurance: string(credential.Assurance)}, attrs)
	if err != nil {
		return Issued{}, err
	}
	credential.ID = issued.AuthSessionID
	principal := access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: subject.Account.ID}, Credential: credential}
	s.emitSignIn(ctx, attrs, audit.Event{Actor: audit.ActorFromPrincipal(principal), Outcome: audit.OutcomeSuccess})
	return issued, nil
}

// StartSession starts a sign-in session for an account another service has
// already verified, such as the account that just accepted an invitation.
func (s *Service) StartSession(ctx context.Context, account database.Account, auth database.SessionAuth, attrs access.RequestAttributes) (Issued, error) {
	return s.issue(ctx, account, auth, attrs)
}

func (s *Service) issue(ctx context.Context, account database.Account, auth database.SessionAuth, attrs access.RequestAttributes) (Issued, error) {
	raw, hash, err := token.Generate()
	if err != nil {
		return Issued{}, err
	}
	authSession, _, err := s.store.CreateAuthSessionWithRefreshToken(
		ctx, account.ID, s.now().Add(RefreshTokenTTL), attrs.UserAgent,
		clientIP(attrs), hash, database.NewID(), auth,
	)
	if err != nil {
		return Issued{}, err
	}
	accessToken, err := s.accessToken(ctx, account, authSession.ID)
	if err != nil {
		return Issued{}, err
	}
	return Issued{
		AccountID: account.ID, AuthSessionID: authSession.ID,
		AccessToken: accessToken, RefreshToken: raw, RefreshTTL: RefreshTokenTTL,
	}, nil
}

func (s *Service) accessToken(ctx context.Context, account database.Account, authSessionID string) (string, error) {
	ttl, err := s.tokens.AccessTokenTTL(ctx)
	if err != nil {
		return "", err
	}
	accessToken, _, err := token.IssueWithSessionTTL(strconv.FormatInt(account.ID, 10), authSessionID, account.Email, account.Name, s.secret, ttl)
	return accessToken, err
}

// RefreshInput carries the raw refresh token to exchange.
type RefreshInput struct {
	RefreshToken string
}

// Refresh rotates a refresh token and issues a new access token for its sign-in
// session. Presenting an expired token revokes its whole family. Every
// rejection unwraps to ErrInvalidRefreshToken.
func (s *Service) Refresh(ctx context.Context, in RefreshInput, attrs access.RequestAttributes) (Issued, error) {
	if in.RefreshToken == "" {
		return Issued{}, &RefreshRejection{}
	}
	now := s.now()
	rt, found, err := s.store.GetRefreshTokenByHash(ctx, token.Hash(in.RefreshToken))
	if err != nil {
		return Issued{}, err
	}
	if !found {
		return Issued{}, &RefreshRejection{}
	}
	if rt.RevokedAt != nil || now.After(rt.ExpiresAt) {
		reason := "refresh_token_revoked"
		if rt.RevokedAt == nil {
			reason = "refresh_token_expired"
			if err := s.store.RevokeFamilyTokens(ctx, rt.Family); err != nil {
				s.logger.WarnContext(ctx, "refresh token family revocation failed", slog.Int64("account_id", rt.AccountID), slog.Any("error", err))
			}
		}
		return Issued{}, &RefreshRejection{Reason: reason, AccountID: rt.AccountID, AuthSessionID: rt.AuthSessionID}
	}
	if rt.AuthSessionID == "" {
		return Issued{}, &RefreshRejection{}
	}

	account, found, err := s.store.GetAccount(ctx, rt.AccountID)
	if err != nil {
		return Issued{}, err
	}
	if !found || !account.IsActive {
		return Issued{}, &RefreshRejection{}
	}
	authSession, found, err := s.store.GetAuthSession(ctx, rt.AuthSessionID, account.ID)
	if err != nil {
		return Issued{}, err
	}
	if !found || authSession.RevokedAt != nil || now.After(authSession.ExpiresAt) {
		reason := "auth_session_not_found"
		if found && authSession.RevokedAt != nil {
			reason = "auth_session_revoked"
		} else if found {
			reason = "auth_session_expired"
		}
		return Issued{}, &RefreshRejection{Reason: reason, AccountID: account.ID, AuthSessionID: rt.AuthSessionID}
	}

	accessToken, err := s.accessToken(ctx, account, authSession.ID)
	if err != nil {
		return Issued{}, err
	}
	raw, hash, err := token.Generate()
	if err != nil {
		return Issued{}, err
	}
	// The rotated token keeps the family of the token it replaces, so reuse
	// detection still revokes the whole chain.
	if _, err := s.store.RotateRefreshToken(ctx, rt.ID, rt.AccountID, authSession.ID, hash, rt.Family,
		now.Add(RefreshTokenTTL), attrs.UserAgent, clientIP(attrs)); err != nil {
		return Issued{}, err
	}
	return Issued{
		AccountID: account.ID, AuthSessionID: authSession.ID,
		AccessToken: accessToken, RefreshToken: raw, RefreshTTL: RefreshTokenTTL,
	}, nil
}

// LogoutInput carries the raw refresh token whose sign-in session ends.
type LogoutInput struct {
	RefreshToken string
}

// LoggedOut identifies the sign-in session a logout ended. AuthSessionID is
// empty when the refresh token named no session.
type LoggedOut struct {
	AccountID     int64
	AuthSessionID string
}

// Logout revokes the refresh token and its sign-in session. The refresh token
// is the credential, so an unknown or empty token ends nothing and is not an
// error. Revoking the sign-in session is what ends access, so it is attempted
// even when revoking the refresh token fails; both failures are returned.
func (s *Service) Logout(ctx context.Context, in LogoutInput) (LoggedOut, error) {
	if in.RefreshToken == "" {
		return LoggedOut{}, nil
	}
	rt, found, err := s.store.GetRefreshTokenByHash(ctx, token.Hash(in.RefreshToken))
	if err != nil || !found {
		return LoggedOut{}, err
	}
	tokenErr := s.store.RevokeRefreshToken(ctx, rt.ID)
	if rt.AuthSessionID == "" {
		return LoggedOut{}, tokenErr
	}
	sessionErr := s.store.RevokeAuthSession(ctx, rt.AuthSessionID, &rt.AccountID, "logout")
	out := LoggedOut{AccountID: rt.AccountID, AuthSessionID: rt.AuthSessionID}
	if sessionErr != nil {
		out = LoggedOut{}
	}
	return out, errors.Join(tokenErr, sessionErr)
}

// emitSignIn records a sign-in event on a best-effort basis; an audit outage
// must not change the outcome of a sign-in.
func (s *Service) emitSignIn(ctx context.Context, attrs access.RequestAttributes, event audit.Event) {
	event.Action = audit.ActionSignIn
	event.Metadata = map[string]string{"client_ip": clientIP(attrs)}
	if err := audit.Emit(ctx, s.audit, event); err != nil {
		s.logger.WarnContext(ctx, "audit write failed", slog.String("action", event.Action), slog.Any("error", err))
	}
}

func clientIP(attrs access.RequestAttributes) string {
	if !attrs.ClientIP.IsValid() {
		return ""
	}
	return attrs.ClientIP.String()
}

func requireAccount(p access.Principal) error {
	if p.Subject.Kind != access.SubjectAccount || p.Subject.ID == 0 || p.Credential.Kind.Delegated() {
		return ErrForbidden
	}
	return nil
}
