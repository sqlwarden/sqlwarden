package mcp

import (
	"context"
	"encoding/json"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
)

const nativeName = "execute_native"

const nativeSchema = `{"type":"object","required":["sql","confirm_execute"],"additionalProperties":false,
"oneOf":[{"required":["connection_id"]},{"required":["session_id"]}],"properties":{
"connection_id":{"type":"integer","minimum":1},"session_id":{"type":"string","minLength":1},
"sql":{"type":"string","minLength":1},"confirm_execute":{"type":"boolean"}}}`

func executeNative(q *query.Service) Tool {
	type input struct {
		ConnectionID int64  `json:"connection_id,omitempty"`
		SessionID    string `json:"session_id,omitempty"`
		SQL          string `json:"sql"`
		Confirm      bool   `json:"confirm_execute"`
	}
	tool := sdk.Tool{
		Name: nativeName, InputSchema: json.RawMessage(nativeSchema),
		Description: `Execute one native database statement with the target login's privileges. Set confirm_execute to true only if you intend to run it. Choose exactly one connection_id for a fresh connection or session_id from open_session mode native. For a native session, send transaction commands as SQL here, not as separate tools. No scripts or fallback. Check the target independently after an unknown outcome; do not retry automatically.`,
		Annotations: &sdk.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: false},
	}
	return define(tool, []string{access.PermConnExecute}, func(ctx context.Context, p access.Principal, in input) (any, error) {
		return q.ExecuteNative(ctx, p, query.NativeInput{ConnectionID: in.ConnectionID, SessionID: in.SessionID, SQL: in.SQL, ConfirmExecute: in.Confirm})
	})
}
