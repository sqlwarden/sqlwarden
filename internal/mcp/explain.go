package mcp

import (
	"context"
	"crypto/rand"
	"strings"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
)

const explainName = "explain_query"

func explainQuery(q *query.Service) Tool {
	type input struct {
		ID  int64  `json:"connection_id"`
		SQL string `json:"sql"`
	}
	const description = `Return the estimated plan of one read without running it. Pass the bare read, without EXPLAIN. Refuses changes, scripts and unsupported connections; it never runs the query instead. For measured times use analyze_query, which runs the query. Example: {"connection_id":1,"sql":"SELECT * FROM orders"}.`
	return Define(explainName, description, []string{access.PermConnDQL}, true, false, func(ctx context.Context, p access.Principal, in input) (any, error) {
		if in.ID <= 0 || strings.TrimSpace(in.SQL) == "" {
			return nil, errInvalidArguments
		}
		return q.RunDelegatedRead(ctx, p, query.RunDelegatedReadInput{RequestID: rand.Text(), ConnectionID: in.ID, SQL: in.SQL, Estimate: true})
	})
}
