// Command anvil runs and tests the Anvil key-value store.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/navignareddy/anvil/internal/agent"
	"github.com/navignareddy/anvil/internal/gateway"
	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/server"
	"github.com/navignareddy/anvil/web"
)

const usage = `anvil: a replicated key-value store that keeps its promises

  anvil up         run a 5-server cluster and the console on this machine
  anvil check      run seeded chaos simulations and check linearizability
  anvil torture    kill -9 and partition a real cluster, then check it
  anvil failover   measure how long a killed leader interrupts writes
  anvil bench      measure throughput and latency

  anvil node       run one server            (used by "up" and Docker)
  anvil agent      supervise one server      (used by Docker)
  anvil gateway    console for a remote cluster (used by Docker)

Add -h to any command for its flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmds := map[string]func(context.Context, []string) error{
		"up": cmdUp, "node": cmdNode, "agent": cmdAgent, "gateway": cmdGateway,
		"check": cmdCheck, "torture": cmdTorture, "failover": cmdFailover, "bench": cmdBench,
	}
	cmd, ok := cmds[os.Args[1]]
	if !ok {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err := cmd(ctx, os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "anvil:", err)
		os.Exit(1)
	}
}

// parsePeers reads "1=host:port,2=host:port,...".
func parsePeers(s string) (map[raft.NodeID]string, error) {
	out := map[raft.NodeID]string{}
	for _, part := range strings.Split(s, ",") {
		id, addr, ok := strings.Cut(part, "=")
		n, err := strconv.ParseUint(id, 10, 64)
		if !ok || err != nil || n == 0 {
			return nil, fmt.Errorf("bad -peers entry %q; want id=host:port", part)
		}
		out[raft.NodeID(n)] = addr
	}
	return out, nil
}

func cmdNode(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("node", flag.ExitOnError)
	id := fs.Uint64("id", 0, "this server's number")
	peers := fs.String("peers", "", "every server: 1=host:port,2=host:port,...")
	httpAddr := fs.String("http", "127.0.0.1:8001", "client API address")
	dir := fs.String("dir", "data", "data directory")
	chaos := fs.Bool("chaos", false, "allow network faults through POST /admin/net")
	snap := fs.Uint64("snapshot-every", 20000, "log entries between snapshots")
	fs.Parse(args)
	ps, err := parsePeers(*peers)
	if err != nil {
		return err
	}
	if _, ok := ps[raft.NodeID(*id)]; !ok {
		return fmt.Errorf("-id %d is not in -peers", *id)
	}
	return server.Run(ctx, server.Config{
		ID: raft.NodeID(*id), Peers: ps, HTTPAddr: *httpAddr, Dir: *dir, Chaos: *chaos, SnapshotEvery: *snap,
	}, slog.New(slog.NewTextHandler(os.Stderr, nil)))
}

func cmdAgent(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:7001", "control address")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: anvil agent [-listen addr] -- <flags for anvil node>")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	a := &agent.Agent{Args: append([]string{"node"}, fs.Args()...), Log: slog.Default(), Out: os.Stderr}
	return a.Serve(ctx, l)
}

func cmdGateway(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("gateway", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "console address")
	nodes := fs.String("nodes", "", "servers in order, each as serverURL|agentURL, separated by commas")
	fs.Parse(args)
	var ns []gateway.Node
	for _, part := range strings.Split(*nodes, ",") {
		h, a, ok := strings.Cut(part, "|")
		if !ok {
			return fmt.Errorf("bad -nodes entry %q", part)
		}
		ns = append(ns, gateway.Node{HTTP: h, Agent: a})
	}
	return serveGateway(ctx, *listen, ns)
}

func serveGateway(ctx context.Context, listen string, ns []gateway.Node) error {
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	g := gateway.New(ns, web.UI(), slog.Default())
	go g.Run(ctx)
	srv := &http.Server{Handler: g.Handler(), ReadHeaderTimeout: 5 * time.Second}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	fmt.Printf("Anvil console: http://%s\n", l.Addr())
	if err := srv.Serve(l); ctx.Err() == nil {
		return err
	}
	return nil
}

func cmdUp(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("up", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "console address; the console can kill servers, so keep it private")
	dir := fs.String("dir", "data", "data directory")
	n := fs.Int("n", 5, "number of servers")
	base := fs.Int("base-port", 8000, "server i uses base+i, base+100+i and base+200+i")
	fs.Parse(args)
	c, err := startCluster(ctx, *n, *dir, *base)
	if err != nil {
		return err
	}
	defer c.stop()
	return serveGateway(ctx, *listen, c.nodes)
}
