package query

import (
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/execution"
)

func completeInputFor(ref access.ConnRef, id execution.SessionID, in CompleteInput) CompleteInput {
	in.Ref = ref
	in.ID = id
	return in
}

func executeInputFor(ref access.ConnRef, in ExecuteInput) ExecuteInput {
	in.Ref = ref
	return in
}
