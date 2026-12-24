package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/navignareddy/anvil/client"
)

// FailoverSummary is what "anvil failover -json" writes, in milliseconds.
type FailoverSummary struct {
	Rounds  int       `json:"rounds"`
	Median  float64   `json:"medianMs"`
	P99     float64   `json:"p99Ms"`
	Max     float64   `json:"maxMs"`
	Samples []float64 `json:"samplesMs"`
}

// BenchResult is one row of "anvil bench -json".
type BenchResult struct {
	System    string  `json:"system"`
	Op        string  `json:"op"`
	Clients   int     `json:"clients"`
	ValueSize int     `json:"valueBytes"`
	Nodes     int     `json:"nodes"`
	Ops       int     `json:"ops"`
	PerSecond float64 `json:"perSecond"`
	P50       float64 `json:"p50Ms"`
	P99       float64 `json:"p99Ms"`
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[min(len(sorted)-1, int(p*float64(len(sorted))))]
}

func writeJSON(path string, v any) error {
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// cmdFailover kills the leader again and again and measures the longest time a
// steady writer goes without a confirmed write.
func cmdFailover(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("failover", flag.ExitOnError)
	rounds := fs.Int("rounds", 100, "how many leaders to kill")
	base := fs.Int("base-port", 18000, "first port")
	out := fs.String("json", "", "write a summary to this file")
	fs.Parse(args)
	dir, err := os.MkdirTemp("", "anvil-failover-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	c, err := startCluster(ctx, 5, dir, *base)
	if err != nil {
		return err
	}
	defer c.stop()
	if err := c.waitReady(ctx); err != nil {
		return err
	}
	sum := FailoverSummary{Rounds: *rounds}
	cl := c.client()
	for i := range *rounds {
		time.Sleep(700 * time.Millisecond) // let the last victim catch up
		l := c.leader()
		if l == 0 {
			return errors.New("no leader")
		}
		ses := cl.Session()
		if err := ses.Put(ctx, "probe", "before"); err != nil {
			return err
		}
		start := time.Now()
		c.agents[l-1].Kill()
		// Clients retry until the new leader confirms this write.
		if err := ses.Put(ctx, "probe", fmt.Sprint(i)); err != nil {
			return err
		}
		sum.Samples = append(sum.Samples, ms(time.Since(start)))
		c.agents[l-1].Start()
	}
	s := slices.Sorted(slices.Values(sum.Samples))
	sum.Median, sum.P99, sum.Max = percentile(s, 0.5), percentile(s, 0.99), s[len(s)-1]
	fmt.Printf("%d leader kills: writes resumed after %.0f ms (median), %.0f ms (p99), %.0f ms (worst)\n", sum.Rounds, sum.Median, sum.P99, sum.Max)
	return writeJSON(*out, sum)
}

func cmdBench(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	servers := fs.String("servers", "", "comma-separated base URLs; empty starts a fresh local cluster")
	secs := fs.Int("seconds", 8, "seconds per measurement")
	size := fs.Int("value", 256, "value size in bytes")
	levels := fs.String("clients", "1,16,64,256", "numbers of concurrent clients")
	base := fs.Int("base-port", 18000, "first port")
	out := fs.String("json", "", "write results to this file")
	fs.Parse(args)

	var cl *client.Client
	nodes := 5
	if *servers == "" {
		dir, err := os.MkdirTemp("", "anvil-bench-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		c, err := startCluster(ctx, 5, dir, *base)
		if err != nil {
			return err
		}
		defer c.stop()
		if err := c.waitReady(ctx); err != nil {
			return err
		}
		cl = c.client()
	} else {
		urls := strings.Split(*servers, ",")
		cl, nodes = client.New(urls), len(urls)
	}
	value := strings.Repeat("x", *size)
	var results []BenchResult
	for _, lv := range strings.Split(*levels, ",") {
		var n int
		if _, err := fmt.Sscan(lv, &n); err != nil || n < 1 {
			return fmt.Errorf("bad -clients value %q", lv)
		}
		for _, op := range []string{"write", "read"} {
			r, err := Load(ctx, n, time.Duration(*secs)*time.Second, func(id int) func(context.Context, int) error {
				ses := cl.Session()
				if op == "write" {
					return func(ctx context.Context, i int) error {
						return ses.Put(ctx, fmt.Sprintf("bench/%d/%d", id, i%100), value)
					}
				}
				return func(ctx context.Context, i int) error {
					_, _, err := ses.Get(ctx, fmt.Sprintf("bench/%d/%d", id%n, i%100))
					return err
				}
			})
			if err != nil {
				return err
			}
			r.System, r.Op, r.Clients, r.ValueSize, r.Nodes = "anvil", op, n, *size, nodes
			fmt.Printf("%-6s %4d clients  %8.0f/s  p50 %6.2f ms  p99 %6.2f ms\n", op, n, r.PerSecond, r.P50, r.P99)
			results = append(results, r)
		}
	}
	return writeJSON(*out, results)
}

// Load runs n closed-loop clients: each starts its next request as soon as the
// last one is confirmed.
func Load(ctx context.Context, n int, d time.Duration, newClient func(id int) func(context.Context, int) error) (BenchResult, error) {
	var mu sync.Mutex
	var all []float64
	var firstErr error
	var wg sync.WaitGroup
	start := time.Now()
	for id := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			op := newClient(id)
			var mine []float64
			var err error
			for i := 0; time.Since(start) < d && err == nil; i++ {
				t := time.Now()
				if err = op(ctx, i); err == nil {
					mine = append(mine, ms(time.Since(t)))
				}
			}
			mu.Lock()
			defer mu.Unlock()
			all = append(all, mine...)
			if err != nil {
				firstErr = err
			}
		}()
	}
	wg.Wait()
	took := time.Since(start).Seconds()
	slices.Sort(all)
	return BenchResult{Ops: len(all), PerSecond: float64(len(all)) / took, P50: percentile(all, 0.5), P99: percentile(all, 0.99)}, firstErr
}
