package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/helmsman/helmsman/internal/queue"
)

// dlqCmd implements `engine dlq inspect [--limit N]`. Read-only: lists
// recent entries on the Redis dead-letter stream (helmsman:jobs:dlq)
// so ops can see which jobs failed without spelunking through Redis
// directly.
//
// Sprint 5 ships only `inspect`. Future subcommands (e.g.,
// `engine dlq replay <msg_id>`) live behind the same dispatch.
func dlqCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: engine dlq <inspect> [flags]")
		return exitInvalidConfig
	}
	switch args[0] {
	case "inspect":
		return dlqInspect(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "engine dlq: unknown subcommand %q (try `inspect`)\n", args[0])
		return exitInvalidConfig
	}
}

// dlqInspect reads up to --limit entries from helmsman:jobs:dlq and
// pretty-prints them, one line per entry plus the JSON-decoded job
// body when possible.
func dlqInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dlq inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var limit int
	fs.IntVar(&limit, "limit", 10, "maximum number of entries to print (0 = unlimited)")
	fs.Usage = func() { fmt.Fprint(stderr, "usage: engine dlq inspect [--limit N]\n") }
	if err := fs.Parse(args); err != nil {
		return exitInvalidConfig
	}

	ctx := context.Background()
	rdb, err := queue.Open(ctx, "")
	if err != nil {
		fmt.Fprintf(stderr, "engine dlq inspect: redis: %v\n", err)
		return exitOperational
	}
	defer rdb.Close() //nolint:errcheck

	msgs, err := rdb.XRange(ctx, queue.StreamDLQ, "-", "+").Result()
	if err != nil {
		fmt.Fprintf(stderr, "engine dlq inspect: XRANGE: %v\n", err)
		return exitOperational
	}

	fmt.Fprintf(stdout, "DLQ stream %s — %d entries\n", queue.StreamDLQ, len(msgs))
	count := 0
	for _, m := range msgs {
		if limit > 0 && count >= limit {
			break
		}
		count++
		reason, _ := m.Values["reason"].(string)
		ts, _ := m.Values["ts"].(string)
		rawAny := m.Values["job"]
		fmt.Fprintf(stdout, "\n──── %s ────\n", m.ID)
		if ts != "" {
			fmt.Fprintf(stdout, "  ts:     %s\n", ts)
		}
		fmt.Fprintf(stdout, "  reason: %s\n", reason)
		if rawAny != nil {
			raw := fmt.Sprint(rawAny)
			var job map[string]any
			if err := json.Unmarshal([]byte(raw), &job); err == nil {
				fmt.Fprintf(stdout, "  job:    run_id=%v node_id=%v attempt=%v (schema v%v)\n",
					job["run_id"], job["node_id"], job["attempt"], job["v"])
			} else {
				fmt.Fprintf(stdout, "  job (raw): %s\n", raw)
			}
		}
	}
	if limit > 0 && len(msgs) > limit {
		fmt.Fprintf(stdout, "\n(showing %d of %d; raise --limit to see more)\n", limit, len(msgs))
	}
	return exitRunSuccess
}
