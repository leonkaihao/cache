package redis

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/leonkaihao/cache/v3/internal/glob"
	"github.com/leonkaihao/cache/v3/internal/invalid"
	"github.com/leonkaihao/cache/v3/pkg/model"
	redis "github.com/redis/go-redis/v9"
)

type ClientOption func(*client)

func WithTimeout(d time.Duration) ClientOption {
	return func(c *client) {
		c.defaultTimeout = d
	}
}

type client struct {
	rc             *redis.Client
	bkts           map[string]model.CacheBucket
	collections    map[string]model.CacheCollection
	timelines      map[string]model.CacheTimeline
	defaultTimeout time.Duration
	mu             sync.Mutex // guards bkts, collections and timelines
}

func NewClient(url, pass string, dbIndex int, opts ...ClientOption) model.CacheClient {
	cli := &client{
		rc:             redis.NewClient(&redis.Options{Addr: url, Password: pass, DB: dbIndex}),
		bkts:           make(map[string]model.CacheBucket),
		collections:    make(map[string]model.CacheCollection),
		timelines:      make(map[string]model.CacheTimeline),
		defaultTimeout: time.Second, // Default timeout
	}
	for _, opt := range opts {
		opt(cli)
	}
	Logger.Info("redis cache client started", "url", url, "timeout", cli.defaultTimeout)
	return cli
}

func (cli *client) WithBucket(bkt model.CacheBucket) model.CacheBucket {
	if bkt == nil {
		return nil
	}
	cli.mu.Lock()
	defer cli.mu.Unlock()

	cli.bkts[bkt.Name()] = bkt
	return bkt
}

func (cli *client) Bucket(name string) model.CacheBucket {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	return cli.bkts[name]
}

func (cli *client) Buckets() []model.CacheBucket {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	bkts := make([]model.CacheBucket, len(cli.bkts))
	var i int
	for _, bkt := range cli.bkts {
		bkts[i] = bkt
		i++
	}
	return bkts
}

func (cli *client) RemoveBucket(bktName string) {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	delete(cli.bkts, bktName)
}

func (cli *client) getRedisCli() *redis.Client {
	return cli.rc
}

// Collection returns the named collection, creating it on first use. For a
// name model.ValidateName rejects, it returns a collection whose methods all
// return that error.
func (cli *client) Collection(name string) model.CacheCollection {
	if err := model.ValidateName(name); err != nil {
		return invalid.NewCollection(name, err)
	}
	cli.mu.Lock()
	defer cli.mu.Unlock()

	clt, ok := cli.collections[name]
	if !ok {
		clt = newCacheCollection(cli, name)
		cli.collections[name] = clt
	}
	return clt

}

func (cli *client) Collections() []model.CacheCollection {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	result := []model.CacheCollection{}
	for _, clt := range cli.collections {
		result = append(result, clt)
	}
	return result
}

func (cli *client) RemoveCollection(name string) {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	delete(cli.collections, name)
}

// Timeline returns the named timeline, creating it on first use. For a name
// model.ValidateName rejects, it returns a timeline whose methods all return
// that error.
func (cli *client) Timeline(name string) model.CacheTimeline {
	if err := model.ValidateName(name); err != nil {
		return invalid.NewTimeline(name, err)
	}
	cli.mu.Lock()
	defer cli.mu.Unlock()

	tl, ok := cli.timelines[name]
	if !ok {
		tl = &redisTimeline{
			name:      name,
			cli:       cli,
			retention: model.RetentionPolicy{Strategy: model.RetentionMax},
		}
		cli.timelines[name] = tl
	}
	return tl
}

func (cli *client) Timelines() []model.CacheTimeline {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	result := make([]model.CacheTimeline, 0, len(cli.timelines))
	for _, tl := range cli.timelines {
		result = append(result, tl)
	}
	return result
}

func (cli *client) RemoveTimeline(name string) error {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	delete(cli.timelines, name)
	return nil
}

// scanAndDeleteByPrefix scans all keys starting with prefix and deletes them in batches.
// prefix is literal: glob characters in it (e.g. from a bucket name) are escaped.
// This provides thorough cleanup without relying on tracking sets, ensuring orphaned keys are removed.
//
// The operation is non-atomic - keys added during scanning may not be deleted.
// This is acceptable for startup/reload scenarios where no concurrent writes are expected.
//
// Prefix examples: "B@bucket-name/", "C@collection-name/", "T@timeline-name/"
func scanAndDeleteByPrefix(ctx context.Context, redisCli *redis.Client, prefix string) error {
	pattern := glob.Escape(prefix) + "*"
	const batchSize = 100

	var cursor uint64
	var allKeys []string

	// Scan all keys matching pattern
	for {
		keys, nextCursor, err := redisCli.Scan(ctx, cursor, pattern, batchSize).Result()
		if err != nil {
			return fmt.Errorf("scan failed for pattern %s: %w", pattern, err)
		}

		allKeys = append(allKeys, keys...)
		cursor = nextCursor

		if cursor == 0 {
			break
		}
	}

	// No keys to delete
	if len(allKeys) == 0 {
		return nil
	}

	// Delete in batches using pipeline
	for i := 0; i < len(allKeys); i += batchSize {
		end := i + batchSize
		if end > len(allKeys) {
			end = len(allKeys)
		}

		batch := allKeys[i:end]
		pipe := redisCli.Pipeline()

		for _, key := range batch {
			pipe.Unlink(ctx, key)
		}

		if _, err := pipe.Exec(ctx); err != nil {
			return fmt.Errorf("batch delete failed: %w", err)
		}
	}

	return nil
}
