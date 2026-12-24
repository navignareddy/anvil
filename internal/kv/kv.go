// Package kv is the replicated state machine: a map of keys to values plus the
// table that makes retried writes take effect once.
package kv

import (
	"encoding/binary"
	"errors"
	"hash/fnv"
	"slices"
)

// Op is a client operation.
type Op uint8

// Operations. Get never enters the log; it is served through ReadIndex.
const (
	Get Op = iota
	Put
	Delete
	CAS // compare-and-swap: write Value only if the current value is Expect
)

func (o Op) String() string { return [...]string{"get", "put", "delete", "cas"}[o] }

// Command is one client request.
//
// Client and Seq form the request ID. A client numbers its writes 1, 2, 3...
// and reuses the same number when it retries, so the store can recognise a
// write it has already applied. Client 0 opts out: its writes apply every
// time they arrive.
type Command struct {
	Op     Op
	Client uint64
	Seq    uint64
	Key    string
	Value  string
	Expect string
}

// Result is the outcome of an applied command.
type Result struct {
	OK    bool // for CAS: whether the swap happened; for Get: whether the key exists
	Value string
	// Expired means the store no longer remembers this client, so it cannot
	// tell whether the write already happened. The client must not retry.
	Expired bool
}

// MaxSessions bounds the request ID table. When it is full the client that
// has been quiet longest is forgotten.
const MaxSessions = 4096

type session struct {
	seq    uint64
	index  uint64 // log index of the last write, for eviction
	result Result
}

// Store is the state machine. Every server applies the same commands in the
// same order and must end up with identical bytes.
type Store struct {
	data     map[string]string
	sessions map[uint64]session

	// SkipDedup ignores request IDs. Unsafe on purpose; see raft.Unsafe.
	SkipDedup bool
}

// New returns an empty store.
func New() *Store {
	return &Store{data: map[string]string{}, sessions: map[uint64]session{}}
}

// Get reads a key.
func (s *Store) Get(key string) (string, bool) {
	v, ok := s.data[key]
	return v, ok
}

// Len returns the number of keys.
func (s *Store) Len() int { return len(s.data) }

// Apply executes the command stored at a log index.
func (s *Store) Apply(index uint64, c Command) Result {
	dedup := c.Client != 0 && !s.SkipDedup
	if dedup {
		last, known := s.sessions[c.Client]
		switch {
		case known && c.Seq == last.seq:
			return last.result // a retry: repeat the answer, not the write
		case known && c.Seq < last.seq, !known && c.Seq > 1:
			return Result{Expired: true}
		}
	}
	var res Result
	switch c.Op {
	case Put:
		s.data[c.Key] = c.Value
		res.OK = true
	case Delete:
		_, res.OK = s.data[c.Key]
		delete(s.data, c.Key)
	case CAS:
		cur, ok := s.data[c.Key]
		if ok && cur == c.Expect {
			s.data[c.Key] = c.Value
			res.OK = true
		} else {
			res.Value = cur
		}
	}
	if dedup {
		if _, known := s.sessions[c.Client]; !known && len(s.sessions) >= MaxSessions {
			s.evictOldest()
		}
		s.sessions[c.Client] = session{seq: c.Seq, index: index, result: res}
	}
	return res
}

func (s *Store) evictOldest() {
	var oldest uint64
	first := true
	for id, ses := range s.sessions {
		if first || ses.index < s.sessions[oldest].index {
			oldest, first = id, false // indexes are unique, so map order is irrelevant
		}
	}
	delete(s.sessions, oldest)
}

// Hash fingerprints the whole state, to compare servers.
func (s *Store) Hash() uint64 {
	h := fnv.New64a()
	h.Write(s.Snapshot())
	return h.Sum64()
}

// ---- encoding ----

func appendString(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

type reader struct {
	b   []byte
	bad bool
}

func (r *reader) uint() uint64 {
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		r.bad = true
		return 0
	}
	r.b = r.b[n:]
	return v
}

func (r *reader) string() string {
	n := r.uint()
	if r.bad || n > uint64(len(r.b)) {
		r.bad = true
		return ""
	}
	s := string(r.b[:n])
	r.b = r.b[n:]
	return s
}

var errDecode = errors.New("kv: malformed data")

// Encode serialises a command for the log.
func (c Command) Encode() []byte {
	b := make([]byte, 0, 16+len(c.Key)+len(c.Value)+len(c.Expect))
	b = append(b, byte(c.Op))
	b = binary.AppendUvarint(b, c.Client)
	b = binary.AppendUvarint(b, c.Seq)
	b = appendString(b, c.Key)
	b = appendString(b, c.Value)
	return appendString(b, c.Expect)
}

// DecodeCommand is the inverse of Encode.
func DecodeCommand(b []byte) (Command, error) {
	if len(b) == 0 || Op(b[0]) > CAS {
		return Command{}, errDecode
	}
	r := reader{b: b[1:]}
	c := Command{Op: Op(b[0]), Client: r.uint(), Seq: r.uint(), Key: r.string(), Value: r.string(), Expect: r.string()}
	if r.bad || len(r.b) != 0 {
		return Command{}, errDecode
	}
	return c, nil
}

func sortedKeys[K ~string | ~uint64, V any](m map[K]V) []K {
	ks := make([]K, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// Snapshot serialises the state. Equal stores give equal bytes.
func (s *Store) Snapshot() []byte {
	b := binary.AppendUvarint(nil, uint64(len(s.data)))
	for _, k := range sortedKeys(s.data) {
		b = appendString(b, k)
		b = appendString(b, s.data[k])
	}
	b = binary.AppendUvarint(b, uint64(len(s.sessions)))
	for _, id := range sortedKeys(s.sessions) {
		ses := s.sessions[id]
		b = binary.AppendUvarint(b, id)
		b = binary.AppendUvarint(b, ses.seq)
		b = binary.AppendUvarint(b, ses.index)
		flags := uint64(0)
		if ses.result.OK {
			flags = 1
		}
		b = binary.AppendUvarint(b, flags)
		b = appendString(b, ses.result.Value)
	}
	return b
}

// Restore replaces the state with a snapshot.
func (s *Store) Restore(b []byte) error {
	r := reader{b: b}
	data := map[string]string{}
	for n := r.uint(); n > 0 && !r.bad; n-- {
		k := r.string()
		data[k] = r.string()
	}
	sessions := map[uint64]session{}
	for n := r.uint(); n > 0 && !r.bad; n-- {
		id := r.uint()
		sessions[id] = session{seq: r.uint(), index: r.uint(), result: Result{OK: r.uint() == 1, Value: r.string()}}
	}
	if r.bad || len(r.b) != 0 {
		return errDecode
	}
	s.data, s.sessions = data, sessions
	return nil
}
