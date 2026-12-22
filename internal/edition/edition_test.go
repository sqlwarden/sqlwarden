package edition

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/jobs"
)

type testEdition struct {
	name     string
	licenser Licenser
	modules  []Module
}

func (e testEdition) Name() string       { return e.name }
func (e testEdition) Licenser() Licenser { return e.licenser }
func (e testEdition) Modules() []Module  { return e.modules }

type testModule struct {
	name, feature string
	register      func(*Registrar) error
}

func (m testModule) Name() string    { return m.name }
func (m testModule) Feature() string { return m.feature }
func (m testModule) Register(r *Registrar) error {
	if m.register == nil {
		return nil
	}
	return m.register(r)
}

func licensed(features ...string) Licenser {
	return LicenserFunc(func(context.Context) (License, error) {
		result := make(map[string]bool, len(features))
		for _, feature := range features {
			result[feature] = true
		}
		return License{Features: result}, nil
	})
}

func TestComposeFiltersUnlicensedModulesAndReportsState(t *testing.T) {
	called := false
	composition, err := Compose(context.Background(), testEdition{
		name:     editionNameForTest,
		licenser: licensed(),
		modules: []Module{testModule{name: "audit", feature: Catalog[0].Key, register: func(*Registrar) error {
			called = true
			return nil
		}}},
	}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("unlicensed module was registered")
	}
	if got := composition.Capabilities().Features[0].State; got != StateUnlicensed {
		t.Fatalf("state = %q, want %q", got, StateUnlicensed)
	}
}

func TestComposeTreatsExpiredLicenseAsUnlicensed(t *testing.T) {
	expired := time.Now().Add(-time.Second)
	composition, err := Compose(context.Background(), testEdition{
		name: editionNameForTest,
		licenser: LicenserFunc(func(context.Context) (License, error) {
			return License{Features: map[string]bool{Catalog[0].Key: true}, ExpiresAt: &expired}, nil
		}),
		modules: []Module{testModule{name: "audit", feature: Catalog[0].Key}},
	}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	if got := composition.Capabilities().Features[0].State; got != StateUnlicensed {
		t.Fatalf("state = %q, want %q", got, StateUnlicensed)
	}
}

func TestComposeLogsExpiredLicense(t *testing.T) {
	var logs bytes.Buffer
	expired := time.Now().Add(-time.Second)
	_, err := Compose(context.Background(), testEdition{
		name: editionNameForTest,
		licenser: LicenserFunc(func(context.Context) (License, error) {
			return License{Features: map[string]bool{Catalog[0].Key: true}, ExpiresAt: &expired}, nil
		}),
	}, Dependencies{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	if got := logs.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, "edition license expired") {
		t.Fatalf("expired license not logged as a warning: %q", got)
	}
}

func TestComposeDoesNotLogUnexpiredLicense(t *testing.T) {
	var logs bytes.Buffer
	future := time.Now().Add(time.Hour)
	_, err := Compose(context.Background(), testEdition{
		name: editionNameForTest,
		licenser: LicenserFunc(func(context.Context) (License, error) {
			return License{Features: map[string]bool{Catalog[0].Key: true}, ExpiresAt: &future}, nil
		}),
	}, Dependencies{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "edition license expired") {
		t.Fatalf("unexpired license logged as expired: %q", logs.String())
	}
}

func TestUnwiredReportsEveryUnconsumedContributionKind(t *testing.T) {
	composition, err := Compose(context.Background(), testEdition{
		name:     editionNameForTest,
		licenser: licensed(Catalog[0].Key),
		modules: []Module{testModule{name: "unwired", feature: Catalog[0].Key, register: func(r *Registrar) error {
			r.Method(nil)
			r.Factor(nil)
			r.FactorPolicy(nil)
			r.SignInPolicy(nil)
			r.Condition(nil)
			return r.Setting(Setting{Key: "retention"})
		}}},
	}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"conditions", "factorPolicies", "factors", "methods", "settings", "signInPolicies"}
	if got := composition.Unwired(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Unwired() = %v, want %v", got, want)
	}
}

func TestConsumedContributionsNameRegistrarSliceFields(t *testing.T) {
	fields := map[string]reflect.Kind{}
	for _, field := range reflect.VisibleFields(reflect.TypeFor[Registrar]()) {
		fields[field.Name] = field.Type.Kind()
	}
	for name := range consumedContributions {
		if kind, ok := fields[name]; !ok || kind != reflect.Slice {
			t.Errorf("consumedContributions lists %q, which is not a Registrar slice field", name)
		}
	}
}

func TestComposeRejectsInvalidModulesAndDuplicateContributions(t *testing.T) {
	tests := map[string][]Module{
		"nil module": {nil},
		"duplicate module": {
			testModule{name: "audit", feature: Catalog[0].Key},
			testModule{name: "audit", feature: Catalog[0].Key},
		},
		"duplicate route": {testModule{name: "audit", feature: Catalog[0].Key, register: func(r *Registrar) error {
			if err := r.Route(httpHandler{}); err != nil {
				return err
			}
			return r.Route(httpHandler{})
		}}},
		"duplicate migration": {testModule{name: "audit", feature: Catalog[0].Key, register: func(r *Registrar) error {
			migration := testMigration{name: "enterprise"}
			if err := r.Migration(migration); err != nil {
				return err
			}
			return r.Migration(migration)
		}}},
		"duplicate job": {testModule{name: "audit", feature: Catalog[0].Key, register: func(r *Registrar) error {
			definition := jobs.Definition{Type: "audit.reconcile"}
			if err := r.Job(definition); err != nil {
				return err
			}
			return r.Job(definition)
		}}},
	}
	for name, modules := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Compose(context.Background(), testEdition{name: editionNameForTest, licenser: licensed(Catalog[0].Key), modules: modules}, Dependencies{})
			if err == nil {
				t.Fatal("Compose succeeded")
			}
		})
	}
}

func TestDecoratorOrderAndCapabilityCopies(t *testing.T) {
	var order []string
	module := testModule{name: "audit", feature: Catalog[0].Key, register: func(r *Registrar) error {
		for _, name := range []string{"first", "second"} {
			name := name
			if err := r.DecorateAudit(func(next audit.Writer) audit.Writer {
				return audit.WriterFunc(func(ctx context.Context, event audit.Event) error {
					order = append(order, name)
					return next.Write(ctx, event)
				})
			}); err != nil {
				return err
			}
		}
		return nil
	}}
	composition, err := Compose(context.Background(), testEdition{name: editionNameForTest, licenser: licensed(Catalog[0].Key), modules: []Module{module}}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	writer := composition.Audit(audit.WriterFunc(func(context.Context, audit.Event) error {
		order = append(order, "core")
		return nil
	}))
	if err := writer.Write(context.Background(), audit.Event{}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"second", "first", "core"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	copy := composition.Capabilities()
	copy.Features[0].State = StateUpgrade
	if !composition.Capabilities().Available(Catalog[0].Key) {
		t.Fatal("mutating capability copy changed composition")
	}
}

func TestCredentialDecoratorsComposeInRegistrationOrderAndAreWired(t *testing.T) {
	var order []string
	module := testModule{name: "audit", feature: Catalog[0].Key, register: func(r *Registrar) error {
		for _, name := range []string{"first", "second"} {
			name := name
			if err := r.DecorateCredential(func(next credentials.Provider) credentials.Provider {
				return recordingProvider{name: name, next: next, order: &order}
			}); err != nil {
				return err
			}
		}
		return nil
	}}
	composition, err := Compose(context.Background(), testEdition{
		name: editionNameForTest, licenser: licensed(Catalog[0].Key), modules: []Module{module},
	}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	if unwired := composition.Unwired(); len(unwired) != 0 {
		t.Fatalf("credential decorator reported as unwired: %v", unwired)
	}

	provider := composition.Credentials(recordingProvider{name: "core", order: &order})
	if _, err := provider.Resolve(context.Background(), credentials.ConnectionRef{}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"second", "first", "core"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

func TestDecorateCredentialRejectsNil(t *testing.T) {
	module := testModule{name: "audit", feature: Catalog[0].Key, register: func(r *Registrar) error {
		return r.DecorateCredential(nil)
	}}
	_, err := Compose(context.Background(), testEdition{
		name: editionNameForTest, licenser: licensed(Catalog[0].Key), modules: []Module{module},
	}, Dependencies{})
	if err == nil || err.Error() != "register edition module \"audit\": edition: nil credential decorator" {
		t.Fatalf("error = %v, want nil credential decorator", err)
	}
}

func TestCredentialDecoratorPassesThroughCoreNotFound(t *testing.T) {
	module := testModule{name: "audit", feature: Catalog[0].Key, register: func(r *Registrar) error {
		return r.DecorateCredential(func(next credentials.Provider) credentials.Provider {
			return recordingProvider{next: next}
		})
	}}
	composition, err := Compose(context.Background(), testEdition{
		name: editionNameForTest, licenser: licensed(Catalog[0].Key), modules: []Module{module},
	}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}

	provider := composition.Credentials(recordingProvider{resolveErr: credentials.ErrNotFound})
	_, err = provider.Resolve(context.Background(), credentials.ConnectionRef{})
	if !errors.Is(err, credentials.ErrNotFound) {
		t.Fatalf("Resolve error = %v, want core ErrNotFound", err)
	}
}

func TestPolicyDecoratorCannotBypassCoreAndMayRestrict(t *testing.T) {
	module := testModule{name: "audit", feature: Catalog[0].Key, register: func(r *Registrar) error {
		return r.DecoratePolicy(func(access.PolicyEvaluator) access.PolicyEvaluator {
			return fixedPolicy{allow: true, permissions: []string{"read", "write"}}
		})
	}}
	composition, err := Compose(context.Background(), testEdition{name: editionNameForTest, licenser: licensed(Catalog[0].Key), modules: []Module{module}}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	policy := composition.Policy(fixedPolicy{permissions: []string{"read"}})
	if policy.Can(context.Background(), 0, 0, "", "", 0, "read") {
		t.Fatal("decorator bypassed core denial")
	}
	permissions, err := policy.EffectivePermissions(context.Background(), 0, 0, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(permissions, []string{"read"}) {
		t.Fatalf("permissions = %v", permissions)
	}
}

func TestPolicyIsRestrictingOnlyWithDecorators(t *testing.T) {
	undecorated, err := Compose(context.Background(), testEdition{name: editionNameForTest, licenser: licensed(Catalog[0].Key)}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := undecorated.Policy(fixedPolicy{}).(access.Restricting); ok {
		t.Fatal("policy without decorators reports that it restricts role bindings")
	}

	module := testModule{name: "audit", feature: Catalog[0].Key, register: func(r *Registrar) error {
		return r.DecoratePolicy(func(core access.PolicyEvaluator) access.PolicyEvaluator { return core })
	}}
	decorated, err := Compose(context.Background(), testEdition{name: editionNameForTest, licenser: licensed(Catalog[0].Key), modules: []Module{module}}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := decorated.Policy(fixedPolicy{}).(access.Restricting); !ok {
		t.Fatal("decorated policy does not report that it restricts role bindings")
	}
}

func TestRestrictivePolicyEffectivePermissionsDoesNotMutateBaseline(t *testing.T) {
	baseline := fixedPolicy{permissions: []string{"c", "a", "b"}}
	policy := restrictivePolicy{
		baseline:  baseline,
		extension: fixedPolicy{permissions: []string{"b"}},
	}

	permissions, err := policy.EffectivePermissions(context.Background(), 0, 0, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(permissions, []string{"b"}) {
		t.Errorf("permissions = %v, want [b]", permissions)
	}
	if !reflect.DeepEqual(baseline.permissions, []string{"c", "a", "b"}) {
		t.Errorf("baseline permissions = %v, want [c a b]", baseline.permissions)
	}
}

func TestComposeDelegatesLicenserError(t *testing.T) {
	want := errors.New("license unavailable")
	_, err := Compose(context.Background(), testEdition{name: editionNameForTest, licenser: LicenserFunc(func(context.Context) (License, error) {
		return License{}, want
	})}, Dependencies{})
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want wrapped %v", err, want)
	}
}

func TestMigrateValidatesEveryStreamBeforeApplyingAnyAndPreservesOrder(t *testing.T) {
	var order []string
	compatible := CoreCompatibility{Minimum: database.CoreMigrationVersion, Maximum: database.CoreMigrationVersion}
	streams := []MigrationStream{
		testMigration{name: "first", compatibility: compatible, migrate: func() { order = append(order, "first") }},
		testMigration{name: "second", compatibility: compatible, migrate: func() { order = append(order, "second") }},
	}
	if err := Migrate(context.Background(), nil, streams); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"first", "second"}) {
		t.Fatalf("migration order = %v", order)
	}

	order = nil
	streams = append(streams, testMigration{name: "incompatible", compatibility: CoreCompatibility{Minimum: database.CoreMigrationVersion + 1}, migrate: func() { order = append(order, "incompatible") }})
	if err := Migrate(context.Background(), nil, streams); err == nil {
		t.Fatal("incompatible stream was accepted")
	}
	if len(order) != 0 {
		t.Fatalf("migration ran before compatibility validation completed: %v", order)
	}
}

const editionNameForTest = "test"

type httpHandler struct{}

func (httpHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

type testMigration struct {
	name          string
	compatibility CoreCompatibility
	migrate       func()
}

func (m testMigration) Name() string { return m.name }
func (m testMigration) CoreCompatibility() CoreCompatibility {
	return m.compatibility
}
func (m testMigration) Migrate(context.Context, *database.DB) error {
	if m.migrate != nil {
		m.migrate()
	}
	return nil
}

type fixedPolicy struct {
	allow       bool
	permissions []string
}

type recordingProvider struct {
	name       string
	next       credentials.Provider
	order      *[]string
	resolveErr error
}

func (p recordingProvider) Resolve(ctx context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	if p.order != nil {
		*p.order = append(*p.order, p.name)
	}
	if p.next != nil {
		return p.next.Resolve(ctx, ref)
	}
	return credentials.Credentials{}, p.resolveErr
}

func (p recordingProvider) Reveal(ctx context.Context, ref credentials.ConnectionRef, name credentials.SecretName) (string, error) {
	if p.next != nil {
		return p.next.Reveal(ctx, ref, name)
	}
	return "", credentials.ErrNotRevealable
}

func (p recordingProvider) Describe(ctx context.Context, ref credentials.ConnectionRef) (map[credentials.SecretName]credentials.SecretState, error) {
	if p.next != nil {
		return p.next.Describe(ctx, ref)
	}
	return nil, p.resolveErr
}

func (p fixedPolicy) Can(context.Context, int64, int64, string, string, int64, string) bool {
	return p.allow
}
func (p fixedPolicy) EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error) {
	return p.permissions, nil
}

func (fixedPolicy) Prefetch(context.Context, int64, int64, string, string, []int64) error {
	return nil
}
