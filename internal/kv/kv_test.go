package kv

import (
	"bytes"
	"testing"
)

func TestRetryAppliesOnce(t *testing.T) {
	s := New()
	first := Command{Op: Put, Client: 9, Seq: 1, Key: "k", Value: "old"}
	s.Apply(1, first)
	s.Apply(2, Command{Op: Put, Client: 8, Seq: 1, Key: "k", Value: "new"})
	if r := s.Apply(3, first); !r.OK {
		t.Fatal("a retry must repeat the first answer")
	}
	if v, _ := s.Get("k"); v != "new" {
		t.Fatalf("a retry overwrote a newer value: %q", v)
	}
	if r := s.Apply(4, Command{Op: Put, Client: 7, Seq: 5, Key: "k", Value: "x"}); !r.Expired {
		t.Fatal("an unknown client with history must be told its session expired")
	}
}

func TestCAS(t *testing.T) {
	s := New()
	if r := s.Apply(1, Command{Op: CAS, Key: "k", Value: "a"}); r.OK {
		t.Fatal("swap succeeded on a missing key")
	}
	s.Apply(2, Command{Op: Put, Key: "k", Value: "a"})
	if r := s.Apply(3, Command{Op: CAS, Key: "k", Expect: "z", Value: "b"}); r.OK || r.Value != "a" {
		t.Fatalf("got %+v", r)
	}
	if r := s.Apply(4, Command{Op: CAS, Key: "k", Expect: "a", Value: "b"}); !r.OK {
		t.Fatal("swap failed")
	}
}

func TestSessionTableIsBounded(t *testing.T) {
	s := New()
	for i := uint64(1); i <= MaxSessions+10; i++ {
		s.Apply(i, Command{Op: Put, Client: i, Seq: 1, Key: "k"})
	}
	if len(s.sessions) != MaxSessions {
		t.Fatalf("%d sessions", len(s.sessions))
	}
	if _, ok := s.sessions[1]; ok {
		t.Fatal("the oldest session should have been forgotten")
	}
}

func FuzzCommand(f *testing.F) {
	f.Add(Command{Op: CAS, Client: 1, Seq: 2, Key: "a", Value: "b", Expect: "c"}.Encode())
	f.Fuzz(func(t *testing.T, b []byte) {
		if c, err := DecodeCommand(b); err == nil {
			if c2, err := DecodeCommand(c.Encode()); err != nil || c2 != c {
				t.Fatalf("%+v became %+v", c, c2)
			}
		}
	})
}

func FuzzRestore(f *testing.F) {
	s := New()
	s.Apply(1, Command{Op: Put, Client: 1, Seq: 1, Key: "a", Value: "b"})
	f.Add(s.Snapshot())
	f.Fuzz(func(t *testing.T, b []byte) {
		s := New()
		if s.Restore(b) == nil {
			again := New()
			if err := again.Restore(s.Snapshot()); err != nil || !bytes.Equal(again.Snapshot(), s.Snapshot()) {
				t.Fatal("snapshot does not round-trip")
			}
		}
	})
}
