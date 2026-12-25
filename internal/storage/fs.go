// Package storage keeps a server's Raft state on disk: a checksummed
// write-ahead log plus snapshots.
//
// It talks to the disk through a small FS interface. Real servers use the
// operating system; the simulator uses MemFS, which forgets everything that
// was not flushed when a server "loses power". Killing a real process cannot
// test that, because the operating system still holds the unflushed bytes.
package storage

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
)

// FS is the part of a file system the log needs. All names are flat.
type FS interface {
	Create(name string) (File, error)                 // truncates
	OpenAppend(name string, size int64) (File, error) // cuts the file to size first
	ReadFile(name string) ([]byte, error)
	Rename(from, to string) error
	Remove(name string) error
	List() ([]string, error)
	// SyncDir makes creations, renames and removals durable.
	SyncDir() error
}

// File is an append-only file.
type File interface {
	io.Writer
	Sync() error
	Close() error
}

// ErrPowerLoss is returned by MemFS once its machine has lost power.
var ErrPowerLoss = errors.New("storage: power lost")

// DirFS is an FS rooted at a real directory.
type DirFS string

// NewDirFS creates the directory if needed.
func NewDirFS(dir string) (DirFS, error) {
	return DirFS(dir), os.MkdirAll(dir, 0o755)
}

func (d DirFS) path(name string) string { return filepath.Join(string(d), name) }

// Create implements FS.
func (d DirFS) Create(name string) (File, error) { return os.Create(d.path(name)) }

// OpenAppend implements FS.
func (d DirFS) OpenAppend(name string, size int64) (File, error) {
	f, err := os.OpenFile(d.path(name), os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	if err = f.Truncate(size); err == nil {
		if _, err = f.Seek(size, io.SeekStart); err == nil {
			return f, nil
		}
	}
	f.Close()
	return nil, err
}

// ReadFile implements FS.
func (d DirFS) ReadFile(name string) ([]byte, error) { return os.ReadFile(d.path(name)) }

// Rename implements FS.
func (d DirFS) Rename(from, to string) error { return os.Rename(d.path(from), d.path(to)) }

// Remove implements FS.
func (d DirFS) Remove(name string) error { return os.Remove(d.path(name)) }

// List implements FS.
func (d DirFS) List() ([]string, error) {
	es, err := os.ReadDir(string(d))
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names, err
}

// SyncDir implements FS.
func (d DirFS) SyncDir() error {
	f, err := os.Open(string(d))
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// MemFS is a simulated disk with a volatile cache in front of it.
type MemFS struct {
	cached  map[string]*memInode // what a running process sees
	durable map[string]*memInode // directory entries that survive power loss
	dead    bool

	// SyncsUntilPowerLoss, when positive, counts down on every file flush.
	// The flush that reaches zero never completes. This lands crashes on the
	// worst moment: after the leader has sent an entry, before it is on disk.
	SyncsUntilPowerLoss int

	Syncs        int
	BytesDropped int // unflushed bytes lost over all crashes
}

type memInode struct {
	data   []byte
	synced int
}

// NewMemFS returns an empty simulated disk.
func NewMemFS() *MemFS {
	return &MemFS{cached: map[string]*memInode{}, durable: map[string]*memInode{}}
}

// PowerLoss drops everything that was not flushed. Now and then part of a
// file's unflushed tail survives, because real disks tear writes.
func (m *MemFS) PowerLoss(rand func(n int) int) {
	m.cached = map[string]*memInode{}
	names := make([]string, 0, len(m.durable))
	for n := range m.durable {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		ino := m.durable[n]
		if lost := len(ino.data) - ino.synced; lost > 0 {
			keep := 0
			if rand(3) == 0 {
				keep = rand(lost)
			}
			m.BytesDropped += lost - keep
			ino.data = ino.data[:ino.synced+keep]
			ino.synced = len(ino.data)
		}
		m.cached[n] = ino
	}
	m.dead = true
	m.SyncsUntilPowerLoss = 0
}

// PowerOn makes the disk usable again after PowerLoss.
func (m *MemFS) PowerOn() { m.dead = false }

type memFile struct {
	fs  *MemFS
	ino *memInode
}

func (f *memFile) Write(p []byte) (int, error) {
	if f.fs.dead {
		return 0, ErrPowerLoss
	}
	f.ino.data = append(f.ino.data, p...)
	return len(p), nil
}

func (f *memFile) Sync() error {
	if f.fs.dead {
		return ErrPowerLoss
	}
	if f.fs.SyncsUntilPowerLoss > 0 {
		f.fs.SyncsUntilPowerLoss--
		if f.fs.SyncsUntilPowerLoss == 0 {
			f.fs.dead = true
			return ErrPowerLoss
		}
	}
	f.fs.Syncs++
	f.ino.synced = len(f.ino.data)
	return nil
}

func (f *memFile) Close() error { return nil }

// Create implements FS.
func (m *MemFS) Create(name string) (File, error) {
	if m.dead {
		return nil, ErrPowerLoss
	}
	ino := &memInode{}
	m.cached[name] = ino
	return &memFile{m, ino}, nil
}

// OpenAppend implements FS.
func (m *MemFS) OpenAppend(name string, size int64) (File, error) {
	ino, ok := m.cached[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	ino.data = ino.data[:size]
	ino.synced = min(ino.synced, int(size))
	return &memFile{m, ino}, nil
}

// ReadFile implements FS.
func (m *MemFS) ReadFile(name string) ([]byte, error) {
	ino, ok := m.cached[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return append([]byte(nil), ino.data...), nil
}

// Rename implements FS.
func (m *MemFS) Rename(from, to string) error {
	if m.dead {
		return ErrPowerLoss
	}
	ino, ok := m.cached[from]
	if !ok {
		return os.ErrNotExist
	}
	delete(m.cached, from)
	m.cached[to] = ino
	return nil
}

// Remove implements FS.
func (m *MemFS) Remove(name string) error {
	if m.dead {
		return ErrPowerLoss
	}
	delete(m.cached, name)
	return nil
}

// List implements FS.
func (m *MemFS) List() ([]string, error) {
	names := make([]string, 0, len(m.cached))
	for n := range m.cached {
		names = append(names, n)
	}
	sort.Strings(names)
	return names, nil
}

// SyncDir implements FS.
func (m *MemFS) SyncDir() error {
	if m.dead {
		return ErrPowerLoss
	}
	m.durable = make(map[string]*memInode, len(m.cached))
	for n, ino := range m.cached {
		m.durable[n] = ino
	}
	return nil
}
