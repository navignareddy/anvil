package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/navignareddy/anvil/internal/check"
	"github.com/navignareddy/anvil/internal/kv"
	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/server"
)

// TortureSummary is what "anvil torture -json" writes.
type TortureSummary struct {
	Seconds      int  `json:"seconds"`
	Operations   int  `json:"operations"`
	Unknown      int  `json:"unknownOutcomes"`
	Kills        int  `json:"kills"`
	Partitions   int  `json:"partitions"`
	Linearizable bool `json:"linearizable"`
}

func post(url string, in any) error {
	b, _ := json.Marshal(in)
	resp, err := http.Post(url, "application/json", bytes.NewReader(b))
	if err == nil {
		resp.Body.Close()
	}
	return err
}

// leader asks every server who leads and believes the highest term.
func (c *cluster) leader() (id raft.NodeID) {
	hc := http.Client{Timeout: 300 * time.Millisecond}
	var term uint64
	for _, n := range c.nodes {
		resp, err := hc.Get(n.HTTP + "/status")
		if err != nil {
			continue
		}
		var st server.Status
		if json.NewDecoder(resp.Body).Decode(&st) == nil && st.Role == "leader" && st.Term > term {
			id, term = st.ID, st.Term
		}
		resp.Body.Close()
	}
	return id
}

func (c *cluster) isolate(group map[int]bool) {
	for i, n := range c.nodes {
		f := server.NetFault{Blocked: []raft.NodeID{}}
		for j := range c.nodes {
			if len(group) > 0 && group[i] != group[j] {
				f.Blocked = append(f.Blocked, raft.NodeID(j+1))
			}
		}
		post(n.HTTP+"/admin/net", f)
	}
}

func cmdTorture(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("torture", flag.ExitOnError)
	secs := fs.Int("seconds", 60, "how long to break things")
	clients := fs.Int("clients", 12, "concurrent clients")
	keys := fs.Int("keys", 40, "number of keys")
	base := fs.Int("base-port", 18000, "first port")
	out := fs.String("json", "", "write a summary to this file")
	fs.Parse(args)

	dir, err := os.MkdirTemp("", "anvil-torture-")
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

	start := time.Now()
	runCtx, stop := context.WithTimeout(ctx, time.Duration(*secs)*time.Second)
	defer stop()
	var mu sync.Mutex
	var history []check.Op
	var wg sync.WaitGroup
	for id := range *clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ops := tortureClient(runCtx, c, id, *keys, start)
			mu.Lock()
			history = append(history, ops...)
			mu.Unlock()
		}()
	}
	sum := TortureSummary{Seconds: *secs}
	for runCtx.Err() == nil {
		c.breakSomething(runCtx, &sum)
	}
	wg.Wait()

	sum.Operations, sum.Unknown = check.Counts(history)
	fmt.Printf("%d operations confirmed, %d unknown, through %d kills and %d partitions\n", sum.Operations, sum.Unknown, sum.Kills, sum.Partitions)
	v := check.History(history, 2*time.Minute)
	sum.Linearizable = v.Linearizable
	if *out != "" {
		b, _ := json.MarshalIndent(sum, "", "  ")
		if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	switch {
	case v.TimedOut:
		return errors.New("the checker ran out of time; nothing was proven")
	case !v.Linearizable:
		printViolation(v.Violation)
		return errors.New("the history is not linearizable")
	}
	fmt.Println("The history is linearizable.")
	return nil
}

func tortureClient(ctx context.Context, c *cluster, id, keys int, start time.Time) (h []check.Op) {
	cl := c.client()
	ses := cl.Session()
	seen := map[string]string{}
	for n := 0; ctx.Err() == nil; n++ {
		cmd := kv.Command{Op: kv.Get, Key: fmt.Sprintf("k%d", rand.IntN(keys))}
		fresh := fmt.Sprintf("%d-%d", id, n)
		switch p := rand.IntN(100); {
		case p < 45:
		case p < 80:
			cmd.Op, cmd.Value = kv.Put, fresh
		case p < 85:
			cmd.Op = kv.Delete
		default:
			cmd.Op, cmd.Value, cmd.Expect = kv.CAS, fresh, seen[cmd.Key]
		}
		o := check.Op{Client: id, Cmd: cmd, Call: time.Since(start).Nanoseconds()}
		opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		var err error
		switch cmd.Op {
		case kv.Get:
			o.Result.Value, o.Result.OK, err = ses.Get(opCtx, cmd.Key)
		case kv.Put:
			err = ses.Put(opCtx, cmd.Key, cmd.Value)
			o.Result.OK = true
		case kv.Delete:
			o.Result.OK, err = ses.Delete(opCtx, cmd.Key)
		case kv.CAS:
			o.Result.OK, o.Result.Value, err = ses.CompareAndSwap(opCtx, cmd.Key, cmd.Expect, cmd.Value)
			if o.Result.OK {
				o.Result.Value = ""
			}
		}
		cancel()
		o.Return, o.Outcome = time.Since(start).Nanoseconds(), check.OK
		if err != nil {
			o.Outcome, o.Result = check.Unknown, kv.Result{}
			ses = cl.Session()
		} else if cmd.Op == kv.Get || (cmd.Op == kv.CAS && !o.Result.OK) {
			seen[cmd.Key] = o.Result.Value
		}
		h = append(h, o)
		time.Sleep(time.Duration(rand.IntN(6)) * time.Millisecond)
	}
	return h
}

// breakSomething injects one fault, waits, and repairs it.
func (c *cluster) breakSomething(ctx context.Context, sum *TortureSummary) {
	pause := func(lo, hi int) {
		select {
		case <-time.After(time.Duration(lo+rand.IntN(hi-lo)) * time.Millisecond):
		case <-ctx.Done():
		}
	}
	victim := rand.IntN(len(c.nodes))
	if l := c.leader(); l != 0 && rand.IntN(3) > 0 {
		victim = int(l) - 1
	}
	switch rand.IntN(3) {
	case 0, 1:
		victims := []int{victim}
		if rand.IntN(3) == 0 {
			victims = append(victims, (victim+1+rand.IntN(4))%5)
		}
		for _, v := range victims {
			c.agents[v].Kill()
			sum.Kills++
		}
		pause(100, 1500)
		for _, v := range victims {
			c.agents[v].Start()
		}
	case 2:
		group := map[int]bool{victim: true}
		if rand.IntN(2) == 0 {
			group[(victim+1)%5] = true
		}
		c.isolate(group)
		sum.Partitions++
		pause(200, 2000)
		c.isolate(nil)
	}
	pause(100, 900)
}
