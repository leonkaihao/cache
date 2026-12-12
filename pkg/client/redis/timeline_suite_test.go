//go:build integration

package redis

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/leonkaihao/cache/v3/pkg/client/test"
	"github.com/leonkaihao/cache/v3/pkg/model"
)

// TestTimelineSuite runs the backend-agnostic timeline behaviour suite, which
// the memory backend runs too, so both implementations stay equivalent.
func TestTimelineSuite(t *testing.T) {
	cli := NewClient(getRedisAddr(), "", 0)
	prefix := fmt.Sprintf("suite_%d_", time.Now().UnixNano())
	suite := test.TimelineTestSuite{
		CreateTimeline: func(name string) model.CacheTimeline {
			tl := cli.Timeline(prefix + name)
			// Clear leftovers so each test starts from an empty timeline.
			_ = tl.Clear(context.Background())
			return tl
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
	cli := NewClient(getRedisAddr(), "", 0)
	prefix := fmt.Sprintf("bench_%d_", time.Now().UnixNano())
	suite := test.TimelineBenchSuite{
		CreateTimeline: func(name string) model.CacheTimeline {
			tl := cli.Timeline(prefix + name)
			_ = tl.Clear(context.Background())
			return tl
		},
		Cleanup: func() {
			for _, tl := range cli.Timelines() {
				_ = tl.Delete(context.Background())
			}
		},
	}
	suite.RunAll(b)
}
