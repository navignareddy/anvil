package storage

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"strings"

	"github.com/navignareddy/anvil/internal/raft"
)

// On-disk layout, one directory per server:
//
//	wal-<n>.log    records: length u32 | crc32c u32 | type u8 | payload
//	snap-<i>.snap  one record holding index, term and state machine data
//
// An entry record at index i replaces anything previously logged at i or
// later, so truncating a conflicting suffix never rewrites the file.
const (
	recHardState byte = 1
	recEntry     byte = 2
	recSnapshot  byte = 3

	headerSize = 9
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Options tunes a WAL.
type Options struct {
	// NoFlush makes Save return before the log is on disk. This is unsafe on
	// purpose: the test suite uses it to prove that lost writes are detected.
	NoFlush bool
	// OnFlush, if set, wraps each flush of the log, for timing.
	OnFlush func(flush func() error) error
}

// State is what a server recovers at startup.
type State struct {
	HardState raft.HardState
	Snapshot  raft.Snapshot
	Entries   []raft.Entry
}

// WAL is the durable half of a Raft server.
type WAL struct {
	fs   FS
	opts Options
	seq  uint64
	f    File
	hs   raft.HardState
	snap uint64
	buf  []byte
}

// Open recovers state from fs, creating a new log when the directory is empty.
func Open(fs FS, opts Options) (*WAL, State, error) {
	w := &WAL{fs: fs, opts: opts}
	var st State
	names, err := fs.List()
	if err != nil {
		return nil, st, err
	}

	haveLog := false
	for _, n := range names {
		var id uint64
		switch {
		case strings.HasSuffix(n, ".tmp"):
			// A file that was still being written when the server died.
			if err := fs.Remove(n); err != nil {
				return nil, st, err
			}
		case scan(n, "snap-%d.snap", &id) && id > st.Snapshot.Index:
			b, err := fs.ReadFile(n)
			if err != nil {
				return nil, st, err
			}
			// Snapshots are flushed before they are renamed into place, so a
			// damaged one is real corruption, not a torn write.
			s, err := decodeSnapshot(b)
			if err != nil {
				return nil, st, fmt.Errorf("%s: %w", n, err)
			}
			st.Snapshot = s
		case scan(n, "wal-%d.log", &id) && (id > w.seq || !haveLog):
			w.seq, haveLog = id, true
		}
	}
	w.snap = st.Snapshot.Index

	if !haveLog {
		return w, st, w.rewrite(raft.HardState{}, nil)
	}
	data, err := fs.ReadFile(w.name(w.seq))
	if err != nil {
		return nil, st, err
	}
	good := 0
	for {
		typ, payload, n, ok := nextRecord(data[good:])
		if !ok {
			break // the torn end of the last write; nothing here was confirmed
		}
		good += n
		switch typ {
		case recHardState:
			st.HardState = raft.HardState{
				Term: binary.LittleEndian.Uint64(payload),
				Vote: raft.NodeID(binary.LittleEndian.Uint64(payload[8:])),
			}
		case recEntry:
			e := raft.Entry{Index: binary.LittleEndian.Uint64(payload), Term: binary.LittleEndian.Uint64(payload[8:])}
			if len(payload) > 16 {
				e.Data = append([]byte(nil), payload[16:]...)
			}
			if k := len(st.Entries); k > 0 {
				first := st.Entries[0].Index
				if e.Index < first {
					st.Entries = st.Entries[:0]
				} else if e.Index <= st.Entries[k-1].Index {
					st.Entries = st.Entries[:e.Index-first]
				}
			}
			st.Entries = append(st.Entries, e)
		}
	}
	st.Entries = afterSnapshot(st.Entries, st.Snapshot)
	w.hs = st.HardState
	if w.f, err = fs.OpenAppend(w.name(w.seq), int64(good)); err != nil {
		return nil, st, err
	}
	return w, st, w.flush(w.f)
}

// afterSnapshot keeps the entries that continue the snapshot. If the log does
// not contain the snapshot's own last entry it belongs to another history.
func afterSnapshot(es []raft.Entry, s raft.Snapshot) []raft.Entry {
	if len(es) == 0 || s.Index < es[0].Index {
		if len(es) > 0 && es[0].Index != s.Index+1 {
			return nil
		}
		return es
	}
	at := s.Index - es[0].Index
	if at >= uint64(len(es)) || es[at].Term != s.Term {
		return nil
	}
	return es[at+1:]
}

func scan(name, format string, id *uint64) bool {
	n, err := fmt.Sscanf(name, format, id)
	return err == nil && n == 1 && fmt.Sprintf(format, *id) == name
}

func (w *WAL) name(seq uint64) string { return fmt.Sprintf("wal-%d.log", seq) }

func (w *WAL) flush(f File) error {
	if w.opts.OnFlush != nil {
		return w.opts.OnFlush(f.Sync)
	}
	return f.Sync()
}

// Save appends a batch and flushes it. Nothing may be acknowledged before it
// returns.
func (w *WAL) Save(hs *raft.HardState, entries []raft.Entry) error {
	if hs == nil && len(entries) == 0 {
		return nil
	}
	w.buf = w.buf[:0]
	if hs != nil {
		w.hs = *hs
		w.buf = appendHardState(w.buf, *hs)
	}
	for _, e := range entries {
		w.buf = appendEntry(w.buf, e)
	}
	if _, err := w.f.Write(w.buf); err != nil {
		return err
	}
	if w.opts.NoFlush {
		return nil
	}
	return w.flush(w.f)
}

// SaveSnapshot stores s and starts a new log holding only entries after it.
// A crash at any point leaves either the old pair or the new one usable.
func (w *WAL) SaveSnapshot(s raft.Snapshot, rest []raft.Entry) error {
	name := fmt.Sprintf("snap-%d.snap", s.Index)
	if err := w.writeAtomic(name, encodeSnapshot(s)); err != nil {
		return err
	}
	old, oldSnap := w.seq, w.snap
	w.snap = s.Index
	if err := w.rewrite(w.hs, rest); err != nil {
		return err
	}
	if err := w.fs.Remove(w.name(old)); err != nil {
		return err
	}
	if oldSnap > 0 && oldSnap != s.Index {
		return w.fs.Remove(fmt.Sprintf("snap-%d.snap", oldSnap))
	}
	return nil
}

func (w *WAL) rewrite(hs raft.HardState, entries []raft.Entry) error {
	if w.f != nil {
		w.f.Close()
	}
	w.seq++
	b := appendHardState(nil, hs)
	for _, e := range entries {
		b = appendEntry(b, e)
	}
	if err := w.writeAtomic(w.name(w.seq), b); err != nil {
		return err
	}
	var err error
	w.f, err = w.fs.OpenAppend(w.name(w.seq), int64(len(b)))
	return err
}

func (w *WAL) writeAtomic(name string, b []byte) error {
	f, err := w.fs.Create(name + ".tmp")
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = w.flush(f)
	}
	f.Close()
	if err != nil {
		return err
	}
	if err := w.fs.Rename(name+".tmp", name); err != nil {
		return err
	}
	return w.fs.SyncDir()
}

// Close releases the log file.
func (w *WAL) Close() error { return w.f.Close() }

// ---- encoding ----

func appendRecord(b []byte, typ byte, write func([]byte) []byte) []byte {
	at := len(b)
	b = append(b, make([]byte, 8)...)
	b = append(b, typ)
	b = write(b)
	binary.LittleEndian.PutUint32(b[at:], uint32(len(b)-at-headerSize))
	binary.LittleEndian.PutUint32(b[at+4:], crc32.Checksum(b[at+8:], castagnoli))
	return b
}

func appendHardState(b []byte, hs raft.HardState) []byte {
	return appendRecord(b, recHardState, func(b []byte) []byte {
		b = binary.LittleEndian.AppendUint64(b, hs.Term)
		return binary.LittleEndian.AppendUint64(b, uint64(hs.Vote))
	})
}

func appendEntry(b []byte, e raft.Entry) []byte {
	return appendRecord(b, recEntry, func(b []byte) []byte {
		b = binary.LittleEndian.AppendUint64(b, e.Index)
		b = binary.LittleEndian.AppendUint64(b, e.Term)
		return append(b, e.Data...)
	})
}

func encodeSnapshot(s raft.Snapshot) []byte {
	return appendRecord(nil, recSnapshot, func(b []byte) []byte {
		b = binary.LittleEndian.AppendUint64(b, s.Index)
		b = binary.LittleEndian.AppendUint64(b, s.Term)
		return append(b, s.Data...)
	})
}

var errCorrupt = errors.New("storage: checksum mismatch")

func decodeSnapshot(b []byte) (raft.Snapshot, error) {
	typ, p, _, ok := nextRecord(b)
	if !ok || typ != recSnapshot {
		return raft.Snapshot{}, errCorrupt
	}
	return raft.Snapshot{
		Index: binary.LittleEndian.Uint64(p),
		Term:  binary.LittleEndian.Uint64(p[8:]),
		Data:  append([]byte(nil), p[16:]...),
	}, nil
}

func nextRecord(b []byte) (typ byte, payload []byte, size int, ok bool) {
	if len(b) < headerSize {
		return 0, nil, 0, false
	}
	n := int(binary.LittleEndian.Uint32(b))
	typ = b[8]
	if n < 16 || n > len(b)-headerSize || crc32.Checksum(b[8:headerSize+n], castagnoli) != binary.LittleEndian.Uint32(b[4:]) {
		return 0, nil, 0, false
	}
	return typ, b[headerSize : headerSize+n], headerSize + n, true
}
