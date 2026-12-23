package keyrotation

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/credentials"
)

// ActionKeysRotated is the audit action recorded once per rotation run.
const ActionKeysRotated = "encryption_keys.rotated"

// Report summarizes a rotation pass. It carries counts only, never values.
type Report struct {
	ConnectionsSplit         int `json:"connections_split"`
	ConnectionsNeedReentry   int `json:"connections_need_reentry"`
	ConnectionSecretsRotated int `json:"connection_secrets_rotated"`
	ConnectionSecretsSkipped int `json:"connection_secrets_skipped"`
	FileContentsScanned      int `json:"file_contents_scanned"`
	FileContentsRotated      int `json:"file_contents_rotated"`
	SMTPPasswordsScanned     int `json:"smtp_passwords_scanned"`
	SMTPPasswordsRotated     int `json:"smtp_passwords_rotated"`
}

// Options tunes a rotation pass. The zero value rotates every stage.
type Options struct{}

// ConnectionRotator converts legacy connection rows and re-seals stored
// connection secrets.
type ConnectionRotator interface {
	// Run processes every connection and reports the counts. An error can leave
	// some connections rotated.
	Run(ctx context.Context) (credentials.RotationReport, error)
}

// SMTPRotator re-seals the stored SMTP password. scanned reports whether a
// password is stored at all.
type SMTPRotator interface {
	// RotateSMTPPassword re-seals the password unless the primary key already
	// sealed it.
	RotateSMTPPassword(ctx context.Context) (scanned, rotated bool, err error)
}

// FileRotator re-seals application-encrypted file contents.
type FileRotator interface {
	// RotateContents re-seals every encrypted content that the primary key did
	// not seal, and returns how many it looked at and changed.
	RotateContents(ctx context.Context) (scanned, rotated int, err error)
}

// Deps are the stage ports and logger the service runs with.
type Deps struct {
	Connections ConnectionRotator
	SMTP        SMTPRotator
	Files       FileRotator
	Audit       audit.Writer
	Logger      *slog.Logger
}

// Service runs key rotation for authorized callers.
type Service struct {
	connections ConnectionRotator
	smtp        SMTPRotator
	files       FileRotator
	audit       audit.Writer
	logger      *slog.Logger
}

// New returns a Service. A nil Logger discards logs.
func New(deps Deps) *Service {
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{connections: deps.Connections, smtp: deps.SMTP, files: deps.Files, audit: deps.Audit, logger: logger}
}

// OperatorPrincipal is the principal of the rotate-keys command. Anyone who
// can run the binary against the deployment's configuration and database
// already holds the keys.
func OperatorPrincipal() access.Principal {
	return access.Principal{Credential: access.CredentialInfo{Kind: access.CredentialLocal, Method: "cli"}}
}

func isOperator(p access.Principal) bool {
	return p.Credential.Kind == access.CredentialLocal &&
		p.Subject == (access.SubjectRef{}) &&
		p.OnBehalfOf == nil
}

// Rotate re-encrypts every value not sealed with the primary key. Instance
// administrators and the operator command may run it.
//
// Rotation is idempotent. Each connection, file, and settings row commits on
// its own, so a failure leaves earlier items rotated. A failing stage stops the
// run; the returned report holds the counts reached so far.
func (s *Service) Rotate(ctx context.Context, p access.Principal, opts Options) (Report, error) {
	if !access.IsInstanceAdmin(p) && !isOperator(p) {
		s.logger.WarnContext(ctx, "encryption key rotation denied")
		return Report{}, access.ErrForbidden
	}
	report, err := s.rotate(ctx, opts)
	s.emitRotation(ctx, p, report, err)
	return report, err
}

// emitRotation records the run on a best-effort basis. Each stage commits
// per item, so a failed run that rotated rows is recorded too.
func (s *Service) emitRotation(ctx context.Context, p access.Principal, report Report, runErr error) {
	event := audit.Event{
		Actor:    audit.ActorFromPrincipal(p),
		Action:   ActionKeysRotated,
		Resource: "encryption_keys",
		Outcome:  audit.OutcomeSuccess,
		Metadata: map[string]string{
			"connections_split":          strconv.Itoa(report.ConnectionsSplit),
			"connections_need_reentry":   strconv.Itoa(report.ConnectionsNeedReentry),
			"connection_secrets_rotated": strconv.Itoa(report.ConnectionSecretsRotated),
			"connection_secrets_skipped": strconv.Itoa(report.ConnectionSecretsSkipped),
			"file_contents_scanned":      strconv.Itoa(report.FileContentsScanned),
			"file_contents_rotated":      strconv.Itoa(report.FileContentsRotated),
			"smtp_passwords_scanned":     strconv.Itoa(report.SMTPPasswordsScanned),
			"smtp_passwords_rotated":     strconv.Itoa(report.SMTPPasswordsRotated),
		},
	}
	if runErr != nil {
		event.Outcome = audit.OutcomeFailure
		event.DecisionReason = "stage_failed"
	}
	if err := audit.Emit(ctx, s.audit, event); err != nil {
		s.logger.WarnContext(ctx, "encryption key rotation audit failed", slog.Any("error", err))
	}
}

func (s *Service) rotate(ctx context.Context, _ Options) (Report, error) {

	var report Report
	s.logger.InfoContext(ctx, "encryption key rotation started")

	rotated, err := s.connections.Run(ctx)
	report.ConnectionsSplit = rotated.Split
	report.ConnectionsNeedReentry = rotated.NeedsReentry
	report.ConnectionSecretsRotated = rotated.Reencrypted
	report.ConnectionSecretsSkipped = rotated.Skipped
	if err != nil {
		return report, fmt.Errorf("rotate connection credentials: %w", err)
	}

	scanned, rotatedFiles, err := s.files.RotateContents(ctx)
	report.FileContentsScanned = scanned
	report.FileContentsRotated = rotatedFiles
	if err != nil {
		return report, err
	}
	s.logger.InfoContext(ctx, "file content encryption rotation pass complete",
		slog.Int("file_contents_scanned", report.FileContentsScanned),
		slog.Int("file_contents_rotated", report.FileContentsRotated),
	)

	smtpScanned, smtpRotated, err := s.smtp.RotateSMTPPassword(ctx)
	if smtpScanned {
		report.SMTPPasswordsScanned++
	}
	if smtpRotated {
		report.SMTPPasswordsRotated++
	}
	if err != nil {
		return report, err
	}

	s.logger.InfoContext(ctx, "encryption key rotation complete",
		slog.Int("connections_split", report.ConnectionsSplit),
		slog.Int("connections_need_reentry", report.ConnectionsNeedReentry),
		slog.Int("connection_secrets_rotated", report.ConnectionSecretsRotated),
		slog.Int("connection_secrets_skipped", report.ConnectionSecretsSkipped),
		slog.Int("file_contents_scanned", report.FileContentsScanned),
		slog.Int("file_contents_rotated", report.FileContentsRotated),
	)
	return report, nil
}
