// Package pagination holds the page envelope of list responses.
package pagination

// Page is one page of a list response in the shape every paginated endpoint
// returns. Total counts all items, not only those in Items.
type Page[T any] struct {
	Items    []T `json:"items"`
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
	Total    int `json:"total"`
}

// PaginateItems cuts one page out of a complete list. A page below 1 becomes 1,
// a pageSize below 1 becomes 25, and a page past the end is empty. Items is
// never nil, so it encodes as an array, and it shares memory with items.
func PaginateItems[T any](items []T, page, pageSize int) Page[T] {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 25
	}

	total := len(items)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}

	paged := items[start:end]
	if paged == nil {
		paged = []T{}
	}

	return Page[T]{
		Items:    paged,
		Page:     page,
		PageSize: pageSize,
		Total:    total,
	}
}
