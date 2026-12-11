package redis

import (
	"context"
	"strconv"

	"github.com/redis/go-redis/v9"
)

// labelFilterScript evaluates a label filter inside Redis, so one round trip
// returns only the matching keys instead of every label set's members.
//
// KEYS[1]  set of all keys (stands for an empty filter step)
// KEYS[2]  ZSET of key -> last update time (only read when ARGV[1] ~= ”)
// KEYS[3:] label sets, step by step
// ARGV[1]  exclusive minimum update time, or ” for no time filter
// ARGV[2]  number of steps; ARGV[3:] number of labels in each step
//
// A key matches when, for every step, it is in at least one of the step's
// label sets (OR within a step, AND across steps). The step with the fewest
// members (by SCARD, O(1)) supplies the candidates. Each other step is
// checked per candidate with SISMEMBER when it is much larger than the
// candidates, and otherwise loaded once into a Lua table, which is cheaper
// than many SISMEMBER calls.
var labelFilterScript = redis.NewScript(`
local nsteps = tonumber(ARGV[2])
local steps = {}
local cards = {}
local k = 3
local best, bestCard
for i = 1, nsteps do
  local n = tonumber(ARGV[2 + i])
  local sets = {}
  if n == 0 then
    sets[1] = KEYS[1]
  else
    for j = 1, n do
      sets[j] = KEYS[k]
      k = k + 1
    end
  end
  local card = 0
  for _, s in ipairs(sets) do
    card = card + redis.call('SCARD', s)
  end
  steps[i] = sets
  cards[i] = card
  if best == nil or card < bestCard then
    best, bestCard = i, card
  end
end

local candidates
if #steps[best] == 1 then
  candidates = redis.call('SMEMBERS', steps[best][1])
else
  candidates = {}
  local seen = {}
  for _, s in ipairs(steps[best]) do
    for _, m in ipairs(redis.call('SMEMBERS', s)) do
      if not seen[m] then
        seen[m] = true
        candidates[#candidates + 1] = m
      end
    end
  end
end

-- loaded[i] is a member set for steps cheap enough to load whole.
local loaded = {}
for i = 1, nsteps do
  if i ~= best and cards[i] <= 2 * #candidates * #steps[i] then
    local set = {}
    for _, s in ipairs(steps[i]) do
      for _, m in ipairs(redis.call('SMEMBERS', s)) do
        set[m] = true
      end
    end
    loaded[i] = set
  end
end

local after = ARGV[1]
local afterNum = tonumber(after)
local out = {}
for _, m in ipairs(candidates) do
  local ok = true
  for i = 1, nsteps do
    if i ~= best then
      local hit = false
      if loaded[i] then
        hit = loaded[i][m] == true
      else
        for _, s in ipairs(steps[i]) do
          if redis.call('SISMEMBER', s, m) == 1 then
            hit = true
            break
          end
        end
      end
      if not hit then
        ok = false
        break
      end
    end
  end
  if ok and after ~= '' then
    local score = redis.call('ZSCORE', KEYS[2], m)
    ok = score and tonumber(score) > afterNum
  end
  if ok then
    out[#out + 1] = m
  end
end
return out
`)

// labelFilterClient is the part of the Redis client filterKeysByLabels uses.
type labelFilterClient interface {
	redis.Scripter
	SMembers(ctx context.Context, key string) *redis.StringSliceCmd
	SUnion(ctx context.Context, keys ...string) *redis.StringSliceCmd
}

// filterKeysByLabels returns the keys matching steps (OR within a step, AND
// across steps; an empty step matches every key in allKeys), evaluated in
// Redis. labelKey maps a label to its set's Redis key. When after is non-nil,
// only keys whose score in tsKey is greater than *after are returned.
// steps must not be empty.
func filterKeysByLabels(ctx context.Context, rc labelFilterClient, allKeys, tsKey string,
	labelKey func(string) string, steps [][]string, after *int64) ([]string, error) {
	// One step without a time filter is a plain union: no script needed.
	if len(steps) == 1 && after == nil {
		var res []string
		var err error
		switch len(steps[0]) {
		case 0:
			res, err = rc.SMembers(ctx, allKeys).Result()
		case 1:
			// Faster than SUNION, which builds a temporary set.
			res, err = rc.SMembers(ctx, labelKey(steps[0][0])).Result()
		default:
			sets := make([]string, len(steps[0]))
			for i, label := range steps[0] {
				sets[i] = labelKey(label)
			}
			res, err = rc.SUnion(ctx, sets...).Result()
		}
		if err != nil && err != redis.Nil {
			return nil, err
		}
		if res == nil {
			res = []string{}
		}
		return res, nil
	}

	if tsKey == "" {
		tsKey = allKeys // not read without a time filter
	}
	keys := []string{allKeys, tsKey}
	argv := make([]interface{}, 0, len(steps)+2)
	if after != nil {
		argv = append(argv, strconv.FormatInt(*after, 10))
	} else {
		argv = append(argv, "")
	}
	argv = append(argv, len(steps))
	for _, step := range steps {
		argv = append(argv, len(step))
		for _, label := range step {
			keys = append(keys, labelKey(label))
		}
	}
	res, err := labelFilterScript.Run(ctx, rc, keys, argv...).StringSlice()
	if err != nil && err != redis.Nil {
		return nil, err
	}
	if res == nil {
		res = []string{}
	}
	return res, nil
}
