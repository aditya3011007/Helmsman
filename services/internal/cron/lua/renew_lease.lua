-- Sprint 7 / S07-03 — cron-leader lease renewal CAS.
--
-- Renews the lease ONLY if the current holder is still this instance.
-- A different value (the lease was lost + reacquired by a peer)
-- means we've been demoted; the script returns 0 so the caller
-- enters candidate state.
--
-- KEYS[1]   = lease key (e.g. helmsman:cron:leader)
-- ARGV[1]   = this instance's uuid (matches the value SET at acquire time)
-- ARGV[2]   = new TTL in milliseconds
--
-- Returns 1 when the lease was renewed (we still own it), 0 when
-- another instance now holds it.
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 0
