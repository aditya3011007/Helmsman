// Package cron implements the Sprint-7 cron scheduler (S07-03):
// a Redis-leased leader-elected scheduler that fires cron-driven
// workflow runs with SQL-CAS-on-`next_fire_at` correctness
// (ADR-021 catch-up policy + ADR-022 leader election).
//
// The package exposes two coordinating types:
//   - Elector: competes for the leader lease, emits promote/demote
//     signals on a channel. Stateless across promotions — every
//     promotion is a fresh leadership term.
//   - Scheduler: owns the per-schedule goroutines + the SQL CAS on
//     next_fire_at. Started on a Promotion(true), Stopped on
//     Promotion(false).
//
// The engine `serve` subcommand wires them together. Workers don't
// import this package — only the engine does.
package cron

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// Defaults for Elector. See ADR-022 for the rationale.
const (
	DefaultLeaseTTL          = 10 * time.Second
	DefaultRenewInterval     = 3 * time.Second
	DefaultCandidateInterval = 2 * time.Second

	// LeaderKey is the well-known Redis key the leader's instance id
	// is SET at. Stable string — referenced from RUNBOOK ("how to
	// inspect / force-handover the cron lease").
	LeaderKey = "helmsman:cron:leader"

	// Env-var names so callers + docs reference one location.
	EnvCronEnabled  = "ENGINE_CRON_ENABLED"
	EnvLeaseTTLMs   = "ENGINE_CRON_LEASE_TTL_MS"
	EnvRenewMs      = "ENGINE_CRON_RENEW_MS"
	EnvCandidateMs  = "ENGINE_CRON_CANDIDATE_MS"
)

//go:embed lua/renew_lease.lua
var renewLeaseScript string

//go:embed lua/release_lease.lua
var releaseLeaseScript string

// ElectorOpts configures an Elector. Zero-valued fields fall back to
// package defaults.
type ElectorOpts struct {
	// LeaseTTL is the lease duration in Redis. Set on every acquire
	// and refreshed by RenewInterval. ADR-022 default = 10s.
	LeaseTTL time.Duration
	// RenewInterval is how often a leader refreshes its lease. Must
	// be < LeaseTTL with enough margin for 2-3 retries before
	// expiry. ADR-022 default = 3s (3 attempts in a 10s window).
	RenewInterval time.Duration
	// CandidateInterval is how often a non-leader attempts to
	// acquire. ADR-022 default = 2s.
	CandidateInterval time.Duration
	// InstanceID overrides the auto-generated random per-process id.
	// Tests use this to make assertions deterministic; production
	// leaves it zero-valued and lets the constructor generate.
	InstanceID string
}

// Elector competes for the cron-leader lease + emits leadership
// transitions. One Elector per engine `serve` process; safe to
// have arbitrarily many across the fleet (Redis serialises the
// SET ... NX).
//
// The Promotions channel emits a single bool per transition: true
// when this Elector just became leader (caller should Start the
// Scheduler), false when it just lost leadership (caller should
// Stop the Scheduler). The channel never closes until Run's ctx
// is cancelled; consumers MUST drain it (a buffered channel of
// length 1 with overflow-collapse is the contract — see
// emitPromotion below).
type Elector struct {
	rdb           *redis.Client
	logger        *slog.Logger
	opts          ElectorOpts
	renewScript   *redis.Script
	releaseScript *redis.Script

	// instanceID is the value we SET at the lease key. Random per
	// constructor invocation (or test-supplied via opts.InstanceID).
	instanceID string

	// isLeader is set atomically as transitions happen so /health
	// can poll it without holding a goroutine-local mutex.
	isLeader atomic.Bool

	// promotions carries one transition at a time. Length 1 so a
	// slow consumer doesn't block Run's loop; if a second
	// transition arrives before the first is read, the older one is
	// dropped (the channel reflects "current intent", not history).
	promotions chan bool
}

// NewElector constructs an Elector. The supplied redis client must
// reach the same Redis instance the rest of the engine uses (the
// key is global). The logger is non-nil-checked; pass nil to get
// slog.Default(). InstanceID overrides are for tests; production
// must use the auto-generated random uuid so a restarted leader
// cannot accidentally renew its predecessor's lease.
func NewElector(rdb *redis.Client, logger *slog.Logger, opts ElectorOpts) *Elector {
	if opts.LeaseTTL <= 0 {
		opts.LeaseTTL = DefaultLeaseTTL
	}
	if opts.RenewInterval <= 0 {
		opts.RenewInterval = DefaultRenewInterval
	}
	if opts.CandidateInterval <= 0 {
		opts.CandidateInterval = DefaultCandidateInterval
	}
	if logger == nil {
		logger = slog.Default()
	}
	instanceID := opts.InstanceID
	if instanceID == "" {
		instanceID = mustNewInstanceID()
	}
	return &Elector{
		rdb:           rdb,
		logger:        logger.With("component", "cron-elector", "instance_id", instanceID),
		opts:          opts,
		renewScript:   redis.NewScript(renewLeaseScript),
		releaseScript: redis.NewScript(releaseLeaseScript),
		instanceID:    instanceID,
		promotions:    make(chan bool, 1),
	}
}

// InstanceID returns the random id this Elector uses at the lease
// key. Exposed for telemetry / /health output.
func (e *Elector) InstanceID() string { return e.instanceID }

// IsLeader returns the current leadership state without contending
// for the lease. Cheap; safe to call from /health probes at any
// rate.
func (e *Elector) IsLeader() bool { return e.isLeader.Load() }

// Promotions yields one bool per leadership transition: true on
// promote, false on demote. Buffered length 1 + overflow-drop, so
// a stuck consumer never blocks Run.
func (e *Elector) Promotions() <-chan bool { return e.promotions }

// Run blocks until ctx is cancelled, juggling acquire / renew /
// release. On shutdown (ctx.Done) the leader releases its lease
// via Lua CAS so a peer promotes within RenewInterval instead of
// waiting for the lease TTL to expire. Caller runs this in a
// goroutine and waits on ctx done.
func (e *Elector) Run(ctx context.Context) {
	// Two timers: renew (when leader) vs. candidate poll (when not
	// leader). Only one is active at a time; we tear down + recreate
	// on transitions.
	candidateTicker := time.NewTicker(e.opts.CandidateInterval)
	defer candidateTicker.Stop()

	var renewTicker *time.Ticker
	stopRenew := func() {
		if renewTicker != nil {
			renewTicker.Stop()
			renewTicker = nil
		}
	}
	defer stopRenew()

	// Cleanup on shutdown — best-effort Lua CAS DEL.
	defer func() {
		if e.isLeader.Load() {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := e.releaseScript.Run(releaseCtx, e.rdb, []string{LeaderKey}, e.instanceID).Result(); err != nil && !errors.Is(err, redis.Nil) {
				e.logger.Warn("lease release failed (peer will promote on TTL expiry)", "error", err.Error())
			}
			e.transitionTo(false)
		}
	}()

	// First-tick fast path: try once immediately so a fresh process
	// doesn't have to wait CandidateInterval to compete.
	if e.tryAcquire(ctx) {
		renewTicker = time.NewTicker(e.opts.RenewInterval)
	}

	for {
		select {
		case <-ctx.Done():
			return

		case <-candidateTicker.C:
			if e.isLeader.Load() {
				continue
			}
			if e.tryAcquire(ctx) {
				renewTicker = time.NewTicker(e.opts.RenewInterval)
			}

		case tick := <-renewTickerC(renewTicker):
			_ = tick
			ok, err := e.tryRenew(ctx)
			if err != nil {
				// Network blip — treat as demoted to be safe. The
				// next candidate tick re-attempts.
				e.logger.Warn("lease renew errored; assuming demoted", "error", err.Error())
				ok = false
			}
			if !ok {
				stopRenew()
				e.transitionTo(false)
			}
		}
	}
}

func (e *Elector) tryAcquire(ctx context.Context) bool {
	acqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ok, err := e.rdb.SetNX(acqCtx, LeaderKey, e.instanceID, e.opts.LeaseTTL).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		e.logger.Debug("lease acquire errored (will retry)", "error", err.Error())
		return false
	}
	if !ok {
		return false
	}
	e.logger.Info("lease acquired", "ttl", e.opts.LeaseTTL.String())
	e.transitionTo(true)
	return true
}

func (e *Elector) tryRenew(ctx context.Context) (bool, error) {
	rnwCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	res, err := e.renewScript.Run(rnwCtx, e.rdb, []string{LeaderKey},
		e.instanceID, e.opts.LeaseTTL.Milliseconds()).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return false, err
	}
	n, _ := res.(int64)
	if n != 1 {
		e.logger.Info("lease lost", "redis_return", n)
		return false, nil
	}
	return true, nil
}

// transitionTo flips the atomic + emits exactly one promotion
// signal. Overflow-collapses if the consumer hasn't drained the
// previous signal — see field doc on promotions.
func (e *Elector) transitionTo(leader bool) {
	prev := e.isLeader.Swap(leader)
	if prev == leader {
		return
	}
	select {
	case e.promotions <- leader:
	default:
		// Consumer is slow — drop the older signal so the freshest
		// intent wins.
		select {
		case <-e.promotions:
		default:
		}
		select {
		case e.promotions <- leader:
		default:
		}
	}
}

// renewTickerC returns the .C channel of a possibly-nil ticker.
// nil tickers yield nil channels (blocked forever in select),
// which is exactly the no-leader-no-renew behaviour we want.
func renewTickerC(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

func mustNewInstanceID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Crypto/rand is essentially infallible; panic so the
		// failure mode is loud rather than a silent collision.
		panic(fmt.Sprintf("cron: instance-id rand: %v", err))
	}
	return hex.EncodeToString(b[:])
}
