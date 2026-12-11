package mem

import (
	"context"
	"testing"

	"github.com/leonkaihao/cache/v2/pkg/client/test"
	"github.com/leonkaihao/cache/v2/pkg/model"
)

// TestTimelineSuite runs the backend-agnostic timeline behaviour suite, which
// the Redis backend runs too, so both implementations stay equivalent.
func TestTimelineSuite(t *testing.T) {
	cli := NewClient()
	suite := test.TimelineTestSuite{
		CreateTimeline: func(name string) model.CacheTimeline {
			return cli.Timeline(name)
		},
		Cleanup: func() {
			for _, tl := range cli.Timelines() {
				_ = tl.Delete(context.Background())
			}
		},
	}
	suite.RunAllTests(t)
}

// BenchmarkTimelineSuite runs the backend-agnostic timeline benchmarks.
func BenchmarkTimelineSuite(b *testing.B) {
	cli := NewClient()
	suite := test.TimelineBenchSuite{
		CreateTimeline: func(name string) model.CacheTimeline {
			return cli.Timeline(name)
		},
		Cleanup: func() {
			for _, tl := range cli.Timelines() {
				_ = tl.Delete(context.Background())
			}
		},
	}
	suite.RunAll(b)
}
