// Package query holds the use cases on a connected database: connect and
// disconnect, statements, cursors, transactions, database sessions, schema
// reads and changes, completion, query history, and favorites. Every exported
// method authorizes the principal before touching the store.
package query
