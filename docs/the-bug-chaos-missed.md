# The bug 6,000 chaos runs could not find

Anvil's test suite removes one safety rule at a time and checks that something fails. Four of the five planted bugs were caught almost at once. The fifth went unnoticed in 6,000 random runs, and it is one of the most famous mistakes in Raft.

## The rule

A leader may count copies to commit an entry only if the entry is from its **own** term. Figure 8 of the Raft paper shows why. An entry from an older term can sit on three of five servers and still be overwritten, because a server that never saw it may hold a newer term and win the next election. A leader that counts copies of old entries can confirm a write that later disappears.

Removing the rule is a one-line change (`Unsafe.CommitOldTerms` in [`internal/raft/raft.go`](../internal/raft/raft.go)).

## Why random testing missed it

A new Anvil leader immediately adds an empty entry of its own term. It sends each follower everything that is missing in one message, so the old entry and the new one arrive together. By the time a majority holds the old entry, it nearly always holds the new one too, and committing is legal again.

To go wrong, a run needs all of this in order:

1. a leader copies an entry to a minority and crashes,
2. another server wins, writes an entry only to its own disk, and crashes,
3. the first server wins again and gets the old entry, but not its own new one, onto a majority,
4. it crashes before the new entry spreads, and
5. the second server wins and overwrites the old entry.

Step 3 is the problem. In this implementation the window between the two entries is almost closed, so the random schedules never landed in it.

## What I did about it

I wrote the case by hand. [`TestFigure8`](../internal/raft/raft_test.go) puts a leader in term 4 with an old entry from term 2 and delivers acknowledgements that stop just before the new entry. With the rule in place nothing commits. Without it, the old entry does.

## What it taught me

- **"Thousands of random runs passed" says nothing about bugs the schedule can't reach.** Removing rules on purpose is what exposed the blind spot.
- An optimisation can hide a bug instead of fixing it. Sending entries in smaller batches would bring this one back.
- Random and directed tests answer different questions. This project needs both.
