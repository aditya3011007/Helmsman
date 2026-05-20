-- decr_parents.lua — atomic per-run pending-parent counter decrement.
--
-- Called by Dispatcher.OnNodeSuccess after a parent node completes
-- successfully. For each child node id in ARGV, decrements its counter
-- in the run's pending HASH and returns the subset whose counter is now
-- ≤ 0 (those children are ready to dispatch).
--
-- KEYS[1] : the pending HASH key (e.g. helmsman:run:<run_id>:pending)
-- ARGV    : one or more child node IDs to decrement.
-- Returns : list of child IDs whose counter is now ≤ 0.
--
-- The script is atomic relative to other Redis commands by Redis-Lua
-- contract. Two workers completing two parents of the same child
-- concurrently CANNOT both observe their decrement as "the last one"
-- — exactly one will see counter == 0 and return the child as ready.
--
-- Idempotency on re-delivery: if a parent's success message is
-- re-delivered (worker crashed between persist + ack), the child's
-- counter decrements twice. Going below 0 still triggers ready, so
-- the child job is enqueued a second time — but the worker's
-- node_runs-terminal-status idempotency check (S05-05) acks the
-- duplicate as a no-op. See ADR-015 for the trade-off rationale.
--
-- After returning a child as ready, the field is HDEL'd so subsequent
-- (erroneous) decrements don't accumulate negative counters that
-- could confuse downstream tooling.

local key = KEYS[1]
local ready = {}
for i = 1, #ARGV do
    local child = ARGV[i]
    local n = redis.call('HINCRBY', key, child, -1)
    if n <= 0 then
        table.insert(ready, child)
        redis.call('HDEL', key, child)
    end
end
return ready
