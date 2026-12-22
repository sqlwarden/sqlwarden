package response

import "github.com/sqlwarden/internal/pagination"

// Paginated is the body of a paginated list response.
type Paginated[T any] = pagination.Page[T]

// PaginateItems cuts one page out of a complete list. See
// [pagination.PaginateItems].
func PaginateItems[T any](items []T, page, pageSize int) Paginated[T] {
	return pagination.PaginateItems(items, page, pageSize)
}
