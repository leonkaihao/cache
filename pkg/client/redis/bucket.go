package redis

import (
	"context"
	"fmt"
	"time"

	"github.com/leonkaihao/cache/v3/internal/expiry"
	"github.com/leonkaihao/cache/v3/pkg/consts"
	"github.com/leonkaihao/cache/v3/pkg/model"
	goredis "github.com/redis/go-redis/v9"
)

type bucket[T any] struct {
	name    string
	cli     *client
	coder   model.Coder
	timeout time.Duration
	timers  expiry.Timers // expiry per key, shared by all doc handles
}

func NewBucket[T any](cli model.CacheClient, name string, coder model.Coder) (model.CacheBucket, error) {
	c, ok := cli.(*client)
	if !ok {
		return nil, fmt.Errorf("expected *redis.client, got %T", cli)
	}
	if coder == nil {
		return nil, fmt.Errorf("coder cannot be nil")
	}
	if err := model.ValidateName(name); err != nil {
		return nil, err
	}
	return &bucket[T]{
		name:    name,
		cli:     c,
		coder:   coder,
		timeout: c.defaultTimeout,
	}, nil
}

func (bkt *bucket[T]) Name() string {
	return bkt.name
}

func (bkt *bucket[T]) Docs(ctx context.Context, keys []string) ([]model.CacheDoc, error) {
	ctx, cancel := context.WithTimeout(ctx, bkt.timeout)
	defer cancel()

	docs := make([]model.CacheDoc, len(keys))
	redisCli := bkt.cli.getRedisCli()
	pipe := redisCli.Pipeline()
	cmds := []*goredis.IntCmd{}
	newKeys := []string{}

	for _, key := range keys {
		newKey := formatDocKey(bkt, key)
		newKeys = append(newKeys, newKey)
		cmd := pipe.Exists(ctx, newKey)
		cmds = append(cmds, cmd)
	}

	// A failed command is reported for its key below; only a failed round
	// trip fails the whole call.
	if err := execPipe(ctx, pipe); err != nil {
		return nil, fmt.Errorf("fail to check docs existence: %w", err)
	}

	be := model.NewBatchError(len(keys))
	for i, cmd := range cmds {
		exists, err := cmd.Result()
		if err != nil {
			be.Add(keys[i], fmt.Errorf("fail to check cache doc %v: %w", newKeys[i], err))
			continue
		}
		if exists == 0 {
			docs[i] = nil
			continue
		}
		docs[i] = &cacheDoc[T]{
			bucket: bkt,
			key:    keys[i],
		}
	}

	return docs, be.OrNil()
}

func (bkt *bucket[T]) Values(ctx context.Context, keys []string) ([]any, error) {
	ctx, cancel := context.WithTimeout(ctx, bkt.timeout)
	defer cancel()

	values := make([]any, len(keys))
	redisCli := bkt.cli.getRedisCli()
	pipe := redisCli.Pipeline()
	cmds := []*goredis.StringCmd{}
	newKeys := []string{}

	for _, key := range keys {
		newKey := formatDocKey(bkt, key)
		newKeys = append(newKeys, newKey)
		cmd := pipe.HGet(ctx, newKey, CACHEDOC_VAL)
		cmds = append(cmds, cmd)
	}

	// A failed command is reported for its key below; only a failed round
	// trip fails the whole call.
	if err := execPipe(ctx, pipe); err != nil {
		return nil, fmt.Errorf("fail to get values: %w", err)
	}

	be := model.NewBatchError(len(keys))
	for i, cmd := range cmds {
		jsonData, err := cmd.Result()
		if err != nil {
			if err == goredis.Nil {
				values[i] = nil
				continue
			}
			be.Add(keys[i], fmt.Errorf("fail to fetch cache doc %v: %w", newKeys[i], err))
			continue
		}
		data := new(T)
		if err := bkt.coder.Decode(jsonData, data); err != nil {
			be.Add(keys[i], fmt.Errorf("fail to decode value of cache doc %v: %w", newKeys[i], err))
			continue
		}
		values[i] = data
	}

	return values, be.OrNil()
}

func (bkt *bucket[T]) Update(ctx context.Context, key string, data any) (model.CacheDoc, error) {
	if key == "" {
		return nil, fmt.Errorf("key cannot be empty")
	}

	doc := NewCacheDoc(bkt, key)
	if err := doc.SetValue(ctx, data); err != nil {
		return nil, err
	}

	return doc, nil
}

func (bkt *bucket[T]) UpdateWithTs(ctx context.Context, key string, data any, ts time.Time) (model.CacheDoc, bool, error) {
	if key == "" {
		return nil, false, fmt.Errorf("key cannot be empty")
	}

	doc := NewCacheDoc(bkt, key)
	updated, err := doc.SetValueWithTs(ctx, data, ts)
	if err != nil {
		return nil, false, err
	}

	return doc, updated, nil
}

// Keys returns all keys in the bucket, optionally filtered by labels.
// Supports label-based filtering with OR within each slice and AND between slices.
// Example:
//   Keys(ctx, FilterOptions{}) - returns all keys
//   Keys(ctx, FilterOptions{LabelFilter: {{"foo", "bar"}}}) - keys with label foo OR bar
//   Keys(ctx, FilterOptions{LabelFilter: {{"foo"}, {"bar"}}}) - keys with label foo AND bar
func (bkt *bucket[T]) Keys(ctx context.Context, opt model.FilterOptions) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, bkt.timeout)
	defer cancel()

	redisCli := bkt.cli.getRedisCli()

	filterSteps := opt.LabelFilter

	if len(filterSteps) == 0 {
		result, err := redisCli.SMembers(ctx, formatBucketKeys(bkt)).Result()
		if err != nil {
			return nil, fmt.Errorf("fail to get bucket keys: %w", err)
		}
		return result, nil
	}

	pipe := redisCli.Pipeline()
	cmds := map[string]*goredis.StringSliceCmd{}

	for _, labels := range filterSteps {
		for _, label := range labels {
			newLabel := formatLabel(bkt, label)
			cmd := pipe.SMembers(ctx, newLabel)
			cmds[newLabel] = cmd
		}
	}

	if _, err := pipe.Exec(ctx); err != nil && err != goredis.Nil {
		return nil, fmt.Errorf("fail to get label members: %w", err)
	}

	filterStepsNew := [][]map[string]bool{}
	for _, labels := range filterSteps {
		newMaps := []map[string]bool{}
		for _, label := range labels {
			newLabel := formatLabel(bkt, label)
			result, err := cmds[newLabel].Result()
			if err != nil && err != goredis.Nil {
				return nil, fmt.Errorf("fail to get members from label %v: %w", newLabel, err)
			}
			newMaps = append(newMaps, arrToMap(result))
		}
		filterStepsNew = append(filterStepsNew, newMaps)
	}

	base := map[string]bool{}
	for i, keysets := range filterStepsNew {
		collection := map[string]bool{}

		for j, keyset := range keysets {
			if j == 0 {
				collection = keyset
				continue
			}
			collection = union(collection, keyset)
		}

		if len(keysets) == 0 {
			result, err := redisCli.SMembers(ctx, formatBucketKeys(bkt)).Result()
			if err != nil {
				return nil, fmt.Errorf("fail to get bucket keys: %w", err)
			}
			collection = arrToMap(result)
		}

		if i == 0 {
			base = collection
			continue
		}

		base = intersect(base, collection)
	}

	ret := make([]string, 0, len(base))
	for key := range base {
		ret = append(ret, key)
	}

	return ret, nil
}

// Scan returns the bucket's keys matching the Redis glob pattern match
// ("" matches every key). It iterates the bucket's key index with SSCAN, so
// it never visits other keys in the Redis database.
func (bkt *bucket[T]) Scan(ctx context.Context, match string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, bkt.timeout)
	defer cancel()

	redisCli := bkt.cli.getRedisCli()
	var (
		cursor uint64 = 0
		result        = []string{}
		// SSCAN may return an element more than once.
		seen = map[string]struct{}{}
	)
	keysKey := formatBucketKeys(bkt)

	for {
		keys, nextCursor, err := redisCli.SScan(ctx, keysKey, cursor, match, 100).Result()
		if err != nil {
			return nil, fmt.Errorf("fail to scan bucket %v with pattern %v: %w", bkt.name, match, err)
		}

		for _, key := range keys {
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			result = append(result, key)
		}

		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}

	return result, nil
}

func (bkt *bucket[T]) Clear(ctx context.Context) error {
	return bkt.clear(ctx)
}

func (bkt *bucket[T]) Remove(ctx context.Context, keys []string) error {
	for _, key := range keys {
		doc := NewCacheDoc(bkt, key)
		if err := doc.Delete(ctx); err != nil {
			return fmt.Errorf("failed to remove key %s: %w", key, err)
		}
	}
	return nil
}

func (bkt *bucket[T]) Delete(ctx context.Context) error {
	if err := bkt.clear(ctx); err != nil {
		return fmt.Errorf("failed to clear bucket: %w", err)
	}

	if bkt.cli != nil {
		bkt.cli.RemoveBucket(bkt.name)
		bkt.cli = nil
	}

	return nil
}

// clear removes all keys in the bucket using prefix-based scanning.
// This ensures complete cleanup including any orphaned keys not tracked in sets.
//
// Clear is intended for startup/reload scenarios. It is non-atomic - keys added
// during the scan may not be deleted. All keys matching "B@{name}/*" are removed.
func (bkt *bucket[T]) clear(ctx context.Context) error {
	bkt.timers.CancelAll()
	ctx, cancel := context.WithTimeout(ctx, bkt.timeout)
	defer cancel()

	redisCli := bkt.cli.getRedisCli()
	return scanAndDeleteByPrefix(ctx, redisCli, consts.BUCKET_PREFIX+bkt.name+"/")
}

func arrToMap(src []string) map[string]bool {
	result := map[string]bool{}
	for _, key := range src {
		result[key] = true
	}
	return result
}

func intersect(set1, set2 map[string]bool) map[string]bool {
	for key := range set1 {
		if _, ok := set2[key]; !ok {
			delete(set1, key)
		}
	}
	return set1
}

func union(set1, set2 map[string]bool) map[string]bool {
	for key := range set2 {
		if _, ok := set1[key]; !ok {
			set1[key] = true
		}
	}
	return set1
}

func formatDocKey(bkt model.CacheBucket, key string) string {
	return fmt.Sprintf("%v%v/%v%v", consts.BUCKET_PREFIX, bkt.Name(), consts.KEYS_PREFIX, key)
}

func formatLabel(bkt model.CacheBucket, label string) string {
	return fmt.Sprintf("%v%v/%v%v", consts.BUCKET_PREFIX, bkt.Name(), consts.LABELS_PREFIX, label)
}

func formatBucketKeys(bkt model.CacheBucket) string {
	return fmt.Sprintf("%v%v/%v", consts.BUCKET_PREFIX, bkt.Name(), consts.KEYS_PREFIX)
}

func formatBucketLabels(bkt model.CacheBucket) string {
	return fmt.Sprintf("%v%v/%v", consts.BUCKET_PREFIX, bkt.Name(), consts.LABELS_PREFIX)
}
