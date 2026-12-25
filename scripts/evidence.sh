#!/bin/sh
# Measures everything the Evidence page shows and writes it to results/.
# Set ETCD to an etcd binary to compare against etcd as well.
# Steps run one after another so that they do not disturb each other.
set -eu
cd "$(dirname "$0")/.."
mkdir -p results bin
go build -o bin/anvil ./cmd/anvil

bin/anvil check -runs "${RUNS:-5000}" -prove 200 -json results/check.json
bin/anvil torture -seconds 60 -json results/torture.json
bin/anvil failover -rounds 100 -json results/failover.json
bin/anvil bench -json results/bench-anvil.json
if [ -n "${ETCD:-}" ]; then
  (cd bench/etcd && go build -o ../../bin/etcd-bench .)
  bin/etcd-bench -etcd "$ETCD" -json results/bench-etcd.json
fi

cpu=$(sed -n 's/^model name[^:]*: //p' /proc/cpuinfo 2>/dev/null | head -1)
[ -n "$cpu" ] || cpu=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || echo unknown)
cat > results/machine.json <<JSON
{
  "date": "$(date -u +%Y-%m-%d)",
  "cpu": "$cpu",
  "cores": $(getconf _NPROCESSORS_ONLN),
  "os": "$(uname -sr)",
  "go": "$(go env GOVERSION)",
  "etcd": "$( [ -n "${ETCD:-}" ] && "$ETCD" --version | sed -n 's/etcd Version: //p' )"
}
JSON
