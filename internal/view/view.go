// Package view defines what the console draws. The browser simulator and the
// live gateway both produce these frames, so there is one user interface.
package view

import (
	"github.com/navignareddy/anvil/internal/kv"
	"github.com/navignareddy/anvil/internal/raft"
)

// Link is the message rate from one server to another.
type Link struct {
	From raft.NodeID `json:"from"`
	To   raft.NodeID `json:"to"`
	Rate float64     `json:"rate"`
}

// Log converts log entries for display.
func Log(es []raft.Entry) []Slot {
	out := make([]Slot, 0, len(es))
	for _, e := range es {
		out = append(out, Slot{e.Index, e.Term, entryLabel(e)})
	}
	return out
}

// Flight is a message on its way. From or To is zero for the visitor.
type Flight struct {
	ID      uint64      `json:"id"`
	From    raft.NodeID `json:"from"`
	To      raft.NodeID `json:"to"`
	Kind    string      `json:"kind"`
	Entries int         `json:"entries"`
	Reject  bool        `json:"reject"`
	Lost    bool        `json:"lost"`
	Sent    int64       `json:"sent"`
	Arrives int64       `json:"arrives"`
}

// Story is one event worth telling a person about.
type Story struct {
	At    int64         `json:"at"`
	Kind  string        `json:"kind"`
	Node  raft.NodeID   `json:"node,omitempty"`
	Peer  raft.NodeID   `json:"peer,omitempty"`
	Term  uint64        `json:"term,omitempty"`
	Index uint64        `json:"index,omitempty"`
	Lost  int           `json:"lost,omitempty"`
	Group []raft.NodeID `json:"group,omitempty"`
}

// Slot is a log entry as the console draws it.
type Slot struct {
	Index uint64 `json:"i"`
	Term  uint64 `json:"t"`
	Label string `json:"l"`
}

// Node is one server as the console draws it.
type Node struct {
	ID      raft.NodeID   `json:"id"`
	Up      bool          `json:"up"`
	Slow    bool          `json:"slow"`
	Role    string        `json:"role"`
	Term    uint64        `json:"term"`
	Leader  raft.NodeID   `json:"leader"`
	Votes   int           `json:"votes"`
	Commit  uint64        `json:"commit"`
	Last    uint64        `json:"last"`
	Snap    uint64        `json:"snap"`
	Keys    int           `json:"keys"`
	Log     []Slot        `json:"log"`
	CutFrom []raft.NodeID `json:"cut"`
}

// UserOp is one of the visitor's operations.
type UserOp struct {
	N       int    `json:"n"`
	Op      string `json:"op"`
	Key     string `json:"key"`
	Value   string `json:"value"`
	State   string `json:"state"` // waiting, ok, unknown
	Found   bool   `json:"found"`
	Answer  string `json:"answer"`
	At      int64  `json:"at"`
	Took    int64  `json:"took"`
	Attempt int    `json:"attempt"`
}

// Frame is everything the console needs to draw one moment.
type Frame struct {
	Now        int64    `json:"now"`
	Nodes      []Node   `json:"nodes"`
	Flights    []Flight `json:"flights"`
	Story      []Story  `json:"story"` // from index StoryFrom
	StoryFrom  int      `json:"storyFrom"`
	User       []UserOp `json:"user"`
	Confirmed  int      `json:"confirmed"`
	Unknown    int      `json:"unknown"`
	Violations []string `json:"violations"`
	// Traffic counts messages per second on each link. Live clusters only;
	// the simulator lists every message in Flights instead.
	Traffic []Link `json:"traffic,omitempty"`
}

func entryLabel(e raft.Entry) string {
	if len(e.Data) == 0 {
		return "new leader"
	}
	c, err := kv.DecodeCommand(e.Data)
	if err != nil {
		return "?"
	}
	switch c.Op {
	case kv.Delete:
		return "del " + c.Key
	case kv.CAS:
		return "swap " + c.Key
	}
	return c.Key + " = " + c.Value
}
