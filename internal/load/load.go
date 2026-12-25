// Package load is a closed-loop load generator shared by the Anvil and etcd
// benchmarks, so both are measured by the same code.
package load

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Result is one measurement.
type Result struct {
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

// Percentile reads a sorted slice.
func Percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[min(len(sorted)-1, int(p*float64(len(sorted))))]
}

// MS converts to milliseconds.
func MS(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Run runs n closed-loop clients: each starts its next request as soon as the
// last one is confirmed.
func Run(ctx context.Context, n int, d time.Duration, newClient func(id int) func(context.Context, int) error) (Result, error) {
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
					mine = append(mine, MS(time.Since(t)))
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
	return Result{Ops: len(all), PerSecond: float64(len(all)) / took, P50: Percentile(all, 0.5), P99: Percentile(all, 0.99)}, firstErr
}
