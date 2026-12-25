package api

// PageSize is Airflow's default api.maximum_page_limit; the server silently
// clamps anything larger.
const PageSize = 100

// FetchPages reads consecutive pages until the server's total is reached or
// maxPages have been read, in which case total exceeds len(items). fetch gets
// the offset and returns one page of at most PageSize items plus the total.
func FetchPages[T any](maxPages int, fetch func(offset int) (page []T, total int, err error)) (items []T, total int, err error) {
	for range maxPages {
		page, n, err := fetch(len(items))
		if err != nil {
			return nil, 0, err
		}
		items, total = append(items, page...), n
		if len(page) == 0 || len(items) >= total {
			return items, len(items), nil
		}
	}
	return items, total, nil
}
