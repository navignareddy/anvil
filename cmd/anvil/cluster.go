package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/navignareddy/anvil/client"
	"github.com/navignareddy/anvil/internal/agent"
	"github.com/navignareddy/anvil/internal/gateway"
)

// cluster is a set of real server processes on this machine.
type cluster struct {
	nodes  []gateway.Node
	agents []*agent.Agent
	cancel context.CancelFunc
	log    *os.File
}

func startCluster(ctx context.Context, n int, dir string, base int) (*cluster, error) {
	if n < 1 || n > 9 {
		return nil, fmt.Errorf("the number of servers must be 1 to 9")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	logf, err := os.OpenFile(filepath.Join(dir, "servers.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	addr := func(offset, i int) string { return fmt.Sprintf("127.0.0.1:%d", base+offset+i) }
	var peers []string
	for i := 1; i <= n; i++ {
		peers = append(peers, fmt.Sprintf("%d=%s", i, addr(100, i)))
	}
	ctx, cancel := context.WithCancel(ctx)
	c := &cluster{cancel: cancel, log: logf}
	for i := 1; i <= n; i++ {
		l, err := net.Listen("tcp", addr(200, i))
		if err != nil {
			c.stop()
			return nil, err
		}
		a := &agent.Agent{Log: slog.Default(), Out: logf, Args: []string{
			"node", "-id", fmt.Sprint(i), "-peers", strings.Join(peers, ","), "-http", addr(0, i),
			"-dir", filepath.Join(dir, fmt.Sprintf("n%d", i)), "-chaos",
		}}
		c.agents = append(c.agents, a)
		c.nodes = append(c.nodes, gateway.Node{HTTP: "http://" + addr(0, i), Agent: "http://" + addr(200, i)})
		go a.Serve(ctx, l)
	}
	return c, nil
}

func (c *cluster) stop() {
	c.cancel()
	for _, a := range c.agents {
		a.Kill()
	}
	c.log.Close()
}

func (c *cluster) client() *client.Client {
	var urls []string
	for _, n := range c.nodes {
		urls = append(urls, n.HTTP)
	}
	return client.New(urls)
}

// waitReady blocks until the cluster accepts a write.
func (c *cluster) waitReady(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return c.client().Session().Put(ctx, "ready", "yes")
}
