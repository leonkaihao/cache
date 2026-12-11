package redis

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leonkaihao/cache/v3/internal/tlsnap"
	"github.com/leonkaihao/cache/v3/pkg/consts"
	"github.com/leonkaihao/cache/v3/pkg/model"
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
	return consts.TIMELINE_PREFIX + name + "/" + consts.KEYS_PREFIX
}

func formatTimelineFields(name string) string {
	return consts.TIMELINE_PREFIX + name + "/" + consts.FIELDS_PREFIX
}

func formatTimelineField(name, key, field string) string {
	return consts.TIMELINE_PREFIX + name + "/" + consts.KEYS_PREFIX + key + "/" + consts.FIELDS_PREFIX + field
}

func formatTimelineLabels(name string) string {
	return consts.TIMELINE_PREFIX + name + "/" + consts.LABELS_PREFIX
}

func formatTimelineLabel(name, label string) string {
	return consts.TIMELINE_PREFIX + name + "/" + consts.LABELS_PREFIX + label
}

func formatTimelineKeyLabels(name, key string) string {
	return consts.TIMELINE_PREFIX + name + "/" + consts.KEYS_PREFIX + key + "/" + consts.LABELS_PREFIX
}

func formatTimelineGlobalTS(name string) string {
	return consts.TIMELINE_PREFIX + name + "/" + consts.GLOBAL_TS_SUFFIX
}

// encodeMember encodes timestamp and value into ZSET member format: "{ts}:{value}".
// appendScript builds the same format in Lua.
func encodeMember(tsMicros int64, value string) string {
	return strconv.FormatInt(tsMicros, 10) + ":" + value
}

// decodeMember decodes ZSET member format "{ts}:{value}" into timestamp and value.
func decodeMember(member string) (int64, string, error) {
	sep := strings.IndexByte(member, ':')
	if sep < 0 {
		return 0, "", fmt.Errorf("invalid member format: %s", member)
	}
	ts, err := strconv.ParseInt(member[:sep], 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("invalid timestamp in member: %s", member)
	}
	return ts, member[sep+1:], nil
}

// normalizeTimestamp truncates a time.Time to microsecond precision and returns microseconds since epoch.
func normalizeTimestamp(ts time.Time) int64 {
	return ts.Truncate(time.Microsecond).UnixMicro()
}

// Name returns the timeline name.
func (t *redisTimeline) Name() string {
	return t.name
}

// appendScript writes one Append atomically: conflict check over every
// field before any write, the writes themselves (replacing any value at the
// same timestamp), the field/key/global-timestamp indexes, and retention for
// the written fields. One round trip, and no window between check and write
// for concurrent writers. Returns 0, or the name of a conflicting field.
var appendScript = redis.NewScript(`
-- KEYS[1] keys set, KEYS[2] fields set, KEYS[3] global ts zset, KEYS[3+i] field i zset
-- ARGV[1] key, ARGV[2] ts (integer micros), ARGV[3] force (1/0),
-- ARGV[4] max count, ARGV[5] max duration micros, ARGV[6] strategy min (1/0),
-- ARGV[5+2i] field i name, ARGV[6+2i] field i value
local ts = ARGV[2]
local n = #KEYS - 3

if ARGV[3] ~= '1' then
  for i = 1, n do
    local existing = redis.call('ZRANGEBYSCORE', KEYS[3 + i], ts, ts, 'LIMIT', 0, 1)
    if #existing > 0 then
      local m = existing[1]
      local sep = string.find(m, ':', 1, true)
      if sep == nil or string.sub(m, sep + 1) ~= ARGV[6 + 2 * i] then
        return ARGV[5 + 2 * i]
      end
    end
  end
end

local maxCount = tonumber(ARGV[4])
local maxDur = tonumber(ARGV[5])
local strategyMin = ARGV[6] == '1'

for i = 1, n do
  local fk = KEYS[3 + i]
  redis.call('ZREMRANGEBYSCORE', fk, ts, ts)
  redis.call('ZADD', fk, ts, ts .. ':' .. ARGV[6 + 2 * i])
  redis.call('SADD', KEYS[2], ARGV[5 + 2 * i])
  if maxCount > 0 or maxDur > 0 then
    local byCount = 0
    if maxCount > 0 then
      local count = redis.call('ZCARD', fk)
      if count > maxCount then byCount = count - maxCount end
    end
    local byDur = 0
    if maxDur > 0 then
      local latest = redis.call('ZREVRANGE', fk, 0, 0, 'WITHSCORES')
      local cutoff = tonumber(latest[2]) - maxDur
      byDur = redis.call('ZCOUNT', fk, '-inf', '(' .. string.format('%.0f', cutoff))
    end
    local remove
    if maxCount == 0 then
      remove = byDur
    elseif maxDur == 0 then
      remove = byCount
    elseif strategyMin then
      remove = math.max(byCount, byDur)
    else
      remove = math.min(byCount, byDur)
    end
    if remove > 0 then
      redis.call('ZREMRANGEBYRANK', fk, 0, remove - 1)
    end
  end
end

redis.call('SADD', KEYS[1], ARGV[1])
redis.call('ZADD', KEYS[3], 'GT', ts, ARGV[1])
return 0
`)

// Append adds or updates fields at the specified timestamp.
func (t *redisTimeline) Append(ctx context.Context, key string, ts time.Time, data map[string]string, force bool) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	if err := model.ValidateTimelineKey(key); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}

	tsMicros := normalizeTimestamp(ts)
	t.mu.RLock()
	policy := t.retention
	t.mu.RUnlock()

	keys := make([]string, 3, 3+len(data))
	keys[0] = formatTimelineKeys(t.name)
	keys[1] = formatTimelineFields(t.name)
	keys[2] = formatTimelineGlobalTS(t.name)
	args := make([]interface{}, 6, 6+2*len(data))
	args[0] = key
	args[1] = strconv.FormatInt(tsMicros, 10)
	args[2] = boolArg(force)
	args[3] = policy.MaxCount
	args[4] = policy.MaxDuration.Microseconds()
	args[5] = boolArg(policy.Strategy == model.RetentionMin)
	for field, value := range data {
		keys = append(keys, formatTimelineField(t.name, key, field))
		args = append(args, field, value)
	}

	res, err := appendScript.Run(ctx, t.cli.getRedisCli(), keys, args...).Result()
	if err != nil {
		return fmt.Errorf("failed to write data: %w", err)
	}
	if field, conflict := res.(string); conflict {
		return fmt.Errorf("field '%s' already exists at %s", field, time.UnixMicro(tsMicros).Format(time.RFC3339Nano))
	}
	return nil
}

func boolArg(b bool) string {
	if b {
		return "1"
	}
	return "0"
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

// invalidKeys validates every key of a batch read and records failures in
// be. It returns the per-key errors, or nil when every key is valid; invalid
// keys must not be sent to Redis, where they could address another key.
func invalidKeys(keys []string, be *model.BatchError) []error {
	var errs []error
	for i, key := range keys {
		if err := model.ValidateTimelineKey(key); err != nil {
			if errs == nil {
				errs = make([]error, len(keys))
			}
			errs[i] = err
			be.Add(key, err)
		}
	}
	return errs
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
	be := model.NewBatchError(len(keys))
	invalid := invalidKeys(keys, be)
	nf := len(fields)
	if nf == 0 || len(keys) == 0 {
		return results, be.OrNil()
	}

	cmds := make([]*redis.StringSliceCmd, len(keys)*nf)
	keyErrs := execPerKey(ctx, t.cli.getRedisCli(), len(keys), nf, func(p redis.Pipeliner, i int) {
		if invalid != nil && invalid[i] != nil {
			return
		}
		for j, field := range fields {
			cmds[i*nf+j] = query(p, formatTimelineField(t.name, keys[i], field))
		}
	})

	for i, key := range keys {
		if invalid != nil && invalid[i] != nil {
			continue
		}
		if keyErrs != nil && keyErrs[i] != nil {
			be.Add(key, keyErrs[i])
			continue
		}
		var state map[string]*model.FieldTimeValue
		var vals []model.FieldTimeValue // one backing array for the key's values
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
				vals = make([]model.FieldTimeValue, 0, nf)
			}
			vals = append(vals, model.FieldTimeValue{Time: time.UnixMicro(ts), Value: value})
			state[field] = &vals[len(vals)-1]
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
	invalid := invalidKeys(keys, be)
	nf := len(fields)
	if nf == 0 || len(keys) == 0 {
		return results, be
	}

	inRange := &redis.ZRangeBy{Min: strconv.FormatInt(startMicros, 10), Max: end}
	prior := &redis.ZRangeBy{Min: "-inf", Max: "(" + strconv.FormatInt(startMicros, 10), Count: 1}
	rangeCmds := make([]*redis.StringSliceCmd, len(keys)*nf)
	priorCmds := make([]*redis.StringSliceCmd, len(keys)*nf)
	keyErrs := execPerKey(ctx, t.cli.getRedisCli(), len(keys), 2*nf, func(p redis.Pipeliner, i int) {
		if invalid != nil && invalid[i] != nil {
			return
		}
		for j, field := range fields {
			fieldKey := formatTimelineField(t.name, keys[i], field)
			rangeCmds[i*nf+j] = p.ZRangeByScore(ctx, fieldKey, inRange)
			priorCmds[i*nf+j] = p.ZRevRangeByScore(ctx, fieldKey, prior)
		}
	})

	series := make([]tlsnap.Series, 0, nf)
	for i, key := range keys {
		if invalid != nil && invalid[i] != nil {
			continue
		}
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

	if err := model.ValidateTimelineKey(key); err != nil {
		return nil, err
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

	if err := model.ValidateTimelineKey(key); err != nil {
		return nil, err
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

	if err := model.ValidateTimelineKey(key); err != nil {
		return err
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

	if err := model.ValidateTimelineKey(key); err != nil {
		return err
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

	if err := model.ValidateTimelineKey(key); err != nil {
		return nil, err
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

// Remove removes the specified keys from the timeline, cleaning up label
// indexes and field data. Two round trips for any number of keys: one reads
// the timeline's field set and the keys' labels, one deletes. Field ZSET
// names are derived from the field set, so no keyspace SCAN is needed and
// key names are never interpreted as glob patterns.
func (t *redisTimeline) Remove(ctx context.Context, keys []string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if len(keys) == 0 {
		return nil
	}
	// Validate every key before touching anything: an invalid key could
	// address another key's field ZSETs.
	for _, key := range keys {
		if err := model.ValidateTimelineKey(key); err != nil {
			return err
		}
	}

	rc := t.cli.getRedisCli()
	keysKey := formatTimelineKeys(t.name)
	globalTSKey := formatTimelineGlobalTS(t.name)

	pipe := rc.Pipeline()
	fieldsCmd := pipe.SMembers(ctx, formatTimelineFields(t.name))
	labelCmds := make([]*redis.StringSliceCmd, len(keys))
	for i, key := range keys {
		labelCmds[i] = pipe.SMembers(ctx, formatTimelineKeyLabels(t.name, key))
	}
	if err := execPipe(ctx, pipe); err != nil {
		return fmt.Errorf("failed to read keys to remove: %w", err)
	}
	if err := cmdErr(fieldsCmd); err != nil {
		return fmt.Errorf("failed to get timeline fields: %w", err)
	}
	maxLabels := 0
	for i, cmd := range labelCmds {
		if err := cmdErr(cmd); err != nil {
			return fmt.Errorf("failed to read labels for key %s: %w", keys[i], err)
		}
		if n := len(cmd.Val()); n > maxLabels {
			maxLabels = n
		}
	}
	fields := fieldsCmd.Val()

	cmds := make([][]redis.Cmder, len(keys))
	keyErrs := execPerKey(ctx, rc, len(keys), 3+maxLabels, func(p redis.Pipeliner, i int) {
		key := keys[i]
		for _, label := range labelCmds[i].Val() {
			cmds[i] = append(cmds[i], p.SRem(ctx, formatTimelineLabel(t.name, label), key))
		}
		dead := make([]string, 0, 1+len(fields))
		dead = append(dead, formatTimelineKeyLabels(t.name, key))
		for _, field := range fields {
			dead = append(dead, formatTimelineField(t.name, key, field))
		}
		cmds[i] = append(cmds[i],
			p.Unlink(ctx, dead...),
			p.SRem(ctx, keysKey, key),
			p.ZRem(ctx, globalTSKey, key))
	})
	for i, key := range keys {
		if keyErrs != nil && keyErrs[i] != nil {
			return fmt.Errorf("failed to remove key %s: %w", key, keyErrs[i])
		}
		for _, cmd := range cmds[i] {
			if err := cmdErr(cmd); err != nil {
				return fmt.Errorf("failed to remove key %s: %w", key, err)
			}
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
