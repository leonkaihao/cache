package test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/leonkaihao/cache/v3/pkg/model"
)

// TimelineBenchSuite runs the same timeline workloads against any backend so
// results are directly comparable between implementations.
type TimelineBenchSuite struct {
	// CreateTimeline returns an empty timeline with the given name.
	CreateTimeline func(name string) model.CacheTimeline
	// Cleanup releases every timeline created so far.
	Cleanup func()
}

const benchFields = 8

var benchBase = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

func benchFieldName(i int) string { return fmt.Sprintf("f%d", i) }

// fillSparse writes `points` updates per key, each touching one field
// round-robin, one second apart: the sparse, field-level pattern the
// timeline is designed for. Point p is at benchBase + p seconds.
func fillSparse(b *testing.B, tl model.CacheTimeline, keys []string, points int) {
	b.Helper()
	ctx := context.Background()
	for _, key := range keys {
		for p := 0; p < points; p++ {
			err := tl.Append(ctx, key, benchBase.Add(time.Duration(p)*time.Second),
				map[string]string{benchFieldName(p % benchFields): fmt.Sprintf("v%d", p)}, false)
			if err != nil {
				b.Fatalf("setup append: %v", err)
			}
		}
	}
}

func benchKeys(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("key%d", i)
	}
	return keys
}

// RunAll runs every timeline benchmark as a sub-benchmark of b.
func (s *TimelineBenchSuite) RunAll(b *testing.B) {
	b.Run("Append_1Field", s.benchAppend(1, model.RetentionPolicy{}))
	b.Run("Append_8Fields", s.benchAppend(benchFields, model.RetentionPolicy{}))
	b.Run("Append_8Fields_Retention", s.benchAppend(benchFields, model.RetentionPolicy{MaxCount: 64, MaxDuration: time.Hour}))
	b.Run("GetAt_100Keys", s.benchGetAt(100))
	b.Run("GetLatest_100Keys", s.benchGetLatest(100))
	b.Run("GetRange_1Key_1000Points", s.benchGetRange(1, 1000))
	b.Run("GetRange_10Keys_200Points", s.benchGetRange(10, 200))
	b.Run("GetAffectedRange_1000Points", s.benchGetAffectedRange(1000))
	b.Run("Timeline_1000Points", s.benchTimeline(1000))
	b.Run("KeysLabelFilter_10KKeys_10Match", s.benchKeysLabelFilter(10000, 10))
}

func (s *TimelineBenchSuite) benchAppend(fields int, retention model.RetentionPolicy) func(*testing.B) {
	return func(b *testing.B) {
		tl := s.CreateTimeline("bench_append")
		defer s.Cleanup()
		tl.WithOptions(model.TimelineOptions{Retention: retention})
		ctx := context.Background()
		data := make(map[string]string, fields)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			for f := 0; f < fields; f++ {
				data[benchFieldName(f)] = "value"
			}
			if err := tl.Append(ctx, "key", benchBase.Add(time.Duration(i)*time.Millisecond), data, false); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func (s *TimelineBenchSuite) benchGetAt(nKeys int) func(*testing.B) {
	return func(b *testing.B) {
		tl := s.CreateTimeline("bench_get_at")
		defer s.Cleanup()
		keys := benchKeys(nKeys)
		fillSparse(b, tl, keys, 4*benchFields)
		ctx := context.Background()
		// Between two points, so every field needs a floor lookup.
		at := benchBase.Add(20*time.Second + 500*time.Millisecond)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := tl.GetAt(ctx, keys, at, model.QueryOptions{})
			if err != nil || len(res[0]) != benchFields {
				b.Fatalf("GetAt: %v %v", err, res[0])
			}
		}
	}
}

func (s *TimelineBenchSuite) benchGetLatest(nKeys int) func(*testing.B) {
	return func(b *testing.B) {
		tl := s.CreateTimeline("bench_get_latest")
		defer s.Cleanup()
		keys := benchKeys(nKeys)
		fillSparse(b, tl, keys, 4*benchFields)
		ctx := context.Background()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := tl.GetLatest(ctx, keys, model.QueryOptions{})
			if err != nil || len(res[0]) != benchFields {
				b.Fatalf("GetLatest: %v %v", err, res[0])
			}
		}
	}
}

func (s *TimelineBenchSuite) benchGetRange(nKeys, points int) func(*testing.B) {
	return func(b *testing.B) {
		tl := s.CreateTimeline("bench_get_range")
		defer s.Cleanup()
		keys := benchKeys(nKeys)
		fillSparse(b, tl, keys, points)
		ctx := context.Background()
		// Middle half of the timeline.
		start := benchBase.Add(time.Duration(points/4) * time.Second)
		end := benchBase.Add(time.Duration(3*points/4-1) * time.Second)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := tl.GetRange(ctx, keys, start, end, model.QueryOptions{})
			if err != nil || len(res[0]) != points/2 {
				b.Fatalf("GetRange: %v len=%d", err, len(res[0]))
			}
		}
	}
}

func (s *TimelineBenchSuite) benchGetAffectedRange(points int) func(*testing.B) {
	return func(b *testing.B) {
		tl := s.CreateTimeline("bench_affected")
		defer s.Cleanup()
		fillSparse(b, tl, []string{"key0"}, points)
		ctx := context.Background()
		// Last 10% of the timeline.
		from := benchBase.Add(time.Duration(points*9/10) * time.Second)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := tl.GetAffectedRange(ctx, "key0", from, model.QueryOptions{})
			if err != nil || len(res) != points/10 {
				b.Fatalf("GetAffectedRange: %v len=%d", err, len(res))
			}
		}
	}
}

func (s *TimelineBenchSuite) benchTimeline(points int) func(*testing.B) {
	return func(b *testing.B) {
		tl := s.CreateTimeline("bench_timeline_series")
		defer s.Cleanup()
		fillSparse(b, tl, []string{"key0"}, points)
		ctx := context.Background()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			res, err := tl.Timeline(ctx, "key0", model.QueryOptions{})
			if err != nil || len(res) != benchFields {
				b.Fatalf("Timeline: %v len=%d", err, len(res))
			}
		}
	}
}

// benchKeysLabelFilter labels every key "common" and `match` of them also
// "rare", then filters common AND rare: the typical selective query.
func (s *TimelineBenchSuite) benchKeysLabelFilter(nKeys, match int) func(*testing.B) {
	return func(b *testing.B) {
		tl := s.CreateTimeline("bench_timeline_labels")
		defer s.Cleanup()
		ctx := context.Background()
		for i := 0; i < nKeys; i++ {
			key := fmt.Sprintf("key%d", i)
			labels := []string{"common"}
			if i < match {
				labels = append(labels, "rare")
			}
			if err := tl.Append(ctx, key, benchBase, map[string]string{"f": "v"}, false); err != nil {
				b.Fatalf("setup append: %v", err)
			}
			if err := tl.AddKeyLabels(ctx, key, labels); err != nil {
				b.Fatalf("setup labels: %v", err)
			}
		}
		filter := model.FilterOptions{LabelFilter: [][]string{{"common"}, {"rare"}}}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			keys, err := tl.Keys(ctx, filter)
			if err != nil || len(keys) != match {
				b.Fatalf("Keys: %v len=%d", err, len(keys))
			}
		}
	}
}
