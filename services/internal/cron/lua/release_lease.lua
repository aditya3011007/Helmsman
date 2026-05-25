-- Sprint 7 / S07-03 — cron-leader lease release CAS.
--
-- DELs the lease ONLY if the current holder is still this instance.
-- Prevents the "we lost the lease then tried to clean up" race from
-- accidentally evicting a different leader's freshly-acquired
-- lease.
--
-- KEYS[1] = lease key
-- ARGV[1] = this instance's uuid
--
-- Returns 1 when we deleted our own lease, 0 when the key didn't
-- exist or belonged to someone else (both are no-op outcomes from
-- the caller's perspective).
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
