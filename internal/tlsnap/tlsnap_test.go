package tlsnap

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"
	"time"

	"github.com/leonkaihao/cache/v3/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildEmpty(t *testing.T) {
	assert.Nil(t, Build(nil))
	assert.Nil(t, Build([]Series{{Field: "a", Prior: Point{1, "x"}, HasPrior: true}}))
}

func TestBuildSparse(t *testing.T) {
	out := Build([]Series{
		{Field: "a", Prior: Point{0, "a0"}, HasPrior: true, Points: []Point{{20, "a20"}}},
		{Field: "b", Points: []Point{{10, "b10"}, {20, "b20"}, {30, "b30"}}},
	})
	require.Len(t, out, 3)
	assert.Equal(t, time.UnixMicro(10), out[0].Time)
	assert.Equal(t, "a0", out[0].Value["a"].Value)
	assert.Equal(t, time.UnixMicro(0), out[0].Value["a"].Time)
	assert.Equal(t, "b10", out[0].Value["b"].Value)
	assert.Equal(t, "a20", out[1].Value["a"].Value)
	assert.Equal(t, "b20", out[1].Value["b"].Value)
	assert.Equal(t, "a20", out[2].Value["a"].Value)
	assert.Equal(t, "b30", out[2].Value["b"].Value)
	// Unchanged values are shared between snapshots.
	assert.Same(t, out[1].Value["a"], out[2].Value["a"])
}

// naive is the straightforward definition Build must match.
func naive(series []Series) []*model.TimeValue {
	tsSet := map[int64]bool{}
	for _, s := range series {
		for _, p := range s.Points {
			tsSet[p.TS] = true
		}
	}
	var tss []int64
	for ts := range tsSet {
		tss = append(tss, ts)
	}
	sort.Slice(tss, func(i, j int) bool { return tss[i] < tss[j] })
	var out []*model.TimeValue
	for _, ts := range tss {
		v := map[string]*model.FieldTimeValue{}
		for _, s := range series {
			var best *Point
			if s.HasPrior {
				p := s.Prior
				best = &p
			}
			for i := range s.Points {
				if s.Points[i].TS <= ts {
					best = &s.Points[i]
				}
			}
			if best != nil {
				v[s.Field] = &model.FieldTimeValue{Time: time.UnixMicro(best.TS), Value: best.Value}
			}
		}
		out = append(out, &model.TimeValue{Time: time.UnixMicro(ts), Value: v})
	}
	return out
}

func TestBuildMatchesNaive(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for iter := 0; iter < 500; iter++ {
		nf := rng.Intn(6)
		series := make([]Series, nf)
		for f := range series {
			series[f].Field = fmt.Sprintf("f%d", f)
			if rng.Intn(2) == 0 {
				series[f].HasPrior = true
				series[f].Prior = Point{-int64(rng.Intn(10)) - 1, "prior"}
			}
			ts := int64(0)
			for n := rng.Intn(8); n > 0; n-- {
				ts += int64(rng.Intn(3)) + 1
				series[f].Points = append(series[f].Points, Point{ts, fmt.Sprintf("v%d", ts)})
			}
		}
		assert.Equal(t, naive(series), Build(series), "iteration %d: %+v", iter, series)
	}
}

func TestFields(t *testing.T) {
	assert.Nil(t, Fields(nil))
	assert.Nil(t, Fields([]string{}))
	assert.Equal(t, []string{"a", "b"}, Fields([]string{"a", "b", "a"}))
}

func BenchmarkBuild_8Fields_500Points(b *testing.B) {
	series := make([]Series, 8)
	for f := range series {
		series[f].Field = fmt.Sprintf("f%d", f)
		series[f].HasPrior = true
		series[f].Prior = Point{-1, "p"}
		for p := f; p < 500; p += 8 {
			series[f].Points = append(series[f].Points, Point{int64(p), "v"})
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Build(series)
	}
}
