package sim

import "github.com/navignareddy/anvil/internal/replica"

// Bug is a safety rule that can be switched off.
type Bug struct {
	Name   string
	Title  string
	Enable func(*replica.Unsafe)
}

// Bugs lists the switches random chaos can expose, in the order the safety lab
// shows them.
//
// raft.Unsafe.CommitOldTerms (Figure 8 of the paper) is missing on purpose:
// 6,000 random runs never triggered it, because a new leader ships old entries
// together with its own first entry. A directed test in package raft covers it.
var Bugs = []Bug{
	{"skip-flush", "Confirm writes before they reach the disk", func(u *replica.Unsafe) { u.SkipFlush = true }},
	{"stale-reads", "Let a leader answer reads without checking it still leads", func(u *replica.Unsafe) { u.SkipReadIndex = true }},
	{"skip-dedup", "Forget request IDs, so retries apply twice", func(u *replica.Unsafe) { u.SkipDedup = true }},
	{"skip-vote-check", "Vote for candidates with an outdated log", func(u *replica.Unsafe) { u.SkipVoteLogCheck = true }},
}

// FindBug looks a switch up by name.
func FindBug(name string) (Bug, bool) {
	for _, b := range Bugs {
		if b.Name == name {
			return b, true
		}
	}
	return Bug{}, false
}
