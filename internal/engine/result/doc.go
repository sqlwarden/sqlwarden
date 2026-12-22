// Package result defines the normalized result set that every engine returns:
// typed columns, typed cell values, and the size, truncation, and cursor
// details of one statement's result. API responses encode these types directly,
// so their JSON field names are part of the HTTP API.
package result
