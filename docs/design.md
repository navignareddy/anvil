# Design notes

## The core is a state machine

`internal/raft` never starts a goroutine, reads a clock, opens a file or touches the network. Time comes in through `Tick`, messages through `Step`, and all work goes out through `Ready`. Two drivers use it:

| | Simulator (`internal/sim`) | Real server (`internal/server`) |
|---|---|---|
| Clock | virtual, event by event | `time.Ticker` |
| Network | delays, losses, duplicates, one-way cuts | gRPC streams |
| Disk | `MemFS`, which forgets unflushed bytes | files and `fsync` |
| Randomness | one seed | the operating system |

`internal/replica` joins the core, the log and the store. Both drivers run the same replica, so the chaos tests exercise the code that ships.

## A write, step by step

1. The leader appends the command to its log and sends it to the followers right away.
2. The leader and the followers flush it to disk at the same time. A follower answers only after its flush.
3. The leader counts itself only after its own flush.
4. When three of five have it, the entry is committed, applied and confirmed.

Requests that arrive during a flush share the next one, which is why throughput rises with the number of clients.

## A read, step by step

Reads never enter the log. The leader notes its commit position, sends a numbered heartbeat, and answers once a majority has echoed that number or a later one. An answer to an older heartbeat does not count. A new leader first waits until an entry of its own term is committed, because until then it can't know how far the previous leader got.

## HTTP API

| Request | Success | Meaning |
|---|---|---|
| `PUT /kv/{key}` (value as body) | 200 | saved on a majority of disks |
| `GET /kv/{key}` | 200 or 404 | the current value, never a stale one |
| `DELETE /kv/{key}` | 200 | `found` says whether it existed |
| `POST /cas/{key}` with `{"expect","value"}` | 200 or 409 | swapped, or the current value |

| Error | Code | What to do |
|---|---|---|
| `not_leader` | 421 | nothing happened; ask `leader` |
| `unknown_outcome` | 504 | it **may** have happened; retry with the same request ID |
| `session_expired` | 410 | do not retry; read the key to find out |
| `bad_request` | 400 | fix the request |

**Request IDs.** A client picks a random `Anvil-Client` number and counts its writes in `Anvil-Seq`: 1, 2, 3 and so on. A retry repeats both, and the store returns the first answer instead of writing again. The table of clients is part of the replicated state and of every snapshot. It holds 4,096 clients, and the quietest one is dropped first. A write without these headers still works, but a direct retry of it could apply twice.

The gateway (port 8080) offers the same API plus `GET /cluster`, `WS /events`, and `POST /chaos/{kill,restart,slow,partition,link,heal,reset}`.

## Disk format

A server's directory holds one log and at most one snapshot. Each record has a length, a CRC-32C checksum and a type. On startup the log is read until the first record that doesn't check out; that is the torn end of a write nobody was told about. Snapshots and new logs are written under a temporary name, flushed, renamed, and the directory is flushed too.

`TestPowerLoss` cuts the power at random flushes and checks that everything confirmed is still there.

## Choices worth defending

**Why a majority, and why five servers?** Any two majorities share at least one server, so a new leader's voters always include one that has every committed entry. Five servers survive two failures. Four also need three votes but survive only one failure.

**What happens to an old leader after a split?** Its entries can't reach a majority, so it confirms nothing. After 150 ms without hearing from a majority it steps down. When the network returns it sees the higher term and drops its unconfirmed entries.

**When is an entry safe to apply?** When a majority has it on disk and it is from the leader's own term, or comes before such an entry. See [the bug chaos missed](the-bug-chaos-missed.md).

**Why pre-votes?** Without them, a server returning from a split carries a high term and deposes a healthy leader. A pre-vote asks first and changes nothing.

**Why kill -9 is not enough.** After a process dies, the operating system still writes its cached data. Only a power cut loses it. The simulated disk drops unflushed bytes, so a missing flush is caught.

## Known limits

- Membership is fixed. Changing it safely needs joint consensus or single-server changes.
- The whole store is copied for each snapshot, which pauses the server for large data sets.
- If a disk damages data that was already flushed, in the middle of the log, startup treats it as the end of the log. A production system should refuse to start.
- No authentication and no encryption between servers.
- The simulator covers the replica, not the gRPC and HTTP layers. `anvil torture` covers those with real processes, but it can't replay a failure exactly.
