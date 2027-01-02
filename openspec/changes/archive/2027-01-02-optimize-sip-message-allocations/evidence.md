# SIP message preparation allocations evidence

The [initial baseline](../2027-01-02-add-performance-load-harness/evidence.md) and its pinned executable are
preserved independently of the optimized builds. The following comparisons use
local loopback workloads on the same Apple M3 Pro (12 logical CPUs), Darwin
ARM64 and Go 1.27.2. All generated binaries, plans and raw profiles are stored
outside the checkout.

## SIP message preparation allocations

The immediate control is the archived UDP admission build, SHA-256
`ba3a3745e60dc07e467ade86d8edd5b5f588d31add0cefdcacb9676ecbc87aac`.
The original accepted component baseline also remains available. The response
validation pass now retains only the identity and To row needed for tag
construction. The copy pass walks the ordered source again. Header name and
value use one independently owned allocation when both spans are nonempty.
All typed metadata retains its existing independent clone path.

### Row storage trade-off

A private synthetic probe used the same borrowed generic header in constructed
responses with increasing row counts, GOMAXPROCS=4 and three 100 ms repetitions.
The selected policy grows the buffer toward eight rows on the third append.
The evaluated first-append capacities of four and eight raised the cost of a
one-row message from 720 B to 1,056 B and 1,632 B respectively. Growing to eight
on the second append raised the two-row cost from 968 B to 1,768 B. The selected
third-append policy retains the original byte cost for zero, one and two rows. The
three- and four-row cases reserve eight rows earlier than the previous growth
to four, increasing reserved row storage for those sizes. The probe did not
sample those two intermediate sizes directly.

| Rows | Median B/op before → after | Median allocs/op before → after | Median ns/op before → after |
| ---: | ---: | ---: | ---: |
| 0 | 584 → 584 | 2 → 2 | 74.1 → 75.8 |
| 1 | 720 → 720 | 5 → 4 | 113.1 → 119.7 |
| 2 | 968 → 968 | 8 → 6 | 186.0 → 179.2 |
| 5 | 2,512 → 2,064 | 16 → 10 | 423.4 → 317.4 |
| 7 | 2,560 → 2,112 | 20 → 12 | 491.3 → 366.5 |
| 8 | 2,584 → 2,136 | 22 → 13 | 539.6 → 390.0 |
| 16 | 4,824 → 4,376 | 39 → 22 | 952.7 → 718.1 |

Raw probe source (`header-row-probe.go`), binaries and outputs for each evaluated
capacity are in the private `2027-01-02-message-allocations` evidence directory.

### Component benchmarks

The same existing benchmark cases ran with Go 1.27.2, GOMAXPROCS=4, five
200 ms repetitions. All 120 measurements completed. Medians are shown below.

| Benchmark | ns/op before → after | B/op before → after | allocs/op before → after |
| --- | ---: | ---: | ---: |
| EndpointMessagePreparation/tracking-off/request | 3,002.00 → 2,978.00 | 6,736 → 6,264 | 67 → 61 |
| EndpointMessagePreparation/tracking-off/response | 2,317.00 → 2,102.00 | 8,296 → 6,008 | 70 → 60 |
| EndpointMessagePreparation/tracking-off/retain-release | 25.75 → 26.07 | 112 → 112 | 1 → 1 |
| EndpointMessagePreparation/tracking-on/request | 3,489.00 → 3,237.00 | 6,784 → 6,312 | 69 → 63 |
| EndpointMessagePreparation/tracking-on/response | 2,895.00 → 2,460.00 | 8,344 → 6,056 | 72 → 62 |
| EndpointMessagePreparation/tracking-on/retain-release | 392.60 → 402.70 | 160 → 160 | 3 → 3 |
| MessageEnvelope/warmed-scratch | 1,811.00 → 1,789.00 | 0 → 0 | 0 → 0 |
| MessageEnvelope/growing-scratch | 2,123.00 → 2,144.00 | 3,080 → 3,080 | 16 → 16 |
| MessageEnvelope/convenience | 2,165.00 → 2,188.00 | 3,656 → 3,656 | 17 → 17 |
| MessageEnvelope/malformed-start | 160.20 → 159.10 | 224 → 224 | 4 → 4 |
| MessageEnvelope/recoverable-diagnostic | 187.50 → 190.10 | 88 → 88 | 3 → 3 |
| MessageEnvelope/write | 612.10 → 594.70 | 0 → 0 | 0 → 0 |

Raw results are `components-before.txt` and `components-after.txt`.

### Matched exchange and profile evidence

The candidate target SHA-256 was
`2e79f027be60b5da7f9dd33decd7113394698feb360cd9b1335ac00cb7531365`.
The archived peer and controller and their driver identity were identical to
change 106. The initial third control trial at 500/s overlapped compilation,
missed seven arrivals and reported one peer capacity event. It remains in the
raw manifest and was invalidated by the harness. A replacement repetition
using the same plan passed. The comparison tool accepted three valid control
and three valid candidate repetitions, with 6,000/6,000 completed exchanges
in each group and the offered rate of 500/s maintained in all six trials.

| Target workload | Allocated bytes/attempt before → after | Allocations/attempt before → after | CPU µs/success before → after | Successful/planned before → after |
| --- | ---: | ---: | ---: | ---: |
| UDP server 500/s, unprofiled, median | 13,466 → 11,171 | 138.20 → 128.16 | 65.72 → 63.63 | 6,000/6,000 → 6,000/6,000 |
| UDP server 1,000/s, profile | 14,124 → 11,831 | 138.41 → 128.39 | 68.54 → 65.96 | 15,000/15,000 → 15,000/15,000 |
| TCP client 1,000/s, profile | 18,707 → 18,242 | 230.37 → 223.39 | 1,790.47 → 1,795.85 | 15,000/15,000 → 15,000/15,000 |

Unprofiled p99 ranges were 0.197–0.229 ms before and 0.180–0.197 ms after.
The comparison report observes equal throughput at the fixed offered rate.
The sampled allocation profile for UDP shows 214.69 MiB before and 155.61
MiB after across the steady-window delta; `collectResponseFields` was a
32.52 MiB flat allocation site before and dropped out of the top 25 after.
Client sampled allocation totals were 274.04 and 272.95 MiB, respectively.
The runtime allocation counters provide the per-attempt figures in the table;
pprof samples and single diagnostic runs have sampling and timing variance.
Profiled runs are excluded from throughput comparison.

Private evidence directory `~/.local/share/sipforge/performance-baselines/2027-01-02-message-allocations/`
contains both raw manifests, plan and result files, the accepted comparison
report, CPU, heap, allocation and trace captures, and flat/cumulative pprof
analysis. Each analysis command completed successfully.
