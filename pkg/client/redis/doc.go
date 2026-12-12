package redis

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/leonkaihao/cache/v3/pkg/model"
	goredis "github.com/redis/go-redis/v9"
)

const (
	CACHEDOC_KEY    = "key"
	CACHEDOC_VAL    = "val"
	CACHEDOC_LABELS = "labels"
	CACHEDOC_TS     = "ts"
)

// cacheDoc is a handle to the doc stored under key; any number of handles
// may refer to the same key.
type cacheDoc[T any] struct {
	bucket *bucket[T]
	key    string
}

func NewCacheDoc[T any](bucket *bucket[T], key string) *cacheDoc[T] {
	return &cacheDoc[T]{
		bucket: bucket,
		key:    key,
	}
}

func (doc *cacheDoc[T]) Key() string {
	return doc.key
}

func (doc *cacheDoc[T]) Val(ctx context.Context) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, doc.bucket.timeout)
	defer cancel()

	redisCli := doc.bucket.cli.getRedisCli()
	newKey := formatDocKey(doc.bucket, doc.key)

	valStr, err := redisCli.HGet(ctx, newKey, CACHEDOC_VAL).Result()
	if err != nil {
		if err == goredis.Nil {
			return nil, fmt.Errorf("document not found")
		}
		return nil, fmt.Errorf("fail to get value of cache doc %v: %w", newKey, err)
	}

	data := new(T)
	if err := doc.bucket.coder.Decode(valStr, data); err != nil {
		return nil, fmt.Errorf("fail to decode value of cache doc %v: %w", newKey, err)
	}

	return data, nil
}

func (doc *cacheDoc[T]) SetValue(ctx context.Context, val any) error {
	ctx, cancel := context.WithTimeout(ctx, doc.bucket.timeout)
	defer cancel()

	redisCli := doc.bucket.cli.getRedisCli()
	newKey := formatDocKey(doc.bucket, doc.key)

	data, err := doc.bucket.coder.Encode(val)
	if err != nil {
		return fmt.Errorf("fail to encode value: %w", err)
	}

	// Value and bucket membership change together, or not at all.
	_, err = redisCli.TxPipelined(ctx, func(p goredis.Pipeliner) error {
		p.HSet(ctx, newKey, CACHEDOC_VAL, string(data))
		p.SAdd(ctx, formatBucketKeys(doc.bucket), doc.key)
		return nil
	})
	if err != nil {
		return fmt.Errorf("fail to set value of cache doc %v: %w", newKey, err)
	}
	return nil
}

// maxTxRetries bounds optimistic-transaction retries. Each retry means
// another writer committed to the same doc in between, so N concurrent
// writers need at most N attempts.
const maxTxRetries = 64

// watchRetry runs fn as an optimistic transaction over keys (WATCH, read,
// MULTI/EXEC), retrying while a concurrent writer invalidates it.
func watchRetry(ctx context.Context, rc *goredis.Client, fn func(tx *goredis.Tx) error, keys ...string) error {
	for i := 0; i < maxTxRetries; i++ {
		err := rc.Watch(ctx, fn, keys...)
		if err != goredis.TxFailedErr {
			return err
		}
	}
	return fmt.Errorf("transaction on %v aborted: too much contention after %d attempts", keys, maxTxRetries)
}

// SetValueWithTs writes val only if ts is after the stored timestamp. The
// check and the write form one optimistic transaction, so a concurrent
// writer with an older timestamp can never overwrite a newer value.
func (doc *cacheDoc[T]) SetValueWithTs(ctx context.Context, val any, ts time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, doc.bucket.timeout)
	defer cancel()

	redisCli := doc.bucket.cli.getRedisCli()
	newKey := formatDocKey(doc.bucket, doc.key)

	data, err := doc.bucket.coder.Encode(val)
	if err != nil {
		return false, fmt.Errorf("fail to encode value: %w", err)
	}

	var updated bool
	err = watchRetry(ctx, redisCli, func(tx *goredis.Tx) error {
		updated = false
		tsStr, err := tx.HGet(ctx, newKey, CACHEDOC_TS).Result()
		if err != nil && err != goredis.Nil {
			return fmt.Errorf("fail to get timestamp: %w", err)
		}
		if err != goredis.Nil { // Has existing timestamp
			preTs, err := time.Parse(time.RFC3339Nano, tsStr)
			if err != nil {
				return fmt.Errorf("fail to parse timestamp: %w", err)
			}
			if !ts.After(preTs) {
				Logger.Debug("SetValueWithTs: not updated, incoming time not after current time",
					"key", newKey, "incoming", ts, "current", preTs)
				return nil
			}
		}
		_, err = tx.TxPipelined(ctx, func(p goredis.Pipeliner) error {
			p.HSet(ctx, newKey, CACHEDOC_TS, ts.UTC().Format(time.RFC3339Nano), CACHEDOC_VAL, string(data))
			p.SAdd(ctx, formatBucketKeys(doc.bucket), doc.key)
			return nil
		})
		if err == nil {
			updated = true
		}
		return err
	}, newKey)
	if err != nil {
		return false, fmt.Errorf("fail to update doc %v: %w", newKey, err)
	}
	return updated, nil
}

// setFieldIfExistsScript sets one hash field only if the hash exists, so a
// write through a stale handle cannot leave a partial doc behind.
var setFieldIfExistsScript = goredis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
  return 0
end
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
return 1
`)

// WithTime sets the doc's timestamp. It fails if the doc does not exist.
func (doc *cacheDoc[T]) WithTime(ctx context.Context, ts time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, doc.bucket.timeout)
	defer cancel()

	redisCli := doc.bucket.cli.getRedisCli()
	newKey := formatDocKey(doc.bucket, doc.key)

	set, err := setFieldIfExistsScript.Run(ctx, redisCli, []string{newKey},
		CACHEDOC_TS, ts.UTC().Format(time.RFC3339Nano)).Int()
	if err != nil {
		return fmt.Errorf("fail to set timestamp of cache doc %v: %w", newKey, err)
	}
	if set == 0 {
		return fmt.Errorf("cache doc %v does not exist", newKey)
	}
	return nil
}

// getField reads one field of the doc's hash, and whether the doc exists.
// A missing field of an existing doc is reported as "" with exists true.
func (doc *cacheDoc[T]) getField(ctx context.Context, field string) (val string, exists bool, err error) {
	redisCli := doc.bucket.cli.getRedisCli()
	newKey := formatDocKey(doc.bucket, doc.key)

	var existsCmd *goredis.IntCmd
	var getCmd *goredis.StringCmd
	_, err = redisCli.TxPipelined(ctx, func(p goredis.Pipeliner) error {
		existsCmd = p.Exists(ctx, newKey)
		getCmd = p.HGet(ctx, newKey, field)
		return nil
	})
	if err != nil && err != goredis.Nil {
		return "", false, err
	}
	if existsCmd.Val() == 0 {
		return "", false, nil
	}
	return getCmd.Val(), true, nil
}

func (doc *cacheDoc[T]) Time(ctx context.Context) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, doc.bucket.timeout)
	defer cancel()

	newKey := formatDocKey(doc.bucket, doc.key)

	tsStr, exists, err := doc.getField(ctx, CACHEDOC_TS)
	if err != nil {
		return time.Time{}, fmt.Errorf("fail to get timestamp of cache doc %v: %w", newKey, err)
	}
	if !exists {
		return time.Time{}, fmt.Errorf("cache doc %v does not exist", newKey)
	}
	if tsStr == "" {
		return time.Time{}, nil // never timestamped, as in the memory backend
	}

	preTs, err := time.Parse(time.RFC3339Nano, tsStr)
	if err != nil {
		return time.Time{}, fmt.Errorf("fail to parse timestamp of cache doc %v: %w", newKey, err)
	}

	return preTs, nil
}

// labelEscaper and labelUnescaper encode labels for the comma-separated
// "labels" hash field. Labels without '%' or ',' are stored unchanged, so
// data written by earlier versions reads back as before.
var (
	labelEscaper   = strings.NewReplacer("%", "%25", ",", "%2C")
	labelUnescaper = strings.NewReplacer("%2C", ",", "%25", "%")
)

// encodeLabels formats labels for the doc's labels hash field.
func encodeLabels(ls model.LabelSet) string {
	parts := make([]string, 0, len(ls))
	for l := range ls {
		parts = append(parts, labelEscaper.Replace(l))
	}
	return strings.Join(parts, ",")
}

// decodeLabels parses the doc's labels hash field.
func decodeLabels(s string) model.LabelSet {
	ls := model.LabelSet{}
	for _, part := range strings.Split(s, ",") {
		if part != "" {
			ls[labelUnescaper.Replace(part)] = true
		}
	}
	return ls
}

func (doc *cacheDoc[T]) Labels(ctx context.Context) (model.LabelSet, error) {
	ctx, cancel := context.WithTimeout(ctx, doc.bucket.timeout)
	defer cancel()

	newKey := formatDocKey(doc.bucket, doc.key)

	labelsStr, exists, err := doc.getField(ctx, CACHEDOC_LABELS)
	if err != nil {
		return nil, fmt.Errorf("fail to get labels of cache doc %v: %w", newKey, err)
	}
	if !exists {
		return nil, fmt.Errorf("cache doc %v does not exist", newKey)
	}

	return decodeLabels(labelsStr), nil
}

// AddLabels adds labels to the doc and to the bucket's label index in one
// optimistic transaction, so concurrent label changes are never lost. It
// fails for a doc that does not exist rather than recreating it.
func (doc *cacheDoc[T]) AddLabels(ctx context.Context, labels []string) error {
	return doc.changeLabels(ctx, labels, true)
}

// RemoveLabels removes labels from the doc and from the bucket's label index
// in one optimistic transaction.
func (doc *cacheDoc[T]) RemoveLabels(ctx context.Context, labels []string) error {
	return doc.changeLabels(ctx, labels, false)
}

func (doc *cacheDoc[T]) changeLabels(ctx context.Context, labels []string, add bool) error {
	ctx, cancel := context.WithTimeout(ctx, doc.bucket.timeout)
	defer cancel()

	valid := make([]string, 0, len(labels))
	for _, label := range labels {
		if label != "" {
			valid = append(valid, label)
		}
	}
	if len(valid) == 0 {
		return nil
	}

	redisCli := doc.bucket.cli.getRedisCli()
	newKey := formatDocKey(doc.bucket, doc.key)

	err := watchRetry(ctx, redisCli, func(tx *goredis.Tx) error {
		labelsStr, err := tx.HGet(ctx, newKey, CACHEDOC_LABELS).Result()
		switch {
		case err == goredis.Nil:
			exists, err := tx.Exists(ctx, newKey).Result()
			if err != nil {
				return err
			}
			if exists == 0 {
				if !add {
					return nil // nothing to remove
				}
				return fmt.Errorf("cannot add labels: cache doc %v does not exist", newKey)
			}
		case err != nil:
			return err
		}
		labelSet := decodeLabels(labelsStr)

		_, err = tx.TxPipelined(ctx, func(p goredis.Pipeliner) error {
			for _, label := range valid {
				if add {
					p.SAdd(ctx, formatLabel(doc.bucket, label), doc.key)
					p.SAdd(ctx, formatBucketLabels(doc.bucket), label)
					labelSet[label] = true
				} else {
					p.SRem(ctx, formatLabel(doc.bucket, label), doc.key)
					delete(labelSet, label)
				}
			}
			p.HSet(ctx, newKey, CACHEDOC_LABELS, encodeLabels(labelSet))
			return nil
		})
		return err
	}, newKey)
	if err != nil {
		return fmt.Errorf("fail to update labels of cache doc %v: %w", newKey, err)
	}
	return nil
}

// Delete removes the doc, its bucket membership and its label index entries
// in one optimistic transaction, so a concurrent label change cannot leave
// index entries behind.
func (doc *cacheDoc[T]) Delete(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, doc.bucket.timeout)
	defer cancel()

	doc.bucket.timers.Cancel(doc.key)

	redisCli := doc.bucket.cli.getRedisCli()
	newKey := formatDocKey(doc.bucket, doc.key)

	err := watchRetry(ctx, redisCli, func(tx *goredis.Tx) error {
		labelsStr, err := tx.HGet(ctx, newKey, CACHEDOC_LABELS).Result()
		if err != nil && err != goredis.Nil {
			return fmt.Errorf("fail to get labels for deletion: %w", err)
		}
		_, err = tx.TxPipelined(ctx, func(p goredis.Pipeliner) error {
			for label := range decodeLabels(labelsStr) {
				p.SRem(ctx, formatLabel(doc.bucket, label), doc.key)
			}
			p.SRem(ctx, formatBucketKeys(doc.bucket), doc.key)
			p.Del(ctx, newKey)
			return nil
		})
		return err
	}, newKey)
	if err != nil {
		return fmt.Errorf("fail to delete doc %v: %w", newKey, err)
	}
	return nil
}

// Expire calls onExpire once after d, replacing any expiry set for the key
// through any handle of this bucket. The timer runs in this process; it
// does not expire the Redis data.
func (doc *cacheDoc[T]) Expire(d time.Duration, onExpire func(model.CacheDoc)) error {
	doc.bucket.timers.Set(doc.key, d, func() {
		if onExpire != nil {
			onExpire(doc)
		}
	})
	return nil
}

// CancelExpire cancels the key's expiry, whichever handle set it.
func (doc *cacheDoc[T]) CancelExpire() error {
	doc.bucket.timers.Cancel(doc.key)
	return nil
}
