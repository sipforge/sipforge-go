# SipForge performance baseline

## Component benchmarks

Initial development-tree baseline at commit `48a756d011942f5218545a81bf43a6fa2a01bd10`, with the WebSocket archival and performance planning artifacts present locally. No production Go changes. Apple M3 Pro, 12 logical CPUs, 36 GiB RAM, Darwin ARM64, Go 1.27.2. The benchmark process used GOMAXPROCS=4. Each case used the existing synthetic corpus in its test file and five repetitions of 200 ms. Other development activity on the host was possible, so treat this as preliminary local evidence.

```sh
GOWORK=off GOTOOLCHAIN=local GOMAXPROCS=4 go test -run '^$' \
  -bench 'Benchmark(MessageEnvelope|FrameLength|EndpointMessagePreparation|TransactionIndex|TimerScheduleCancel|ScannerBorrowed|ReferenceLifetime|MultipartCounted|SIPURIPrivateOperations|URIFormsPrivateOperations|HeaderRegistry)$' \
  -benchmem -benchtime=200ms -count=5 -timeout=8m \
  ./sip ./endpoint ./integration/transaction ./internal/scheduler \
  ./internal/text ./internal/lifetime
```

All six packages passed. The table shows median and observed range of ns/op, median bytes/op and median allocations/op. The 38 cases produced 190 measurements.

| Benchmark | Median ns/op | Range ns/op | B/op | Allocations/op |
| --- | ---: | ---: | ---: | ---: |
| URIFormsPrivateOperations/telephone/parse | 360.7 | 348.9–422.4 | 565 | 7 |
| URIFormsPrivateOperations/telephone/write | 35.33 | 34.13–36.23 | 0 | 0 |
| URIFormsPrivateOperations/opaque/parse | 132 | 131.5–135.7 | 80 | 2 |
| URIFormsPrivateOperations/opaque/write | 8.653 | 8.237–8.805 | 0 | 0 |
| URIFormsPrivateOperations/wrapped/parse | 304.2 | 301.2–309.6 | 547 | 7 |
| URIFormsPrivateOperations/wrapped/write | 55.24 | 54.15–56.1 | 0 | 0 |
| SIPURIPrivateOperations/bare/parse | 93.72 | 92.66–99.28 | 224 | 1 |
| SIPURIPrivateOperations/bare/write | 13.75 | 13.29–14.41 | 0 | 0 |
| SIPURIPrivateOperations/bare/clone | 58.98 | 57.8–59.4 | 248 | 3 |
| SIPURIPrivateOperations/extended/parse | 617.8 | 613.2–646.1 | 1312 | 11 |
| SIPURIPrivateOperations/extended/write | 123.4 | 119.6–124.6 | 0 | 0 |
| SIPURIPrivateOperations/extended/clone | 360.5 | 343–380.4 | 1032 | 21 |
| FrameLength/stream | 256.2 | 247.2–261 | 0 | 0 |
| FrameLength/stream-and-warmed-parser | 2023 | 1976–2031 | 0 | 0 |
| FrameLength/fragmented-prefix | 63.09 | 60.78–66.22 | 1 | 1 |
| FrameLength/malformed-length | 56.1 | 55.56–58.43 | 1 | 1 |
| HeaderRegistry/generic | 2012 | 1991–2023 | 0 | 0 |
| HeaderRegistry/configured | 2342 | 2279–2370 | 0 | 0 |
| MessageEnvelope/warmed-scratch | 1709 | 1691–1734 | 0 | 0 |
| MessageEnvelope/growing-scratch | 2231 | 2205–2420 | 3080 | 16 |
| MessageEnvelope/convenience | 2305 | 2231–2371 | 3656 | 17 |
| MessageEnvelope/malformed-start | 164.6 | 156.9–166.9 | 224 | 4 |
| MessageEnvelope/recoverable-diagnostic | 183.8 | 182.6–186 | 88 | 3 |
| MessageEnvelope/write | 612.4 | 564.9–624.1 | 0 | 0 |
| MultipartCounted/parse-four-binary-parts | 2236 | 2233–2322 | 2344 | 25 |
| MultipartCounted/write-four-binary-parts | 2052 | 2048–2138 | 0 | 0 |
| EndpointMessagePreparation/tracking-off/request | 2934 | 2798–3027 | 6736 | 67 |
| EndpointMessagePreparation/tracking-off/response | 2375 | 2314–2579 | 8296 | 70 |
| EndpointMessagePreparation/tracking-off/retain-release | 26.77 | 25.89–28.37 | 112 | 1 |
| EndpointMessagePreparation/tracking-on/request | 3410 | 3269–3748 | 6784 | 69 |
| EndpointMessagePreparation/tracking-on/response | 2813 | 2736–3000 | 8344 | 72 |
| EndpointMessagePreparation/tracking-on/retain-release | 394.2 | 388.1–401.7 | 160 | 3 |
| TransactionIndex/registered_lookup | 58.55 | 57.8–67.21 | 32 | 1 |
| TransactionIndex/register_and_retire | 571.7 | 569.9–575.2 | 2640 | 8 |
| TimerScheduleCancel | 161.8 | 151.7–172.1 | 96 | 1 |
| ScannerBorrowed | 56.03 | 53.08–62.27 | 0 | 0 |
| ReferenceLifetime/tracking-off | 6.925 | 6.658–8.132 | 0 | 0 |
| ReferenceLifetime/tracking-on | 203.8 | 203.2–206 | 80 | 2 |


These measurements quantify component operations. The end-to-end trials will establish whether their costs matter during live SIP traffic.


## Resource population probes

The following forced-GC samples use freshly constructed local endpoints for each resource. Each probe samples idle and two increasing object populations, then releases owners and closes the endpoint. The timer probe uses an explicit 1,024-timer bound. Costs include the harness retention closures and any shared service allocations. Dialogs and sessions are allocated in their initial state, and registration clients have local configuration without an active refresh. The connection result includes the accepted peer socket in the same process. Live session and refresh costs also require the traffic workloads.

```sh
GOWORK=off GOTOOLCHAIN=local go test -v -run '^TestPerformancePopulations$' \
  -timeout=45s ./integration/performance -perf-populations /tmp/sipforge-performance-baseline
```

| Population | Idle live heap (B) | First population | Increment B/unit | Second population | Increment B/unit | Composite |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| connection | 456904 | 16 | 8903.0 | 32 | 9200.2 | Yes |
| copy | 563200 | 32 | 3136.8 | 64 | 3195.8 | No |
| dialog | 436440 | 128 | 2877.6 | 256 | 2913.4 | No |
| hold | 564856 | 32 | 68456.0 | 64 | 68567.6 | No |
| registration | 455096 | 128 | 2051.5 | 256 | 2087.6 | No |
| session | 450968 | 128 | 5272.4 | 256 | 5308.6 | Yes |
| timer | 437368 | 512 | 187.0 | 1024 | 193.2 | No |
| transaction | 351048 | 128 | 2685.8 | 256 | 2666.9 | No |

These population probes are sensitive to GC and runtime initialization variance. Negative deltas, if present, indicate sampling noise. The incremental bytes include shared runtime and harness costs.

## Implementation verification

The root module was checked with the workspace disabled and the local toolchain selected.

| Check | Go 1.26.11 | Go 1.27.2 |
| --- | --- | --- |
| `go build ./...` | Pass | Pass |
| `go vet ./...` | Pass | Pass |
| `go test -count=1 -timeout=3m ./...` | Pass | Pass |
| `go test -race -count=1 -timeout=5m ./...` | Pass | Pass |

A final Go 1.26.11 run of `go test -count=1 -timeout=90s ./integration/performance`
passed after the spelling and cleanup corrections. `gofmt -l integration/performance`
returned no files. The repository's Golangci-lint v2.13.2 returned zero issues
with Go 1.26.11 on PATH. The same pinned linter could not load the Go 1.27.2
export format, so lint evidence uses Go 1.26.11.

Independent implementation and protocol reviews identified and resolved
incorrect retention inference for late finals and reliable INVITE, missing
active snapshots, duplicate run identities, peer failure attribution, default
limit comparability, binary selection, registration fixture semantics and
duplicate logical completions. Subsequent read-only reviews passed the
corrected blocking items.

## End-to-end trials

Build SHA-256 `03e75b136a9ebd6c1625367415c4856cc04162583d08b0b79ae440772a148218`, driver SHA-256 `429abe773f5aa3c4c45a62651fed32d1f3690ddb23cbd64026680e9b1f350ab4`. Target and peer used the same build with go1.27.2, darwin/arm64. The development tree was dirty with the reviewed harness and WebSocket archival. Every trial ran in fresh controller-supervised processes. Peer GOMAXPROCS was fixed at four with increased capacity.

The low-rate role and transport matrix verifies complete exchanges and recovery. Root verification activity overlapped some of these low-rate runs, so the latency values are descriptive. Separate capacity steps use repeated measurements. All timings below are the recorded histogram upper bounds.

| Group | Role | Transport | Scenario | Rate/s | Success/planned | Missed | Local capacity errors | Peer capacity errors | p99 ms | Recovery complete |
| --- | --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| matrix | server | udp | stateless | 10 | 20/20 | 0 | 0 | 0 | 2.88 | Yes |
| matrix | server | udp | stateful | 10 | 20/20 | 0 | 0 | 0 | 3.01 | Yes |
| matrix | server | tcp | stateless | 10 | 20/20 | 0 | 0 | 0 | 11.53 | Yes |
| matrix | server | tcp | stateful | 10 | 20/20 | 0 | 0 | 0 | 3.15 | Yes |
| matrix | server | tls | stateless | 10 | 20/20 | 0 | 0 | 0 | 3.01 | Yes |
| matrix | server | tls | stateful | 10 | 20/20 | 0 | 0 | 0 | 3.28 | Yes |
| matrix | server | ws | stateless | 10 | 20/20 | 0 | 0 | 0 | 2.62 | Yes |
| matrix | server | ws | stateful | 10 | 20/20 | 0 | 0 | 0 | 3.01 | Yes |
| matrix | server | wss | stateless | 10 | 20/20 | 0 | 0 | 0 | 3.01 | Yes |
| matrix | server | wss | stateful | 10 | 20/20 | 0 | 0 | 0 | 3.41 | Yes |
| matrix | client | udp | stateless | 10 | 20/20 | 0 | 0 | 0 | 2.88 | Yes |
| matrix | client | udp | stateful | 10 | 19/20 | 1 | 0 | 0 | 3.28 | Yes |
| matrix | client | tcp | stateless | 10 | 20/20 | 0 | 0 | 0 | 2.49 | Yes |
| matrix | client | tcp | stateful | 10 | 19/20 | 1 | 0 | 0 | 6.29 | Yes |
| matrix | client | tls | stateless | 10 | 19/20 | 1 | 0 | 0 | 6.29 | Yes |
| matrix | client | tls | stateful | 10 | 20/20 | 0 | 0 | 0 | 2.75 | Yes |
| matrix | client | ws | stateless | 10 | 20/20 | 0 | 0 | 0 | 2.75 | Yes |
| matrix | client | ws | stateful | 10 | 20/20 | 0 | 0 | 0 | 2.49 | Yes |
| matrix | client | wss | stateless | 10 | 20/20 | 0 | 0 | 0 | 2.88 | Yes |
| matrix | client | wss | stateful | 10 | 20/20 | 0 | 0 | 0 | 3.15 | Yes |
| calls | server | udp | call | 5 | 9/10 | 1 | 0 | 0 | 243.27 | Yes |
| calls | server | tcp | call | 5 | 10/10 | 0 | 0 | 0 | 209.72 | Yes |
| calls | client | udp | call | 5 | 9/10 | 0 | 1 | 0 | 209.72 | Yes |
| calls | client | tcp | call | 5 | 10/10 | 0 | 0 | 0 | 209.72 | Yes |
| registration | client | udp | register | 5 | 9/10 | 0 | 1 | 0 | 1006.63 | Yes |
| registration | client | udp | register-auth | 5 | 8/10 | 0 | 2 | 0 | 1040.19 | Yes |
| registration | client | wss | register | 5 | 10/10 | 0 | 0 | 0 | 1040.19 | Yes |
| registration | client | wss | register-auth | 5 | 10/10 | 0 | 0 | 0 | 1040.19 | Yes |

Plans for the matrix used 10/s for OPTIONS and 5/s for calls or registrations, two seconds of arrivals, no warm-up, one target endpoint, four target CPU slots, 256 in-flight slots and increased finite capacity. The drain was 33 seconds for UDP stateful OPTIONS, 34 seconds for calls, six seconds for registration, and one second for the remaining OPTIONS. Calls used 256 added SDP bytes, 200 ms holding time.

## Scaling and capacity

Capacity steps used the same 1% unsuccessful fraction, 50 ms scheduled-to-success p99, at least ten successful samples and at most ten additional outstanding flows across the steady window. Generator misses in warm-up or steady and peer capacity failures invalidate capacity attribution. The table counts steady arrival misses and all observed capacity error events across the run, including warm-up and drain. Capacity errors can exceed logical flow counts. Rates below are offered flows/s. The steady completion rate can include results from the warm-up cohort. The eventual success/planned column counts only steady arrivals and their eventual outcomes. The ranges represent independent unprofiled runs.

| Series | Transport | Rate/s | CPU | Endpoints | Increased capacity | Runs | Eventual success/planned | Success rate/s median (range) | p99 ms median (range) | Missed | Target capacity errors | Peer capacity errors | CPU time μs/success (median) | B/attempt (median) | Allocations/attempt (median) | Target CPU cores (median) | Peer CPU cores (median) |
| --- | --- | ---: | ---: | ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| capacity | udp | 100 | 4 | 1 | Yes | 3 | 1199/1200 | 100.00 (99.75–100.00) | 2.75 (2.62–3.41) | 1 | 0 | 0 | 526.60 | 13580.88 | 138.65 | 0.05 | 0.10 |
| capacity | udp | 500 | 4 | 1 | Yes | 3 | 6000/6000 | 500.00 (500.00–500.00) | 0.23 (0.22–0.26) | 0 | 0 | 0 | 68.92 | 13461.37 | 138.13 | 0.03 | 1.74 |
| capacity | udp | 2000 | 4 | 1 | Yes | 3 | 23998/24000 | 2000.00 (1999.50–2000.00) | 0.22 (0.22–0.25) | 2 | 0 | 0 | 69.06 | 13445.33 | 138.13 | 0.14 | 1.80 |
| capacity | udp | 5000 | 4 | 1 | Yes | 3 | 59998/60000 | 5000.00 (4999.50–5000.00) | 0.15 (0.15–0.16) | 0 | 0 | 5 | 57.11 | 13431.27 | 138.05 | 0.29 | 1.90 |
| capacity | tcp | 100 | 4 | 1 | Yes | 3 | 1198/1200 | 100.00 (99.50–100.00) | 3.28 (3.15–9.96) | 2 | 0 | 0 | 574.71 | 15670.35 | 163.19 | 0.06 | 0.11 |
| capacity | tcp | 500 | 4 | 1 | Yes | 3 | 6000/6000 | 500.00 (500.00–500.00) | 0.22 (0.21–0.22) | 0 | 0 | 0 | 68.82 | 15573.92 | 162.81 | 0.03 | 1.73 |
| capacity | tcp | 2000 | 4 | 1 | Yes | 3 | 23971/24000 | 2000.00 (1992.75–2000.00) | 0.20 (0.20–0.21) | 29 | 0 | 0 | 70.30 | 15573.60 | 162.77 | 0.14 | 1.80 |
| capacity | tcp | 5000 | 4 | 1 | Yes | 3 | 60000/60000 | 5000.00 (5000.00–5000.00) | 0.16 (0.16–0.16) | 0 | 0 | 0 | 56.63 | 15569.83 | 162.75 | 0.28 | 1.89 |
| capacity | tcp | 10000 | 4 | 1 | Yes | 3 | 120000/120000 | 10000.00 (9999.75–10000.00) | 0.17 (0.16–0.17) | 0 | 0 | 0 | 54.81 | 15568.55 | 162.74 | 0.55 | 2.05 |
| capacity | tcp | 20000 | 4 | 1 | Yes | 3 | 239394/240000 | 19948.00 (19946.50–19953.50) | 0.26 (0.25–0.29) | 606 | 0 | 0 | 51.34 | 15550.23 | 162.45 | 1.02 | 2.38 |
| cpu | tcp | 2000 | 1 | 1 | Yes | 3 | 18000/18000 | 2000.00 (2000.00–2000.00) | 0.22 (0.22–0.23) | 0 | 0 | 0 | 57.49 | 15570.84 | 162.76 | 0.11 | 1.80 |
| cpu | tcp | 2000 | 2 | 1 | Yes | 3 | 18000/18000 | 2000.00 (2000.00–2000.00) | 0.22 (0.21–0.24) | 0 | 0 | 0 | 66.58 | 15571.93 | 162.76 | 0.13 | 1.80 |
| cpu | tcp | 2000 | 4 | 1 | Yes | 3 | 18000/18000 | 2000.00 (2000.00–2000.00) | 0.21 (0.20–0.21) | 0 | 0 | 0 | 71.67 | 15576.63 | 162.78 | 0.14 | 1.80 |
| cpu | tcp | 2000 | 8 | 1 | Yes | 3 | 18000/18000 | 2000.00 (2000.00–2000.00) | 0.21 (0.21–0.22) | 0 | 0 | 0 | 71.90 | 15576.62 | 162.78 | 0.14 | 1.80 |
| cpu | tcp | 2000 | 12 | 1 | Yes | 3 | 17999/18000 | 2000.00 (1999.67–2000.00) | 0.20 (0.20–0.25) | 1 | 0 | 0 | 73.28 | 15579.40 | 162.78 | 0.15 | 1.79 |
| endpoint | tcp | 2000 | 4 | 1 | Yes | 3 | 18000/18000 | 2000.00 (2000.00–2000.00) | 0.20 (0.20–0.20) | 0 | 0 | 0 | 70.76 | 15574.80 | 162.77 | 0.14 | 1.79 |
| endpoint | tcp | 2000 | 4 | 2 | Yes | 3 | 18000/18000 | 2000.00 (2000.00–2000.00) | 0.22 (0.22–0.22) | 0 | 0 | 0 | 72.08 | 15576.75 | 162.78 | 0.14 | 1.80 |
| endpoint | tcp | 2000 | 4 | 4 | Yes | 3 | 18000/18000 | 2000.00 (2000.00–2000.00) | 0.22 (0.22–0.25) | 0 | 0 | 0 | 74.16 | 15575.54 | 162.78 | 0.15 | 1.82 |
| stateful-capacity | udp | 8 | 4 | 1 | No | 3 | 48/72 | 8.00 (7.67–8.33) | 3623.88 (1543.50–3623.88) | 0 | 1126 | 329 | 1170.44 | 57623.33 | 509.50 | 0.01 | 0.02 |
| stateful-capacity | udp | 8 | 4 | 1 | Yes | 3 | 72/72 | 8.00 (8.00–8.00) | 2.88 (2.75–3.67) | 0 | 0 | 0 | 1055.75 | 26964.33 | 250.04 | 0.01 | 0.01 |

Capacity series used 500 ms warm-up, four seconds steady and one second drain. CPU and endpoint sweeps used 500 ms warm-up, three seconds steady and one second drain. UDP stateful capacity paired default and increased profiles at 8/s with 33 seconds warm-up, three seconds steady and 34 seconds drain. All used 256 in-flight slots. The CPU sweep shares the host with the fixed peer and measures the configured Go parallelism, with no CPU affinity.

## Faults, soak and diagnostic observations

| Group | Role | Transport | Scenario | Rate/s | Mode | Duration (s) | Success/planned | Missed | Target cap errors | Peer cap errors | p99 ms | Recovery complete | Sampled peak heap MiB | Recovered heap MiB | Peak RSS MiB |
| --- | --- | --- | --- | ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- | ---: | ---: | ---: |
| fault | server | udp | stateful | 5 | steady | 2 | 10/10 | 0 | 0 | 0 | 520.09 | Yes | 1.04 | 1.04 | 17.12 |
| fault | server | tcp | slow-reader | 300 | steady | 5 | 188/1500 | 0 | 0 | 0 | 2.36 | No | 105.23 | 105.22 | 129.47 |
| fault | server | udp | burst | 200 | steady | 3 | 300/600 | 0 | 0 | 0 | 2.03 | Yes | 2.00 | 1.99 | 21.06 |
| fault | server | tcp | burst | 1000 | burst | 1 | 311/1000 | 689 | 0 | 0 | 9.44 | Yes | 2.73 | 2.72 | 21.36 |
| soak | server | udp | stateful | 50 | soak | 300 | 14964/15000 | 36 | 0 | 0 | 3.93 | Yes | 11.02 | 7.32 | 32.89 |
| diagnostic | server | udp | stateless | 1000 | steady | 15 | 15000/15000 | 0 | 0 | 0 | 0.22 | Yes | 1.71 | 0.56 | 27.50 |
| diagnostic | client | tcp | stateless | 1000 | steady | 15 | 15000/15000 | 0 | 0 | 0 | 0.25 | No | 1.71 | 0.56 | 27.88 |
| diagnostic | server | udp | stateful | 60 | steady | 10 | 600/600 | 0 | 0 | 0 | 3.28 | Yes | 2.73 | 0.69 | 27.27 |
| diagnostic | server | tcp | call | 100 | steady | 10 | 1000/1000 | 0 | 0 | 0 | 109.05 | Yes | 12.26 | 1.13 | 47.53 |
| diagnostic | server | udp | burst | 500 | burst | 5 | 239/2500 | 1776 | 0 | 148 | 12.58 | Yes | 1.71 | 0.57 | 25.36 |
| diagnostic | server | udp | stateful | 50 | steady | 60 | 3000/3000 | 0 | 0 | 0 | 2.88 | Yes | 7.56 | 1.24 | 39.08 |
| diagnostic | client | tcp | stateless | 1000 | steady | 15 | 15000/15000 | 0 | 0 | 0 | 0.20 | Yes | 1.71 | 0.56 | 28.52 |
| diagnostic | server | tcp | stateless | 5000 | steady | 20 | 99998/100000 | 2 | 0 | 0 | 0.17 | Yes | 1.66 | 0.50 | 26.33 |
| diagnostic | server | tcp | burst | 500 | steady | 6 | 3000/3000 | 0 | 0 | 0 | 0.25 | Yes | 1.60 | 0.45 | 26.94 |
| diagnostic | server | tcp | slow-reader | 300 | steady | 5 | 188/1500 | 0 | 0 | 0 | 2.23 | No | 50.74 | 1.74 | 130.38 |
| long-dialog | server | tcp | call | 20 | steady | 12 | 240/240 | 0 | 0 | 0 | 8053.06 | Yes | 3.27 | 0.66 | 29.61 |
| registration-stress | client | wss | register-auth | 50 | steady | 10 | 500/500 | 0 | 0 | 0 | 1040.19 | Yes | 2.07 | 0.60 | 30.66 |

Heap allocated is a sampled Go heap value. Diagnostic snapshots perform a forced GC. Darwin provides process peak RSS; current RSS is unavailable. Raw profiles and reports remain in the private run directory outside Git.

| Run | Idle heap MiB | Active heap MiB | Cutoff heap MiB | Post-close heap MiB | Active live transactions | Cutoff live transactions | Outstanding flows at cutoff | GC count (post-close) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| fault-server-udp-stateful-5-cpu4-ep1-cap1-rep1 | 0.47 | 0.86 | 1.03 | 1.04 | 5 | 0 | 0 | 0 |
| fault-server-tcp-slow-reader-300-cpu4-ep1-cap1-rep1 | 0.47 | 51.67 | 105.21 | 105.23 | 0 | 0 | 0 | 7 |
| fault-server-udp-burst-200-cpu4-ep1-cap1-rep1 | 0.40 | 0.72 | 1.98 | 2.00 | 0 | 0 | 0 | 1 |
| fault-server-tcp-burst-1000-cpu4-ep1-cap1-rep1 | 0.40 | 2.69 | 2.71 | 2.73 | 0 | 0 | 0 | 1 |
| soak-server-udp-stateful-50-cpu4-ep1-cap1-rep1 | 0.40 | 11.02 | 7.30 | 7.33 | 1598 | 0 | 0 | 82 |
| diagnostic-server-udp-stateless-1000-cpu4-ep1-cap1-rep1 | 0.45 | 1.71 | 0.56 | 0.49 | 0 | 0 | 0 | 124 |
| diagnostic-client-tcp-stateless-1000-cpu4-ep1-cap1-rep1 | 0.40 | 1.71 | 0.57 | 0.54 | 0 | 0 | 0 | 166 |
| diagnostic-server-udp-stateful-60-cpu4-ep1-cap1-rep1 | 0.45 | 2.73 | 0.69 | 0.45 | 300 | 0 | 0 | 24 |
| diagnostic-server-tcp-call-100-cpu4-ep1-cap1-rep1 | 0.39 | 7.68 | 1.14 | 0.50 | 0 | 0 | 0 | 45 |
| diagnostic-server-udp-burst-500-cpu4-ep1-cap1-rep1 | 0.45 | 1.71 | 0.57 | 0.50 | 0 | 0 | 0 | 19 |
| diagnostic-server-udp-stateful-50-cpu4-ep1-cap1-rep1 | 0.45 | 7.56 | 1.24 | 0.50 | 1600 | 0 | 0 | 42 |
| diagnostic-client-tcp-stateless-1000-cpu4-ep1-cap1-rep2 | 0.40 | 1.71 | 0.57 | 0.54 | 0 | 0 | 0 | 167 |
| diagnostic-server-tcp-stateless-5000-cpu4-ep1-cap1-rep1 | 0.39 | 1.66 | 0.50 | 0.49 | 0 | 0 | 0 | 885 |
| diagnostic-server-tcp-burst-500-cpu4-ep1-cap1-rep1 | 0.39 | 1.60 | 0.46 | 0.44 | 0 | 0 | 0 | 39 |
| diagnostic-server-tcp-slow-reader-300-cpu4-ep1-cap1-rep1 | 0.42 | 50.74 | 1.75 | 1.65 | 0 | 0 | 0 | 22 |
| long-dialog-server-tcp-call-20-cpu4-ep1-cap1-rep1 | 0.39 | 3.09 | 0.67 | 0.49 | 0 | 0 | 0 | 32 |
| registration-stress-client-wss-register-auth-50-cpu4-ep1-cap1-rep1 | 0.43 | 2.07 | 0.61 | 0.57 | 0 | 0 | 0 | 56 |

The trial tables derive from `matrix.jsonl` and per-trial `result.json` generated by the harness. A failed trial remains visible in the table.


## Capacity classification

The harness sweep command evaluated each repeated rate with the declared
1% unsuccessful fraction, 50 ms successful p99, minimum ten successes
and backlog-growth limit of ten.

| Offered OPTIONS/s | UDP stateless server | TCP stateless server |
| ---: | --- | --- |
| 100 | Inconclusive (driver misses) | Inconclusive (driver misses) |
| 500 | Passing | Passing |
| 2,000 | Inconclusive (driver misses) | Inconclusive (driver misses) |
| 5,000 | Inconclusive (peer capacity errors) | Passing |
| 10,000 | Unmeasured | Passing |
| 20,000 | Unmeasured | Inconclusive (driver misses) |

The TCP 10,000/s step is the highest independently passing tested step.
The sweep has no consecutive passing range beginning at 100/s because
some earlier steps had driver misses. No target saturation rate was
established. The default UDP stateful step at 8/s observed 1,126 target
capacity error events and 329 peer capacity error events across three trials,
with 48 of 72 steady arrivals successful. The increased profile completed
72 of 72 steady arrivals and reported zero capacity errors. The increased
profile's sweep was inconclusive due to a warm-up miss. The actual
steady-state population was 256 completed transactions, compared with the
observed 128 timer-bound population under default capacity.

## Workload and recovery evidence

The 105 trial plans used one target executable and driver hash, including
12 diagnostic runs. Across different workload types and deliberate faults
there were 862,474 scheduled steady arrivals and 855,887 successful flows.
These totals are coverage evidence across the investigation.

- Lost UDP finals. Ten initial final responses were discarded. All ten
  logical exchanges completed, and the server observed 20 requests and
  the client 20 responses. After expiry, the server retired all ten
  transactions.
- Slow TCP reader. Of 1,500 planned arrivals, all 188 independent healthy
  flows completed. The 1,312 deliberately unread flows remained unresolved.
  The server recorded 1,292 local failures while the stalled stream was
  retired. The diagnostic run sampled 53.17 MB live heap while active,
  1.84 MB at cutoff and 1.73 MB after close. Peak RSS was 136.71 MB.
  No observed flow or protocol retention remained at cutoff. The report
  retains the incomplete outcome classification for intentionally unread
  replies.
- Large then small messages. Explicit structured UDP sending limits the
  wire extent to 1,300 bytes through [signaling.DatagramLimit](../../../../signaling/stateless.go).
  The large UDP series therefore observed 300 failed 8 KiB payload sends
  and 300 completed small sends. The TCP paced diagnostic variant offered
  1,500 large then 1,500 small messages and all 3,000 completed. The
  separate simultaneous-arrival TCP burst completed 311 of 1,000 scheduled
  flows with 689 driver misses under the finite in-flight limit.
- Five-minute stateful UDP soak. At 50/s, 14,964 attempted arrivals
  succeeded and the generator missed 36 of 15,000 scheduled arrivals.
  There were zero capacity errors. The active population was 1,598
  completed transactions, falling to zero at cutoff. Sampled allocated
  heap peaked at 11.02 MiB and RSS at 32.89 MiB. The goroutine count
  returned from nine to three after close. The GC count stayed at 82
  from drain through close, so the 7.33 MiB post-close allocated heap
  still includes memory awaiting collection.
- Diagnostic equilibrium repeat at 50/s, 33 s warm-up, 60 s load and
  34 s drain. All 3,000 steady arrivals succeeded. At the steady-start
  snapshot, heap after GC was 6,349,096 bytes with 1,600 retained
  transactions. The active diagnostic snapshot reported 7,929,816
  bytes, including profiling allocations. After expiry and GC the
  live heap was 1,304,192 bytes at cutoff, followed by 524,120 bytes
  after close versus 476,752 idle bytes. This supports reclamation of
  the measured transaction population.
- Long TCP calls. The eight-second hold trial offered 20 calls/s for
  12 s with 256 added SDP bytes, then drained for 44 s. All 240 calls
  completed. At the active snapshot there were 120 confirmed calls and
  3,240,056 live heap bytes. At drain there were 160 active calls and
  3,424,544 live heap bytes, and at cutoff there were zero confirmed
  calls and 706,320 live heap bytes. This includes session, transaction,
  dialog, SDP, stream and application-driver state.
- Authenticated WSS registration. All 500 logical registrations at 50/s
  completed with exactly 500 challenges, refreshes and removals. The
  client reused one verified connection. At the active snapshot there
  were 50 active registration flows and 2,166,896 live heap bytes. At
  cutoff there were zero active registration flows and 644,928 live
  heap bytes.

The initial soak used five minutes at the selected rate to establish local
recovery evidence. The suggested 30–60 minute endurance runs remain useful
for a subsequent stress campaign. The current samples cannot establish the
absence of leaks under every workload.

## Supplemental focused probes

The following local probes were run with the same production library after
the main trial series. Their small temporary Go sources, output and raw
profiles are in the private run directory. The UDP probe measures local
send admission to a loopback reader without SIP response processing.
Each driver worker submits 2,000 structured OPTIONS requests through one
UDP transport with explicit 4,096 socket, transport and stateless operation
limits and 32 MiB socket and transport budgets.

| Concurrent workers | Local sends completed | I/O direction occupied | Other failures |
| ---: | ---: | ---: | ---: |
| 1 | 2,000 | 0 | 0 |
| 2 | 3,076 | 924 | 0 |
| 4 | 4,661 | 3,339 | 0 |
| 8 | 8,027 | 7,973 | 0 |

All concurrent refusals in this probe reported the explicit secondary
cause `I/O direction is already occupied`. These results identify a
specific source of write admission rejection independent of configured
aggregate operation limits.

The connection probe uses two SipForge endpoints and opens independent
local connections with verified TLS for secure transports. The measurements
include both connection owners and harness costs, and are incremental live
heap bytes per connected pair after forced GC.

| Transport | 16 pairs (B/pair) | 32 pairs (B/pair) |
| --- | ---: | ---: |
| TCP | 18,245 | 18,197 |
| TLS | 34,563 | 34,493 |
| WS | 29,054 | 28,891 |
| WSS | 27,932 | 35,482 |

The driver-only control copied the same pacing and accounting source into
a temporary test and returned success from an empty flow operation, without
network I/O. It used GOMAXPROCS=4, three seconds of arrivals, a 500 ms drain,
256 in-flight slots and 10 ms scheduling tolerance. This quantifies pacing
overhead separately.

| Arrivals/s | Attempts | Driver misses | CPU time per attempt (μs) |
| ---: | ---: | ---: | ---: |
| 100 | 300 | 0 | 118.03 |
| 500 | 1,500 | 0 | 3,539.93 |
| 1,000 | 3,000 | 0 | 1,767.69 |
| 2,000 | 6,000 | 0 | 884.69 |
| 5,000 | 15,000 | 0 | 353.76 |

The yield-based pacing loop consumes roughly 1.77 CPU cores during
the steady high-rate control. Client-side process CPU measurements include
this cost. A separate faster pacing strategy or raw traffic driver would
improve future client CPU attribution and saturation studies.

All three probe sources and their output are available in the private
baseline directory under `udp-lane-probe.go`, `connection-population/`
and `driver-overhead/`. The primary versioned harness population probes
remain in [population_test.go](../../../../integration/performance/population_test.go).

## Profile evidence

Eleven diagnostic trials successfully captured their selected role.
The twelve initial and repeated diagnostic attempts include one TCP client
run whose scheduler trace reached the default output quota. All 15,000
SIP exchanges succeeded, and the report correctly recorded failed
diagnostic captures. The repeated run held the same rate and workload
with a 512 MiB finite output budget and produced a complete 42,000,212-byte
trace.

All 99 selected profile and trace analysis commands returned success.
The repeated CPU and allocation samples listed below are estimates from
Go's sampled profiles. CPU profiles on this Darwin host include substantial
runtime scheduling and kernel-call stacks. Diagnostic samples and overhead
are excluded from the unprofiled capacity classification.

| Target workload | CPU sampled / measured wall | Allocation observations |
| --- | ---: | --- |
| UDP stateless server, 1,000/s | 0.83 s / 15.11 s | 210.65 MiB allocation difference. AppendHeader 28.52 MiB flat, collectResponseFields 28.02 MiB flat. |
| TCP stateless server, 5,000/s | 4.98 s / 20.11 s | 1,440.07 MiB allocation difference. AppendHeader 177.62 MiB flat, collectResponseFields 167.62 MiB flat, context cancellation propagation 86.51 MiB flat. |
| TCP stateless client, 1,000/s | 22.35 s / 15.10 s | 266.36 MiB allocation difference. AppendHeader 27.52 MiB flat and context cancellation propagation 26.50 MiB flat. CPU is dominated by the pacing control. |
| TCP call server, 100/s | 2.10 s / 10.12 s | 149.03 MiB allocation difference. SIP URI cloning 18 MiB flat and address-header cloning 13 MiB flat. |
| TCP slow reader, 300/s | 0.52 s / 5.11 s | 124.78 MiB allocation difference. encodeTransportMessage 55.62 MiB flat and bytes.Clone 41.23 MiB flat. |

For the allocation differences, the commands used the steady allocation
snapshot as `-base` and the drain allocation snapshot as the target.
Profiles, the executable, JSON trial input and the complete local
`pprof` text reports remain outside Git. See [profiling instructions](../../../../docs/performance.md#profiling).

## Interpretation and follow-up work

The measurements show several separate costs and limiting conditions.

- **UDP write admission.** Stateful call and registration trials at only five arrivals/s already observed capacity failures on the sending side. All three 5,000/s stateless UDP trials recorded at least one peer-side capacity error, while TCP completed all 60,000 scheduled exchanges across its three 5,000/s runs and all 120,000 exchanges across three 10,000/s runs. At 20,000/s the driver missed 606 of 240,000 steady arrivals, so the target saturation point remains unmeasured. The UDP native registration enforces a single occupied I/O lane per direction in [Registration.admit](../../../../internal/socket/io_service.go). The prepared send path translates the socket capacity error into an endpoint capacity error in [submitUDP](../../../../endpoint/udp_delivery.go). The focused concurrent UDP probe above confirmed the exact occupied-direction secondary error at 2, 4 and 8 workers. Test a bounded UDP admission/write design and preserve callback timing, ownership, cancellation and shutdown behavior.

- **Response preparation allocations.** The 1,000/s UDP stateless server run generated 210.65 MiB of estimated cumulative allocation in the steady profile difference. `sip.Message.AppendHeader` accounted for 28.52 MiB flat (13.54%) and 63.03 MiB cumulative (29.92%). `endpoint.collectResponseFields` accounted for 28.02 MiB flat (13.30%). The TCP call profile also attributed 18 MiB flat to SIP URI cloning and 13 MiB flat to address-header cloning. Test pre-sizing the ordinary borrowed response row list and the owned message row storage and reducing avoidable temporary copies. Preserve header order, independent response ownership, malformed-input handling and the shared-buffer invariants in ADR 0001.

- **Transaction and frame retention.** Allocated transaction records cost roughly 2.60 KiB per object in the separate 256-object probe after conversion from sampled bytes. A live UDP transaction adds deadline and replay storage. The default 128-timer budget and 32-second Timer J naturally constrain new stateful transactions. At 8/s after warm-up, the three default-capacity trials completed 48 of 72 steady arrivals, while the increased-capacity trials completed 72 of 72 with 256 retained transactions at equilibrium. The default trials observed both target and peer errors, so they establish observed resource saturation and do not isolate the maximum target rate. Keep the protocol timers intact while investigating the retained record layout, replay buffer size and practical capacity configuration. Tiny held UDP frames consumed roughly 66.96 KiB per hold in the probe, while cloned short SIP messages consumed roughly 3.12 KiB. A hold pins the complete backing allocation by contract. For callers that only need small fields, copy those values or clone the message. Investigate smaller receive-buffer configurations and retention policy under the existing lifetime contract before proposing changes.

- **CPU and synchronization.** On macOS, the UDP stateless CPU profile contained 830 ms of samples over 15.11 seconds, dominated by runtime and syscall activity. The TCP call profile contained 2.10 seconds of samples over 10.12 seconds, with `runtime.pthread_cond_signal` at 33.33% flat. The sampled mutex delays in these runs were only 0.47 ms and 4.31 ms respectively, and block samples largely reflected idle channel and condition waits. These data suggest investigating scheduling and send-path wakeups under higher load, with no established case yet for broad lock restructuring. Runtime yielding for the high-rate peer driver itself consumed substantial CPU and is visible in the client-side diagnostic.

- **Scaling.** At 2,000/s TCP, one Go CPU slot delivered all 18,000 scheduled exchanges across three repetitions. Increasing parallelism to four or eight did not increase completed throughput at the fixed offered rate. Four endpoints were similarly able to sustain the same offered rate, with slightly higher measured p99. The 10,000/s TCP step passed all three repetitions. At 20,000/s all 239,394 attempted flows succeeded, with 606 missed arrivals. Generator misses at some lower steps prevent a consecutive passing range, and the inability of the local driver or peer to maintain a proposed step prevents a target saturation claim.

The first optimization proposal should focus on the confirmed UDP send-lane bottleneck. A separate proposal can focus on response-message allocation and ownership. The slow-reader profile also identifies encoded wire allocations and buffer copying as candidates for bounded stream-send optimization. Each change should compare matched
baseline and candidate runs with independently fixed peer/controller builds
and retain the existing SIP, lifecycle, race and security tests.

The approved UDP admission optimization, SIP preparation allocation change
and parallel TCP generator investigation are documented with their subsequent
matched and diagnostic results in the archived evidence for
[UDP admission](../2027-01-02-optimize-udp-send-admission/evidence.md),
[SIP message preparation](../2027-01-02-optimize-sip-message-allocations/evidence.md)
and [parallel TCP generators](../2027-01-02-add-parallel-load-generators/evidence.md).
The figures above describe the initial archived baseline.
