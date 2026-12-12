package httpapi

import (
	"context"
	"encoding/json"
)

// digestReadWords returns the total word count of the items each digest result
// links, for the results on one page.
//
// A result carries no body of its own — it is a selection of items — so its
// reading time is the sum over those items' stored word counts. One grouped
// query per page, keyed by the ids the handler already has, instead of a
// correlated subquery per row.
//
// A result is reported as NULL (unknown) when it links no items, or when any
// linked item is still unmeasured: a partial sum would tell the reader a long
// digest is short, which is worse than showing no estimate at all.
func (s *Server) digestReadWords(ctx context.Context, ids []int64) (map[int64]*int64, error) {
	out := make(map[int64]*int64, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.queries.ListReadWordsByResultIDs(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		// linked == known means every linked item has a measurement. Zero
		// linked is the empty digest, which has nothing to read.
		if r.Linked == 0 || r.Known < r.Linked {
			out[r.ResultID] = nil
			continue
		}
		words := r.Words
		out[r.ResultID] = &words
	}
	return out, nil
}
