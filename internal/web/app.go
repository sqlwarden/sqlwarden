package web

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/orgs"
	"github.com/sqlwarden/internal/services"
	"github.com/sqlwarden/internal/web/clientip"
)

// App is the web application: the HTTP API and the embedded frontend.
type App = application

// Dependencies are the already-constructed resources the web application
// uses. The caller owns their lifecycle: closing the App never closes them.
// internal/architecture pins every field type, so web holds no handle that
// skips service authorization.
type Dependencies struct {
	Config config.Config
	Logger *slog.Logger
	// Services is the transport half of the service graph; every handler
	// reaches metadata, secrets, and database sessions through it.
	Services *services.Services
	// AccessLogsEnabled reports, per request, whether the access log is
	// written. The instance settings applier owns the value; nil never logs.
	AccessLogsEnabled     func() bool
	Edition               EditionCapabilities
	EditionHandler        http.Handler
	MCPHandler            func(identity.Chain, func(*http.Request) access.RequestAttributes) http.Handler
	Authenticators        []identity.Authenticator
	DecorateAuthenticator func(identity.Authenticator) identity.Authenticator
	RequestPolicies       []identity.RequestPolicy
	PostureProviders      []identity.PostureProvider

	TrustedProxies []netip.Prefix

	Invitations orgs.InvitationPolicy
}

type application struct {
	config                config.Config
	logger                *slog.Logger
	services              *services.Services
	accessLogsEnabled     func() bool
	invitationPolicy      orgs.InvitationPolicy
	clientIPs             clientip.Resolver
	authChain             identity.Chain
	edition               EditionCapabilities
	editionHandler        http.Handler
	mcpHandler            http.Handler
	authenticators        []identity.Authenticator
	decorateAuthenticator func(identity.Authenticator) identity.Authenticator
	requestPolicies       []identity.RequestPolicy
	postureProviders      []identity.PostureProvider
}

// NewApplication wires the web application from its dependencies. It starts
// no background work and applies no instance settings; the caller applies
// them and runs the settings watcher and job runner.
func NewApplication(deps Dependencies) (*App, error) {
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if deps.Invitations == nil {
		return nil, errors.New("web: invitation policy is required")
	}
	if deps.Services == nil {
		return nil, errors.New("web: services are required")
	}
	app := &application{
		invitationPolicy:      deps.Invitations,
		config:                deps.Config,
		logger:                logger,
		services:              deps.Services,
		accessLogsEnabled:     deps.AccessLogsEnabled,
		edition:               deps.Edition,
		editionHandler:        deps.EditionHandler,
		authenticators:        deps.Authenticators,
		decorateAuthenticator: deps.DecorateAuthenticator,
		requestPolicies:       deps.RequestPolicies,
		postureProviders:      deps.PostureProviders,
	}
	app.clientIPs = clientip.New(deps.TrustedProxies)
	app.authChain = app.newAuthChain()
	if deps.MCPHandler != nil {
		app.mcpHandler = deps.MCPHandler(app.authChain, app.requestAttributes)
	}
	return app, nil
}

// Close marks the end of the web application's lifecycle. The application
// owns no background work: database sessions, cursors, the settings watcher,
// the job runner, and the database belong to the caller that created them.
func (app *application) Close() {
	app.logger.Info("web application stopped")
}

// Handler returns the root handler with every route and middleware.
func (app *application) Handler() http.Handler {
	return app.routes()
}
