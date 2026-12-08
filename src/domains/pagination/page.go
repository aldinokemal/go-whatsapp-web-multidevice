// Package pagination defines the offset-based list response used by GOWA.
package pagination

type Request struct {
	Limit  int `json:"limit" query:"limit"`
	Offset int `json:"offset" query:"offset"`
}

type Metadata struct {
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
	Total  int `json:"total"`
}

type Page[T any] struct {
	Data       []T      `json:"data"`
	Pagination Metadata `json:"pagination"`
}

// Slice takes a page of already filtered, ordered items using validated bounds.
func Slice[T any](items []T, limit, offset int) Page[T] {
	total := len(items)
	start := min(offset, total)
	end := start + min(limit, total-start)
	data := items[start:end]
	if data == nil {
		data = []T{}
	}
	return Page[T]{Data: data, Pagination: Metadata{Limit: limit, Offset: offset, Total: total}}
}
