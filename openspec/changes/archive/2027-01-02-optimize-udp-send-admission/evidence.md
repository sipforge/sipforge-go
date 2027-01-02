# Prepared UDP write admission evidence

The [initial baseline](../2027-01-02-add-performance-load-harness/evidence.md) and its pinned executable are
preserved independently of the optimized builds. The following comparisons use
local loopback workloads on the same Apple M3 Pro (12 logical CPUs), Darwin
ARM64 and Go 1.27.2. All generated binaries, plans and raw profiles are stored
outside the checkout.

## Prepared UDP write admission

Three repetitions of the original occupied-direction probe, augmented with
process CPU time, wall time and runtime allocation deltas, used GOMAXPROCS=4
and 2,000 structured UDP submissions per worker. The peer drained UDP packets
without generating SIP responses. The probe counts local send results, and
therefore measures local write admission and completed writes rather than
remote SIP exchanges. Both builds used the same augmented probe source.

| Workers | Before successful/planned | After successful/planned | Before occupied | After occupied | Median successful sends/s before → after | Median CPU µs/success before → after | Median B/attempt before → after | Median allocs/attempt before → after |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 6,000/6,000 | 6,000/6,000 | 0 | 0 | 46,334 → 46,036 | 41.56 → 41.75 | 13,518 → 13,480 | 165.37 → 165.34 |
| 2 | 9,769/12,000 | 12,000/12,000 | 2,231 | 0 | 76,235 → 88,456 | 36.01 → 31.05 | 13,318 → 13,440 | 163.60 → 165.29 |
| 4 | 13,922/24,000 | 24,000/24,000 | 10,078 | 0 | 82,496 → 96,277 | 40.10 → 29.49 | 13,179 → 13,583 | 161.66 → 167.93 |
| 8 | 24,535/48,000 | 48,000/48,000 | 23,465 | 0 | 78,705 → 99,775 | 44.06 → 28.41 | 13,134 → 13,584 | 161.09 → 168.02 |

No other errors occurred in either group. Allocation cost per attempt grows
under contention as formerly rejected attempts now reach the actual write and
queued operations allocate their wait records. The CPU cost per completed
local send falls. The short trials include runtime, peer-draining and
measurement work, so the timing is descriptive.

Raw evidence: `~/.local/share/sipforge/performance-baselines/2027-01-02-udp-admission/`
contains the augmented `probe.go`, `probe-before`, `probe-after-final` and their
three-run output files.

SHA-256 of the baseline probe: `2e48d3604632fed5f9a605142890898c43cef5fd328a96848762875b90e25a10`.
SHA-256 of the corrected probe: `c5af58e5f4fc3825429996dbd69588c08e080285e8c1d21df57500067333566c`.

### Matched endpoint exchanges

The archived controller and peer remained fixed at SHA-256
`03e75b136a9ebd6c1625367415c4856cc04162583d08b0b79ae440772a148218`.
The corrected target was `ba3a3745e60dc07e467ade86d8edd5b5f588d31add0cefdcacb9676ecbc87aac`,
with the identical embedded driver hash
`429abe773f5aa3c4c45a62651fed32d1f3690ddb23cbd64026680e9b1f350ab4`.
Each group has three unprofiled, four-second steady windows with one UDP
server endpoint, target CPU=4, explicit increased limits and the original
warmup and drain durations.

| Offered/s | Success/planned before → after | Misses before → after | Peer capacity events before → after | Target capacity events before → after | p99 range ms before → after | Median server CPU µs/success before → after | Median bytes/attempt before → after |
| ---: | ---: | ---: | ---: | ---: | --- | ---: | ---: |
| 2,000 | 23,998/24,000 → 24,000/24,000 | 2 → 0 | 0 → 1 | 0 → 0 | 0.221–0.246 → 0.172–0.180 | 69.06 → 65.08 | 13,445 → 13,443 |
| 5,000 | 59,998/60,000 → 59,999/60,000 | 0 → 1 | 5 → 1 | 0 → 0 | 0.147–0.164 → 0.139–0.156 | 57.11 → 53.03 | 13,431 → 13,433 |

Peer capacity events include warm-up and drain. A focused regression run
may have overlapped the first candidate trial. The harness comparison reports
insufficient valid independent repetitions because of generator misses and
peer capacity events. The table therefore records descriptive observations,
and the corrected admission behavior is established by the direct probe and
deterministic tests. `comparison-manifest.json`, both comparison reports and
all six trial directories are retained in the private evidence directory.
