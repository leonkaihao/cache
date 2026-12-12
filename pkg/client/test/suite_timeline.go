package test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonkaihao/cache/v3/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TimelineTestSuite defines behavioral tests for CacheTimeline implementations.
type TimelineTestSuite struct {
	CreateTimeline func(name string) model.CacheTimeline
	Cleanup        func()
}

// RunAllTests runs all timeline behavioral tests.
func (suite *TimelineTestSuite) RunAllTests(t *testing.T) {
	t.Run("AppendAndGetAt", suite.TestAppendAndGetAt)
	t.Run("SparseFieldUpdates", suite.TestSparseFieldUpdates)
	t.Run("FieldConflicts", suite.TestFieldConflicts)
	t.Run("TimestampNormalization", suite.TestTimestampNormalization)
	t.Run("GetRange", suite.TestGetRange)
	t.Run("GetLatest", suite.TestGetLatest)
	t.Run("Timeline", suite.TestTimeline)
	t.Run("GetAffectedRange", suite.TestGetAffectedRange)
	t.Run("ManagementOperations", suite.TestManagementOperations)
	t.Run("RetentionPolicy", suite.TestRetentionPolicy)
	t.Run("FieldLevelRetention", suite.TestFieldLevelRetention)
	t.Run("PerFieldTimestamps", suite.TestPerFieldTimestamps)
	t.Run("QueryOptionsFiltering", suite.TestQueryOptionsFiltering)
	t.Run("KeysWithAfterTs", suite.TestKeysWithAfterTs)
	t.Run("TimelineFieldGrouping", suite.TestTimelineFieldGrouping)
	t.Run("ContextCancellation", suite.TestContextCancellation)
	t.Run("GetAtBetweenPoints", suite.TestGetAtBetweenPoints)
	t.Run("GetRangeSparseFields", suite.TestGetRangeSparseFields)
	t.Run("GetAffectedRangeSparseFields", suite.TestGetAffectedRangeSparseFields)
	t.Run("AppendConflictIsAtomic", suite.TestAppendConflictIsAtomic)
	t.Run("ForceOverwriteReplacesValue", suite.TestForceOverwriteReplacesValue)
	t.Run("ForceOverwriteWithRetention", suite.TestForceOverwriteWithRetention)
	t.Run("OutOfOrderInsertKeepsLatestTs", suite.TestOutOfOrderInsertKeepsLatestTs)
	t.Run("MissingKey", suite.TestMissingKey)
	t.Run("RetentionAppliesToWrittenFields", suite.TestRetentionAppliesToWrittenFields)
	t.Run("RetentionDurationAndStrategies", suite.TestRetentionDurationAndStrategies)
	t.Run("ConcurrentConflictingAppends", suite.TestConcurrentConflictingAppends)
	t.Run("RemoveCleansUp", suite.TestRemoveCleansUp)
	t.Run("RemoveGlobLikeKey", suite.TestRemoveGlobLikeKey)
	t.Run("InvalidKeys", suite.TestInvalidKeys)
	t.Run("LabelFilterMatchesReference", suite.TestLabelFilterMatchesReference)
	t.Run("RemoveKeyLabels", suite.TestRemoveKeyLabels)
}

func (suite *TimelineTestSuite) TestAppendAndGetAt(t *testing.T) {
	tl := suite.CreateTimeline("test_append")
	defer suite.Cleanup()

	ctx := context.Background()
	now := time.Now()

	err := tl.Append(ctx, "key1", now, map[string]string{
		"field1": "value1",
	}, false)
	require.NoError(t, err)

	state, err := tl.GetAt(ctx, []string{"key1"}, now, model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, state[0])
	assert.Equal(t, "value1", state[0]["field1"].Value)
}

func (suite *TimelineTestSuite) TestSparseFieldUpdates(t *testing.T) {
	tl := suite.CreateTimeline("test_sparse")
	defer suite.Cleanup()

	ctx := context.Background()
	t1 := time.Now()
	t2 := t1.Add(time.Second)

	_ = tl.Append(ctx, "key1", t1, map[string]string{
		"field1": "value1",
		"field2": "value2",
	}, false)

	_ = tl.Append(ctx, "key1", t2, map[string]string{
		"field1": "updated",
	}, false)

	results, err := tl.GetAt(ctx, []string{"key1"}, t2, model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, results[0])
	assert.Equal(t, "updated", results[0]["field1"].Value)
	assert.Equal(t, "value2", results[0]["field2"].Value)
}

func (suite *TimelineTestSuite) TestFieldConflicts(t *testing.T) {
	tl := suite.CreateTimeline("test_conflicts")
	defer suite.Cleanup()

	ctx := context.Background()
	now := time.Now()

	_ = tl.Append(ctx, "key1", now, map[string]string{"field1": "value1"}, false)

	// Should fail
	err := tl.Append(ctx, "key1", now, map[string]string{"field1": "value2"}, false)
	assert.Error(t, err)

	// Should succeed with force
	err = tl.Append(ctx, "key1", now, map[string]string{"field1": "value2"}, true)
	assert.NoError(t, err)
}

func (suite *TimelineTestSuite) TestTimestampNormalization(t *testing.T) {
	tl := suite.CreateTimeline("test_normalization")
	defer suite.Cleanup()

	ctx := context.Background()
	ts := time.Date(2024, 6, 13, 10, 0, 0, 123456789, time.UTC)

	_ = tl.Append(ctx, "key1", ts, map[string]string{"field1": "value1"}, false)

	// Query with same time (nanoseconds should be truncated)
	normResults, err := tl.GetAt(ctx, []string{"key1"}, ts, model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, normResults[0])
	assert.Equal(t, "value1", normResults[0]["field1"].Value)
}

func (suite *TimelineTestSuite) TestGetRange(t *testing.T) {
	tl := suite.CreateTimeline("test_get_range")
	defer suite.Cleanup()

	ctx := context.Background()
	base := time.Now()

	_ = tl.Append(ctx, "key1", base, map[string]string{"v": "1"}, false)
	_ = tl.Append(ctx, "key1", base.Add(time.Second), map[string]string{"v": "2"}, false)
	_ = tl.Append(ctx, "key1", base.Add(2*time.Second), map[string]string{"v": "3"}, false)

	rangeResults, err := tl.GetRange(ctx, []string{"key1"}, base, base.Add(2*time.Second), model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, rangeResults[0])
	assert.Len(t, rangeResults[0], 3)
}

func (suite *TimelineTestSuite) TestGetLatest(t *testing.T) {
	tl := suite.CreateTimeline("test_get_latest")
	defer suite.Cleanup()

	ctx := context.Background()
	base := time.Now()

	_ = tl.Append(ctx, "key1", base, map[string]string{"f1": "v1"}, false)
	_ = tl.Append(ctx, "key1", base.Add(time.Second), map[string]string{"f2": "v2"}, false)

	latestResults, err := tl.GetLatest(ctx, []string{"key1"}, model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, latestResults[0])
	assert.Equal(t, "v1", latestResults[0]["f1"].Value)
	assert.Equal(t, "v2", latestResults[0]["f2"].Value)
}

func (suite *TimelineTestSuite) TestTimeline(t *testing.T) {
	tl := suite.CreateTimeline("test_timeline")
	defer suite.Cleanup()

	ctx := context.Background()
	base := time.Now()

	_ = tl.Append(ctx, "key1", base, map[string]string{"v": "1"}, false)
	_ = tl.Append(ctx, "key1", base.Add(time.Second), map[string]string{"v": "2"}, false)

	results, err := tl.Timeline(ctx, "key1", model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, results)
	require.Contains(t, results, "v")
	assert.Len(t, results["v"], 2)
}

func (suite *TimelineTestSuite) TestGetAffectedRange(t *testing.T) {
	tl := suite.CreateTimeline("test_affected")
	defer suite.Cleanup()

	ctx := context.Background()
	base := time.Now()

	_ = tl.Append(ctx, "key1", base, map[string]string{"v": "1"}, false)
	_ = tl.Append(ctx, "key1", base.Add(2*time.Second), map[string]string{"v": "3"}, false)

	// Insert in between
	_ = tl.Insert(ctx, "key1", base.Add(time.Second), map[string]string{"v": "2"}, false)

	affected, err := tl.GetAffectedRange(ctx, "key1", base.Add(time.Second), model.QueryOptions{})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(affected), 2)
}

func (suite *TimelineTestSuite) TestManagementOperations(t *testing.T) {
	tl := suite.CreateTimeline("test_mgmt")
	defer suite.Cleanup()

	ctx := context.Background()
	now := time.Now()

	_ = tl.Append(ctx, "key1", now, map[string]string{"f": "v"}, false)
	_ = tl.Append(ctx, "key2", now, map[string]string{"f": "v"}, false)

	keys, err := tl.Keys(ctx, model.FilterOptions{})
	require.NoError(t, err)
	assert.Len(t, keys, 2)

	_ = tl.Remove(ctx, []string{"key1"})
	keys, err = tl.Keys(ctx, model.FilterOptions{})
	require.NoError(t, err)
	assert.Len(t, keys, 1)
}

func (suite *TimelineTestSuite) TestRetentionPolicy(t *testing.T) {
	tl := suite.CreateTimeline("test_retention")
	defer suite.Cleanup()

	ctx := context.Background()

	tl.WithOptions(model.TimelineOptions{Retention: model.RetentionPolicy{
		MaxCount:    2,
		MaxDuration: 0,
		Strategy:    model.RetentionMax,
	}})

	base := time.Now()
	_ = tl.Append(ctx, "key1", base, map[string]string{"v": "1"}, false)
	_ = tl.Append(ctx, "key1", base.Add(time.Second), map[string]string{"v": "2"}, false)
	_ = tl.Append(ctx, "key1", base.Add(2*time.Second), map[string]string{"v": "3"}, false)

	timeline, err := tl.Timeline(ctx, "key1", model.QueryOptions{})
	require.NoError(t, err)

	// With field-level retention, each field keeps its last 2 updates
	require.Contains(t, timeline, "v")
	assert.Equal(t, 2, len(timeline["v"]), "retention should keep exactly 2 points per field")

	// Verify correct points remain (last 2)
	if len(timeline["v"]) == 2 {
		assert.Equal(t, "2", timeline["v"][0].Value, "first point should be '2'")
		assert.Equal(t, "3", timeline["v"][1].Value, "second point should be '3'")
	}
}

// TestFieldLevelRetention tests that low-frequency fields survive retention when high-frequency fields trigger cleanup
func (suite *TimelineTestSuite) TestFieldLevelRetention(t *testing.T) {
	tl := suite.CreateTimeline("test_field_retention")
	defer suite.Cleanup()

	ctx := context.Background()

	tl.WithOptions(model.TimelineOptions{Retention: model.RetentionPolicy{
		MaxCount:    2,
		MaxDuration: 0,
		Strategy:    model.RetentionMax,
	}})

	base := time.Now()

	// t1: temp=20, voltage=12.5, status=on, location=A
	_ = tl.Append(ctx, "key1", base, map[string]string{
		"temp":     "20",
		"voltage":  "12.5",
		"status":   "on",
		"location": "A",
	}, false)

	// t2: only temp updates (high frequency)
	_ = tl.Append(ctx, "key1", base.Add(time.Second), map[string]string{
		"temp": "21",
	}, false)

	// t3: only status updates
	_ = tl.Append(ctx, "key1", base.Add(2*time.Second), map[string]string{
		"status": "off",
	}, false)

	// With MaxCount=2 per field:
	// - temp: [t1:20, t2:21] (keeps 2)
	// - voltage: [t1:12.5] (only 1 update, keeps it)
	// - status: [t1:on, t3:off] (keeps 2)
	// - location: [t1:A] (only 1 update, keeps it)

	latest, err := tl.GetLatest(ctx, []string{"key1"}, model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, latest[0])

	// All fields should be present
	assert.Equal(t, "21", latest[0]["temp"].Value, "temp should have latest value")
	assert.Equal(t, "12.5", latest[0]["voltage"].Value, "voltage should survive retention")
	assert.Equal(t, "off", latest[0]["status"].Value, "status should have latest value")
	assert.Equal(t, "A", latest[0]["location"].Value, "location should survive retention")
}

// TestPerFieldTimestamps tests that each field includes its actual update timestamp
func (suite *TimelineTestSuite) TestPerFieldTimestamps(t *testing.T) {
	tl := suite.CreateTimeline("test_field_timestamps")
	defer suite.Cleanup()

	ctx := context.Background()
	t1 := time.Now().Truncate(time.Microsecond)
	t2 := t1.Add(time.Second)
	t3 := t2.Add(time.Second)

	// Sparse updates at different times
	_ = tl.Append(ctx, "key1", t1, map[string]string{
		"temp":    "20",
		"voltage": "12.5",
	}, false)

	_ = tl.Append(ctx, "key1", t2, map[string]string{
		"temp": "21",
	}, false)

	_ = tl.Append(ctx, "key1", t3, map[string]string{
		"voltage": "12.3",
	}, false)

	// Query at t3
	results, err := tl.GetAt(ctx, []string{"key1"}, t3, model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, results[0])

	// temp's timestamp should be t2 (last update)
	assert.Equal(t, "21", results[0]["temp"].Value)
	assert.Equal(t, t2, results[0]["temp"].Time)

	// voltage's timestamp should be t3 (last update)
	assert.Equal(t, "12.3", results[0]["voltage"].Value)
	assert.Equal(t, t3, results[0]["voltage"].Time)
}

// TestQueryOptionsFiltering tests that Fields filtering works in all query methods
func (suite *TimelineTestSuite) TestQueryOptionsFiltering(t *testing.T) {
	tl := suite.CreateTimeline("test_query_options")
	defer suite.Cleanup()

	ctx := context.Background()
	now := time.Now()

	_ = tl.Append(ctx, "key1", now, map[string]string{
		"field1": "value1",
		"field2": "value2",
		"field3": "value3",
	}, false)

	// Test GetAt with field filtering
	results, err := tl.GetAt(ctx, []string{"key1"}, now, model.QueryOptions{
		Fields: []string{"field1", "field3"},
	})
	require.NoError(t, err)
	require.NotNil(t, results[0])
	assert.Len(t, results[0], 2)
	assert.Contains(t, results[0], "field1")
	assert.Contains(t, results[0], "field3")
	assert.NotContains(t, results[0], "field2")

	// Test GetLatest with field filtering
	latest, err := tl.GetLatest(ctx, []string{"key1"}, model.QueryOptions{
		Fields: []string{"field2"},
	})
	require.NoError(t, err)
	require.NotNil(t, latest[0])
	assert.Len(t, latest[0], 1)
	assert.Contains(t, latest[0], "field2")

	// Test Timeline with field filtering
	timeline, err := tl.Timeline(ctx, "key1", model.QueryOptions{
		Fields: []string{"field1"},
	})
	require.NoError(t, err)
	assert.Len(t, timeline, 1)
	assert.Contains(t, timeline, "field1")
	assert.NotContains(t, timeline, "field2")
}

// TestKeysWithAfterTs tests time-based key filtering
func (suite *TimelineTestSuite) TestKeysWithAfterTs(t *testing.T) {
	tl := suite.CreateTimeline("test_keys_after_ts")
	defer suite.Cleanup()

	ctx := context.Background()
	t1 := time.Now().Truncate(time.Microsecond)
	t2 := t1.Add(time.Second)
	t3 := t2.Add(time.Second)

	// Add keys at different times
	_ = tl.Append(ctx, "k1", t1, map[string]string{"f": "v1"}, false)
	_ = tl.Append(ctx, "k2", t2, map[string]string{"f": "v2"}, false)
	_ = tl.Append(ctx, "k3", t3, map[string]string{"f": "v3"}, false)

	// Query keys updated after t1 (exclusive)
	keys, err := tl.Keys(ctx, model.FilterOptions{AfterTs: &t1})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"k2", "k3"}, keys)

	// Query keys updated after t2 (exclusive)
	keys, err = tl.Keys(ctx, model.FilterOptions{AfterTs: &t2})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"k3"}, keys)

	// Query keys updated after t3 (exclusive) - should be empty
	keys, err = tl.Keys(ctx, model.FilterOptions{AfterTs: &t3})
	require.NoError(t, err)
	assert.Empty(t, keys)
}

// TestTimelineFieldGrouping tests that Timeline returns per-field time series
func (suite *TimelineTestSuite) TestTimelineFieldGrouping(t *testing.T) {
	tl := suite.CreateTimeline("test_timeline_grouping")
	defer suite.Cleanup()

	ctx := context.Background()
	base := time.Now().Truncate(time.Microsecond)

	// Create timeline with multiple fields updating at different times
	_ = tl.Append(ctx, "key1", base, map[string]string{
		"temp":    "20",
		"voltage": "12.5",
	}, false)

	_ = tl.Append(ctx, "key1", base.Add(time.Second), map[string]string{
		"temp": "21",
	}, false)

	_ = tl.Append(ctx, "key1", base.Add(2*time.Second), map[string]string{
		"voltage": "12.3",
		"temp":    "22",
	}, false)

	// Query Timeline - should return per-field time series
	timeline, err := tl.Timeline(ctx, "key1", model.QueryOptions{})
	require.NoError(t, err)

	// Should have 2 fields
	assert.Len(t, timeline, 2)
	assert.Contains(t, timeline, "temp")
	assert.Contains(t, timeline, "voltage")

	// temp has 3 updates
	assert.Len(t, timeline["temp"], 3)
	assert.Equal(t, "20", timeline["temp"][0].Value)
	assert.Equal(t, base, timeline["temp"][0].Time)
	assert.Equal(t, "21", timeline["temp"][1].Value)
	assert.Equal(t, "22", timeline["temp"][2].Value)

	// voltage has 2 updates
	assert.Len(t, timeline["voltage"], 2)
	assert.Equal(t, "12.5", timeline["voltage"][0].Value)
	assert.Equal(t, base, timeline["voltage"][0].Time)
	assert.Equal(t, "12.3", timeline["voltage"][1].Value)
}

func (suite *TimelineTestSuite) TestContextCancellation(t *testing.T) {
	tl := suite.CreateTimeline("test_context")
	defer suite.Cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := tl.Append(ctx, "key1", time.Now(), map[string]string{"f": "v"}, false)
	assert.Error(t, err)
}

// sparseFixture writes two fields that never update at the same timestamp:
//
//	f1: t0=a0         t2=a2
//	f2:       t1=b1         t3=b3
func (suite *TimelineTestSuite) sparseFixture(t *testing.T, tl model.CacheTimeline) [4]time.Time {
	ctx := context.Background()
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var ts [4]time.Time
	for i := range ts {
		ts[i] = base.Add(time.Duration(i) * time.Second)
	}
	require.NoError(t, tl.Append(ctx, "key1", ts[0], map[string]string{"f1": "a0"}, false))
	require.NoError(t, tl.Append(ctx, "key1", ts[1], map[string]string{"f2": "b1"}, false))
	require.NoError(t, tl.Append(ctx, "key1", ts[2], map[string]string{"f1": "a2"}, false))
	require.NoError(t, tl.Append(ctx, "key1", ts[3], map[string]string{"f2": "b3"}, false))
	return ts
}

// assertSnapshot checks that tv is the state at want, holding exactly fields
// (name -> [value, source time]).
func assertSnapshot(t *testing.T, tv *model.TimeValue, want time.Time, fields map[string]struct {
	v  string
	at time.Time
}) {
	t.Helper()
	require.NotNil(t, tv)
	assert.True(t, want.Equal(tv.Time), "snapshot time: want %v got %v", want, tv.Time)
	require.Len(t, tv.Value, len(fields), "snapshot at %v: %v", want, tv.Value)
	for name, f := range fields {
		got := tv.Value[name]
		require.NotNil(t, got, "field %s missing at %v", name, want)
		assert.Equal(t, f.v, got.Value, "field %s at %v", name, want)
		assert.True(t, f.at.Equal(got.Time), "field %s source time at %v: want %v got %v", name, want, f.at, got.Time)
	}
}

type fv = struct {
	v  string
	at time.Time
}

// TestGetAtBetweenPoints queries timestamps that fall between stored points.
func (suite *TimelineTestSuite) TestGetAtBetweenPoints(t *testing.T) {
	tl := suite.CreateTimeline("test_get_at_between")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := suite.sparseFixture(t, tl)
	half := 500 * time.Millisecond

	res, err := tl.GetAt(ctx, []string{"key1"}, ts[0].Add(-half), model.QueryOptions{})
	require.NoError(t, err)
	assert.Nil(t, res[0], "no state before the first point")

	res, err = tl.GetAt(ctx, []string{"key1"}, ts[0].Add(half), model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, res[0])
	assert.Len(t, res[0], 1)
	assert.Equal(t, "a0", res[0]["f1"].Value)
	assert.True(t, ts[0].Equal(res[0]["f1"].Time))

	res, err = tl.GetAt(ctx, []string{"key1"}, ts[2].Add(half), model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, res[0])
	assert.Equal(t, "a2", res[0]["f1"].Value)
	assert.Equal(t, "b1", res[0]["f2"].Value)
	assert.True(t, ts[1].Equal(res[0]["f2"].Time))

	res, err = tl.GetAt(ctx, []string{"key1"}, ts[3].Add(time.Hour), model.QueryOptions{Fields: []string{"f2"}})
	require.NoError(t, err)
	require.NotNil(t, res[0])
	assert.Len(t, res[0], 1)
	assert.Equal(t, "b3", res[0]["f2"].Value)
}

// TestGetRangeSparseFields checks that every snapshot carries the complete
// state, including fields last updated before the snapshot or before start.
func (suite *TimelineTestSuite) TestGetRangeSparseFields(t *testing.T) {
	tl := suite.CreateTimeline("test_get_range_sparse")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := suite.sparseFixture(t, tl)

	res, err := tl.GetRange(ctx, []string{"key1", "missing"}, ts[0], ts[3], model.QueryOptions{})
	require.NoError(t, err)
	require.Len(t, res, 2)
	assert.Nil(t, res[1])
	require.Len(t, res[0], 4)
	assertSnapshot(t, res[0][0], ts[0], map[string]fv{"f1": {"a0", ts[0]}})
	assertSnapshot(t, res[0][1], ts[1], map[string]fv{"f1": {"a0", ts[0]}, "f2": {"b1", ts[1]}})
	assertSnapshot(t, res[0][2], ts[2], map[string]fv{"f1": {"a2", ts[2]}, "f2": {"b1", ts[1]}})
	assertSnapshot(t, res[0][3], ts[3], map[string]fv{"f1": {"a2", ts[2]}, "f2": {"b3", ts[3]}})

	// Range starting between points: f2's value comes from before start.
	res, err = tl.GetRange(ctx, []string{"key1"}, ts[1].Add(time.Millisecond), ts[2], model.QueryOptions{})
	require.NoError(t, err)
	require.Len(t, res[0], 1)
	assertSnapshot(t, res[0][0], ts[2], map[string]fv{"f1": {"a2", ts[2]}, "f2": {"b1", ts[1]}})

	// Field filter: only f2's update points, only f2's values.
	res, err = tl.GetRange(ctx, []string{"key1"}, ts[0], ts[3], model.QueryOptions{Fields: []string{"f2"}})
	require.NoError(t, err)
	require.Len(t, res[0], 2)
	assertSnapshot(t, res[0][0], ts[1], map[string]fv{"f2": {"b1", ts[1]}})
	assertSnapshot(t, res[0][1], ts[3], map[string]fv{"f2": {"b3", ts[3]}})

	// Empty range.
	res, err = tl.GetRange(ctx, []string{"key1"}, ts[3].Add(time.Second), ts[3].Add(time.Hour), model.QueryOptions{})
	require.NoError(t, err)
	assert.Nil(t, res[0])
}

// TestGetAffectedRangeSparseFields checks complete states from insertedAt on.
func (suite *TimelineTestSuite) TestGetAffectedRangeSparseFields(t *testing.T) {
	tl := suite.CreateTimeline("test_affected_sparse")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := suite.sparseFixture(t, tl)

	res, err := tl.GetAffectedRange(ctx, "key1", ts[1], model.QueryOptions{})
	require.NoError(t, err)
	require.Len(t, res, 3)
	assertSnapshot(t, res[0], ts[1], map[string]fv{"f1": {"a0", ts[0]}, "f2": {"b1", ts[1]}})
	assertSnapshot(t, res[1], ts[2], map[string]fv{"f1": {"a2", ts[2]}, "f2": {"b1", ts[1]}})
	assertSnapshot(t, res[2], ts[3], map[string]fv{"f1": {"a2", ts[2]}, "f2": {"b3", ts[3]}})

	res, err = tl.GetAffectedRange(ctx, "key1", ts[2], model.QueryOptions{Fields: []string{"f1"}})
	require.NoError(t, err)
	require.Len(t, res, 1)
	assertSnapshot(t, res[0], ts[2], map[string]fv{"f1": {"a2", ts[2]}})
}

// TestAppendConflictIsAtomic checks that a rejected non-force write leaves
// no partial data behind, and that rewriting an identical value is allowed.
func (suite *TimelineTestSuite) TestAppendConflictIsAtomic(t *testing.T) {
	tl := suite.CreateTimeline("test_conflict_atomic")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	require.NoError(t, tl.Append(ctx, "key1", ts, map[string]string{"a": "1"}, false))
	require.NoError(t, tl.Append(ctx, "key1", ts, map[string]string{"a": "1"}, false), "same value is not a conflict")

	data := map[string]string{"a": "2"}
	for i := 0; i < 16; i++ {
		data[fmt.Sprintf("new%d", i)] = "x"
	}
	require.Error(t, tl.Append(ctx, "key1", ts, data, false))

	tline, err := tl.Timeline(ctx, "key1", model.QueryOptions{})
	require.NoError(t, err)
	assert.Len(t, tline, 1, "rejected write must not leave partial fields: %v", tline)
	require.Len(t, tline["a"], 1)
	assert.Equal(t, "1", tline["a"][0].Value)
}

// TestForceOverwriteReplacesValue checks that force replaces the value at a
// timestamp instead of storing a second value next to it.
func (suite *TimelineTestSuite) TestForceOverwriteReplacesValue(t *testing.T) {
	tl := suite.CreateTimeline("test_force_overwrite")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	// "z" sorts after "a": the replacement must win regardless of ordering.
	require.NoError(t, tl.Append(ctx, "key1", ts, map[string]string{"f": "z"}, false))
	require.NoError(t, tl.Append(ctx, "key1", ts, map[string]string{"f": "a"}, true))

	tline, err := tl.Timeline(ctx, "key1", model.QueryOptions{})
	require.NoError(t, err)
	require.Len(t, tline["f"], 1, "force must replace, not add: %v", tline["f"])
	assert.Equal(t, "a", tline["f"][0].Value)

	at, err := tl.GetAt(ctx, []string{"key1"}, ts, model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, at[0])
	assert.Equal(t, "a", at[0]["f"].Value)

	latest, err := tl.GetLatest(ctx, []string{"key1"}, model.QueryOptions{})
	require.NoError(t, err)
	require.NotNil(t, latest[0])
	assert.Equal(t, "a", latest[0]["f"].Value)

	// After a force overwrite, a non-force write of the replaced value conflicts.
	assert.Error(t, tl.Append(ctx, "key1", ts, map[string]string{"f": "z"}, false))
}

// TestForceOverwriteWithRetention checks that overwriting a point does not
// count as an extra point for MaxCount retention.
func (suite *TimelineTestSuite) TestForceOverwriteWithRetention(t *testing.T) {
	tl := suite.CreateTimeline("test_force_retention")
	defer suite.Cleanup()
	ctx := context.Background()
	tl.WithOptions(model.TimelineOptions{Retention: model.RetentionPolicy{MaxCount: 2}})
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	require.NoError(t, tl.Append(ctx, "key1", base, map[string]string{"f": "0"}, false))
	require.NoError(t, tl.Append(ctx, "key1", base.Add(time.Second), map[string]string{"f": "1"}, false))
	require.NoError(t, tl.Append(ctx, "key1", base.Add(time.Second), map[string]string{"f": "1b"}, true))

	tline, err := tl.Timeline(ctx, "key1", model.QueryOptions{})
	require.NoError(t, err)
	require.Len(t, tline["f"], 2)
	assert.Equal(t, "0", tline["f"][0].Value)
	assert.Equal(t, "1b", tline["f"][1].Value)
}

// TestOutOfOrderInsertKeepsLatestTs checks that inserting history does not
// move a key's latest update time backwards (used by Keys AfterTs).
func (suite *TimelineTestSuite) TestOutOfOrderInsertKeepsLatestTs(t *testing.T) {
	tl := suite.CreateTimeline("test_ooo_latest_ts")
	defer suite.Cleanup()
	ctx := context.Background()
	t1 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)

	require.NoError(t, tl.Append(ctx, "key1", t2, map[string]string{"f": "new"}, false))
	require.NoError(t, tl.Insert(ctx, "key1", t1, map[string]string{"f": "old"}, false))

	keys, err := tl.Keys(ctx, model.FilterOptions{AfterTs: &t1})
	require.NoError(t, err)
	assert.Equal(t, []string{"key1"}, keys)
}

// TestMissingKey pins down behaviour for keys that were never written.
func (suite *TimelineTestSuite) TestMissingKey(t *testing.T) {
	tl := suite.CreateTimeline("test_missing_key")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, tl.Append(ctx, "present", ts, map[string]string{"f": "v"}, false))

	keys := []string{"missing", "present"}
	at, err := tl.GetAt(ctx, keys, ts, model.QueryOptions{})
	require.NoError(t, err)
	assert.Nil(t, at[0])
	assert.NotNil(t, at[1])

	latest, err := tl.GetLatest(ctx, keys, model.QueryOptions{})
	require.NoError(t, err)
	assert.Nil(t, latest[0])
	assert.NotNil(t, latest[1])

	rng, err := tl.GetRange(ctx, keys, ts, ts, model.QueryOptions{})
	require.NoError(t, err)
	assert.Nil(t, rng[0])
	assert.Len(t, rng[1], 1)

	_, err = tl.Timeline(ctx, "missing", model.QueryOptions{})
	assert.Error(t, err)
	_, err = tl.GetAffectedRange(ctx, "missing", ts, model.QueryOptions{})
	assert.Error(t, err)

	// Unknown field filter: key exists but has nothing to report.
	at, err = tl.GetAt(ctx, []string{"present"}, ts, model.QueryOptions{Fields: []string{"nope"}})
	require.NoError(t, err)
	assert.Nil(t, at[0])

	// After Remove the key behaves as missing.
	require.NoError(t, tl.Remove(ctx, []string{"present"}))
	_, err = tl.Timeline(ctx, "present", model.QueryOptions{})
	assert.Error(t, err)
	latest, err = tl.GetLatest(ctx, []string{"present"}, model.QueryOptions{})
	require.NoError(t, err)
	assert.Nil(t, latest[0])
}

// TestRetentionAppliesToWrittenFields pins down when retention runs: a field
// is trimmed when it is written, and writes to other fields leave it alone.
func (suite *TimelineTestSuite) TestRetentionAppliesToWrittenFields(t *testing.T) {
	tl := suite.CreateTimeline("test_retention_written")
	defer suite.Cleanup()
	ctx := context.Background()
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	for i := 0; i < 3; i++ {
		require.NoError(t, tl.Append(ctx, "key1", base.Add(time.Duration(i)*time.Second), map[string]string{"a": fmt.Sprint(i)}, false))
	}
	tl.WithOptions(model.TimelineOptions{Retention: model.RetentionPolicy{MaxCount: 2}})

	require.NoError(t, tl.Append(ctx, "key1", base.Add(10*time.Second), map[string]string{"b": "x"}, false))
	tline, err := tl.Timeline(ctx, "key1", model.QueryOptions{})
	require.NoError(t, err)
	assert.Len(t, tline["a"], 3, "writing b must not trim a")

	require.NoError(t, tl.Append(ctx, "key1", base.Add(11*time.Second), map[string]string{"a": "3"}, false))
	tline, err = tl.Timeline(ctx, "key1", model.QueryOptions{})
	require.NoError(t, err)
	require.Len(t, tline["a"], 2)
	assert.Equal(t, "2", tline["a"][0].Value)
	assert.Equal(t, "3", tline["a"][1].Value)
}

// TestRetentionDurationAndStrategies covers MaxDuration alone and combined
// with MaxCount under both strategies.
func (suite *TimelineTestSuite) TestRetentionDurationAndStrategies(t *testing.T) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		policy model.RetentionPolicy
		want   []string // remaining values after writing 0..4 one second apart
	}{
		// Cutoff is latest-3s = 1s; points older than the cutoff go.
		{"DurationOnly", model.RetentionPolicy{MaxDuration: 3 * time.Second}, []string{"1", "2", "3", "4"}},
		// Count keeps 3, duration keeps 3 (>= 2s): both agree.
		{"Max", model.RetentionPolicy{MaxCount: 3, MaxDuration: 2 * time.Second, Strategy: model.RetentionMax}, []string{"2", "3", "4"}},
		// Count keeps 4, duration keeps 3: Max keeps the larger set.
		{"MaxKeepsMore", model.RetentionPolicy{MaxCount: 4, MaxDuration: 2 * time.Second, Strategy: model.RetentionMax}, []string{"1", "2", "3", "4"}},
		// Same limits, Min keeps the smaller set.
		{"MinKeepsLess", model.RetentionPolicy{MaxCount: 4, MaxDuration: 2 * time.Second, Strategy: model.RetentionMin}, []string{"2", "3", "4"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tl := suite.CreateTimeline("test_retention_" + tc.name)
			defer suite.Cleanup()
			ctx := context.Background()
			tl.WithOptions(model.TimelineOptions{Retention: tc.policy})
			for i := 0; i < 5; i++ {
				require.NoError(t, tl.Append(ctx, "key1", base.Add(time.Duration(i)*time.Second), map[string]string{"v": fmt.Sprint(i)}, false))
			}
			tline, err := tl.Timeline(ctx, "key1", model.QueryOptions{})
			require.NoError(t, err)
			var got []string
			for _, p := range tline["v"] {
				got = append(got, p.Value)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestConcurrentConflictingAppends races non-force writers of different
// values to the same timestamp: exactly one may win, and its value is stored.
func (suite *TimelineTestSuite) TestConcurrentConflictingAppends(t *testing.T) {
	tl := suite.CreateTimeline("test_concurrent_conflict")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	const writers = 16
	var wg sync.WaitGroup
	errs := make([]error, writers)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			errs[w] = tl.Append(ctx, "key1", ts, map[string]string{"f": fmt.Sprint(w), "g": fmt.Sprint(w)}, false)
		}(w)
	}
	wg.Wait()

	winner := -1
	for w, err := range errs {
		if err == nil {
			require.Equal(t, -1, winner, "more than one conflicting write succeeded")
			winner = w
		}
	}
	require.NotEqual(t, -1, winner)

	tline, err := tl.Timeline(ctx, "key1", model.QueryOptions{})
	require.NoError(t, err)
	for _, f := range []string{"f", "g"} {
		require.Len(t, tline[f], 1)
		assert.Equal(t, fmt.Sprint(winner), tline[f][0].Value)
	}
}

// TestRemoveCleansUp removes several keys at once and checks that data,
// labels, the key index and the update-time index forget them, while the
// remaining key is untouched.
func (suite *TimelineTestSuite) TestRemoveCleansUp(t *testing.T) {
	tl := suite.CreateTimeline("test_remove_cleanup")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	before := ts.Add(-time.Second)

	for i, key := range []string{"k1", "k2", "keep"} {
		// Different fields per key: Remove must find all of them.
		require.NoError(t, tl.Append(ctx, key, ts, map[string]string{"shared": "v", fmt.Sprintf("only%d", i): "v"}, false))
		require.NoError(t, tl.AddKeyLabels(ctx, key, []string{"grp", "l-" + key}))
	}

	require.NoError(t, tl.Remove(ctx, []string{"k1", "k2", "never-existed"}))

	keys, err := tl.Keys(ctx, model.FilterOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"keep"}, keys)
	keys, err = tl.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{"grp"}}})
	require.NoError(t, err)
	assert.Equal(t, []string{"keep"}, keys)
	keys, err = tl.Keys(ctx, model.FilterOptions{AfterTs: &before})
	require.NoError(t, err)
	assert.Equal(t, []string{"keep"}, keys)

	labels, err := tl.KeyLabels(ctx, "k1")
	require.NoError(t, err)
	assert.Empty(t, labels)

	latest, err := tl.GetLatest(ctx, []string{"k1", "k2", "keep"}, model.QueryOptions{})
	require.NoError(t, err)
	assert.Nil(t, latest[0])
	assert.Nil(t, latest[1])
	require.NotNil(t, latest[2])
	assert.Len(t, latest[2], 2)

	// A removed key can be written again from scratch.
	require.NoError(t, tl.Append(ctx, "k1", ts, map[string]string{"shared": "new"}, false))
	tline, err := tl.Timeline(ctx, "k1", model.QueryOptions{})
	require.NoError(t, err)
	assert.Len(t, tline, 1)
	assert.Equal(t, "new", tline["shared"][0].Value)
}

// TestRemoveGlobLikeKey checks that key names are taken literally by Remove:
// removing "k*" must not touch "k1".
func (suite *TimelineTestSuite) TestRemoveGlobLikeKey(t *testing.T) {
	tl := suite.CreateTimeline("test_remove_glob")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	require.NoError(t, tl.Append(ctx, "k*", ts, map[string]string{"f": "glob"}, false))
	require.NoError(t, tl.Append(ctx, "k1", ts, map[string]string{"f": "plain"}, false))
	require.NoError(t, tl.Remove(ctx, []string{"k*"}))

	latest, err := tl.GetLatest(ctx, []string{"k*", "k1"}, model.QueryOptions{})
	require.NoError(t, err)
	assert.Nil(t, latest[0])
	require.NotNil(t, latest[1], "removing k* must not delete k1's data")
	assert.Equal(t, "plain", latest[1]["f"].Value)
}

// TestInvalidKeys checks that keys containing '/' are rejected by every
// method that takes a key. In the Redis layout '/' separates key and field,
// so such a key could read or overwrite another key's data.
func (suite *TimelineTestSuite) TestInvalidKeys(t *testing.T) {
	tl := suite.CreateTimeline("test_invalid_keys")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	invalid := func(err error) {
		t.Helper()
		require.Error(t, err)
		assert.True(t, errors.Is(err, model.ErrInvalidKey), "want ErrInvalidKey, got %v", err)
	}

	// Field names may contain '/'; only keys are restricted.
	require.NoError(t, tl.Append(ctx, "a", ts, map[string]string{"x/F/y": "owned-by-a"}, false))

	invalid(tl.Append(ctx, "a/F/x", ts, map[string]string{"y": "v"}, false))
	invalid(tl.Insert(ctx, "a/F/x", ts, map[string]string{"y": "v"}, false))
	invalid(tl.Append(ctx, "", ts, map[string]string{"y": "v"}, false))
	invalid(tl.AddKeyLabels(ctx, "a/b", []string{"l"}))
	invalid(tl.RemoveKeyLabels(ctx, "a/b", []string{"l"}))
	_, err := tl.KeyLabels(ctx, "a/b")
	invalid(err)
	_, err = tl.Timeline(ctx, "a/F/x", model.QueryOptions{})
	invalid(err)
	_, err = tl.GetAffectedRange(ctx, "a/F/x", ts, model.QueryOptions{})
	invalid(err)
	invalid(tl.Remove(ctx, []string{"a/F/x"}))

	// Batch reads: the invalid key fails alone, and never sees a's data.
	keys := []string{"a", "a/F/x"}
	assertBatch := func(err error) {
		t.Helper()
		var be *model.BatchError
		require.True(t, errors.As(err, &be), "want *BatchError, got %v", err)
		assert.Equal(t, 1, be.Failed)
		invalid(be.KeyErrors["a/F/x"])
	}
	latest, err := tl.GetLatest(ctx, keys, model.QueryOptions{})
	assertBatch(err)
	require.NotNil(t, latest[0])
	assert.Nil(t, latest[1])
	at, err := tl.GetAt(ctx, keys, ts, model.QueryOptions{})
	assertBatch(err)
	assert.NotNil(t, at[0])
	assert.Nil(t, at[1])
	rng, err := tl.GetRange(ctx, keys, ts, ts, model.QueryOptions{})
	assertBatch(err)
	assert.Len(t, rng[0], 1)
	assert.Nil(t, rng[1])

	// Rejected calls changed nothing.
	tline, err := tl.Timeline(ctx, "a", model.QueryOptions{})
	require.NoError(t, err)
	assert.Equal(t, "owned-by-a", tline["x/F/y"][0].Value)
	all, err := tl.Keys(ctx, model.FilterOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, all)
}

// TestRemoveKeyLabels checks that removed labels disappear from KeyLabels
// and from label-filtered Keys, and that the timeline's name and options
// read back.
func (suite *TimelineTestSuite) TestRemoveKeyLabels(t *testing.T) {
	tl := suite.CreateTimeline("test_remove_key_labels")
	defer suite.Cleanup()
	ctx := context.Background()
	ts := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	// Factories may prefix the name to isolate test runs.
	assert.True(t, strings.HasSuffix(tl.Name(), "test_remove_key_labels"), tl.Name())
	opts := model.TimelineOptions{Retention: model.RetentionPolicy{MaxCount: 7, Strategy: model.RetentionMin}}
	assert.Equal(t, opts, tl.WithOptions(opts).GetOptions())

	for _, key := range []string{"k1", "k2"} {
		require.NoError(t, tl.Append(ctx, key, ts, map[string]string{"f": "v"}, false))
		require.NoError(t, tl.AddKeyLabels(ctx, key, []string{"a", "b"}))
	}

	require.NoError(t, tl.RemoveKeyLabels(ctx, "k1", []string{"a", "", "missing"}))
	labels, err := tl.KeyLabels(ctx, "k1")
	require.NoError(t, err)
	assert.Equal(t, model.LabelSet{"b": true}, labels)

	keys, err := tl.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{"a"}}})
	require.NoError(t, err)
	assert.Equal(t, []string{"k2"}, keys)
	keys, err = tl.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{"b"}}})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"k1", "k2"}, keys)

	require.NoError(t, tl.RemoveKeyLabels(ctx, "k1", nil), "removing nothing")
	assert.Error(t, tl.RemoveKeyLabels(ctx, "bad/key", []string{"b"}))
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	assert.Error(t, tl.RemoveKeyLabels(cancelled, "k1", []string{"b"}))
}
