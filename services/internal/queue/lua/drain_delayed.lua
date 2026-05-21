-- Atomically drain due entries from the delayed-job ZSET into the
-- main jobs stream. Run by Scheduler.Tick.
--
-- KEYS[1] : delayed-jobs ZSET (helmsman:jobs:delayed)
-- KEYS[2] : main jobs stream  (helmsman:jobs)
--
-- ARGV[1] : max score (Unix milliseconds; messages with score <= max
--           are due now)
-- ARGV[2] : batch limit (max members to drain in one tick)
--
-- Returns : the number of members actually XADD'd into the main stream
--           this call. Caller may see this < ARGV[2] either because no
--           more entries are due, or because a concurrent scheduler
--           already drained them. Both are normal.
--
-- Concurrency: redis runs Lua scripts atomically per-key. If two
-- workers each run this script in the same tick, both call
-- ZRANGEBYSCORE and may see the same members — but the ZREM-then-XADD
-- pair serialises them. The losing scheduler sees ZREM == 0 for any
-- member the winner already removed, so it doesn't XADD a duplicate.

local key    = KEYS[1]
local stream = KEYS[2]
local maxScore = tonumber(ARGV[1])
local limit    = tonumber(ARGV[2])

if limit == nil or limit < 1 then
  limit = 64
end

local members = redis.call('ZRANGEBYSCORE', key, '-inf', maxScore, 'LIMIT', 0, limit)
local moved = 0
for _, m in ipairs(members) do
  if redis.call('ZREM', key, m) == 1 then
    redis.call('XADD', stream, '*', 'job', m)
    moved = moved + 1
  end
end
return moved
