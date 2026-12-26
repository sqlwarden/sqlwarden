package audit

import (
	"context"
	"io"
	"log/slog"
	"strconv"

	"github.com/sqlwarden/internal/access"
)

// ActionAccessDenied is the action of the event recorded for every refused
// authorization decision.
const ActionAccessDenied = "access.denied"

// DenialRecorder writes each access.Denial as an [OutcomeDenied] event.
type DenialRecorder struct {
	writer Writer
	logger *slog.Logger
}

var _ access.DenialRecorder = DenialRecorder{}

// NewDenialRecorder records denials through writer. A failed write is logged
// at Warn on logger, which defaults to discarding.
func NewDenialRecorder(writer Writer, logger *slog.Logger) DenialRecorder {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return DenialRecorder{writer: writer, logger: logger}
}

// RecordDenial implements access.DenialRecorder.
func (r DenialRecorder) RecordDenial(ctx context.Context, d access.Denial) {
	event := DenialEvent(d)
	if err := Emit(ctx, r.writer, event); err != nil {
		r.logger.WarnContext(ctx, "audit write failed",
			slog.String("action", event.Action),
			slog.String("reason", event.DecisionReason),
			slog.Any("error", err))
	}
}

// DenialEvent builds the audit event that records d.
func DenialEvent(d access.Denial) Event {
	event := Event{
		Actor:          ActorFromPrincipal(d.Principal),
		Action:         ActionAccessDenied,
		Resource:       d.ResourceType,
		ResourceID:     strconv.FormatInt(d.ResourceID, 10),
		Outcome:        OutcomeDenied,
		DecisionReason: d.Reason,
	}
	if d.OrgID != 0 {
		event.OrgID = &d.OrgID
	}
	if d.Permission != "" {
		event.Metadata = map[string]string{"permission": d.Permission}
	}
	if c := d.Principal.Credential; c.Kind.Delegated() {
		if event.Metadata == nil {
			event.Metadata = make(map[string]string)
		}
		event.Metadata["grant_id"] = c.GrantID
	}
	return event
}
