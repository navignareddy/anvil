// Package server runs one real Anvil server: the replica from package replica
// on a real clock, a real disk and a real network, with an HTTP API.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/navignareddy/anvil/internal/kv"
	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/replica"
	"github.com/navignareddy/anvil/internal/storage"
	"github.com/navignareddy/anvil/internal/transport"
	"github.com/navignareddy/anvil/internal/view"
)

// Limits on what a client may send.
const (
	MaxKey         = 256
	MaxValue       = 64 << 10
	requestTimeout = 3 * time.Second
	maxBatch       = 1024
)

// Request and response headers of the HTTP API.
const (
	HeaderClient = "Anvil-Client" // random non-zero number, one per client
	HeaderSeq    = "Anvil-Seq"    // 1, 2, 3... per client; repeat it when retrying
)

// Config configures a server.
type Config struct {
	ID       raft.NodeID
	Peers    map[raft.NodeID]string // gRPC addresses, including ID
	HTTPAddr string
	Dir      string
	Tick     time.Duration // default 10ms; election timeout is 15 to 30 ticks

	SnapshotEvery uint64
	Chaos         bool // accept POST /admin/net
}

// Status is what GET /status returns.
type Status struct {
	view.Node
	Sent map[raft.NodeID]uint64 `json:"sent"`
}

type metrics struct {
	reg                                          *prometheus.Registry
	term, leader, commit, applied, keys, snapped prometheus.Gauge
	elections                                    prometheus.Counter
	flush, batch                                 prometheus.Histogram
	requests                                     *prometheus.HistogramVec
}

func newMetrics(id raft.NodeID) *metrics {
	reg := prometheus.NewRegistry()
	f := promauto.With(prometheus.WrapRegistererWith(prometheus.Labels{"node": fmt.Sprintf("N%d", id)}, reg))
	g := func(name, help string) prometheus.Gauge {
		return f.NewGauge(prometheus.GaugeOpts{Name: "anvil_" + name, Help: help})
	}
	return &metrics{
		reg:       reg,
		term:      g("term", "Current Raft term."),
		leader:    g("is_leader", "1 while this server leads."),
		commit:    g("commit_index", "Newest log index known to be on a majority."),
		applied:   g("applied_index", "Newest log index applied to the store."),
		keys:      g("keys", "Keys in the store."),
		snapped:   g("snapshot_index", "Log index covered by the newest snapshot."),
		elections: f.NewCounter(prometheus.CounterOpts{Name: "anvil_elections_started_total", Help: "Elections this server started."}),
		flush: f.NewHistogram(prometheus.HistogramOpts{Name: "anvil_flush_seconds", Help: "Time to flush the log to disk.",
			Buckets: prometheus.ExponentialBuckets(0.0001, 2, 14)}),
		batch: f.NewHistogram(prometheus.HistogramOpts{Name: "anvil_batch_inputs", Help: "Inputs handled per disk flush.",
			Buckets: prometheus.ExponentialBuckets(1, 2, 11)}),
		requests: f.NewHistogramVec(prometheus.HistogramOpts{Name: "anvil_request_seconds", Help: "Client request latency on the leader.",
			Buckets: prometheus.ExponentialBuckets(0.0002, 2, 14)}, []string{"op", "result"}),
	}
}

// Server is a running Anvil server.
type Server struct {
	cfg     Config
	log     *slog.Logger
	net     *transport.Transport
	inputs  chan func(*replica.Replica)
	waiting map[uint64]chan replica.Reply // owned by the loop
	token   uint64
	status  atomic.Pointer[view.Node]
	metrics *metrics
}

// Run starts a server and blocks until ctx ends or the disk fails.
func Run(ctx context.Context, cfg Config, log *slog.Logger) error {
	if cfg.Tick == 0 {
		cfg.Tick = 10 * time.Millisecond
	}
	if cfg.SnapshotEvery == 0 {
		cfg.SnapshotEvery = 20000
	}
	fs, err := storage.NewDirFS(cfg.Dir)
	if err != nil {
		return err
	}
	s := &Server{
		cfg: cfg, log: log, inputs: make(chan func(*replica.Replica), 8192),
		waiting: map[uint64]chan replica.Reply{}, metrics: newMetrics(cfg.ID),
	}
	s.net = transport.New(cfg.ID, cfg.Peers, func(m raft.Message) {
		select {
		case s.inputs <- func(r *replica.Replica) { r.Step(m) }:
		case <-ctx.Done():
		}
	})

	peers := make([]raft.NodeID, 0, len(cfg.Peers))
	for id := range cfg.Peers {
		peers = append(peers, id)
	}
	rep, err := replica.Open(replica.Config{
		Raft: raft.Config{ID: cfg.ID, Peers: peers, ElectionTicks: 15, HeartbeatTicks: 5, Rand: rand.IntN, Trace: s.trace},
		FS:   fs, SnapshotEvery: cfg.SnapshotEvery, KeepEntries: cfg.SnapshotEvery / 2,
		Send: s.net.Send,
		Reply: func(r replica.Reply) {
			if ch, ok := s.waiting[r.Token]; ok {
				delete(s.waiting, r.Token)
				ch <- r
			}
		},
		OnFlush: func(flush func() error) error {
			t := time.Now()
			err := flush()
			s.metrics.flush.Observe(time.Since(t).Seconds())
			return err
		},
	})
	if err != nil {
		return err
	}
	defer rep.Close()
	s.publish(rep)

	peerL, err := net.Listen("tcp", cfg.Peers[cfg.ID])
	if err != nil {
		return err
	}
	httpL, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return err
	}
	hs := &http.Server{Handler: s.routes(), ReadHeaderTimeout: 5 * time.Second}
	errs := make(chan error, 3)
	go func() { errs <- s.net.Serve(peerL) }()
	go func() { errs <- hs.Serve(httpL) }()
	loopCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); errs <- s.loop(loopCtx, rep) }()
	log.Info("serving", "node", cfg.ID, "http", cfg.HTTPAddr, "peer", cfg.Peers[cfg.ID], "dir", cfg.Dir)

	select {
	case err = <-errs:
	case <-ctx.Done():
	}
	stop()
	<-done // the disk must be idle before it is closed
	hs.Close()
	s.net.Close()
	return err
}

// loop owns the replica. Everything that arrives while a flush is running is
// handled together and shares the next flush.
func (s *Server) loop(ctx context.Context, rep *replica.Replica) error {
	ticker := time.NewTicker(s.cfg.Tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			rep.Tick()
		case f := <-s.inputs:
			f(rep)
			n := 1
		drain:
			for ; n < maxBatch; n++ {
				select {
				case f := <-s.inputs:
					f(rep)
				default:
					break drain
				}
			}
			s.metrics.batch.Observe(float64(n))
		}
		if err := rep.Flush(); err != nil {
			// Without a working disk this server cannot keep its promises.
			return fmt.Errorf("disk failed, stopping: %w", err)
		}
		s.publish(rep)
	}
}

func (s *Server) publish(rep *replica.Replica) {
	st := rep.Status()
	v := &view.Node{
		ID: st.ID, Up: true, Role: st.Role.String(), Term: st.Term, Leader: st.Leader, Votes: st.Votes,
		Commit: st.Commit, Last: st.LastIndex, Snap: st.SnapIndex, Keys: rep.Store().Len(), CutFrom: []raft.NodeID{},
	}
	s.status.Store(v)
	m := s.metrics
	m.term.Set(float64(st.Term))
	m.commit.Set(float64(st.Commit))
	m.applied.Set(float64(st.Applied))
	m.snapped.Set(float64(st.SnapIndex))
	m.keys.Set(float64(v.Keys))
	lead := 0.0
	if st.Role == raft.Leader {
		lead = 1
	}
	m.leader.Set(lead)
}

func (s *Server) trace(e raft.Event) {
	if e.Kind == raft.EvElectionStarted {
		s.metrics.elections.Inc()
	}
	s.log.Info(string(e.Kind), "node", e.Node, "term", e.Term, "peer", e.Peer, "index", e.Index)
}

// ---- HTTP ----

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /kv/{key...}", s.handleKV(kv.Get))
	mux.HandleFunc("PUT /kv/{key...}", s.handleKV(kv.Put))
	mux.HandleFunc("DELETE /kv/{key...}", s.handleKV(kv.Delete))
	mux.HandleFunc("POST /cas/{key...}", s.handleKV(kv.CAS))
	mux.HandleFunc("GET /status", s.handleStatus)
	mux.Handle("GET /metrics", promhttp.HandlerFor(s.metrics.reg, promhttp.HandlerOpts{}))
	if s.cfg.Chaos {
		mux.HandleFunc("POST /admin/net", s.handleNet)
	}
	return mux
}

// Body is the JSON every key request returns.
type Body struct {
	Key     string      `json:"key"`
	Value   *string     `json:"value,omitempty"`
	Found   *bool       `json:"found,omitempty"`
	Swapped *bool       `json:"swapped,omitempty"`
	Error   string      `json:"error,omitempty"`
	Leader  raft.NodeID `json:"leader,omitempty"`
}

// Values of Body.Error.
const (
	ErrNotLeader      = "not_leader"      // no effect; ask Leader instead
	ErrUnknownOutcome = "unknown_outcome" // may still happen; retry with the same request ID
	ErrSessionExpired = "session_expired" // this client was forgotten; do not retry
	ErrBadRequest     = "bad_request"
)

// WriteJSON sends v with a status code.
func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// ParseCommand reads a key request. It is shared with the gateway.
func ParseCommand(op kv.Op, w http.ResponseWriter, r *http.Request) (kv.Command, error) {
	c := kv.Command{Op: op, Key: r.PathValue("key")}
	if c.Key == "" || len(c.Key) > MaxKey {
		return c, fmt.Errorf("the key must have 1 to %d bytes", MaxKey)
	}
	if op == kv.Put || op == kv.CAS {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2*MaxValue+1024))
		if err != nil {
			return c, fmt.Errorf("the value may have at most %d bytes", MaxValue)
		}
		c.Value = string(b)
		if op == kv.CAS {
			var in struct{ Expect, Value string }
			if err := json.Unmarshal(b, &in); err != nil {
				return c, errors.New(`send {"expect": "...", "value": "..."}`)
			}
			c.Expect, c.Value = in.Expect, in.Value
		}
		if len(c.Value) > MaxValue || len(c.Expect) > MaxValue {
			return c, fmt.Errorf("the value may have at most %d bytes", MaxValue)
		}
	}
	id, seq := r.Header.Get(HeaderClient), r.Header.Get(HeaderSeq)
	if op == kv.Get || (id == "" && seq == "") {
		return c, nil
	}
	var err1, err2 error
	c.Client, err1 = strconv.ParseUint(id, 10, 64)
	c.Seq, err2 = strconv.ParseUint(seq, 10, 64)
	if err1 != nil || err2 != nil || c.Client == 0 || c.Seq == 0 {
		return c, fmt.Errorf("%s and %s must both be positive numbers", HeaderClient, HeaderSeq)
	}
	return c, nil
}

func (s *Server) handleKV(op kv.Op) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		start := time.Now()
		c, err := ParseCommand(op, w, req)
		if err != nil {
			WriteJSON(w, http.StatusBadRequest, Body{Key: c.Key, Error: ErrBadRequest + ": " + err.Error()})
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), requestTimeout)
		defer cancel()
		rep, ok := s.submit(ctx, c)
		result := "timeout"
		if ok {
			result = [...]string{"done", "not_leader", "unknown"}[rep.Status]
		}
		s.metrics.requests.WithLabelValues(op.String(), result).Observe(time.Since(start).Seconds())
		code, body := Respond(c, rep, ok)
		WriteJSON(w, code, body)
	}
}

// Respond maps a reply to HTTP. ok is false when no reply came in time.
func Respond(c kv.Command, rep replica.Reply, ok bool) (int, Body) {
	b := Body{Key: c.Key}
	switch {
	case !ok || rep.Status == replica.Unknown:
		b.Error = ErrUnknownOutcome
		return http.StatusGatewayTimeout, b
	case rep.Status == replica.NotLeader:
		b.Error, b.Leader = ErrNotLeader, rep.Leader
		return http.StatusMisdirectedRequest, b
	case rep.Result.Expired:
		b.Error = ErrSessionExpired
		return http.StatusGone, b
	}
	res := rep.Result
	switch c.Op {
	case kv.Get:
		if !res.OK {
			b.Found = &res.OK
			return http.StatusNotFound, b
		}
		b.Value = &res.Value
	case kv.Delete:
		b.Found = &res.OK
	case kv.CAS:
		b.Swapped = &res.OK
		if !res.OK {
			b.Value = &res.Value
			return http.StatusConflict, b
		}
	}
	return http.StatusOK, b
}

func (s *Server) submit(ctx context.Context, c kv.Command) (replica.Reply, bool) {
	ch := make(chan replica.Reply, 1)
	var token uint64
	select {
	case s.inputs <- func(r *replica.Replica) {
		s.token++
		token = s.token
		s.waiting[token] = ch
		r.Submit(token, c)
	}:
	case <-ctx.Done():
		return replica.Reply{}, false
	}
	select {
	case rep := <-ch:
		return rep, true
	case <-ctx.Done():
		// Runs after the submit closure above, on the loop.
		select {
		case s.inputs <- func(*replica.Replica) { delete(s.waiting, token) }:
		default:
		}
		return replica.Reply{}, false
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, req *http.Request) {
	st := Status{Node: *s.status.Load(), Sent: s.net.Sent()}
	st.Log = []view.Slot{}
	if n, _ := strconv.Atoi(req.URL.Query().Get("log")); n > 0 {
		ch := make(chan []view.Slot, 1)
		select {
		case s.inputs <- func(r *replica.Replica) { ch <- view.Log(r.Tail(min(n, 64))) }:
			select {
			case st.Log = <-ch:
			case <-time.After(200 * time.Millisecond):
			}
		default:
		}
	}
	WriteJSON(w, http.StatusOK, st)
}

// NetFault is the body of POST /admin/net.
type NetFault struct {
	Blocked []raft.NodeID `json:"blocked"`
	DelayMS int           `json:"delay_ms"`
}

func (s *Server) handleNet(w http.ResponseWriter, req *http.Request) {
	var f NetFault
	if err := json.NewDecoder(req.Body).Decode(&f); err != nil {
		WriteJSON(w, http.StatusBadRequest, Body{Error: ErrBadRequest})
		return
	}
	s.net.Fault(f.Blocked, time.Duration(f.DelayMS)*time.Millisecond)
	WriteJSON(w, http.StatusOK, f)
}
