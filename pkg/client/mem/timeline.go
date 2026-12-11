package mem

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/huandu/skiplist"
	"github.com/leonkaihao/cache/v3/internal/tlsnap"
	"github.com/leonkaihao/cache/v3/pkg/model"
)

// memTimeline implements the CacheTimeline interface using in-memory storage with field-level time series.
type memTimeline struct {
	name      string
	data      map[string]*timelineData
	retention model.RetentionPolicy
	// keyLabels maps each logical key to its set of labels (forward index).
	keyLabels map[string]map[string]bool
	// labelIndex maps each label to the set of logical keys with that label (inverted index).
	labelIndex map[string]map[string]bool
	// globalTS maps each key to its latest update timestamp (microseconds since epoch).
	// Used for efficient time-based key filtering in Keys method.
	globalTS map[string]int64
	mu       sync.RWMutex
	client   *client
}

// timelineData holds independent time series for each field of a key.
type timelineData struct {
	fields map[string]*fieldTimeline
}

// fieldTimeline holds the time series for a single field using a skiplist.
type fieldTimeline struct {
	points *skiplist.SkipList // key: int64 (timestamp), value: string (field value)
}

// floor returns the last point at or before ts, or nil if every point is after ts.
// O(log n): Find returns the first element >= ts, so step back one when it overshoots.
func (ft *fieldTimeline) floor(ts int64) *skiplist.Element {
	elem := ft.points.Find(ts)
	if elem == nil {
		return ft.points.Back()
	}
	if elem.Key().(int64) > ts {
		return elem.Prev()
	}
	return elem
}

// normalizeTimestamp truncates a time.Time to microsecond precision and returns microseconds since epoch.
func normalizeTimestamp(ts time.Time) int64 {
	return ts.Truncate(time.Microsecond).UnixMicro()
}

// Name returns the timeline name.
func (t *memTimeline) Name() string {
	return t.name
}

// Append adds or updates fields at the specified timestamp.
func (t *memTimeline) Append(ctx context.Context, key string, ts time.Time, data map[string]string, force bool) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	if err := model.ValidateTimelineKey(key); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}

	tsMicros := normalizeTimestamp(ts)
	t.mu.Lock()
	defer t.mu.Unlock()

	if ctx.Err() != nil {
		return ctx.Err()
	}

	td, ok := t.data[key]

	// Check every field for conflicts before writing any, so a rejected
	// write leaves no partial data behind.
	if !force && ok {
		for fieldName, value := range data {
			ft, exists := td.fields[fieldName]
			if !exists {
				continue
			}
			if existingElem := ft.points.Get(tsMicros); existingElem != nil && existingElem.Value.(string) != value {
				return fmt.Errorf("field '%s' already exists at %s", fieldName, time.UnixMicro(tsMicros).Format(time.RFC3339Nano))
			}
		}
	}

	if !ok {
		td = &timelineData{fields: make(map[string]*fieldTimeline)}
		t.data[key] = td
	}

	// Update each field independently
	for fieldName, value := range data {
		ft, ok := td.fields[fieldName]
		if !ok {
			ft = &fieldTimeline{
				points: skiplist.New(skiplist.Int64),
			}
			td.fields[fieldName] = ft
		}
		ft.points.Set(tsMicros, value)
	}

	// Update global timestamp index
	if currentMax, exists := t.globalTS[key]; !exists || tsMicros > currentMax {
		t.globalTS[key] = tsMicros
	}

	// Enforce retention on the written fields: retention is per field and
	// relative to the field's own latest point, so other fields are unchanged.
	t.enforceRetention(td, data)
	return nil
}

// Insert adds or updates fields at the specified timestamp (supports out-of-order writes).
func (t *memTimeline) Insert(ctx context.Context, key string, ts time.Time, data map[string]string, force bool) error {
	return t.Append(ctx, key, ts, data, force)
}

// each calls fn for every field of td that a query with the given filter
// reads. With a filter it looks the requested fields up directly instead of
// scanning all of the key's fields.
func (td *timelineData) each(filter []string, fn func(name string, ft *fieldTimeline)) {
	if filter == nil {
		for name, ft := range td.fields {
			fn(name, ft)
		}
		return
	}
	for _, name := range filter {
		if ft, ok := td.fields[name]; ok {
			fn(name, ft)
		}
	}
}

// pointState builds a state map from at most one element per field, chosen
// by pick; nil when no field has a point.
func (td *timelineData) pointState(filter []string, pick func(ft *fieldTimeline) *skiplist.Element) map[string]*model.FieldTimeValue {
	n := len(td.fields)
	if filter != nil && len(filter) < n {
		n = len(filter)
	}
	var state map[string]*model.FieldTimeValue
	var vals []model.FieldTimeValue // one backing array for the key's values
	td.each(filter, func(name string, ft *fieldTimeline) {
		elem := pick(ft)
		if elem == nil {
			return
		}
		if state == nil {
			state = make(map[string]*model.FieldTimeValue, n)
			vals = make([]model.FieldTimeValue, 0, n)
		}
		vals = append(vals, model.FieldTimeValue{Time: time.UnixMicro(elem.Key().(int64)), Value: elem.Value.(string)})
		state[name] = &vals[len(vals)-1]
	})
	return state
}

// snapshots returns the complete states at every update in [start, end] of
// the selected fields. Each field costs one O(log n) seek plus a walk over
// its in-range points; tlsnap.Build merges them in O(P log F).
func (td *timelineData) snapshots(filter []string, start, end int64) []*model.TimeValue {
	series := make([]tlsnap.Series, 0, len(td.fields))
	td.each(filter, func(name string, ft *fieldTimeline) {
		s := tlsnap.Series{Field: name}
		elem := ft.points.Find(start)
		prior := ft.points.Back()
		if elem != nil {
			prior = elem.Prev()
		}
		if prior != nil {
			s.Prior, s.HasPrior = tlsnap.Point{TS: prior.Key().(int64), Value: prior.Value.(string)}, true
		}
		for ; elem != nil; elem = elem.Next() {
			ts := elem.Key().(int64)
			if ts > end {
				break
			}
			s.Points = append(s.Points, tlsnap.Point{TS: ts, Value: elem.Value.(string)})
		}
		series = append(series, s)
	})
	return tlsnap.Build(series)
}

// GetAt returns the complete merged state at or before ts for each key.
func (t *memTimeline) GetAt(ctx context.Context, keys []string, ts time.Time, opts model.QueryOptions) ([]map[string]*model.FieldTimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	tsMicros := normalizeTimestamp(ts)
	filter := tlsnap.Fields(opts.Fields)
	t.mu.RLock()
	defer t.mu.RUnlock()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	results := make([]map[string]*model.FieldTimeValue, len(keys))
	be := model.NewBatchError(len(keys))
	for i, key := range keys {
		if err := model.ValidateTimelineKey(key); err != nil {
			be.Add(key, err)
			continue
		}
		if td, ok := t.data[key]; ok {
			results[i] = td.pointState(filter, func(ft *fieldTimeline) *skiplist.Element { return ft.floor(tsMicros) })
		}
	}
	return results, be.OrNil()
}

// GetRange returns all complete states in [start, end] for each key.
func (t *memTimeline) GetRange(ctx context.Context, keys []string, start, end time.Time, opts model.QueryOptions) ([][]*model.TimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	startMicros := normalizeTimestamp(start)
	endMicros := normalizeTimestamp(end)
	filter := tlsnap.Fields(opts.Fields)
	t.mu.RLock()
	defer t.mu.RUnlock()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	results := make([][]*model.TimeValue, len(keys))
	be := model.NewBatchError(len(keys))
	for i, key := range keys {
		if err := model.ValidateTimelineKey(key); err != nil {
			be.Add(key, err)
			continue
		}
		if td, ok := t.data[key]; ok {
			results[i] = td.snapshots(filter, startMicros, endMicros)
		}
	}
	return results, be.OrNil()
}

// GetLatest returns the complete merged state at the most recent timestamp for each key.
func (t *memTimeline) GetLatest(ctx context.Context, keys []string, opts model.QueryOptions) ([]map[string]*model.FieldTimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	filter := tlsnap.Fields(opts.Fields)
	t.mu.RLock()
	defer t.mu.RUnlock()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	results := make([]map[string]*model.FieldTimeValue, len(keys))
	be := model.NewBatchError(len(keys))
	for i, key := range keys {
		if err := model.ValidateTimelineKey(key); err != nil {
			be.Add(key, err)
			continue
		}
		if td, ok := t.data[key]; ok {
			results[i] = td.pointState(filter, func(ft *fieldTimeline) *skiplist.Element { return ft.points.Back() })
		}
	}
	return results, be.OrNil()
}

// Timeline returns field-grouped time series for the key.
func (t *memTimeline) Timeline(ctx context.Context, key string, opts model.QueryOptions) (map[string][]*model.FieldTimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	if err := model.ValidateTimelineKey(key); err != nil {
		return nil, err
	}

	filter := tlsnap.Fields(opts.Fields)
	t.mu.RLock()
	defer t.mu.RUnlock()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	td, ok := t.data[key]
	if !ok {
		return nil, fmt.Errorf("key '%s' not found in timeline '%s'", key, t.name)
	}

	result := make(map[string][]*model.FieldTimeValue)
	td.each(filter, func(name string, ft *fieldTimeline) {
		n := ft.points.Len()
		if n == 0 {
			return
		}
		// One backing array per field instead of one allocation per point.
		points := make([]model.FieldTimeValue, n)
		series := make([]*model.FieldTimeValue, n)
		i := 0
		for elem := ft.points.Front(); elem != nil; elem = elem.Next() {
			points[i] = model.FieldTimeValue{Time: time.UnixMicro(elem.Key().(int64)), Value: elem.Value.(string)}
			series[i] = &points[i]
			i++
		}
		result[name] = series
	})
	return result, nil
}

// GetAffectedRange returns all states from insertedAt (inclusive) to end of timeline.
func (t *memTimeline) GetAffectedRange(ctx context.Context, key string, insertedAt time.Time, opts model.QueryOptions) ([]*model.TimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	if err := model.ValidateTimelineKey(key); err != nil {
		return nil, err
	}

	insertedMicros := normalizeTimestamp(insertedAt)
	filter := tlsnap.Fields(opts.Fields)
	t.mu.RLock()
	defer t.mu.RUnlock()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	td, ok := t.data[key]
	if !ok {
		return nil, fmt.Errorf("key '%s' not found in timeline '%s'", key, t.name)
	}
	return td.snapshots(filter, insertedMicros, math.MaxInt64), nil
}

// Keys returns all logical keys, optionally filtered by labels and update time.
func (t *memTimeline) Keys(ctx context.Context, opt model.FilterOptions) ([]string, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	t.mu.RLock()
	defer t.mu.RUnlock()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	labelFilters := opt.LabelFilter

	// Start with all keys or label-filtered keys
	var result map[string]bool
	if len(labelFilters) == 0 {
		result = make(map[string]bool, len(t.data))
		for key := range t.data {
			result[key] = true
		}
	} else {
		// Step 0: union of all keys matching any label in first filter step.
		result = map[string]bool{}
		firstStep := labelFilters[0]
		if len(firstStep) == 0 {
			for key := range t.data {
				result[key] = true
			}
		} else {
			for _, label := range firstStep {
				for key := range t.labelIndex[label] {
					result[key] = true
				}
			}
		}

		// Subsequent steps: AND — keep only keys that match at least one label in this step.
		for _, step := range labelFilters[1:] {
			if len(step) == 0 {
				continue
			}
			for key := range result {
				labels := t.keyLabels[key]
				matchesStep := false
				for _, label := range step {
					if labels[label] {
						matchesStep = true
						break
					}
				}
				if !matchesStep {
					delete(result, key)
				}
			}
		}
	}

	// Apply time filter if specified
	if opt.AfterTs != nil {
		afterMicros := normalizeTimestamp(*opt.AfterTs)
		for key := range result {
			lastTs, exists := t.globalTS[key]
			if !exists || lastTs <= afterMicros {
				delete(result, key)
			}
		}
	}

	keys := make([]string, 0, len(result))
	for key := range result {
		keys = append(keys, key)
	}
	return keys, nil
}

// AddKeyLabels associates labels with a logical key.
func (t *memTimeline) AddKeyLabels(ctx context.Context, key string, labels []string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	if err := model.ValidateTimelineKey(key); err != nil {
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if t.keyLabels[key] == nil {
		t.keyLabels[key] = make(map[string]bool)
	}
	for _, label := range labels {
		if label == "" {
			continue
		}
		t.keyLabels[key][label] = true
		if t.labelIndex[label] == nil {
			t.labelIndex[label] = make(map[string]bool)
		}
		t.labelIndex[label][key] = true
	}
	return nil
}

// RemoveKeyLabels removes labels from a logical key.
func (t *memTimeline) RemoveKeyLabels(ctx context.Context, key string, labels []string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	if err := model.ValidateTimelineKey(key); err != nil {
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	for _, label := range labels {
		if label == "" {
			continue
		}
		delete(t.keyLabels[key], label)
		if idx, ok := t.labelIndex[label]; ok {
			delete(idx, key)
		}
	}
	return nil
}

// KeyLabels returns the label set for a logical key.
func (t *memTimeline) KeyLabels(ctx context.Context, key string) (model.LabelSet, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	if err := model.ValidateTimelineKey(key); err != nil {
		return nil, err
	}

	t.mu.RLock()
	defer t.mu.RUnlock()

	ls := model.LabelSet{}
	for label := range t.keyLabels[key] {
		ls[label] = true
	}
	return ls, nil
}

// Remove removes the specified keys from the timeline, cleaning up label indexes.
func (t *memTimeline) Remove(ctx context.Context, keys []string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	for _, key := range keys {
		if err := model.ValidateTimelineKey(key); err != nil {
			return err
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if ctx.Err() != nil {
		return ctx.Err()
	}

	for _, key := range keys {
		// Clean up label indexes.
		for label := range t.keyLabels[key] {
			if idx, ok := t.labelIndex[label]; ok {
				delete(idx, key)
			}
		}
		delete(t.keyLabels, key)
		delete(t.data, key)
		delete(t.globalTS, key)
	}

	return nil
}

// Clear removes all data from the timeline but keeps the timeline instance.
func (t *memTimeline) Clear(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if ctx.Err() != nil {
		return ctx.Err()
	}

	t.data = make(map[string]*timelineData)
	t.keyLabels = make(map[string]map[string]bool)
	t.labelIndex = make(map[string]map[string]bool)
	t.globalTS = make(map[string]int64)

	return nil
}

// Delete removes the timeline instance from the client.
func (t *memTimeline) Delete(ctx context.Context) error {
	if err := t.Clear(ctx); err != nil {
		return err
	}

	if t.client != nil {
		return t.client.RemoveTimeline(t.name)
	}

	return nil
}

// WithOptions sets the configuration options for the timeline and returns self for method chaining.
// The options apply to all keys in the timeline and are stored in-memory only.
func (t *memTimeline) WithOptions(opts model.TimelineOptions) model.CacheTimeline {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.retention = opts.Retention
	return t
}

// GetOptions returns the timeline's configuration options.
// Returns zero values if no options have been set (meaning unlimited retention).
func (t *memTimeline) GetOptions() model.TimelineOptions {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return model.TimelineOptions{Retention: t.retention}
}

// enforceRetention removes old time points of the written fields based on
// the retention policy, per field independently.
// Must be called with write lock held.
func (t *memTimeline) enforceRetention(td *timelineData, written map[string]string) {
	policy := t.retention

	if policy.MaxCount == 0 && policy.MaxDuration == 0 {
		return
	}

	for fieldName := range written {
		ft := td.fields[fieldName]
		if ft == nil || ft.points.Len() == 0 {
			continue
		}

		var countBoundary int
		var durationBoundary int

		// Calculate count boundary
		if policy.MaxCount > 0 && ft.points.Len() > policy.MaxCount {
			countBoundary = ft.points.Len() - policy.MaxCount
		}

		// Calculate duration boundary
		if policy.MaxDuration > 0 {
			mostRecentElem := ft.points.Back()
			if mostRecentElem != nil {
				mostRecentTs := mostRecentElem.Key().(int64)
				cutoffTs := mostRecentTs - int64(policy.MaxDuration.Microseconds())

				idx := 0
				elem := ft.points.Front()
				for elem != nil {
					elemTs := elem.Key().(int64)
					if elemTs < cutoffTs {
						idx++
						elem = elem.Next()
					} else {
						break
					}
				}
				durationBoundary = idx
			}
		}

		// Determine removal boundary based on strategy
		var removeCount int
		if policy.MaxCount == 0 {
			removeCount = durationBoundary
		} else if policy.MaxDuration == 0 {
			removeCount = countBoundary
		} else {
			if policy.Strategy == model.RetentionMax {
				// Keep more data: remove less
				if countBoundary < durationBoundary {
					removeCount = countBoundary
				} else {
					removeCount = durationBoundary
				}
			} else {
				// RetentionMin: Keep less data: remove more
				if countBoundary > durationBoundary {
					removeCount = countBoundary
				} else {
					removeCount = durationBoundary
				}
			}
		}

		// Remove old elements from the skiplist
		for i := 0; i < removeCount; i++ {
			ft.points.RemoveFront()
		}
	}
}
