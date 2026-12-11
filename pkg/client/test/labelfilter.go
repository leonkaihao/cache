package test

import (
	"context"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/leonkaihao/cache/v3/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// labelFilterFixture is a random assignment of labels to keys, for checking
// label filters against a reference evaluation.
type labelFilterFixture struct {
	keys   []string
	labels map[string]map[string]bool // key -> labels
	pool   []string                   // labels that may be assigned
}

func newLabelFilterFixture(rnd *rand.Rand, nKeys int) *labelFilterFixture {
	f := &labelFilterFixture{
		labels: map[string]map[string]bool{},
		pool:   []string{"a", "b", "c", "d", "e", "with,comma", "x:y"},
	}
	for i := 0; i < nKeys; i++ {
		key := fmt.Sprintf("k%d", i)
		f.keys = append(f.keys, key)
		f.labels[key] = map[string]bool{}
		for _, l := range f.pool {
			if rnd.Intn(3) == 0 {
				f.labels[key][l] = true
			}
		}
	}
	return f
}

// keyLabels returns key's labels as a slice (possibly empty).
func (f *labelFilterFixture) keyLabels(key string) []string {
	out := []string{}
	for l := range f.labels[key] {
		out = append(out, l)
	}
	return out
}

// randomFilter returns 1-3 steps of 0-3 labels each, including labels that
// no key has and repeated labels.
func (f *labelFilterFixture) randomFilter(rnd *rand.Rand) [][]string {
	choices := append([]string{"unknown"}, f.pool...)
	steps := make([][]string, 1+rnd.Intn(3))
	for i := range steps {
		step := []string{}
		for j := rnd.Intn(4); j > 0; j-- {
			step = append(step, choices[rnd.Intn(len(choices))])
		}
		steps[i] = step
	}
	return steps
}

// expected evaluates filter on the fixture: OR within a step, AND across
// steps, an empty step matching every key; keep (if non-nil) also must hold.
func (f *labelFilterFixture) expected(filter [][]string, keep func(string) bool) []string {
	out := []string{}
	for _, key := range f.keys {
		ok := true
		for _, step := range filter {
			if len(step) == 0 {
				continue
			}
			hit := false
			for _, l := range step {
				if f.labels[key][l] {
					hit = true
					break
				}
			}
			if !hit {
				ok = false
				break
			}
		}
		if ok && (keep == nil || keep(key)) {
			out = append(out, key)
		}
	}
	return out
}

// TestLabelFilterMatchesReference checks bucket Keys(LabelFilter) against a
// reference evaluation over random labels and filters.
func (s *TestSuite) TestLabelFilterMatchesReference(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	rnd := rand.New(rand.NewSource(1))
	f := newLabelFilterFixture(rnd, 60)
	for _, key := range f.keys {
		doc, err := bkt.Update(ctx, key, &TestData{key})
		require.NoError(t, err)
		if ls := f.keyLabels(key); len(ls) > 0 {
			require.NoError(t, doc.AddLabels(ctx, ls))
		}
	}
	for i := 0; i < 200; i++ {
		filter := f.randomFilter(rnd)
		got, err := bkt.Keys(ctx, model.FilterOptions{LabelFilter: filter})
		require.NoError(t, err, "filter %q", filter)
		assert.ElementsMatch(t, f.expected(filter, nil), got, "filter %q", filter)
	}
}

// TestLabelFilterMatchesReference checks timeline Keys(LabelFilter, AfterTs)
// against a reference evaluation over random labels, filters and times.
func (suite *TimelineTestSuite) TestLabelFilterMatchesReference(t *testing.T) {
	tl := suite.CreateTimeline("test_label_filter_reference")
	defer suite.Cleanup()
	ctx := context.Background()
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	rnd := rand.New(rand.NewSource(1))
	f := newLabelFilterFixture(rnd, 60)
	updated := map[string]time.Time{}
	for i, key := range f.keys {
		ts := base.Add(time.Duration(i) * time.Second)
		updated[key] = ts
		require.NoError(t, tl.Append(ctx, key, ts, map[string]string{"f": "v"}, false))
		if ls := f.keyLabels(key); len(ls) > 0 {
			require.NoError(t, tl.AddKeyLabels(ctx, key, ls))
		}
	}
	for i := 0; i < 200; i++ {
		filter := f.randomFilter(rnd)
		opt := model.FilterOptions{LabelFilter: filter}
		var keep func(string) bool
		if i%2 == 1 {
			after := base.Add(time.Duration(rnd.Intn(len(f.keys))) * time.Second)
			opt.AfterTs = &after
			keep = func(key string) bool { return updated[key].After(after) }
		}
		got, err := tl.Keys(ctx, opt)
		require.NoError(t, err, "filter %q", filter)
		assert.ElementsMatch(t, f.expected(filter, keep), got, "filter %q after %v", filter, opt.AfterTs)
	}
}
