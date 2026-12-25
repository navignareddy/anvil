# Anvil

**Break it. It keeps its promises.**

Anvil is a replicated key-value store written from scratch in Go. Five servers agree on every change with the Raft algorithm, so a confirmed write survives crashes, network splits and full power cuts. You don't have to take that on faith: the console lets you cause the disaster yourself, and a checker judges every answer.

**[Open the console](https://navignareddy.github.io/anvil/)**: every visitor gets a private five-server cluster, running in their own browser.

![The console after a leader was killed](docs/console.png)

## What makes it different

- **Every disaster can be replayed.** The consensus code never reads a clock or touches a disk or network. A simulator feeds it all of that from one seed, so a failing run fails the same way every time. You can rewind the console, and share a run as a link.
- **The tests are tested.** The safety lab removes one rule at a time, such as flushing to disk, and shows [Porcupine](https://github.com/anishathalye/porcupine) catching the broken promise.
- **The browser runs the real thing.** The same Go code runs in the simulator, in the browser through WebAssembly, and in real processes that talk gRPC and get killed with `kill -9`.

## Results

Measured on 2026-12-25 on one virtual machine (Intel(R) Xeon(R) Processor @ 2.30GHz, 4 cores), with all five servers and the load generator sharing it.

| What | Result |
|---|---|
| Simulated chaos runs that passed | 5,000 of 5,000 (3,389,817 operations, 75,475 crashes) |
| Confirmed writes lost | 0 |
| Real processes, 60 s of `kill -9` and network splits | 172,665 operations, all linearizable |
| Writes resume after the leader is killed | 194 ms median, 380 ms p99 (100 kills) |

| 256-byte values, 64 clients | Anvil | etcd 3.6.7 |
|---|---|---|
| Writes per second | 18,770 | 9,637 |
| Write latency, p50 / p99 | 2.9 / 8.7 ms | 6.2 / 14.2 ms |
| Linearizable reads per second | 31,333 | 25,509 |

This does not make Anvil a better database. etcd keeps every old version of a key and stores data on disk, while Anvil keeps its data in memory. With 256 clients, etcd also has the lower p99 write latency (36 ms against 70 ms).

Method, latencies, hardware and caveats are on the console's Evidence page and in [`results/`](results). Repeat it with `make evidence`.

One planted bug got past 6,000 random runs. [What it was and why](docs/the-bug-chaos-missed.md) is the most useful thing I learned here.

## Run it

You need Go 1.27 and Node 22.

```sh
make build        # builds the console and one binary that contains it
bin/anvil up      # five real server processes, console on http://localhost:8080
```

In the console, switch to **Live processes** to kill the real ones. Or use curl:

```sh
curl -X PUT localhost:8080/kv/cart:sam -d '2 shoes'
curl localhost:8080/kv/cart:sam
```

With Docker you also get Prometheus and a Grafana dashboard on port 3000:

```sh
docker compose up --build
```

| Command | What it does |
|---|---|
| `make test` | unit tests, power-loss tests and 60 chaos runs |
| `make check` | 1,000 chaos runs, plus proof that planted bugs are caught |
| `bin/anvil check -runs 1 -seed 2 -break stale-reads` | replays one failure and explains it |
| `bin/anvil torture` | kills and partitions real processes for a minute, then checks every answer |
| `bin/anvil bench` | throughput and latency |

## How it fits together

```mermaid
flowchart LR
  subgraph same[The same Go code]
    R[Raft core] --- W[Write-ahead log] --- K[Key-value store]
  end
  S[Simulator: fake clock, network, disks] --> same
  P[Real server: gRPC, files, real time] --> same
  S --> C[Porcupine checker]
  G[Gateway and console] --> P
```

| Folder | Content |
|---|---|
| `internal/raft` | elections with pre-vote, replication, ReadIndex, snapshots |
| `internal/storage` | log and snapshots, plus the disk that loses power |
| `internal/kv` | the store and its request IDs |
| `internal/sim`, `internal/check` | chaos simulator and linearizability checking |
| `internal/server`, `transport`, `gateway`, `agent` | the real cluster |
| `client` | Go client that finds the leader and retries safely |
| `web` | the console: React, TypeScript, Tailwind |

[Design notes](docs/design.md) cover the API, the disk format, the reasons behind each choice and the known limits.

## Cost

Nothing. Every dependency is open source, and GitHub Actions and GitHub Pages are free for public repositories. The public demo needs no server, because each visitor's browser runs the cluster.

## Origin

Written from the [Raft paper](https://raft.github.io) and thesis. It contains no code from the MIT 6.5840 labs.
