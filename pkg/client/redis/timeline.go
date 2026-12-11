package redis

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leonkaihao/cache/v2/pkg/client/internal/tlsnap"
	"github.com/leonkaihao/cache/v2/pkg/consts"
	"github.com/leonkaihao/cache/v2/pkg/model"
	redis "github.com/redis/go-redis/v9"
)

// redisTimeline implements the CacheTimeline interface using Redis backend with field-level storage.
type redisTimeline struct {
	name      string
	cli       *client
	retention model.RetentionPolicy
	mu        sync.RWMutex
}

// Key generation helpers for field-level storage pattern:
// T@{name}/K/                          - SET of all keys
// T@{name}/F/                          - SET of all field names (union across all keys)
// T@{name}/K/{key}/F/{field}           - ZSET: score=timestamp, member="{ts}:{value}"
// T@{name}/L/                          - SET of all labels
// T@{name}/L/{label}                   - SET of keys with this label (inverted index)
// T@{name}/K/{key}/L                   - SET of labels for this key (forward index)
// T@{name}/GTS                         - ZSET: key -> latest timestamp (for AfterTs filtering)

func formatTimelineKeys(name string) string {
	return fmt.Sprintf("%s%s/%s", consts.TIMELINE_PREFIX, name, consts.KEYS_PREFIX)
}

func formatTimelineFields(name string) string {
	return fmt.Sprintf("%s%s/%s", consts.TIMELINE_PREFIX, name, consts.FIELDS_PREFIX)
}

func formatTimelineField(name, key, field string) string {
	return fmt.Sprintf("%s%s/%s%s/%s%s", consts.TIMELINE_PREFIX, name, consts.KEYS_PREFIX, key, consts.FIELDS_PREFIX, field)
}

func formatTimelineLabels(name string) string {
	return fmt.Sprintf("%s%s/%s", consts.TIMELINE_PREFIX, name, consts.LABELS_PREFIX)
}

func formatTimelineLabel(name, label string) string {
	return fmt.Sprintf("%s%s/%s%s", consts.TIMELINE_PREFIX, name, consts.LABELS_PREFIX, label)
}

func formatTimelineKeyLabels(name, key string) string {
	return fmt.Sprintf("%s%s/%s%s/%s", consts.TIMELINE_PREFIX, name, consts.KEYS_PREFIX, key, consts.LABELS_PREFIX)
}

func formatTimelineGlobalTS(name string) string {
	return fmt.Sprintf("%s%s/%s", consts.TIMELINE_PREFIX, name, consts.GLOBAL_TS_SUFFIX)
}

// encodeMember encodes timestamp and value into ZSET member format: "{ts}:{value}"
func encodeMember(tsMicros int64, value string) string {
	return fmt.Sprintf("%d:%s", tsMicros, value)
}

// decodeMember decodes ZSET member format "{ts}:{value}" into timestamp and value
func decodeMember(member string) (int64, string, error) {
	parts := strings.SplitN(member, ":", 2)
	if len(parts) != 2 {
		return 0, "", fmt.Errorf("invalid member format: %s", member)
	}
	ts, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("invalid timestamp in member: %s", member)
	}
	return ts, parts[1], nil
}

// normalizeTimestamp truncates a time.Time to microsecond precision and returns microseconds since epoch.
func normalizeTimestamp(ts time.Time) int64 {
	return ts.Truncate(time.Microsecond).UnixMicro()
}

// Name returns the timeline name.
func (t *redisTimeline) Name() string {
	return t.name
}

// Append adds or updates fields at the specified timestamp.
func (t *redisTimeline) Append(ctx context.Context, key string, ts time.Time, data map[string]string, force bool) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	if key == "" {
		return fmt.Errorf("key cannot be empty")
	}
	if len(data) == 0 {
		return nil
	}

	tsMicros := normalizeTimestamp(ts)
	redisCli := t.cli.getRedisCli()
	keysKey := formatTimelineKeys(t.name)
	fieldsKey := formatTimelineFields(t.name)
	globalTSKey := formatTimelineGlobalTS(t.name)

	// Check for field conflicts if force=false
	if !force {
		pipe := redisCli.Pipeline()
		cmds := make(map[string]*redis.StringSliceCmd)

		for fieldName := range data {
			fieldKey := formatTimelineField(t.name, key, fieldName)
			cmds[fieldName] = pipe.ZRangeByScore(ctx, fieldKey, &redis.ZRangeBy{
				Min: fmt.Sprintf("%d", tsMicros),
				Max: fmt.Sprintf("%d", tsMicros),
			})
		}

		_, _ = pipe.Exec(ctx)

		for fieldName, newValue := range data {
			members, err := cmds[fieldName].Result()
			if err == nil && len(members) > 0 {
				// Found existing member at this timestamp
				_, existingValue, err := decodeMember(members[0])
				if err == nil && existingValue != newValue {
					return fmt.Errorf("field '%s' already exists at %s", fieldName, time.UnixMicro(tsMicros).Format(time.RFC3339Nano))
				}
			}
		}
	}

	// Write all fields. The member encodes the value, so a different value at
	// the same timestamp is a different member: drop whatever sits at this
	// score first so the write replaces it rather than adding a second point.
	pipe := redisCli.TxPipeline()
	tsStr := strconv.FormatInt(tsMicros, 10)

	for fieldName, value := range data {
		fieldKey := formatTimelineField(t.name, key, fieldName)
		member := encodeMember(tsMicros, value)
		pipe.ZRemRangeByScore(ctx, fieldKey, tsStr, tsStr)
		pipe.ZAdd(ctx, fieldKey, redis.Z{Score: float64(tsMicros), Member: member})
		// Maintain timeline-level field set (union of all fields across all keys)
		pipe.SAdd(ctx, fieldsKey, fieldName)
	}

	// Add key to keys set
	pipe.SAdd(ctx, keysKey, key)

	// Update global timestamp index; GT keeps the key's latest time when
	// inserting history out of order.
	pipe.ZAddArgs(ctx, globalTSKey, redis.ZAddArgs{GT: true, Members: []redis.Z{{Score: float64(tsMicros), Member: key}}})

	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("failed to write data: %w", err)
	}

	// Enforce retention policy (best-effort)
	if err := t.enforceRetention(ctx, key); err != nil {
		Logger.Error("retention enforcement failed",
			"key", key,
			"timeline", t.name,
			"error", err)
	}

	return nil
}

// Insert adds or updates fields at the specified timestamp (supports out-of-order writes).
func (t *redisTimeline) Insert(ctx context.Context, key string, ts time.Time, data map[string]string, force bool) error {
	return t.Append(ctx, key, ts, data, force)
}

// maxPipelineCmds bounds how many commands one pipeline round trip carries,
// keeping client and server buffers bounded for very large batches.
const maxPipelineCmds = 4096

// execPerKey queues perKey commands for each of n keys and runs them in as
// few pipelines as maxPipelineCmds allows: one round trip for typical
// batches. It returns, per key, a transport error that failed the key's
// whole pipeline (nil slice when none did); per-command errors are left on
// the commands for the caller to attribute to keys.
func execPerKey(ctx context.Context, rc *redis.Client, n, perKey int, queue func(p redis.Pipeliner, i int)) []error {
	step := n
	if perKey > 0 && perKey*n > maxPipelineCmds {
		step = maxPipelineCmds / perKey
		if step == 0 {
			step = 1
		}
	}
	var keyErrs []error
	for lo := 0; lo < n; lo += step {
		hi := lo + step
		if hi > n {
			hi = n
		}
		pipe := rc.Pipeline()
		for i := lo; i < hi; i++ {
			queue(pipe, i)
		}
		if err := execPipe(ctx, pipe); err != nil {
			if keyErrs == nil {
				keyErrs = make([]error, n)
			}
			for i := lo; i < hi; i++ {
				keyErrs[i] = err
			}
		}
	}
	return keyErrs
}

// execPipe runs pipe and returns an error only when the round trip itself
// failed. go-redis leaves every command's Err() nil when, for example, the
// connection cannot be dialed, so that failure is visible only here. When
// individual commands failed, their errors stay on the commands.
func execPipe(ctx context.Context, pipe redis.Pipeliner) error {
	cmds, err := pipe.Exec(ctx)
	if err == nil || err == redis.Nil {
		return nil
	}
	for _, c := range cmds {
		if cmdErr(c) != nil {
			return nil
		}
	}
	return err
}

// cmdErr returns the command's error, treating redis.Nil (empty) as success.
func cmdErr(cmd redis.Cmder) error {
	if err := cmd.Err(); err != nil && err != redis.Nil {
		return err
	}
	return nil
}

// queryFields returns the fields a query reads: the caller's filter, or
// every field the timeline has seen.
func (t *redisTimeline) queryFields(ctx context.Context, opts model.QueryOptions) ([]string, error) {
	if fields := tlsnap.Fields(opts.Fields); fields != nil {
		return fields, nil
	}
	fields, err := t.cli.getRedisCli().SMembers(ctx, formatTimelineFields(t.name)).Result()
	if err != nil && err != redis.Nil {
		return nil, fmt.Errorf("failed to get timeline fields: %w", err)
	}
	return fields, nil
}

// keyFields checks that key exists and returns the fields to read for it,
// in one round trip when the timeline's field set is needed.
func (t *redisTimeline) keyFields(ctx context.Context, key string, opts model.QueryOptions) ([]string, error) {
	rc := t.cli.getRedisCli()
	pipe := rc.Pipeline()
	existsCmd := pipe.SIsMember(ctx, formatTimelineKeys(t.name), key)
	fields := tlsnap.Fields(opts.Fields)
	var fieldsCmd *redis.StringSliceCmd
	if fields == nil {
		fieldsCmd = pipe.SMembers(ctx, formatTimelineFields(t.name))
	}
	if err := execPipe(ctx, pipe); err != nil {
		return nil, fmt.Errorf("failed to check key: %w", err)
	}
	if err := cmdErr(existsCmd); err != nil {
		return nil, fmt.Errorf("failed to check key: %w", err)
	}
	if !existsCmd.Val() {
		return nil, fmt.Errorf("key '%s' not found in timeline '%s'", key, t.name)
	}
	if fieldsCmd != nil {
		if err := cmdErr(fieldsCmd); err != nil {
			return nil, fmt.Errorf("failed to get timeline fields: %w", err)
		}
		fields = fieldsCmd.Val()
	}
	return fields, nil
}

// pointQuery reads at most one point per (key, field), using query to queue
// the command for a field ZSET, and assembles one state map per key.
func (t *redisTimeline) pointQuery(ctx context.Context, keys []string, opts model.QueryOptions,
	query func(p redis.Pipeliner, fieldKey string) *redis.StringSliceCmd) ([]map[string]*model.FieldTimeValue, error) {

	results := make([]map[string]*model.FieldTimeValue, len(keys))
	fields, err := t.queryFields(ctx, opts)
	if err != nil {
		return nil, err
	}
	nf := len(fields)
	if nf == 0 || len(keys) == 0 {
		return results, nil
	}

	cmds := make([]*redis.StringSliceCmd, len(keys)*nf)
	keyErrs := execPerKey(ctx, t.cli.getRedisCli(), len(keys), nf, func(p redis.Pipeliner, i int) {
		for j, field := range fields {
			cmds[i*nf+j] = query(p, formatTimelineField(t.name, keys[i], field))
		}
	})

	be := model.NewBatchError(len(keys))
	for i, key := range keys {
		if keyErrs != nil && keyErrs[i] != nil {
			be.Add(key, keyErrs[i])
			continue
		}
		var state map[string]*model.FieldTimeValue
		for j, field := range fields {
			cmd := cmds[i*nf+j]
			if err := cmdErr(cmd); err != nil {
				be.Add(key, err)
				state = nil
				break
			}
			members := cmd.Val()
			if len(members) == 0 {
				continue
			}
			ts, value, err := decodeMember(members[0])
			if err != nil {
				continue
			}
			if state == nil {
				state = make(map[string]*model.FieldTimeValue, nf)
			}
			state[field] = &model.FieldTimeValue{Time: time.UnixMicro(ts), Value: value}
		}
		results[i] = state
	}
	return results, be.OrNil()
}

// GetAt returns the complete merged state at or before ts for each key.
// One round trip for all keys (two without a field filter).
func (t *redisTimeline) GetAt(ctx context.Context, keys []string, ts time.Time, opts model.QueryOptions) ([]map[string]*model.FieldTimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	by := &redis.ZRangeBy{Min: "-inf", Max: strconv.FormatInt(normalizeTimestamp(ts), 10), Count: 1}
	return t.pointQuery(ctx, keys, opts, func(p redis.Pipeliner, fieldKey string) *redis.StringSliceCmd {
		return p.ZRevRangeByScore(ctx, fieldKey, by)
	})
}

// GetLatest returns the complete merged state at the most recent timestamp for each key.
// One round trip for all keys (two without a field filter).
func (t *redisTimeline) GetLatest(ctx context.Context, keys []string, opts model.QueryOptions) ([]map[string]*model.FieldTimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	return t.pointQuery(ctx, keys, opts, func(p redis.Pipeliner, fieldKey string) *redis.StringSliceCmd {
		return p.ZRevRange(ctx, fieldKey, 0, 0)
	})
}

// rangeQuery reads, for each key, every field's points in [startMicros, end]
// plus the last point before startMicros, then merges them into snapshots.
// All keys share one pipelined round trip.
func (t *redisTimeline) rangeQuery(ctx context.Context, keys, fields []string, startMicros int64, end string) ([][]*model.TimeValue, *model.BatchError) {
	results := make([][]*model.TimeValue, len(keys))
	be := model.NewBatchError(len(keys))
	nf := len(fields)
	if nf == 0 || len(keys) == 0 {
		return results, be
	}

	inRange := &redis.ZRangeBy{Min: strconv.FormatInt(startMicros, 10), Max: end}
	prior := &redis.ZRangeBy{Min: "-inf", Max: "(" + strconv.FormatInt(startMicros, 10), Count: 1}
	rangeCmds := make([]*redis.StringSliceCmd, len(keys)*nf)
	priorCmds := make([]*redis.StringSliceCmd, len(keys)*nf)
	keyErrs := execPerKey(ctx, t.cli.getRedisCli(), len(keys), 2*nf, func(p redis.Pipeliner, i int) {
		for j, field := range fields {
			fieldKey := formatTimelineField(t.name, keys[i], field)
			rangeCmds[i*nf+j] = p.ZRangeByScore(ctx, fieldKey, inRange)
			priorCmds[i*nf+j] = p.ZRevRangeByScore(ctx, fieldKey, prior)
		}
	})

	series := make([]tlsnap.Series, 0, nf)
	for i, key := range keys {
		if keyErrs != nil && keyErrs[i] != nil {
			be.Add(key, keyErrs[i])
			continue
		}
		series = series[:0]
		failed := false
		for j, field := range fields {
			rc, pc := rangeCmds[i*nf+j], priorCmds[i*nf+j]
			if err := cmdErr(rc); err != nil {
				be.Add(key, err)
				failed = true
				break
			}
			if err := cmdErr(pc); err != nil {
				be.Add(key, err)
				failed = true
				break
			}
			s := tlsnap.Series{Field: field}
			if members := pc.Val(); len(members) > 0 {
				if ts, value, err := decodeMember(members[0]); err == nil {
					s.Prior, s.HasPrior = tlsnap.Point{TS: ts, Value: value}, true
				}
			}
			if members := rc.Val(); len(members) > 0 {
				s.Points = make([]tlsnap.Point, 0, len(members))
				for _, m := range members {
					if ts, value, err := decodeMember(m); err == nil {
						s.Points = append(s.Points, tlsnap.Point{TS: ts, Value: value})
					}
				}
			}
			series = append(series, s)
		}
		if !failed {
			results[i] = tlsnap.Build(series)
		}
	}
	return results, be
}

// GetRange returns all complete states in [start, end] for each key.
// Two commands per (key, field), all keys in one round trip.
func (t *redisTimeline) GetRange(ctx context.Context, keys []string, start, end time.Time, opts model.QueryOptions) ([][]*model.TimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	fields, err := t.queryFields(ctx, opts)
	if err != nil {
		return nil, err
	}
	results, be := t.rangeQuery(ctx, keys, fields, normalizeTimestamp(start), strconv.FormatInt(normalizeTimestamp(end), 10))
	return results, be.OrNil()
}

// Timeline returns field-grouped time series for the key.
func (t *redisTimeline) Timeline(ctx context.Context, key string, opts model.QueryOptions) (map[string][]*model.FieldTimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	if key == "" {
		return nil, fmt.Errorf("key cannot be empty")
	}

	fields, err := t.keyFields(ctx, key, opts)
	if err != nil {
		return nil, err
	}

	pipe := t.cli.getRedisCli().Pipeline()
	cmds := make([]*redis.StringSliceCmd, len(fields))
	for j, field := range fields {
		cmds[j] = pipe.ZRange(ctx, formatTimelineField(t.name, key, field), 0, -1)
	}
	if err := execPipe(ctx, pipe); err != nil {
		return nil, fmt.Errorf("failed to read key '%s': %w", key, err)
	}

	result := make(map[string][]*model.FieldTimeValue)
	for j, cmd := range cmds {
		if err := cmdErr(cmd); err != nil {
			return nil, fmt.Errorf("failed to read field '%s': %w", fields[j], err)
		}
		members := cmd.Val()
		if len(members) == 0 {
			continue
		}
		points := make([]model.FieldTimeValue, 0, len(members))
		series := make([]*model.FieldTimeValue, 0, len(members))
		for _, member := range members {
			ts, value, err := decodeMember(member)
			if err != nil {
				continue
			}
			points = append(points, model.FieldTimeValue{Time: time.UnixMicro(ts), Value: value})
			series = append(series, &points[len(points)-1])
		}
		if len(series) > 0 {
			result[fields[j]] = series
		}
	}
	return result, nil
}

// GetAffectedRange returns all states from insertedAt (inclusive) to end of timeline.
func (t *redisTimeline) GetAffectedRange(ctx context.Context, key string, insertedAt time.Time, opts model.QueryOptions) ([]*model.TimeValue, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	if key == "" {
		return nil, fmt.Errorf("key cannot be empty")
	}

	fields, err := t.keyFields(ctx, key, opts)
	if err != nil {
		return nil, err
	}
	results, be := t.rangeQuery(ctx, []string{key}, fields, normalizeTimestamp(insertedAt), "+inf")
	if err := be.KeyErrors[key]; err != nil {
		return nil, fmt.Errorf("failed to read key '%s': %w", key, err)
	}
	return results[0], nil
}

// Keys returns all logical keys, optionally filtered by labels and update time.
func (t *redisTimeline) Keys(ctx context.Context, opt model.FilterOptions) ([]string, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	redisCli := t.cli.getRedisCli()
	keysKey := formatTimelineKeys(t.name)
	labelFilters := opt.LabelFilter

	// Start with all keys or label-filtered keys
	var result []string
	var err error

	if len(labelFilters) == 0 {
		result, err = redisCli.SMembers(ctx, keysKey).Result()
		if err != nil {
			return nil, fmt.Errorf("failed to get keys: %w", err)
		}
	} else {
		// Pipeline SMEMBERS for every label across all filter steps.
		pipe := redisCli.Pipeline()
		cmds := map[string]*redis.StringSliceCmd{}
		for _, step := range labelFilters {
			for _, label := range step {
				labelKey := formatTimelineLabel(t.name, label)
				if _, exists := cmds[labelKey]; !exists {
					cmds[labelKey] = pipe.SMembers(ctx, labelKey)
				}
			}
		}
		if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
			return nil, fmt.Errorf("failed to get label members: %w", err)
		}

		// Build filterStepsNew: each step is a slice of key-sets (one per label).
		filterStepsNew := make([][]map[string]bool, 0, len(labelFilters))
		for _, step := range labelFilters {
			keysets := make([]map[string]bool, 0, len(step))
			for _, label := range step {
				labelKey := formatTimelineLabel(t.name, label)
				members, err := cmds[labelKey].Result()
				if err != nil && err != redis.Nil {
					return nil, fmt.Errorf("failed to get members for label %s: %w", label, err)
				}
				keysets = append(keysets, arrToMap(members))
			}
			filterStepsNew = append(filterStepsNew, keysets)
		}

		// Step 0: union of all label sets.
		base := map[string]bool{}
		for i, keysets := range filterStepsNew {
			collection := map[string]bool{}
			if len(keysets) == 0 {
				// Empty step — get all keys.
				all, err := redisCli.SMembers(ctx, keysKey).Result()
				if err != nil {
					return nil, fmt.Errorf("failed to get all keys: %w", err)
				}
				collection = arrToMap(all)
			} else {
				for j, keyset := range keysets {
					if j == 0 {
						collection = keyset
					} else {
						collection = union(collection, keyset)
					}
				}
			}
			if i == 0 {
				base = collection
			} else {
				base = intersect(base, collection)
			}
		}

		result = make([]string, 0, len(base))
		for key := range base {
			result = append(result, key)
		}
	}

	// Apply time filter if specified
	if opt.AfterTs != nil {
		afterMicros := normalizeTimestamp(*opt.AfterTs)
		globalTSKey := formatTimelineGlobalTS(t.name)

		// Query keys with timestamp > afterMicros
		updatedKeys, err := redisCli.ZRangeByScore(ctx, globalTSKey, &redis.ZRangeBy{
			Min: fmt.Sprintf("(%d", afterMicros), // Exclusive
			Max: "+inf",
		}).Result()
		if err != nil && err != redis.Nil {
			return nil, fmt.Errorf("failed to query updated keys: %w", err)
		}

		// Intersect with current result
		updatedSet := arrToMap(updatedKeys)
		filtered := []string{}
		for _, key := range result {
			if updatedSet[key] {
				filtered = append(filtered, key)
			}
		}
		result = filtered
	}

	return result, nil
}

// AddKeyLabels associates labels with a logical key.
func (t *redisTimeline) AddKeyLabels(ctx context.Context, key string, labels []string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	redisCli := t.cli.getRedisCli()
	pipe := redisCli.Pipeline()
	labelsKey := formatTimelineLabels(t.name)
	keyLabelsKey := formatTimelineKeyLabels(t.name, key)

	for _, label := range labels {
		if label == "" {
			continue
		}
		labelKey := formatTimelineLabel(t.name, label)
		pipe.SAdd(ctx, labelsKey, label)
		pipe.SAdd(ctx, labelKey, key)
		pipe.SAdd(ctx, keyLabelsKey, label)
	}

	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return fmt.Errorf("failed to add key labels: %w", err)
	}
	return nil
}

// RemoveKeyLabels removes labels from a logical key.
func (t *redisTimeline) RemoveKeyLabels(ctx context.Context, key string, labels []string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	redisCli := t.cli.getRedisCli()
	pipe := redisCli.Pipeline()
	keyLabelsKey := formatTimelineKeyLabels(t.name, key)

	for _, label := range labels {
		if label == "" {
			continue
		}
		labelKey := formatTimelineLabel(t.name, label)
		pipe.SRem(ctx, labelKey, key)
		pipe.SRem(ctx, keyLabelsKey, label)
	}

	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return fmt.Errorf("failed to remove key labels: %w", err)
	}
	return nil
}

// KeyLabels returns the label set for a logical key.
func (t *redisTimeline) KeyLabels(ctx context.Context, key string) (model.LabelSet, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	redisCli := t.cli.getRedisCli()
	keyLabelsKey := formatTimelineKeyLabels(t.name, key)

	members, err := redisCli.SMembers(ctx, keyLabelsKey).Result()
	if err != nil && err != redis.Nil {
		return nil, fmt.Errorf("failed to get key labels: %w", err)
	}

	ls := model.LabelSet{}
	for _, label := range members {
		ls[label] = true
	}
	return ls, nil
}

// Remove removes the specified keys from the timeline, cleaning up label indexes and field data.
func (t *redisTimeline) Remove(ctx context.Context, keys []string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	redisCli := t.cli.getRedisCli()
	keysKey := formatTimelineKeys(t.name)
	globalTSKey := formatTimelineGlobalTS(t.name)

	for _, key := range keys {
		// Read forward label index to clean up inverted index.
		keyLabelsKey := formatTimelineKeyLabels(t.name, key)
		labels, err := redisCli.SMembers(ctx, keyLabelsKey).Result()
		if err != nil && err != redis.Nil {
			return fmt.Errorf("failed to read labels for key %s: %w", key, err)
		}

		// Find all field keys for this key
		pattern := formatTimelineField(t.name, key, "*")
		var fieldKeys []string
		iter := redisCli.Scan(ctx, 0, pattern, 0).Iterator()
		for iter.Next(ctx) {
			fieldKeys = append(fieldKeys, iter.Val())
		}
		if err := iter.Err(); err != nil {
			return fmt.Errorf("failed to scan field keys: %w", err)
		}

		pipe := redisCli.Pipeline()

		// Remove key from each inverted label set.
		for _, label := range labels {
			pipe.SRem(ctx, formatTimelineLabel(t.name, label), key)
		}

		// Delete the forward label index for this key.
		pipe.Del(ctx, keyLabelsKey)

		// Remove from keys set.
		pipe.SRem(ctx, keysKey, key)

		// Remove from global timestamp index.
		pipe.ZRem(ctx, globalTSKey, key)

		// Delete all field ZSETs
		for _, fieldKey := range fieldKeys {
			pipe.Del(ctx, fieldKey)
		}

		if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
			return fmt.Errorf("failed to remove key %s: %w", key, err)
		}
	}

	return nil
}

// Clear removes all data from the timeline using prefix-based scanning.
func (t *redisTimeline) Clear(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	redisCli := t.cli.getRedisCli()
	pattern := fmt.Sprintf("%s%s/*", consts.TIMELINE_PREFIX, t.name)

	return scanAndDeleteByPrefix(ctx, redisCli, pattern)
}

// Delete removes the timeline instance from the client.
func (t *redisTimeline) Delete(ctx context.Context) error {
	if err := t.Clear(ctx); err != nil {
		return err
	}
	return t.cli.RemoveTimeline(t.name)
}

// WithOptions sets the configuration options for the timeline and returns self for method chaining.
func (t *redisTimeline) WithOptions(opts model.TimelineOptions) model.CacheTimeline {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.retention = opts.Retention
	return t
}

// GetOptions returns the timeline's configuration options.
func (t *redisTimeline) GetOptions() model.TimelineOptions {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return model.TimelineOptions{Retention: t.retention}
}

// enforceRetention removes old time points from each field's ZSET based on retention policy.
func (t *redisTimeline) enforceRetention(ctx context.Context, key string) error {
	t.mu.RLock()
	policy := t.retention
	t.mu.RUnlock()

	if policy.MaxCount == 0 && policy.MaxDuration == 0 {
		return nil
	}

	redisCli := t.cli.getRedisCli()
	fieldsKey := formatTimelineFields(t.name)

	// Get all known fields for this timeline
	fieldNames, err := redisCli.SMembers(ctx, fieldsKey).Result()
	if err != nil && err != redis.Nil {
		return fmt.Errorf("failed to get timeline fields: %w", err)
	}

	// For each field, apply retention
	for _, fieldName := range fieldNames {
		fieldKey := formatTimelineField(t.name, key, fieldName)
		count, err := redisCli.ZCard(ctx, fieldKey).Result()
		if err != nil || count == 0 {
			continue
		}

		var countBoundary int64
		var durationBoundary int64

		// Calculate count boundary
		if policy.MaxCount > 0 && int(count) > policy.MaxCount {
			countBoundary = count - int64(policy.MaxCount)
		}

		// Calculate duration boundary
		if policy.MaxDuration > 0 {
			// Get the most recent timestamp
			members, err := redisCli.ZRevRange(ctx, fieldKey, 0, 0).Result()
			if err == nil && len(members) > 0 {
				mostRecentTs, _, err := decodeMember(members[0])
				if err == nil {
					cutoffTs := mostRecentTs - policy.MaxDuration.Microseconds()

					// Count how many elements are below cutoff
					countBelow, err := redisCli.ZCount(ctx, fieldKey, "-inf", fmt.Sprintf("(%d", cutoffTs)).Result()
					if err == nil {
						durationBoundary = countBelow
					}
				}
			}
		}

		// Determine removal boundary based on strategy
		var removeCount int64
		if policy.MaxCount == 0 {
			removeCount = durationBoundary
		} else if policy.MaxDuration == 0 {
			removeCount = countBoundary
		} else {
			if policy.Strategy == model.RetentionMax {
				// Keep more data: remove less
				if countBoundary < durationBoundary {
					removeCount = countBoundary
				} else {
					removeCount = durationBoundary
				}
			} else {
				// RetentionMin: Keep less data: remove more
				if countBoundary > durationBoundary {
					removeCount = countBoundary
				} else {
					removeCount = durationBoundary
				}
			}
		}

		// Remove old elements from the ZSET
		if removeCount > 0 {
			_, err := redisCli.ZPopMin(ctx, fieldKey, removeCount).Result()
			if err != nil {
				return fmt.Errorf("failed to remove old elements: %w", err)
			}
		}
	}

	return nil
}
