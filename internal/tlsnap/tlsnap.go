// Package tlsnap builds complete-state timeline snapshots from per-field
// series. It is shared by the timeline backends so GetRange and
// GetAffectedRange produce identical results from either store.
package tlsnap

import (
	"time"

	"github.com/leonkaihao/cache/v3/pkg/model"
)

// Point is one stored update of a field: microseconds since epoch and value.
type Point struct {
	TS    int64
	Value string
}

// Series is one field's data for a range query.
type Series struct {
	Field string
	// Prior is the field's last point before the range start, carried into
	// the snapshots until the field's first in-range update. Only used when
	// HasPrior is true.
	Prior    Point
	HasPrior bool
	// Points are the field's updates inside the range, ascending by TS with
	// no duplicate TS.
	Points []Point
}

// Build merges the series into one snapshot per distinct timestamp in any
// series' Points, ascending. Each snapshot holds, for every field, its latest
// point at or before the snapshot time. Returns nil when no series has
// in-range points.
//
// It is a single k-way merge, O(P log F) for P in-range points over F
// fields. A field whose value did not change between snapshots shares the
// same *FieldTimeValue across them; results are read-only.
func Build(series []Series) []*model.TimeValue {
	total := 0
	priors := 0
	for i := range series {
		total += len(series[i].Points)
		if series[i].HasPrior {
			priors++
		}
	}
	if total == 0 {
		return nil
	}

	// One backing array for every FieldTimeValue instead of one allocation each.
	ftvs := make([]model.FieldTimeValue, 0, total+priors)
	newFTV := func(p Point) *model.FieldTimeValue {
		ftvs = append(ftvs, model.FieldTimeValue{Time: time.UnixMicro(p.TS), Value: p.Value})
		return &ftvs[len(ftvs)-1]
	}

	state := make(map[string]*model.FieldTimeValue, len(series))
	h := cursorHeap{series: series, pos: make([]int, len(series))}
	for i := range series {
		if series[i].HasPrior {
			state[series[i].Field] = newFTV(series[i].Prior)
		}
		if len(series[i].Points) > 0 {
			h.idx = append(h.idx, i)
		}
	}
	h.init()

	tvs := make([]model.TimeValue, 0, total)
	for len(h.idx) > 0 {
		ts := h.top()
		for len(h.idx) > 0 && h.top() == ts {
			i := h.idx[0]
			state[series[i].Field] = newFTV(series[i].Points[h.pos[i]])
			h.advance()
		}
		snap := make(map[string]*model.FieldTimeValue, len(state))
		for k, v := range state {
			snap[k] = v
		}
		tvs = append(tvs, model.TimeValue{Time: time.UnixMicro(ts), Value: snap})
	}

	out := make([]*model.TimeValue, len(tvs))
	for i := range tvs {
		out[i] = &tvs[i]
	}
	return out
}

// cursorHeap is a min-heap of series indexes keyed by each series' next
// unread point. Hand-rolled to avoid container/heap's interface overhead.
type cursorHeap struct {
	series []Series
	pos    []int
	idx    []int
}

func (h *cursorHeap) ts(i int) int64 { return h.series[i].Points[h.pos[i]].TS }

func (h *cursorHeap) top() int64 { return h.ts(h.idx[0]) }

func (h *cursorHeap) init() {
	for i := len(h.idx)/2 - 1; i >= 0; i-- {
		h.down(i)
	}
}

// advance consumes the top series' current point, dropping it when exhausted.
func (h *cursorHeap) advance() {
	i := h.idx[0]
	h.pos[i]++
	if h.pos[i] == len(h.series[i].Points) {
		last := len(h.idx) - 1
		h.idx[0] = h.idx[last]
		h.idx = h.idx[:last]
	}
	if len(h.idx) > 0 {
		h.down(0)
	}
}

func (h *cursorHeap) down(i int) {
	n := len(h.idx)
	for {
		l := 2*i + 1
		if l >= n {
			return
		}
		m := l
		if r := l + 1; r < n && h.ts(h.idx[r]) < h.ts(h.idx[l]) {
			m = r
		}
		if h.ts(h.idx[i]) <= h.ts(h.idx[m]) {
			return
		}
		h.idx[i], h.idx[m] = h.idx[m], h.idx[i]
		i = m
	}
}

// Fields returns the requested field names with duplicates removed, or nil
// when every field is requested (QueryOptions.Fields empty).
func Fields(requested []string) []string {
	if len(requested) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(requested))
	out := make([]string, 0, len(requested))
	for _, f := range requested {
		if _, dup := seen[f]; dup {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	return out
}
