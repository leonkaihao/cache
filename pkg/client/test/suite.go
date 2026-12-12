package test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/leonkaihao/cache/v3/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestData is a simple test data structure
type TestData struct {
	Value string `json:"value"`
}

// BucketFactory creates a bucket for testing
type BucketFactory func() (model.CacheBucket, error)

// ClientFactory creates a cache client for testing
type ClientFactory func() model.CacheClient

// TestSuite runs a comprehensive test suite against any CacheClient implementation
type TestSuite struct {
	Name          string
	BucketFactory BucketFactory
	ClientFactory ClientFactory
	// NamedBucketFactory creates a bucket with the given name on cli.
	NamedBucketFactory func(cli model.CacheClient, name string) (model.CacheBucket, error)
}

// RunAll runs all tests in the suite
func (s *TestSuite) RunAll(t *testing.T) {
	t.Run(s.Name+"/BasicCRUD", s.TestBasicCRUD)
	t.Run(s.Name+"/Labels", s.TestLabels)
	t.Run(s.Name+"/Timestamps", s.TestTimestamps)
	t.Run(s.Name+"/Expiration", s.TestExpiration)
	t.Run(s.Name+"/Collections", s.TestCollections)
	t.Run(s.Name+"/Concurrency", s.TestConcurrency)
	t.Run(s.Name+"/ErrorCases", s.TestErrorCases)
	t.Run(s.Name+"/ContextCancellation", s.TestContextCancellation)
	t.Run(s.Name+"/ConcurrentUpdateWithTs", s.TestConcurrentUpdateWithTs)
	t.Run(s.Name+"/ConcurrentClientRegistry", s.TestConcurrentClientRegistry)
	t.Run(s.Name+"/ConcurrentLabels", s.TestConcurrentLabels)
	t.Run(s.Name+"/LabelSpecialCharacters", s.TestLabelSpecialCharacters)
	t.Run(s.Name+"/RemovedDocIsGone", s.TestRemovedDocIsGone)
	t.Run(s.Name+"/ExpiryBelongsToKey", s.TestExpiryBelongsToKey)
	t.Run(s.Name+"/Scan", s.TestScan)
	t.Run(s.Name+"/CollectionEmptyArgs", s.TestCollectionEmptyArgs)
	t.Run(s.Name+"/InvalidNames", s.TestInvalidNames)
	t.Run(s.Name+"/LabelFilterMatchesReference", s.TestLabelFilterMatchesReference)
	t.Run(s.Name+"/DocTimeAndDeletedReads", s.TestDocTimeAndDeletedReads)
}

// TestBasicCRUD tests basic create, read, update, delete operations
func (s *TestSuite) TestBasicCRUD(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	// Create
	doc, err := bkt.Update(ctx, "key1", &TestData{"value1"})
	require.NoError(t, err)
	assert.Equal(t, "key1", doc.Key())

	// Read
	val, err := doc.Val(ctx)
	require.NoError(t, err)
	assert.Equal(t, "value1", val.(*TestData).Value)

	// Update
	err = doc.SetValue(ctx, &TestData{"value2"})
	require.NoError(t, err)
	val, err = doc.Val(ctx)
	require.NoError(t, err)
	assert.Equal(t, "value2", val.(*TestData).Value)

	// Delete
	err = doc.Delete(ctx)
	require.NoError(t, err)

	// Verify deletion
	docs, err := bkt.Docs(ctx, []string{"key1"})
	require.NoError(t, err)
	assert.Nil(t, docs[0])
}

// TestLabels tests label operations
func (s *TestSuite) TestLabels(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	// Create docs with labels
	doc1, err := bkt.Update(ctx, "doc1", &TestData{"val1"})
	require.NoError(t, err)
	require.NoError(t, doc1.AddLabels(ctx, []string{"foo", "bar"}))

	doc2, err := bkt.Update(ctx, "doc2", &TestData{"val2"})
	require.NoError(t, err)
	require.NoError(t, doc2.AddLabels(ctx, []string{"foo"}))

	doc3, err := bkt.Update(ctx, "doc3", &TestData{"val3"})
	require.NoError(t, err)
	require.NoError(t, doc3.AddLabels(ctx, []string{"bar"}))

	// Filter by single label
	keys, err := bkt.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{"foo"}}})
	require.NoError(t, err)
	assert.Len(t, keys, 2) // doc1, doc2

	keys, err = bkt.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{"bar"}}})
	require.NoError(t, err)
	assert.Len(t, keys, 2) // doc1, doc3

	// Filter by multiple labels (AND logic)
	keys, err = bkt.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{"foo"}, {"bar"}}})
	require.NoError(t, err)
	assert.Len(t, keys, 1) // doc1

	// Remove labels
	require.NoError(t, doc1.RemoveLabels(ctx, []string{"foo"}))
	keys, err = bkt.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{"foo"}}})
	require.NoError(t, err)
	assert.Len(t, keys, 1) // doc2

	// Get labels
	labels, err := doc1.Labels(ctx)
	require.NoError(t, err)
	assert.Contains(t, labels, "bar")
	assert.NotContains(t, labels, "foo")
}

// TestTimestamps tests timestamp operations and equal timestamp rejection
func (s *TestSuite) TestTimestamps(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	// Create with timestamp
	// Note: Use UTC and strip monotonic clock with Truncate(0) for consistent
	// timestamp handling across different environments and persistence layers
	ts1 := time.Now().UTC().Truncate(0)
	doc, updated, err := bkt.UpdateWithTs(ctx, "key1", &TestData{"val1"}, ts1)
	require.NoError(t, err)
	require.True(t, updated)

	docTime, err := doc.Time(ctx)
	require.NoError(t, err)
	assert.Equal(t, ts1, docTime)

	// Update with newer timestamp
	ts2 := ts1.Add(time.Second)
	updated, err = doc.SetValueWithTs(ctx, &TestData{"val2"}, ts2)
	require.NoError(t, err)
	require.True(t, updated)

	val, err := doc.Val(ctx)
	require.NoError(t, err)
	assert.Equal(t, "val2", val.(*TestData).Value)

	// Try to update with equal timestamp (should be rejected)
	updated, err = doc.SetValueWithTs(ctx, &TestData{"val3"}, ts2)
	require.NoError(t, err)
	require.False(t, updated, "equal timestamp should be rejected")

	val, err = doc.Val(ctx)
	require.NoError(t, err)
	assert.Equal(t, "val2", val.(*TestData).Value, "value should not change")

	// Try to update with older timestamp (should be rejected)
	updated, err = doc.SetValueWithTs(ctx, &TestData{"val4"}, ts1)
	require.NoError(t, err)
	require.False(t, updated, "older timestamp should be rejected")

	val, err = doc.Val(ctx)
	require.NoError(t, err)
	assert.Equal(t, "val2", val.(*TestData).Value, "value should not change")
}

// TestExpiration tests expiration functionality
func (s *TestSuite) TestExpiration(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	// Test that callback fires after expiration (500ms timeout, 1s verification window)
	// Buffered channel for race-free callback coordination
	expiredCh := make(chan model.CacheDoc, 1)
	doc, err := bkt.Update(ctx, "key1", &TestData{"val1"})
	require.NoError(t, err)

	require.NoError(t, doc.Expire(500*time.Millisecond, func(d model.CacheDoc) {
		expiredCh <- d
	}))

	select {
	case d := <-expiredCh:
		assert.NotNil(t, d, "callback should receive non-nil document")
		assert.Equal(t, "key1", d.Key(), "callback should receive correct document")
	case <-time.After(1 * time.Second):
		t.Fatal("expiration callback did not fire within timeout")
	}

	// Test canceling expiration - separate channel to prevent cross-contamination
	canceledCh := make(chan model.CacheDoc, 1)
	doc2, err := bkt.Update(ctx, "key2", &TestData{"val2"})
	require.NoError(t, err)

	require.NoError(t, doc2.Expire(500*time.Millisecond, func(d model.CacheDoc) {
		canceledCh <- d
	}))

	require.NoError(t, doc2.CancelExpire())

	select {
	case <-canceledCh:
		t.Fatal("expiration callback should not fire after cancel")
	case <-time.After(1 * time.Second):
		// Success: callback did not fire
	}
}

// TestCollections tests collection operations
func (s *TestSuite) TestCollections(t *testing.T) {
	ctx := context.Background()
	cli := s.ClientFactory()
	clt := cli.Collection("test_collection")
	defer func() { _ = clt.Delete(ctx) }()

	// Add members
	require.NoError(t, clt.Add(ctx, "key1", []string{"mem1", "mem2", "mem3"}))
	require.NoError(t, clt.Add(ctx, "key2", []string{"mem4", "mem5"}))

	// Get keys
	keys, err := clt.Keys(ctx)
	require.NoError(t, err)
	assert.Len(t, keys, 2)

	// Get members map
	mm, err := clt.MembersMap(ctx, "key1")
	require.NoError(t, err)
	assert.Len(t, mm, 3)
	assert.Contains(t, mm, "mem1")

	// Remove members
	require.NoError(t, clt.Remove(ctx, "key1", []string{"mem1"}))
	mm, err = clt.MembersMap(ctx, "key1")
	require.NoError(t, err)
	assert.Len(t, mm, 2)

	// Clear key
	require.NoError(t, clt.Clear(ctx, "key2"))
	mm, err = clt.MembersMap(ctx, "key2")
	require.NoError(t, err)
	assert.Nil(t, mm)

	// Clear all
	require.NoError(t, clt.ClearAll(ctx))
	keys, err = clt.Keys(ctx)
	require.NoError(t, err)
	assert.Len(t, keys, 0)
}

// TestConcurrency tests concurrent operations
func (s *TestSuite) TestConcurrency(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	wg := sync.WaitGroup{}
	errors := make(chan error, 200)

	// Concurrent writes
	wg.Add(100)
	for i := 0; i < 100; i++ {
		go func(idx int) {
			defer wg.Done()
			key := fmt.Sprintf("key%d", idx)
			_, err := bkt.Update(ctx, key, &TestData{fmt.Sprintf("val%d", idx)})
			if err != nil {
				errors <- err
			}
		}(i)
	}

	// Concurrent reads
	wg.Add(100)
	for i := 0; i < 100; i++ {
		go func(idx int) {
			defer wg.Done()
			keys := []string{fmt.Sprintf("key%d", idx)}
			_, err := bkt.Docs(ctx, keys)
			if err != nil {
				errors <- err
			}
		}(i)
	}

	wg.Wait()
	close(errors)

	for err := range errors {
		t.Errorf("Concurrent operation failed: %v", err)
	}
}

// TestErrorCases tests error handling for edge cases
func (s *TestSuite) TestErrorCases(t *testing.T) {
	ctx := context.Background()
	cli := s.ClientFactory()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	// Empty key
	_, err = bkt.Update(ctx, "", &TestData{"val"})
	assert.Error(t, err)

	// Empty members in collection
	clt := cli.Collection("test_clt")
	defer func() { _ = clt.Delete(ctx) }()
	err = clt.Add(ctx, "key1", []string{})
	assert.Error(t, err)

	// Empty key in collection
	err = clt.Add(ctx, "", []string{"mem1"})
	assert.Error(t, err)
}

// TestContextCancellation tests context cancellation handling
func (s *TestSuite) TestContextCancellation(t *testing.T) {
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(context.Background()) }()

	// Create a doc with good context
	doc, err := bkt.Update(context.Background(), "key1", &TestData{"val1"})
	require.NoError(t, err)

	// Use cancelled context
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Nanosecond)
	defer cancel()
	time.Sleep(10 * time.Millisecond) // Ensure timeout

	// Operations should fail with context error
	err = doc.AddLabels(ctx, []string{"label1"})
	assert.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

// TestConcurrentUpdateWithTs races UpdateWithTs writers with different
// timestamps on the same key: whatever the interleaving, the newest
// timestamp must win, and exactly the writers that raised the timestamp
// report updated=true for it.
func (s *TestSuite) TestConcurrentUpdateWithTs(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	const writers = 8
	for trial := 0; trial < 50; trial++ {
		key := fmt.Sprintf("race%d", trial)
		_, _, err := bkt.UpdateWithTs(ctx, key, &TestData{"v0"}, base)
		require.NoError(t, err)

		var wg sync.WaitGroup
		for w := 1; w <= writers; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				_, _, err := bkt.UpdateWithTs(ctx, key, &TestData{fmt.Sprintf("v%d", w)}, base.Add(time.Duration(w)*time.Second))
				assert.NoError(t, err)
			}(w)
		}
		wg.Wait()

		vals, err := bkt.Values(ctx, []string{key})
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("v%d", writers), vals[0].(*TestData).Value, "trial %d: an older write overwrote a newer one", trial)
		docs, err := bkt.Docs(ctx, []string{key})
		require.NoError(t, err)
		ts, err := docs[0].Time(ctx)
		require.NoError(t, err)
		assert.True(t, ts.Equal(base.Add(writers*time.Second)), "trial %d: timestamp %v", trial, ts)
	}
}

// TestConcurrentClientRegistry uses the client's bucket, collection and
// timeline registries from many goroutines; run with -race.
func (s *TestSuite) TestConcurrentClientRegistry(t *testing.T) {
	cli := s.ClientFactory()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				name := fmt.Sprintf("reg%d_%d", g, i%5)
				cli.WithBucket(bkt)
				_ = cli.Bucket(bkt.Name())
				_ = cli.Buckets()
				_ = cli.Collection(name)
				_ = cli.Collections()
				cli.RemoveCollection(name)
				_ = cli.Timeline(name)
				_ = cli.Timelines()
				_ = cli.RemoveTimeline(name)
			}
			cli.RemoveBucket(bkt.Name())
		}(g)
	}
	wg.Wait()
	assert.Nil(t, cli.Bucket(bkt.Name()))
}

// TestConcurrentLabels adds labels to one doc from many goroutines: no label
// may be lost from the doc or from the label index.
func (s *TestSuite) TestConcurrentLabels(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	_, err = bkt.Update(ctx, "doc", &TestData{"v"})
	require.NoError(t, err)

	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			docs, err := bkt.Docs(ctx, []string{"doc"})
			if !assert.NoError(t, err) {
				return
			}
			assert.NoError(t, docs[0].AddLabels(ctx, []string{fmt.Sprintf("l%d", i), "common"}))
		}(i)
	}
	wg.Wait()

	docs, err := bkt.Docs(ctx, []string{"doc"})
	require.NoError(t, err)
	labels, err := docs[0].Labels(ctx)
	require.NoError(t, err)
	assert.Len(t, labels, n+1, "labels lost: %v", labels.List())
	for i := 0; i < n; i++ {
		keys, err := bkt.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{fmt.Sprintf("l%d", i)}}})
		require.NoError(t, err)
		assert.Equal(t, []string{"doc"}, keys)
	}

	// Concurrent removal of half the labels.
	for i := 0; i < n; i += 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			assert.NoError(t, docs[0].RemoveLabels(ctx, []string{fmt.Sprintf("l%d", i)}))
		}(i)
	}
	wg.Wait()
	labels, err = docs[0].Labels(ctx)
	require.NoError(t, err)
	assert.Len(t, labels, n/2+1, "labels after removal: %v", labels.List())
}

// TestLabelSpecialCharacters checks that labels are opaque strings: commas
// and percent signs survive storage, filtering and deletion.
func (s *TestSuite) TestLabelSpecialCharacters(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	doc, err := bkt.Update(ctx, "doc", &TestData{"v"})
	require.NoError(t, err)
	special := []string{"a,b", "50%", "%2C", "plain"}
	require.NoError(t, doc.AddLabels(ctx, special))

	labels, err := doc.Labels(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, special, labels.List())

	for _, l := range special {
		keys, err := bkt.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{l}}})
		require.NoError(t, err)
		assert.Equal(t, []string{"doc"}, keys, "label %q", l)
	}
	keys, err := bkt.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{"a"}}})
	require.NoError(t, err)
	assert.Empty(t, keys, "\"a,b\" must not be split into \"a\" and \"b\"")

	require.NoError(t, doc.RemoveLabels(ctx, []string{"a,b"}))
	labels, err = doc.Labels(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"50%", "%2C", "plain"}, labels.List())

	require.NoError(t, doc.Delete(ctx))
	for _, l := range special {
		keys, err := bkt.Keys(ctx, model.FilterOptions{LabelFilter: [][]string{{l}}})
		require.NoError(t, err)
		assert.Empty(t, keys, "label %q must be cleaned up on delete", l)
	}
}

// TestRemovedDocIsGone checks that after Bucket.Remove a doc handle the
// caller still holds cannot resurrect the key or its label index entries.
func (s *TestSuite) TestRemovedDocIsGone(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	doc, err := bkt.Update(ctx, "gone", &TestData{"v"})
	require.NoError(t, err)
	require.NoError(t, doc.AddLabels(ctx, []string{"x"}))
	_, err = bkt.Update(ctx, "kept", &TestData{"v"})
	require.NoError(t, err)
	docs, err := bkt.Docs(ctx, []string{"kept"})
	require.NoError(t, err)
	require.NoError(t, docs[0].AddLabels(ctx, []string{"x"}))

	require.NoError(t, bkt.Remove(ctx, []string{"gone"}))

	assert.Error(t, doc.AddLabels(ctx, []string{"x", "y"}), "labelling a removed doc must fail")
	_, err = doc.Val(ctx)
	assert.Error(t, err, "reading a removed doc must fail")

	for _, filter := range [][][]string{{{"x"}}, {{"y"}}, {{"x"}, {"x"}}, {{"x", "y"}, {"y"}}} {
		keys, err := bkt.Keys(ctx, model.FilterOptions{LabelFilter: filter})
		require.NoError(t, err, "filter %v", filter)
		assert.NotContains(t, keys, "gone", "filter %v", filter)
	}
	all, err := bkt.Keys(ctx, model.FilterOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"kept"}, all)
	vals, err := bkt.Values(ctx, []string{"gone"})
	require.NoError(t, err)
	assert.Nil(t, vals[0])
}

// TestExpiryBelongsToKey checks that an expiry timer belongs to the key, not
// to the doc handle that set it: any handle can cancel or replace it, and
// removing the key cancels it.
func (s *TestSuite) TestExpiryBelongsToKey(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	const d = 100 * time.Millisecond
	fired := make(chan string, 16)
	onExpire := func(tag string) func(model.CacheDoc) {
		return func(model.CacheDoc) { fired <- tag }
	}
	handle := func(key string) model.CacheDoc {
		docs, err := bkt.Docs(ctx, []string{key})
		require.NoError(t, err)
		require.NotNil(t, docs[0])
		return docs[0]
	}
	for _, k := range []string{"cancel", "remove", "replace", "clear"} {
		_, err := bkt.Update(ctx, k, &TestData{"v"})
		require.NoError(t, err)
	}

	// Cancel through a different handle.
	require.NoError(t, handle("cancel").Expire(d, onExpire("cancel")))
	require.NoError(t, handle("cancel").CancelExpire())

	// Removing the key cancels its timer.
	require.NoError(t, handle("remove").Expire(d, onExpire("remove")))
	require.NoError(t, bkt.Remove(ctx, []string{"remove"}))

	// A second Expire replaces the first, whichever handle sets it.
	require.NoError(t, handle("replace").Expire(d, onExpire("replace-old")))
	require.NoError(t, handle("replace").Expire(2*d, onExpire("replace-new")))

	select {
	case tag := <-fired:
		t.Fatalf("callback %q fired; want none before %v", tag, 2*d)
	case <-time.After(d + d/2):
	}
	select {
	case tag := <-fired:
		assert.Equal(t, "replace-new", tag)
	case <-time.After(2 * d):
		t.Fatal("replacement timer did not fire")
	}

	// Clear cancels every timer of the bucket.
	require.NoError(t, handle("clear").Expire(d, onExpire("clear")))
	require.NoError(t, bkt.Clear(ctx))
	select {
	case tag := <-fired:
		t.Fatalf("callback %q fired after it was cancelled", tag)
	case <-time.After(3 * d):
	}
}

// TestScan checks that both backends apply the same Redis glob semantics and
// return only the bucket's own keys.
func (s *TestSuite) TestScan(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	keys := []string{"a/b/c", "a/x", "abc", "a*", "a[1]", "b", "user:1", "user:22"}
	for _, k := range keys {
		_, err := bkt.Update(ctx, k, &TestData{k})
		require.NoError(t, err)
	}
	doc, err := bkt.Update(ctx, "labelled", &TestData{"v"})
	require.NoError(t, err)
	require.NoError(t, doc.AddLabels(ctx, []string{"l"}))
	all := append([]string{"labelled"}, keys...)

	tests := []struct {
		pattern string
		want    []string
	}{
		{"*", all},
		{"", all},
		{"a*", []string{"a/b/c", "a/x", "abc", "a*", "a[1]"}},
		{"a/*", []string{"a/b/c", "a/x"}},
		{"*/c", []string{"a/b/c"}},
		{"a?c", []string{"abc"}},
		{"a\\*", []string{"a*"}},
		{"a\\[1]", []string{"a[1]"}},
		{"user:?", []string{"user:1"}},
		{"user:[0-9]*", []string{"user:1", "user:22"}},
		{"[^a]*", []string{"b", "user:1", "user:22", "labelled"}},
		{"nomatch*", []string{}},
	}
	for _, tt := range tests {
		got, err := bkt.Scan(ctx, tt.pattern)
		require.NoError(t, err, "pattern %q", tt.pattern)
		assert.ElementsMatch(t, tt.want, got, "pattern %q", tt.pattern)
	}

	require.NoError(t, bkt.Remove(ctx, []string{"b", "a/x"}))
	got, err := bkt.Scan(ctx, "*")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"labelled", "a/b/c", "abc", "a*", "a[1]", "user:1", "user:22"}, got)
}

// TestCollectionEmptyArgs pins the argument checks both backends share:
// adding no members or using an empty key is an error, removing no members
// is a no-op.
func (s *TestSuite) TestCollectionEmptyArgs(t *testing.T) {
	ctx := context.Background()
	cli := s.ClientFactory()
	clt := cli.Collection("test_collection_empty_args")
	defer func() { _ = clt.Delete(ctx) }()

	require.NoError(t, clt.Add(ctx, "k", []string{"m"}))
	assert.Error(t, clt.Add(ctx, "k", nil), "Add with no members")
	assert.Error(t, clt.Add(ctx, "", []string{"m"}), "Add with empty key")
	assert.Error(t, clt.Remove(ctx, "", []string{"m"}), "Remove with empty key")
	assert.NoError(t, clt.Remove(ctx, "k", nil), "Remove with no members")
	assert.NoError(t, clt.Remove(ctx, "k", []string{}), "Remove with no members")

	mm, err := clt.MembersMap(ctx, "k")
	require.NoError(t, err)
	assert.True(t, mm.Exists("m"))
}

// TestInvalidNames checks that names containing '/' are rejected everywhere:
// NewBucket returns model.ErrInvalidName, and Collection / Timeline return
// objects whose methods all fail with it and that the client does not list.
func (s *TestSuite) TestInvalidNames(t *testing.T) {
	ctx := context.Background()
	cli := s.ClientFactory()
	isInvalid := func(err error) bool { return errors.Is(err, model.ErrInvalidName) }

	_, err := s.NamedBucketFactory(cli, "a/b")
	assert.True(t, isInvalid(err), "NewBucket(\"a/b\"): %v", err)
	bkt, err := s.NamedBucketFactory(cli, "test:names:ok")
	require.NoError(t, err, "':' is allowed")
	defer func() { _ = bkt.Delete(ctx) }()

	clt := cli.Collection("a/b")
	assert.Equal(t, "a/b", clt.Name())
	assert.True(t, isInvalid(clt.Add(ctx, "k", []string{"m"})))
	_, err = clt.Keys(ctx)
	assert.True(t, isInvalid(err))
	_, err = clt.MembersMaps(ctx, []string{"k"})
	assert.True(t, isInvalid(err))
	assert.True(t, isInvalid(clt.ClearAll(ctx)))
	for _, c := range cli.Collections() {
		assert.NotEqual(t, "a/b", c.Name(), "invalid collection must not be registered")
	}

	tl := cli.Timeline("a/b")
	assert.Equal(t, "a/b", tl.Name())
	assert.True(t, isInvalid(tl.Append(ctx, "k", time.Now(), map[string]string{"f": "v"}, false)))
	_, err = tl.GetLatest(ctx, []string{"k"}, model.QueryOptions{})
	assert.True(t, isInvalid(err))
	assert.Same(t, tl, tl.WithOptions(model.TimelineOptions{}))
	assert.True(t, isInvalid(tl.Clear(ctx)))
	for _, x := range cli.Timelines() {
		assert.NotEqual(t, "a/b", x.Name(), "invalid timeline must not be registered")
	}

	okClt := cli.Collection("test:names:ok")
	defer func() { _ = okClt.Delete(ctx) }()
	assert.NoError(t, okClt.Add(ctx, "k", []string{"m"}), "':' is allowed")
}

// TestDocTimeAndDeletedReads pins doc timestamps and reads through a handle
// whose doc was deleted, which must fail rather than look like an empty doc.
func (s *TestSuite) TestDocTimeAndDeletedReads(t *testing.T) {
	ctx := context.Background()
	bkt, err := s.BucketFactory()
	require.NoError(t, err)
	defer func() { _ = bkt.Delete(ctx) }()

	doc, err := bkt.Update(ctx, "timed", &TestData{"v"})
	require.NoError(t, err)
	ts, err := doc.Time(ctx)
	require.NoError(t, err, "a doc never timestamped has the zero time")
	assert.True(t, ts.IsZero())

	want := time.Date(2024, 5, 6, 7, 8, 9, 123456789, time.FixedZone("X", 3600))
	require.NoError(t, doc.WithTime(ctx, want))
	ts, err = doc.Time(ctx)
	require.NoError(t, err)
	assert.True(t, want.Equal(ts), "got %v want %v", ts, want)
	assert.Equal(t, time.UTC, ts.Location())

	labels, err := doc.Labels(ctx)
	require.NoError(t, err)
	assert.Empty(t, labels)

	require.NoError(t, doc.Delete(ctx))
	_, err = doc.Val(ctx)
	assert.Error(t, err, "Val after Delete")
	_, err = doc.Time(ctx)
	assert.Error(t, err, "Time after Delete")
	_, err = doc.Labels(ctx)
	assert.Error(t, err, "Labels after Delete")
	assert.Error(t, doc.WithTime(ctx, want), "WithTime after Delete")

	keys, err := bkt.Scan(ctx, "*")
	require.NoError(t, err)
	assert.Empty(t, keys)
	vals, err := bkt.Values(ctx, []string{"timed"})
	require.NoError(t, err)
	assert.Nil(t, vals[0], "WithTime must not recreate a deleted doc")
}
