// Command etcd-bench runs the "anvil bench" workload against a fresh 5-server
// etcd cluster on this machine, through etcd's own Go client.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"

	"github.com/navignareddy/anvil/internal/load"
)

func main() {
	bin := flag.String("etcd", "etcd", "path to the etcd binary")
	secs := flag.Int("seconds", 8, "seconds per measurement")
	size := flag.Int("value", 256, "value size in bytes")
	levels := flag.String("clients", "1,16,64,256", "numbers of concurrent clients")
	out := flag.String("json", "", "write results to this file")
	flag.Parse()
	if err := run(*bin, *secs, *size, *levels, *out); err != nil {
		log.Fatal(err)
	}
}

func run(bin string, secs, size int, levels, out string) error {
	dir, err := os.MkdirTemp("", "etcd-bench-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	logf, err := os.Create(filepath.Join(dir, "etcd.log"))
	if err != nil {
		return err
	}
	defer logf.Close()
	client := func(i int) string { return fmt.Sprintf("http://127.0.0.1:%d", 23790+i) }
	peer := func(i int) string { return fmt.Sprintf("http://127.0.0.1:%d", 23890+i) }
	var members, endpoints []string
	for i := 1; i <= 5; i++ {
		members = append(members, fmt.Sprintf("e%d=%s", i, peer(i)))
		endpoints = append(endpoints, client(i))
	}
	for i := 1; i <= 5; i++ {
		// Same timing as Anvil: 50 ms heartbeats. Everything else is default.
		cmd := exec.Command(bin, "--name", fmt.Sprintf("e%d", i), "--data-dir", filepath.Join(dir, fmt.Sprint(i)),
			"--listen-client-urls", client(i), "--advertise-client-urls", client(i),
			"--listen-peer-urls", peer(i), "--initial-advertise-peer-urls", peer(i),
			"--initial-cluster", strings.Join(members, ","), "--heartbeat-interval", "50", "--election-timeout", "500", "--log-level", "error")
		cmd.Stdout, cmd.Stderr = logf, logf
		if err := cmd.Start(); err != nil {
			return err
		}
		defer func() { cmd.Process.Kill(); cmd.Wait() }()
	}

	ctx := context.Background()
	admin, err := clientv3.New(clientv3.Config{Endpoints: endpoints, DialTimeout: 10 * time.Second, Logger: zap.NewNop()})
	if err != nil {
		return err
	}
	defer admin.Close()
	ready, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := admin.Put(ready, "ready", "yes"); err != nil {
		return err
	}
	// Anvil's client talks straight to the leader, so let etcd's do the same.
	leader := ""
	for _, e := range endpoints {
		st, err := admin.Status(ready, e)
		if err != nil {
			return err
		}
		if st.Leader == st.Header.MemberId {
			leader = e
		}
	}
	cl, err := clientv3.New(clientv3.Config{Endpoints: []string{leader}, DialTimeout: 5 * time.Second, Logger: zap.NewNop()})
	if err != nil {
		return err
	}
	defer cl.Close()

	value := strings.Repeat("x", size)
	var results []load.Result
	for _, lv := range strings.Split(levels, ",") {
		var n int
		if _, err := fmt.Sscan(lv, &n); err != nil {
			return err
		}
		for _, op := range []string{"write", "read"} {
			r, err := load.Run(ctx, n, time.Duration(secs)*time.Second, func(id int) func(context.Context, int) error {
				return func(ctx context.Context, i int) error {
					key := fmt.Sprintf("bench/%d/%d", id, i%100)
					if op == "write" {
						_, err := cl.Put(ctx, key, value)
						return err
					}
					_, err := cl.Get(ctx, key) // linearizable by default
					return err
				}
			})
			if err != nil {
				return err
			}
			r.System, r.Op, r.Clients, r.ValueSize, r.Nodes = "etcd", op, n, size, 5
			fmt.Printf("%-6s %4d clients  %8.0f/s  p50 %6.2f ms  p99 %6.2f ms\n", op, n, r.PerSecond, r.P50, r.P99)
			results = append(results, r)
		}
	}
	if out == "" {
		return nil
	}
	b, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(out, append(b, '\n'), 0o644)
}
