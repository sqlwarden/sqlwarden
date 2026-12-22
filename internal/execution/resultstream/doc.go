// Package resultstream streams query results from a connected driver as
// formatted bytes.
//
// Streams are intentionally separate from interactive query responses: they
// read rows through engine cursor capabilities and write formatted bytes
// without retaining the full result set in memory. The package performs no
// authorization; callers reach it through execution.Runtime.Stream.
package resultstream
