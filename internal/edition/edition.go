// Package edition defines the build-selected product extension boundary.
package edition

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/jobs"
	"github.com/uptrace/bun"
)

// Edition names as reported to clients.
const (
	CommunityName  = "community"
	EnterpriseName = "enterprise"
)

// State is whether a catalog feature can be used in the running instance.
type State string

// StateUpgrade means that the running edition has no module for the feature,
// StateUnlicensed that it has one the license does not enable.
const (
	StateAvailable  State = "available"
	StateUpgrade    State = "upgrade"
	StateUnlicensed State = "unlicensed"
)

// Feature is core-owned catalog data. Optional presentation targets remain nil
// until a real product surface exists.
type Feature struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Description string  `json:"description"`
	DocsURL     *string `json:"docs_url"`
	Navigation  *string `json:"navigation"`
}

// Catalog lists every feature an edition can license, including those the
// running edition lacks, so clients can present them. Treat it as read-only.
var Catalog = []Feature{{
	Key:         "audit.tamper_evidence",
	Label:       "Tamper-evident audit",
	Description: "Hash-chained audit evidence with retention, optional signing, and a SIEM export hook.",
}}

// Capability is a catalog feature with its state in the running instance.
type Capability struct {
	Feature
	State State `json:"state"`
}

// Capabilities is what the running edition offers, as served to clients. It
// covers every catalog feature.
type Capabilities struct {
	Edition  string       `json:"edition"`
	Features []Capability `json:"features"`
}

// Clone returns a copy whose Features slice is not shared.
func (c Capabilities) Clone() Capabilities {
	return Capabilities{Edition: c.Edition, Features: append([]Capability(nil), c.Features...)}
}

// Available reports whether the feature with the given key can be used. An
// unknown key is not available.
func (c Capabilities) Available(key string) bool {
	for _, feature := range c.Features {
		if feature.Key == key {
			return feature.State == StateAvailable
		}
	}
	return false
}

// License is the result of a license check. A nil ExpiresAt means that the
// license does not expire.
type License struct {
	Features  map[string]bool
	ExpiresAt *time.Time
}

// Licenser determines which features an instance may use.
type Licenser interface {
	// Check returns the current license. An error stops startup; an expired
	// license is returned as is, and Compose disables its features.
	Check(context.Context) (License, error)
}

// LicenserFunc adapts a function to [Licenser].
type LicenserFunc func(context.Context) (License, error)

// Check implements [Licenser].
func (f LicenserFunc) Check(ctx context.Context) (License, error) { return f(ctx) }

// NoopLicenser licenses every feature in the core catalog.
type NoopLicenser struct{}

// Check implements [Licenser]. The license never expires.
func (NoopLicenser) Check(context.Context) (License, error) {
	features := make(map[string]bool, len(Catalog))
	for _, feature := range Catalog {
		features[feature.Key] = true
	}
	return License{Features: features}, nil
}

// Edition is a named set of modules together with the license that enables
// them.
type Edition interface {
	// Name returns the non-empty edition name reported to clients.
	Name() string
	// Licenser returns the license source. It must not be nil.
	Licenser() Licenser
	// Modules returns the modules in registration order, licensed or not.
	Modules() []Module
}

// Module is one licensed unit of edition behavior.
type Module interface {
	// Name returns the non-empty name that also prefixes the module's routes.
	Name() string
	// Feature returns the Catalog key that must be licensed for the module to
	// be registered.
	Feature() string
	// Register adds the module's contributions. It is called at most once,
	// before the application serves, and an error stops startup.
	Register(*Registrar) error
}

// CoreCompatibility bounds the core migration versions a stream was written
// against. A zero Maximum means no upper bound.
type CoreCompatibility struct {
	Minimum uint
	Maximum uint
}

func (c CoreCompatibility) supports(version uint) bool {
	return version >= c.Minimum && (c.Maximum == 0 || version <= c.Maximum)
}

// MigrationStream is a migration history that an edition versions independently
// of the core migrations.
type MigrationStream interface {
	// Name returns the name that identifies the stream in errors and must be
	// unique among modules.
	Name() string
	// CoreCompatibility returns the core migration versions the stream can run
	// against.
	CoreCompatibility() CoreCompatibility
	// Migrate applies the pending migrations of the stream. It runs after the
	// core migrations.
	Migrate(context.Context, *database.DB) error
}

// EmbeddedMigration is the standard independently-versioned migration stream.
type EmbeddedMigration struct {
	StreamName    string
	Files         fs.FS
	PostgresPath  string
	SQLitePath    string
	HistoryTable  string
	Compatibility CoreCompatibility
}

// Name implements [MigrationStream].
func (m EmbeddedMigration) Name() string { return m.StreamName }

// CoreCompatibility implements [MigrationStream].
func (m EmbeddedMigration) CoreCompatibility() CoreCompatibility { return m.Compatibility }

// Migrate implements [MigrationStream]. It uses the migration directory of db's
// driver.
func (m EmbeddedMigration) Migrate(_ context.Context, db *database.DB) error {
	return db.MigrateStream(m.Files, m.PostgresPath, m.SQLitePath, m.HistoryTable)
}

// Dependencies contains only the ports available to edition modules. It never
// exposes the web or app layers.
type Dependencies struct {
	SQL         bun.IDB
	AuditEvents audit.Reader
	Logger      *slog.Logger
	Now         func() time.Time
}

// AuditDecorator wraps the audit writer. The wrapper must keep the durability
// guarantee of the writer it is given.
type AuditDecorator func(audit.Writer) audit.Writer

// PolicyDecorator wraps the policy evaluator. A wrapper can deny but never
// grant: Composition.Policy intersects its answers with the core evaluator.
// Lists ask the wrapper's Can about every resource. A wrapper that looks up data
// for its decision should load it for all of them in Prefetch, through
// [access.StoreOperationFact], and read it in Can with [access.OperationFact].
type PolicyDecorator func(access.PolicyEvaluator) access.PolicyEvaluator

// AuthenticatorDecorator wraps the request authenticator.
type AuthenticatorDecorator func(identity.Authenticator) identity.Authenticator

// CredentialDecorator wraps the connection credential provider.
type CredentialDecorator func(credentials.Provider) credentials.Provider

// Route is an HTTP handler contributed by a module. It is served under a prefix
// that is the module's name.
type Route struct {
	Module  string
	Handler http.Handler
}

// Setting declares a setting key that a module owns. The core does not consume
// settings yet; see Composition.Unwired.
type Setting struct{ Key string }

// Registrar collects typed contributions in module order. Register may only
// be called while a module is being composed.
type Registrar struct {
	deps                    Dependencies
	module                  string
	auditDecorators         []AuditDecorator
	policyDecorators        []PolicyDecorator
	authenticatorDecorators []AuthenticatorDecorator
	credentialDecorators    []CredentialDecorator
	routes                  []Route
	jobs                    []jobs.Definition
	settings                []Setting
	migrations              []MigrationStream
	authenticators          []identity.Authenticator
	methods                 []identity.Method
	factors                 []identity.Factor
	factorPolicies          []identity.FactorPolicy
	signInPolicies          []identity.SignInPolicy
	requestPolicies         []identity.RequestPolicy
	conditions              []access.Condition
	posture                 []identity.PostureProvider
	keys                    map[string]struct{}
}

func newRegistrar(deps Dependencies) *Registrar {
	return &Registrar{deps: deps, keys: make(map[string]struct{})}
}

// Deps returns the ports a module may use to build its contributions.
func (r *Registrar) Deps() Dependencies { return r.deps }

func (r *Registrar) unique(kind, name string) error {
	if name == "" {
		return fmt.Errorf("edition: %s name is required", kind)
	}
	key := kind + ":" + name
	if _, exists := r.keys[key]; exists {
		return fmt.Errorf("edition: duplicate %s %q", kind, name)
	}
	r.keys[key] = struct{}{}
	return nil
}

// DecorateAudit adds a decorator around the audit writer. Later decorators wrap
// earlier ones. A nil decorator is an error.
func (r *Registrar) DecorateAudit(d AuditDecorator) error {
	if d == nil {
		return errors.New("edition: nil audit decorator")
	}
	r.auditDecorators = append(r.auditDecorators, d)
	return nil
}

// DecoratePolicy adds a decorator around the policy evaluator. Later decorators
// wrap earlier ones. A nil decorator is an error.
func (r *Registrar) DecoratePolicy(d PolicyDecorator) error {
	if d == nil {
		return errors.New("edition: nil policy decorator")
	}
	r.policyDecorators = append(r.policyDecorators, d)
	return nil
}

// DecorateIdentity adds a decorator around the request authenticator. A nil
// decorator is an error.
func (r *Registrar) DecorateIdentity(d AuthenticatorDecorator) error {
	if d == nil {
		return errors.New("edition: nil identity decorator")
	}
	r.authenticatorDecorators = append(r.authenticatorDecorators, d)
	return nil
}

// DecorateCredential adds a decorator around the credential provider. A nil
// decorator is an error.
func (r *Registrar) DecorateCredential(d CredentialDecorator) error {
	if d == nil {
		return errors.New("edition: nil credential decorator")
	}
	r.credentialDecorators = append(r.credentialDecorators, d)
	return nil
}

// Route adds the module's HTTP handler. A module has one handler, so a second
// call is an error.
func (r *Registrar) Route(handler http.Handler) error {
	if handler == nil {
		return errors.New("edition: nil route handler")
	}
	if err := r.unique("route", r.module); err != nil {
		return err
	}
	r.routes = append(r.routes, Route{Module: r.module, Handler: handler})
	return nil
}

// Job adds a background job. Its type must be unique among modules.
func (r *Registrar) Job(def jobs.Definition) error {
	if err := r.unique("job", def.Type); err != nil {
		return err
	}
	r.jobs = append(r.jobs, def)
	return nil
}

// Setting claims a setting key. The key must be unique among modules.
func (r *Registrar) Setting(setting Setting) error {
	if err := r.unique("setting", setting.Key); err != nil {
		return err
	}
	r.settings = append(r.settings, setting)
	return nil
}

// Migration adds a migration stream. Its name must be unique among modules.
func (r *Registrar) Migration(stream MigrationStream) error {
	if stream == nil {
		return errors.New("edition: nil migration stream")
	}
	if err := r.unique("migration", stream.Name()); err != nil {
		return err
	}
	r.migrations = append(r.migrations, stream)
	return nil
}

// Authenticator adds a way to authenticate requests.
func (r *Registrar) Authenticator(value identity.Authenticator) {
	r.authenticators = append(r.authenticators, value)
}

// Method adds a sign-in method.
// The core does not consume it yet; see Composition.Unwired.
func (r *Registrar) Method(value identity.Method) { r.methods = append(r.methods, value) }

// Factor adds an additional authentication factor.
// The core does not consume it yet; see Composition.Unwired.
func (r *Registrar) Factor(value identity.Factor) { r.factors = append(r.factors, value) }

// FactorPolicy adds a policy that decides which factors a sign-in needs.
// The core does not consume it yet; see Composition.Unwired.
func (r *Registrar) FactorPolicy(value identity.FactorPolicy) {
	r.factorPolicies = append(r.factorPolicies, value)
}

// SignInPolicy adds a policy that can refuse a sign-in.
// The core does not consume it yet; see Composition.Unwired.
func (r *Registrar) SignInPolicy(value identity.SignInPolicy) {
	r.signInPolicies = append(r.signInPolicies, value)
}

// RequestPolicy adds a policy that can refuse an authenticated request.
func (r *Registrar) RequestPolicy(value identity.RequestPolicy) {
	r.requestPolicies = append(r.requestPolicies, value)
}

// Condition adds a condition that access rules can refer to.
// The core does not consume it yet; see Composition.Unwired.
func (r *Registrar) Condition(value access.Condition) { r.conditions = append(r.conditions, value) }

// PostureProvider adds a source of device posture.
func (r *Registrar) PostureProvider(value identity.PostureProvider) {
	r.posture = append(r.posture, value)
}

// Composition holds the contributions of an edition's licensed modules. It is
// immutable after Compose, and its accessors return copies.
type Composition struct {
	name         string
	capabilities Capabilities
	registrar    *Registrar
}

// Compose checks the license and registers each licensed module with deps.
func Compose(ctx context.Context, candidate Edition, deps Dependencies) (*Composition, error) {
	if candidate == nil {
		return nil, errors.New("edition is required")
	}
	if candidate.Name() == "" {
		return nil, errors.New("edition name is required")
	}
	license, err := checkLicense(ctx, candidate, deps)
	if err != nil {
		return nil, err
	}

	states := make(map[string]State, len(Catalog))
	known := make(map[string]bool, len(Catalog))
	for _, feature := range Catalog {
		states[feature.Key] = StateUpgrade
		known[feature.Key] = true
	}
	registrar := newRegistrar(deps)
	modules := make(map[string]struct{})
	moduleFeatures := make(map[string]string)
	for _, module := range candidate.Modules() {
		if module == nil {
			return nil, fmt.Errorf("edition %q contains a nil module", candidate.Name())
		}
		name, feature := module.Name(), module.Feature()
		if name == "" {
			return nil, fmt.Errorf("edition %q contains a module with no name", candidate.Name())
		}
		if _, exists := modules[name]; exists {
			return nil, fmt.Errorf("edition %q contains duplicate module %q", candidate.Name(), name)
		}
		modules[name] = struct{}{}
		if !known[feature] {
			return nil, fmt.Errorf("module %q references unknown feature %q", name, feature)
		}
		if owner, exists := moduleFeatures[feature]; exists {
			return nil, fmt.Errorf("modules %q and %q reference the same feature %q", owner, name, feature)
		}
		moduleFeatures[feature] = name
		if !license.Features[feature] {
			states[feature] = StateUnlicensed
			continue
		}
		registrar.module = name
		if err := module.Register(registrar); err != nil {
			return nil, fmt.Errorf("register edition module %q: %w", name, err)
		}
		states[feature] = StateAvailable
	}
	registrar.module = ""
	capabilities := Capabilities{Edition: candidate.Name(), Features: make([]Capability, 0, len(Catalog))}
	for _, feature := range Catalog {
		capabilities.Features = append(capabilities.Features, Capability{Feature: feature, State: states[feature.Key]})
	}
	sort.Slice(capabilities.Features, func(i, j int) bool { return capabilities.Features[i].Key < capabilities.Features[j].Key })
	return &Composition{name: candidate.Name(), capabilities: capabilities, registrar: registrar}, nil
}

// checkLicense returns the candidate's license. An expired license is not an
// error; it only loses its features.
func checkLicense(ctx context.Context, candidate Edition, deps Dependencies) (License, error) {
	licenser := candidate.Licenser()
	if licenser == nil {
		return License{}, fmt.Errorf("edition %q has no licenser", candidate.Name())
	}
	license, err := licenser.Check(ctx)
	if err != nil {
		return License{}, fmt.Errorf("check %s license: %w", candidate.Name(), err)
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	if license.ExpiresAt != nil && !now().Before(*license.ExpiresAt) {
		logger := deps.Logger
		if logger == nil {
			logger = slog.New(slog.DiscardHandler)
		}
		logger.WarnContext(ctx, "edition license expired; licensed features are disabled",
			"edition", candidate.Name(), "expired_at", license.ExpiresAt.UTC())
		license.Features = nil
	}
	return license, nil
}

// Name returns the name of the composed edition.
func (c *Composition) Name() string { return c.name }

// Capabilities returns the state of every catalog feature.
func (c *Composition) Capabilities() Capabilities { return c.capabilities.Clone() }

// Migrations returns the contributed migration streams in module order.
func (c *Composition) Migrations() []MigrationStream {
	return append([]MigrationStream(nil), c.registrar.migrations...)
}

// Jobs returns the contributed background jobs in module order.
func (c *Composition) Jobs() []jobs.Definition {
	return append([]jobs.Definition(nil), c.registrar.jobs...)
}

// Authenticators returns the contributed authenticators in module order.
func (c *Composition) Authenticators() []identity.Authenticator {
	return append([]identity.Authenticator(nil), c.registrar.authenticators...)
}

// RequestPolicies returns the contributed request policies in module order.
func (c *Composition) RequestPolicies() []identity.RequestPolicy {
	return append([]identity.RequestPolicy(nil), c.registrar.requestPolicies...)
}

// PostureProviders returns the contributed posture providers in module order.
func (c *Composition) PostureProviders() []identity.PostureProvider {
	return append([]identity.PostureProvider(nil), c.registrar.posture...)
}

// Audit wraps core in the contributed audit decorators. The last one registered
// is outermost.
func (c *Composition) Audit(core audit.Writer) audit.Writer {
	for _, decorator := range c.registrar.auditDecorators {
		core = decorator(core)
	}
	return core
}

// Policy wraps core in the contributed policy decorators. A decorated evaluator
// allows only what core allows too, and it implements [access.Restricting].
// Without decorators it returns core.
func (c *Composition) Policy(core access.PolicyEvaluator) access.PolicyEvaluator {
	baseline := core
	for _, decorator := range c.registrar.policyDecorators {
		core = decorator(core)
	}
	if len(c.registrar.policyDecorators) == 0 {
		return core
	}
	return restrictivePolicy{baseline: baseline, extension: core}
}

// Credentials applies credential decorators in module registration order.
func (c *Composition) Credentials(core credentials.Provider) credentials.Provider {
	for _, decorator := range c.registrar.credentialDecorators {
		core = decorator(core)
	}
	return core
}

// Authenticator applies identity decorators in module registration order.
func (c *Composition) Authenticator(core identity.Authenticator) identity.Authenticator {
	for _, decorator := range c.registrar.authenticatorDecorators {
		core = decorator(core)
	}
	return core
}

// consumedContributions names the Registrar slice fields whose contributions
// the running core consumes. Unwired reports every other slice field, so a
// new contribution kind fails startup until the host consumes it and lists it
// here.
var consumedContributions = map[string]bool{
	"auditDecorators":         true,
	"policyDecorators":        true,
	"authenticatorDecorators": true,
	"credentialDecorators":    true,
	"routes":                  true,
	"jobs":                    true,
	"migrations":              true,
	"authenticators":          true,
	"requestPolicies":         true,
	"posture":                 true,
}

// Unwired lists contribution kinds that a module registered but that the
// running core does not consume yet. The host must refuse to start with them
// rather than drop them silently.
func (c *Composition) Unwired() []string {
	v := reflect.ValueOf(c.registrar).Elem()
	var kinds []string
	for _, field := range reflect.VisibleFields(v.Type()) {
		if field.Type.Kind() != reflect.Slice || consumedContributions[field.Name] {
			continue
		}
		if v.FieldByIndex(field.Index).Len() > 0 {
			kinds = append(kinds, field.Name)
		}
	}
	sort.Strings(kinds)
	return kinds
}

// restrictivePolicy makes the extension seam monotonic: decorators may deny
// a core grant, but they cannot manufacture a grant that core denied.
type restrictivePolicy struct {
	baseline  access.PolicyEvaluator
	extension access.PolicyEvaluator
}

var _ access.Restricting = restrictivePolicy{}

// RestrictsRoleBindings implements [access.Restricting].
func (restrictivePolicy) RestrictsRoleBindings() {}

// Can implements [access.PolicyEvaluator]. Both the core evaluator and the
// decorators must allow.
func (p restrictivePolicy) Can(ctx context.Context, accountID, orgID int64, ownerType, resourceType string, resourceID int64, permission string) bool {
	return p.baseline.Can(ctx, accountID, orgID, ownerType, resourceType, resourceID, permission) &&
		p.extension.Can(ctx, accountID, orgID, ownerType, resourceType, resourceID, permission)
}

// Prefetch implements [access.PolicyEvaluator]. It prefetches for the core
// evaluator even when a decorator does not forward the call.
func (p restrictivePolicy) Prefetch(ctx context.Context, accountID, orgID int64, ownerType, resourceType string, resourceIDs []int64) error {
	return errors.Join(
		p.baseline.Prefetch(ctx, accountID, orgID, ownerType, resourceType, resourceIDs),
		p.extension.Prefetch(ctx, accountID, orgID, ownerType, resourceType, resourceIDs),
	)
}

// EffectivePermissions implements [access.PolicyEvaluator]. It returns the
// permissions that both the core evaluator and the decorators report.
func (p restrictivePolicy) EffectivePermissions(ctx context.Context, accountID, orgID int64, ownerType, resourceType string, resourceID int64) ([]string, error) {
	baseline, err := p.baseline.EffectivePermissions(ctx, accountID, orgID, ownerType, resourceType, resourceID)
	if err != nil {
		return nil, err
	}
	extension, err := p.extension.EffectivePermissions(ctx, accountID, orgID, ownerType, resourceType, resourceID)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]struct{}, len(extension))
	for _, permission := range extension {
		allowed[permission] = struct{}{}
	}
	result := make([]string, 0, len(baseline))
	for _, permission := range baseline {
		if _, ok := allowed[permission]; ok {
			result = append(result, permission)
		}
	}
	sort.Strings(result)
	return result, nil
}

// Routes returns the module handlers that Handler mounts. Handler hides them
// behind one mount, so a route inventory must read them here.
func (c *Composition) Routes() []Route { return slices.Clone(c.registrar.routes) }

// Handler returns a handler that serves each module's route under "/" and the
// module's name, with that prefix stripped. It is nil when no module
// contributes a route.
func (c *Composition) Handler() http.Handler {
	if len(c.registrar.routes) == 0 {
		return nil
	}
	mux := http.NewServeMux()
	for _, route := range c.registrar.routes {
		prefix := "/" + route.Module
		mux.Handle(prefix, http.StripPrefix(prefix, route.Handler))
		mux.Handle(prefix+"/", http.StripPrefix(prefix, route.Handler))
	}
	return mux
}

// Migrate applies streams in order. It first checks that every stream supports
// the running core version and applies none if one does not.
func Migrate(ctx context.Context, db *database.DB, streams []MigrationStream) error {
	for _, stream := range streams {
		compatibility := stream.CoreCompatibility()
		if !compatibility.supports(database.CoreMigrationVersion) {
			return fmt.Errorf("edition migration stream %q supports core migrations %d..%d, running core version is %d", stream.Name(), compatibility.Minimum, compatibility.Maximum, database.CoreMigrationVersion)
		}
	}
	for _, stream := range streams {
		if err := stream.Migrate(ctx, db); err != nil {
			return fmt.Errorf("migrate edition stream %q: %w", stream.Name(), err)
		}
	}
	return nil
}
