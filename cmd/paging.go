package cmd

import (
	"fmt"
	"math"
)

// pageJSON says which part of a list a result holds. The names are those of
// scenesResult.
type pageJSON struct {
	Total   int  `json:"total"`
	Offset  int  `json:"offset"`
	Limit   int  `json:"limit"`
	Count   int  `json:"count"`
	HasMore bool `json:"hasMore"`
}

func newPage(total, offset, limit, count int) pageJSON {
	return pageJSON{Total: total, Offset: offset, Limit: limit, Count: count, HasMore: count > 0 && total-offset > count}
}

const (
	pageDefaultLimit = 50
	pageMaxLimit     = 500
)

// checkPage returns the page size to use: 0 means the default.
func checkPage(limit, offset int) (int, error) {
	if limit == 0 {
		limit = pageDefaultLimit
	}
	if limit < 0 || limit > pageMaxLimit {
		return 0, withCode(codeInvalidArgs, fmt.Errorf("--limit must be 0 (the default, %d) or between 1 and %d, not %d", pageDefaultLimit, pageMaxLimit, limit))
	}
	if offset < 0 {
		return 0, withCode(codeInvalidArgs, fmt.Errorf("--offset must not be negative, not %d", offset))
	}
	return limit, nil
}

// pageBounds cuts offset and limit to a list of n.
func pageBounds(n, offset, limit int) (from, to int) {
	from = min(offset, n)
	return from, from + min(limit, n-from)
}

// serverMaxPage is the most items Stash and Cove give for one request.
const serverMaxPage = 1000

// fetchWindow reads limit items from offset on, from a server that only knows
// whole pages: one request when offset is a multiple of limit, else two.
func fetchWindow[T any](offset, limit int, find func(page, perPage int) ([]T, int, error)) ([]T, int, error) {
	// Past this the server's 32-bit arithmetic overflows.
	offset = min(offset, math.MaxInt32-serverMaxPage)
	per := min(limit, serverMaxPage)
	var out []T
	skip := offset % per
	for page := offset/per + 1; ; page++ {
		items, total, err := find(page, per)
		if err != nil {
			return nil, total, err
		}
		out = append(out, items[min(skip, len(items)):]...)
		skip = 0
		if len(items) < per || len(out) >= limit || page*per >= total {
			return out[:min(limit, len(out))], total, nil
		}
	}
}
