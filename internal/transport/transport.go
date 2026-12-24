// Package transport moves Raft messages between real servers over gRPC. It
// can also misbehave on request: links can be blocked or slowed down, which is
// how the live console cuts the network without touching the machine's.
package transport

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/transport/peerpb"
)

const (
	queueSize      = 4096
	maxMessageSize = 64 << 20 // snapshots travel as one message
)

type outgoing struct {
	m  *peerpb.Message
	at time.Time
}

type peer struct {
	id      raft.NodeID
	addr    string
	queue   chan outgoing
	blocked atomic.Bool
	sent    atomic.Uint64
}

// Transport connects one server to its peers.
type Transport struct {
	peerpb.UnimplementedPeerServer
	id     raft.NodeID
	peers  map[raft.NodeID]*peer
	delay  atomic.Int64
	recv   func(raft.Message)
	srv    *grpc.Server
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New creates a transport. addrs maps every server, including id, to its
// address. recv is called from many goroutines.
func New(id raft.NodeID, addrs map[raft.NodeID]string, recv func(raft.Message)) *Transport {
	ctx, cancel := context.WithCancel(context.Background())
	t := &Transport{id: id, peers: map[raft.NodeID]*peer{}, recv: recv, ctx: ctx, cancel: cancel}
	for p, a := range addrs {
		if p != id {
			t.peers[p] = &peer{id: p, addr: a, queue: make(chan outgoing, queueSize)}
		}
	}
	t.srv = grpc.NewServer(grpc.MaxRecvMsgSize(maxMessageSize))
	peerpb.RegisterPeerServer(t.srv, t)
	return t
}

// Serve accepts peers on l and starts sending. It returns when l closes.
func (t *Transport) Serve(l net.Listener) error {
	for _, p := range t.peers {
		t.wg.Add(1)
		go t.sendLoop(p)
	}
	return t.srv.Serve(l)
}

// Close stops all traffic.
func (t *Transport) Close() {
	t.cancel()
	t.srv.Stop()
	t.wg.Wait()
}

// Send queues a message. It never blocks: when a peer cannot keep up the
// message is dropped, and Raft sends it again later.
func (t *Transport) Send(m raft.Message) {
	p := t.peers[m.To]
	if p == nil || p.blocked.Load() {
		return
	}
	at := time.Time{}
	if d := t.delay.Load(); d > 0 {
		at = time.Now().Add(time.Duration(d))
	}
	select {
	case p.queue <- outgoing{encode(m), at}:
		p.sent.Add(1)
	default:
	}
}

// Fault sets which peers are unreachable and how long messages are held back.
func (t *Transport) Fault(blocked []raft.NodeID, delay time.Duration) {
	set := map[raft.NodeID]bool{}
	for _, id := range blocked {
		set[id] = true
	}
	for id, p := range t.peers {
		p.blocked.Store(set[id])
	}
	t.delay.Store(int64(delay))
}

// Sent returns how many messages were queued for each peer.
func (t *Transport) Sent() map[raft.NodeID]uint64 {
	out := map[raft.NodeID]uint64{}
	for id, p := range t.peers {
		out[id] = p.sent.Load()
	}
	return out
}

func (t *Transport) sendLoop(p *peer) {
	defer t.wg.Done()
	conn, err := grpc.NewClient("passthrough:///"+p.addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithNoProxy(),
		// Reconnect fast: a restarted server should rejoin within one election.
		grpc.WithConnectParams(grpc.ConnectParams{
			Backoff:           backoff.Config{BaseDelay: 50 * time.Millisecond, Multiplier: 1.5, Jitter: 0.2, MaxDelay: 500 * time.Millisecond},
			MinConnectTimeout: time.Second,
		}))
	if err != nil {
		return
	}
	defer conn.Close()
	client := peerpb.NewPeerClient(conn)
	for t.ctx.Err() == nil {
		stream, err := client.Deliver(t.ctx, grpc.WaitForReady(true))
		if err != nil {
			continue
		}
		t.pump(p, stream)
	}
}

func (t *Transport) pump(p *peer, stream grpc.ClientStreamingClient[peerpb.Message, peerpb.Closed]) {
	for {
		select {
		case <-stream.Context().Done():
			return
		case o := <-p.queue:
			if !o.at.IsZero() {
				select {
				case <-time.After(time.Until(o.at)):
				case <-t.ctx.Done():
					return
				}
			}
			if p.blocked.Load() {
				continue
			}
			if stream.Send(o.m) != nil {
				return
			}
		}
	}
}

// Deliver implements the gRPC service.
func (t *Transport) Deliver(s grpc.ClientStreamingServer[peerpb.Message, peerpb.Closed]) error {
	for {
		pm, err := s.Recv()
		if err != nil {
			return err
		}
		m := decode(pm)
		if p := t.peers[m.From]; p == nil || p.blocked.Load() || m.Type > raft.MsgSnap || (m.Type == raft.MsgSnap && m.Snapshot == nil) {
			continue
		}
		t.recv(m)
	}
}

func encode(m raft.Message) *peerpb.Message {
	pm := &peerpb.Message{
		Type: uint32(m.Type), From: uint64(m.From), To: uint64(m.To), Term: m.Term,
		LogIndex: m.LogIndex, LogTerm: m.LogTerm, Commit: m.Commit,
		Match: m.Match, Hint: m.Hint, Reject: m.Reject, Round: m.Round,
	}
	for _, e := range m.Entries {
		pm.Entries = append(pm.Entries, &peerpb.Entry{Index: e.Index, Term: e.Term, Data: e.Data})
	}
	if s := m.Snapshot; s != nil {
		pm.Snapshot = &peerpb.Snapshot{Index: s.Index, Term: s.Term, Data: s.Data}
	}
	return pm
}

func decode(pm *peerpb.Message) raft.Message {
	m := raft.Message{
		Type: raft.MsgType(pm.Type), From: raft.NodeID(pm.From), To: raft.NodeID(pm.To), Term: pm.Term,
		LogIndex: pm.LogIndex, LogTerm: pm.LogTerm, Commit: pm.Commit,
		Match: pm.Match, Hint: pm.Hint, Reject: pm.Reject, Round: pm.Round,
	}
	for _, e := range pm.Entries {
		m.Entries = append(m.Entries, raft.Entry{Index: e.Index, Term: e.Term, Data: e.Data})
	}
	if s := pm.Snapshot; s != nil {
		m.Snapshot = &raft.Snapshot{Index: s.Index, Term: s.Term, Data: s.Data}
	}
	return m
}
