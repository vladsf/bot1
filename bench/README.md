# blackandwhite benchmarks

Throwaway-grade harness comparing the Go (`cmd/blackandwhite`) and Rust
(`services/blackandwhite-rs`) services: identical API, identical synthetic
image set, driven by [wrk](https://github.com/wg/wrk).

## Usage

Requires: Go 1.23+, cargo, wrk, curl. Services bind `:8080`, so run them
one at a time (the script aborts if the port is already taken).

```sh
cd bench
go run gen.go            # generates small/medium/large/huge.jpg once
./run_bench.sh ../cmd/blackandwhite/bw-go go          # build Go first: go build -o bw-go main.go
./run_bench.sh ../services/blackandwhite-rs/target/release/blackandwhite_rs rust
```

Results accumulate in `results.txt`; peak memory comes from `VmHWM` of the
server process. `server-<tag>.log` holds the server output of each run.

## Results (2026-12-16, 8-core x86_64 Linux)

Go binary built from `main.go` (post WriteHeader fix), Rust from
`fix/streaming-threshold` (streaming threshold, semaphore=2, LTO release).
Same machine, sequential runs, warm services, 15s wrk phases.

| Scenario | Go | Rust | Diff |
|---|---|---|---|
| POST small 0.2MP (c4) | 82.6 rps, p50 47ms | 101.8 rps, p50 37ms | Rust +23% |
| POST medium 2MP (c4) | 5.9 rps, p50 676ms | 8.2 rps, p50 481ms | Rust +40%* |
| POST medium, 1 client | p50 265ms, p99 370ms | p50 156ms, p99 277ms | **Rust 1.7x** |
| POST large 8MP (c2) | 0.80 rps, p50 2.12s | 2.06 rps, p50 910ms | **Rust 2.6x** |
| POST huge 12MP (c2) | 0.60 rps, p50 3.22s | 1.40 rps, p50 1.30s | **Rust 2.3x** |
| GET medium (c4) | 61.4 rps, p50 66ms | 107.5 rps, p50 38ms | **Rust 1.8x** |
| Peak RSS | 657 MB | 394 MB | Rust -40% |
| Binary size | 8.8 MB | 2.1 MB | Rust -76% |
| Docker image | 29.6 MB | 25.8 MB | Rust -13% |

\* Rust 4-client throughput is capped by the OOM-protection semaphore
(2 concurrent processing tasks); Go is unbounded, which is why its peak
RSS is higher. Single-client latency is the cleanest pipeline comparison.

## Takeaways

- The Rust pipeline is consistently 1.7-2.6x faster per image; the gap
  grows with pixel count (pure-CPU threshold loop dominates at 8-12MP).
- Memory per request is far lower in Rust even *with* a concurrency cap;
  Go peaked at 657MB processing two 12MP images concurrently.
- Real-world Telegram workload (1-4MP photos sent as files) should see
  roughly a 1.7-2.5x latency reduction.
