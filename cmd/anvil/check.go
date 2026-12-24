package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/navignareddy/anvil/internal/check"
	"github.com/navignareddy/anvil/internal/replica"
	"github.com/navignareddy/anvil/internal/sim"
)

// CheckSummary is what "anvil check -json" writes. The console shows it.
type CheckSummary struct {
	Runs           int          `json:"runs"`
	Passed         int          `json:"passed"`
	VirtualSeconds int          `json:"virtualSecondsPerRun"`
	Operations     int          `json:"operations"`
	Unknown        int          `json:"unknownOutcomes"`
	Crashes        int          `json:"crashes"`
	TornFlushes    int          `json:"crashesDuringFlush"`
	Blackouts      int          `json:"fullBlackouts"`
	Partitions     int          `json:"partitions"`
	Elections      int          `json:"elections"`
	Snapshots      int          `json:"snapshotsInstalled"`
	BytesDropped   int          `json:"unflushedBytesDropped"`
	Messages       int          `json:"messages"`
	WallSeconds    float64      `json:"wallSeconds"`
	Bugs           []BugSummary `json:"bugs"`
}

// BugSummary says how often a planted bug was noticed.
type BugSummary struct {
	Name   string `json:"name"`
	Title  string `json:"title"`
	Runs   int    `json:"runs"`
	Caught int    `json:"caught"`
	First  uint64 `json:"firstSeed"`
}

func parallel(ctx context.Context, first uint64, runs int, f func(seed uint64)) {
	var wg sync.WaitGroup
	next := make(chan uint64)
	for range runtime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range next {
				f(s)
			}
		}()
	}
	for i := range runs {
		if ctx.Err() != nil {
			break
		}
		next <- first + uint64(i)
	}
	close(next)
	wg.Wait()
}

func cmdCheck(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	runs := fs.Int("runs", 1000, "number of runs, each with its own seed")
	first := fs.Uint64("seed", 1, "first seed")
	secs := fs.Int("seconds", 12, "virtual seconds of chaos per run")
	bug := fs.String("break", "", "remove one safety rule: skip-flush, stale-reads, skip-dedup or skip-vote-check")
	prove := fs.Int("prove", 0, "also run every planted bug this many times and count how often it is caught")
	out := fs.String("json", "", "write a summary to this file")
	fs.Parse(args)

	var unsafe replica.Unsafe
	if *bug != "" {
		b, ok := sim.FindBug(*bug)
		if !ok {
			return fmt.Errorf("unknown rule %q", *bug)
		}
		b.Enable(&unsafe)
	}

	start := time.Now()
	sum := CheckSummary{VirtualSeconds: *secs}
	var mu sync.Mutex
	var failed []sim.Report
	parallel(ctx, *first, *runs, func(seed uint64) {
		o := sim.DefaultOptions(seed)
		o.Unsafe = unsafe
		_, r := sim.Run(o, sim.Time(*secs)*sim.Second)
		mu.Lock()
		defer mu.Unlock()
		sum.Runs++
		sum.Operations += r.Confirmed
		sum.Unknown += r.Unknown
		s := r.Stats
		sum.Crashes += s.Crashes
		sum.TornFlushes += s.TornFlushes
		sum.Blackouts += s.Blackouts
		sum.Partitions += s.Partitions
		sum.Elections += s.Elections
		sum.Snapshots += s.Snapshots
		sum.BytesDropped += s.BytesDropped
		sum.Messages += s.Messages
		if r.Passed() {
			sum.Passed++
		} else {
			failed = append(failed, r)
		}
	})
	sum.WallSeconds = time.Since(start).Seconds()

	fmt.Printf("%d of %d runs passed in %.1fs\n", sum.Passed, sum.Runs, sum.WallSeconds)
	fmt.Printf("  %d confirmed operations, %d with unknown outcome\n", sum.Operations, sum.Unknown)
	fmt.Printf("  %d crashes (%d during a disk flush), %d full blackouts, %d partitions, %d elections\n",
		sum.Crashes, sum.TornFlushes, sum.Blackouts, sum.Partitions, sum.Elections)
	slices.SortFunc(failed, func(a, b sim.Report) int { return int(a.Seed) - int(b.Seed) })
	for i, r := range failed {
		if i == 5 {
			fmt.Printf("...and %d more\n", len(failed)-5)
			break
		}
		explainFailure(r, *bug)
	}

	if *prove > 0 {
		fmt.Println("Planted bugs:")
		for _, b := range sim.Bugs {
			bs := BugSummary{Name: b.Name, Title: b.Title}
			parallel(ctx, *first, *prove, func(seed uint64) {
				o := sim.DefaultOptions(seed)
				b.Enable(&o.Unsafe)
				_, r := sim.Run(o, sim.Time(*secs)*sim.Second)
				mu.Lock()
				defer mu.Unlock()
				bs.Runs++
				if !r.Passed() && !r.Verdict.TimedOut {
					bs.Caught++
					if bs.First == 0 || seed < bs.First {
						bs.First = seed
					}
				}
			})
			fmt.Printf("  %-16s caught in %d of %d runs, first at seed %d\n", b.Name, bs.Caught, bs.Runs, bs.First)
			sum.Bugs = append(sum.Bugs, bs)
		}
	}
	if *out != "" {
		b, _ := json.MarshalIndent(sum, "", "  ")
		if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	if len(failed) > 0 && *bug == "" {
		return fmt.Errorf("%d runs failed", len(failed))
	}
	if len(failed) == 0 && *bug != "" {
		return fmt.Errorf("the missing rule went unnoticed; try more -runs")
	}
	return ctx.Err()
}

func explainFailure(r sim.Report, bug string) {
	fmt.Printf("seed %d failed\n", r.Seed)
	for i, b := range r.Broken {
		if i == 3 {
			break
		}
		fmt.Println("  broken invariant at", b)
	}
	if r.Verdict.TimedOut {
		fmt.Println("  the checker ran out of time, so the run counts as failed")
	}
	if v := r.Verdict.Violation; v != nil {
		printViolation(v)
	}
	extra := ""
	if bug != "" {
		extra = " -break " + bug
	}
	fmt.Printf("  replay: anvil check -runs 1 -seed %d%s\n", r.Seed, extra)
}

func printViolation(v *check.Violation) {
	from := max(0, len(v.Context)-4)
	for _, o := range v.Context[from:] {
		fmt.Printf("    %.3fs client %d %s\n", float64(o.Call)/1e6, o.Client, check.Describe(o))
	}
	fmt.Printf("  impossible answer: at %.3fs client %d %s\n", float64(v.Culprit.Return)/1e6, v.Culprit.Client, check.Describe(v.Culprit))
	if len(v.Allowed) > 0 {
		fmt.Printf("  correct answers were: %q\n", v.Allowed)
	}
}
