// Package gateway is the front door of a live cluster: it serves the console,
// routes key requests to the leader and carries out chaos commands.
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"golang.org/x/time/rate"

	"github.com/navignareddy/anvil/client"
	"github.com/navignareddy/anvil/internal/kv"
	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/server"
	"github.com/navignareddy/anvil/internal/view"
)

const (
	pollEvery  = 100 * time.Millisecond
	slowByMS   = 80
	maxStory   = 5000
	maxUserOps = 40
	writeLimit = 5 * time.Second
)

// Node tells the gateway where to find one server and its agent.
type Node struct {
	HTTP  string // base URL of the server
	Agent string // base URL of its agent
}

// Gateway serves one cluster.
type Gateway struct {
	nodes []Node
	log   *slog.Logger
	kv    *client.Client
	http  *http.Client
	ui    fs.FS
	start time.Time

	mu       sync.Mutex
	views    []view.Node
	sent     []map[raft.NodeID]uint64
	sentAt   []time.Time
	rates    map[[2]raft.NodeID]float64
	cut      map[[2]raft.NodeID]bool
	slow     map[raft.NodeID]bool
	story    []view.Story
	ops      []view.UserOp
	opCount  int
	ok, unk  int
	limiters map[string]*rate.Limiter
}

// New creates a gateway. ui may be nil.
func New(nodes []Node, ui fs.FS, log *slog.Logger) *Gateway {
	urls := make([]string, len(nodes))
	views := make([]view.Node, len(nodes))
	for i, n := range nodes {
		urls[i] = n.HTTP
		views[i] = view.Node{ID: raft.NodeID(i + 1), Role: "down", Log: []view.Slot{}, CutFrom: []raft.NodeID{}}
	}
	return &Gateway{
		nodes: nodes, log: log, kv: client.New(urls), ui: ui, start: time.Now(),
		http:  &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}},
		views: views, sent: make([]map[raft.NodeID]uint64, len(nodes)), sentAt: make([]time.Time, len(nodes)),
		rates: map[[2]raft.NodeID]float64{}, cut: map[[2]raft.NodeID]bool{}, slow: map[raft.NodeID]bool{},
		limiters: map[string]*rate.Limiter{},
	}
}

// Run polls the servers until ctx ends.
func (g *Gateway) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for i := range g.nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := time.NewTicker(pollEvery)
			defer t.Stop()
			for {
				g.poll(ctx, i)
				select {
				case <-t.C:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	wg.Wait()
}

func (g *Gateway) now() int64 { return time.Since(g.start).Microseconds() }

func (g *Gateway) tell(s view.Story) { // g.mu held
	s.At = g.now()
	if len(g.story) < maxStory {
		g.story = append(g.story, s)
	}
}

func (g *Gateway) poll(ctx context.Context, i int) {
	id := raft.NodeID(i + 1)
	var st server.Status
	ctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	err := g.call(ctx, "GET", g.nodes[i].HTTP+"/status?log=14", nil, &st)

	g.mu.Lock()
	old := g.views[i]
	if err != nil {
		if old.Up {
			g.tell(view.Story{Kind: "crash", Node: id})
		}
		g.views[i] = view.Node{ID: id, Role: "down", Log: []view.Slot{}}
		g.sent[i] = nil
		for k := range g.rates {
			if k[0] == id {
				delete(g.rates, k)
			}
		}
		g.mu.Unlock()
		return
	}
	v := st.Node
	g.views[i] = v
	if old.Up {
		if v.Role == "leader" && old.Role != "leader" {
			g.tell(view.Story{Kind: "leader", Node: id, Term: v.Term})
		} else if v.Role == "candidate" && v.Term > old.Term {
			g.tell(view.Story{Kind: "election", Node: id, Term: v.Term})
		} else if old.Role == "leader" && v.Role != "leader" {
			g.tell(view.Story{Kind: "stepdown", Node: id, Term: v.Term})
		}
	} else if len(g.story) > 0 { // stay quiet about the first start
		g.tell(view.Story{Kind: "restart", Node: id})
	} else if v.Role == "leader" {
		g.tell(view.Story{Kind: "leader", Node: id, Term: v.Term})
	}
	now := time.Now()
	if prev := g.sent[i]; prev != nil {
		dt := now.Sub(g.sentAt[i]).Seconds()
		for to, n := range st.Sent {
			k := [2]raft.NodeID{id, to}
			if n >= prev[to] && dt > 0 {
				g.rates[k] = 0.7*g.rates[k] + 0.3*float64(n-prev[to])/dt
			}
		}
	}
	g.sent[i], g.sentAt[i] = st.Sent, now
	faulty := !old.Up && (g.slow[id] || len(g.cut) > 0)
	g.mu.Unlock()
	if faulty { // a restarted server does not know about the faults in force
		g.applyFaults(context.WithoutCancel(ctx), id)
	}
}

func (g *Gateway) call(ctx context.Context, method, url string, in, out any) error {
	var rd io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return err
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// applyFaults tells the given servers (or all) about cut links and slowness.
func (g *Gateway) applyFaults(ctx context.Context, ids ...raft.NodeID) {
	if len(ids) == 0 {
		for i := range g.nodes {
			ids = append(ids, raft.NodeID(i+1))
		}
	}
	var wg sync.WaitGroup
	for _, id := range ids {
		g.mu.Lock()
		f := server.NetFault{Blocked: []raft.NodeID{}}
		for k := range g.cut {
			if k[0] == id {
				f.Blocked = append(f.Blocked, k[1])
			}
		}
		if g.slow[id] {
			f.DelayMS = slowByMS
		}
		g.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			g.call(ctx, "POST", g.nodes[id-1].HTTP+"/admin/net", f, nil) // a dead server learns on restart
		}()
	}
	wg.Wait()
}

func (g *Gateway) frame(from int) view.Frame {
	g.mu.Lock()
	defer g.mu.Unlock()
	from = min(from, len(g.story))
	f := view.Frame{
		Now: g.now(), Flights: []view.Flight{}, StoryFrom: from,
		Story: append([]view.Story{}, g.story[from:]...), User: append([]view.UserOp{}, g.ops...),
		Confirmed: g.ok, Unknown: g.unk, Violations: []string{}, Traffic: []view.Link{},
	}
	for _, v := range g.views {
		v.Slow = g.slow[v.ID]
		v.CutFrom = []raft.NodeID{}
		for k := range g.cut {
			if k[0] == v.ID {
				v.CutFrom = append(v.CutFrom, k[1])
			}
		}
		slices.Sort(v.CutFrom)
		f.Nodes = append(f.Nodes, v)
	}
	for k, r := range g.rates {
		f.Traffic = append(f.Traffic, view.Link{From: k[0], To: k[1], Rate: r})
	}
	return f
}

// ---- HTTP ----

// Handler returns the gateway's routes.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /kv/{key...}", g.handleKV(kv.Get))
	mux.HandleFunc("PUT /kv/{key...}", g.handleKV(kv.Put))
	mux.HandleFunc("DELETE /kv/{key...}", g.handleKV(kv.Delete))
	mux.HandleFunc("POST /cas/{key...}", g.handleKV(kv.CAS))
	mux.HandleFunc("GET /cluster", func(w http.ResponseWriter, _ *http.Request) {
		server.WriteJSON(w, http.StatusOK, g.frame(0))
	})
	mux.HandleFunc("GET /events", g.handleEvents)
	for name, f := range map[string]func(context.Context, chaosRequest) error{
		"kill": g.kill, "restart": g.restart, "slow": g.setSlow,
		"partition": g.partition, "link": g.link, "heal": g.heal, "reset": g.reset,
	} {
		mux.HandleFunc("POST /chaos/"+name, g.handleChaos(f))
	}
	if g.ui != nil {
		mux.Handle("GET /", http.FileServerFS(g.ui))
	}
	return g.guard(mux)
}

// guard rejects other websites' requests and slows down floods. Without the
// origin check, any page open in the same browser could kill servers.
func (g *Gateway) guard(next http.Handler) http.Handler {
	cross := http.NewCrossOriginProtection()
	return cross.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || strings.HasPrefix(r.URL.Path, "/kv/") {
			ip, _, _ := net.SplitHostPort(r.RemoteAddr)
			g.mu.Lock()
			l := g.limiters[ip]
			if l == nil {
				if len(g.limiters) > 10000 {
					clear(g.limiters)
				}
				l = rate.NewLimiter(50, 100)
				g.limiters[ip] = l
			}
			g.mu.Unlock()
			if !l.Allow() {
				server.WriteJSON(w, http.StatusTooManyRequests, server.Body{Error: "slow_down"})
				return
			}
		}
		next.ServeHTTP(w, r)
	}))
}

func (g *Gateway) handleKV(op kv.Op) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := server.ParseCommand(op, w, r)
		if err != nil {
			server.WriteJSON(w, http.StatusBadRequest, server.Body{Key: c.Key, Error: server.ErrBadRequest + ": " + err.Error()})
			return
		}
		if c.Client == 0 {
			c.Client, c.Seq = rand.Uint64()|1, 1 // so that our own retries are safe
		}
		g.mu.Lock()
		g.opCount++
		n := g.opCount
		start := g.now()
		g.ops = append(g.ops, view.UserOp{N: n, Op: op.String(), Key: c.Key, Value: c.Value, State: "waiting", At: start})
		if len(g.ops) > maxUserOps {
			g.ops = slices.Delete(g.ops, 0, len(g.ops)-maxUserOps)
		}
		g.mu.Unlock()

		ctx, cancel := context.WithTimeout(r.Context(), writeLimit)
		defer cancel()
		ses := g.kv.Resume(c.Client, c.Seq)
		body, code := server.Body{Key: c.Key}, http.StatusOK
		var found bool
		var value string
		switch op {
		case kv.Get:
			if value, found, err = ses.Get(ctx, c.Key); found {
				body.Value = &value
			} else if err == nil {
				body.Found, code = &found, http.StatusNotFound
			}
		case kv.Put:
			err = ses.Put(ctx, c.Key, c.Value)
			found = true
		case kv.Delete:
			found, err = ses.Delete(ctx, c.Key)
			body.Found = &found
		case kv.CAS:
			found, value, err = ses.CompareAndSwap(ctx, c.Key, c.Expect, c.Value)
			body.Swapped = &found
			if !found {
				body.Value, code = &value, http.StatusConflict
			}
		}
		state := "ok"
		if err != nil {
			state = "unknown"
			body, code = server.Body{Key: c.Key, Error: server.ErrUnknownOutcome}, http.StatusGatewayTimeout
			if errors.Is(err, client.ErrSessionExpired) {
				body.Error, code = server.ErrSessionExpired, http.StatusGone
			}
		}
		g.mu.Lock()
		if state == "ok" {
			g.ok++
		} else {
			g.unk++
		}
		for i := range g.ops {
			if g.ops[i].N == n {
				o := &g.ops[i]
				o.State, o.Found, o.Answer, o.Took = state, found, value, g.now()-start
			}
		}
		g.mu.Unlock()
		server.WriteJSON(w, code, body)
	}
}

func (g *Gateway) handleEvents(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil) // refuses other origins by default
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := c.CloseRead(r.Context())
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	from := 0
	for {
		f := g.frame(from)
		from = f.StoryFrom + len(f.Story)
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := wsjson.Write(wctx, c, f)
		cancel()
		if err != nil {
			return
		}
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

// ---- chaos ----

type chaosRequest struct {
	Node  raft.NodeID   `json:"node"`
	Slow  bool          `json:"slow"`
	Group []raft.NodeID `json:"group"`
	A     raft.NodeID   `json:"a"`
	B     raft.NodeID   `json:"b"`
	Cut   bool          `json:"cut"`
}

var errBadNode = errors.New("no such server")

func (g *Gateway) valid(ids ...raft.NodeID) bool {
	for _, id := range ids {
		if id < 1 || int(id) > len(g.nodes) {
			return false
		}
	}
	return len(ids) > 0
}

func (g *Gateway) handleChaos(f func(context.Context, chaosRequest) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var c chaosRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&c); err != nil && !errors.Is(err, io.EOF) {
			server.WriteJSON(w, http.StatusBadRequest, server.Body{Error: server.ErrBadRequest})
			return
		}
		switch err := f(r.Context(), c); {
		case errors.Is(err, errBadNode):
			server.WriteJSON(w, http.StatusBadRequest, server.Body{Error: err.Error()})
		case err != nil:
			g.log.Error("chaos command failed", "path", r.URL.Path, "err", err)
			server.WriteJSON(w, http.StatusBadGateway, server.Body{Error: "agent_unreachable"})
		default:
			server.WriteJSON(w, http.StatusOK, struct{}{})
		}
	}
}

func (g *Gateway) kill(ctx context.Context, c chaosRequest) error {
	if !g.valid(c.Node) {
		return errBadNode
	}
	return g.call(ctx, "POST", g.nodes[c.Node-1].Agent+"/kill", nil, nil)
}

func (g *Gateway) restart(ctx context.Context, c chaosRequest) error {
	if !g.valid(c.Node) {
		return errBadNode
	}
	return g.call(ctx, "POST", g.nodes[c.Node-1].Agent+"/start", nil, nil)
}

func (g *Gateway) setSlow(ctx context.Context, c chaosRequest) error {
	if !g.valid(c.Node) {
		return errBadNode
	}
	g.mu.Lock()
	g.slow[c.Node] = c.Slow
	kind := "slow-off"
	if c.Slow {
		kind = "slow-on"
	}
	g.tell(view.Story{Kind: kind, Node: c.Node})
	g.mu.Unlock()
	g.applyFaults(ctx, c.Node)
	return nil
}

func (g *Gateway) partition(ctx context.Context, c chaosRequest) error {
	if !g.valid(c.Group...) {
		return errBadNode
	}
	g.mu.Lock()
	for a := range g.nodes {
		for b := range g.nodes {
			x, y := raft.NodeID(a+1), raft.NodeID(b+1)
			if slices.Contains(c.Group, x) != slices.Contains(c.Group, y) {
				g.cut[[2]raft.NodeID{x, y}] = true
			}
		}
	}
	g.tell(view.Story{Kind: "partition", Node: c.Group[0], Group: c.Group})
	g.mu.Unlock()
	g.applyFaults(ctx)
	return nil
}

func (g *Gateway) link(ctx context.Context, c chaosRequest) error {
	if !g.valid(c.A, c.B) || c.A == c.B {
		return errBadNode
	}
	g.mu.Lock()
	kind := "link-repaired"
	for _, k := range [][2]raft.NodeID{{c.A, c.B}, {c.B, c.A}} {
		if c.Cut {
			g.cut[k] = true
			kind = "link-cut"
		} else {
			delete(g.cut, k)
		}
	}
	g.tell(view.Story{Kind: kind, Node: c.A, Peer: c.B})
	g.mu.Unlock()
	g.applyFaults(ctx, c.A, c.B)
	return nil
}

func (g *Gateway) heal(ctx context.Context, _ chaosRequest) error {
	g.mu.Lock()
	if len(g.cut) > 0 {
		g.tell(view.Story{Kind: "heal"})
	}
	clear(g.cut)
	g.mu.Unlock()
	g.applyFaults(ctx)
	return nil
}

func (g *Gateway) reset(ctx context.Context, c chaosRequest) error {
	g.mu.Lock()
	clear(g.slow)
	g.mu.Unlock()
	g.heal(ctx, c)
	var err error
	for i := range g.nodes {
		err = errors.Join(err, g.call(ctx, "POST", g.nodes[i].Agent+"/start", nil, nil))
	}
	return err
}
