package response

import "github.com/sqlwarden/internal/pagination"

type Paginated[T any] = pagination.Page[T]

func PaginateItems[T any](items []T, page, pageSize int) Paginated[T] {
	return pagination.PaginateItems(items, page, pageSize)
}
