package parser

import "testing"

func TestAgentDelimiters(t *testing.T) {
	for _, tc := range []struct {
		sql     string
		refused bool
	}{
		{`SELECT 1`, false},
		{`SELECT 1;`, false},
		{`SELECT 'first; second';`, false},
		{`SELECT 'first''s; second'`, false},
		{`SELECT 'café;'`, false},
		{`SELECT 'first', 'second; third'`, false},
		{`SELECT 'first; second' + 'third'`, false},
		{`SELECT 1; SELECT 2`, true},
		{`SELECT 'first; second'; SELECT 2`, true},
		{`SELECT 'first; second';;`, true},
		{`SELECT 'first; second`, true},
		{`SELECT 'first\; second'`, true},
		{`SELECT 'first; second' /* note */`, true},
		{`SELECT "first; second"`, true},
		{`SELECT q'[first; second]'`, true},
		{`SELECT $$first; second$$`, true},
	} {
		if got := HasExtraAgentDelimiter(tc.sql); got != tc.refused {
			t.Errorf("HasExtraAgentDelimiter(%q) = %t, want %t", tc.sql, got, tc.refused)
		}
	}
}
