package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/query"
)

func TestChangeErrors(t *testing.T) {
	for _, tc := range []struct {
		err   error
		code  string
		retry int
	}{
		{&query.AgentActionRateError{RetryAfter: time.Millisecond}, "action_rate", 1},
		{query.ErrAgentSessionLimit, "agent_session_limit", 0},
		{context.DeadlineExceeded, "timed_out", 0},
		{context.Canceled, "cancelled", 0},
		{query.ErrNotFound, "not_available", 0},
		{query.ErrForbidden, "not_available", 0},
	} {
		wire := changeError(query.ChangeResult{Outcome: "not_started"}, errors.Join(tc.err, errors.New("sensitive-value")))
		var response struct {
			Code    string
			Outcome string
			Retry   int `json:"retry_after_seconds"`
		}
		if json.Unmarshal([]byte(wire), &response) != nil || response.Outcome != "not_started" || response.Code != tc.code || response.Retry != tc.retry || strings.Contains(wire, "sensitive-value") {
			t.Errorf("unsafe or wrong response for %s", tc.code)
		}
	}
}

func TestReadErrors(t *testing.T) {
	for _, tc := range []struct {
		err   error
		code  string
		retry int
	}{
		{&query.AgentSchemaRateError{RetryAfter: time.Nanosecond}, "schema_request_rate", 1},
		{&query.AgentSchemaRateError{Live: true, RetryAfter: time.Second + time.Millisecond}, "schema_live_rate", 2},
		{&query.AgentActionRateError{RetryAfter: 3 * time.Second}, "action_rate", 3},
		{errors.Join(context.Canceled, query.ErrStopUnconfirmed), "stop_unconfirmed", 0},
		{query.ErrRowTooLarge, "result_too_large", 0},
		{query.ErrRelationshipsUnsupported, "unsupported_schema", 0},
		{query.ErrDefinitionUnsupported, "unsupported_schema", 0},
		{query.ErrAgentSessionLimit, "agent_session_limit", 0},
		{query.ErrReadOnlyUnsupported, "read_unsupported", 0},
	} {
		wire := toolError(errors.Join(tc.err, errors.New("sensitive-value")))
		var response struct {
			Code  string
			Retry int `json:"retry_after_seconds"`
		}
		if json.Unmarshal([]byte(wire), &response) != nil || response.Code != tc.code || response.Retry != tc.retry || strings.Contains(wire, "sensitive-value") {
			t.Errorf("unsafe or wrong response for %s", tc.code)
		}
	}
}
