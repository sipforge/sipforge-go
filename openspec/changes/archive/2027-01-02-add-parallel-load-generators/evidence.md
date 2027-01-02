# Parallel TCP load generators evidence

The [initial baseline](../2027-01-02-add-performance-load-harness/evidence.md) and its pinned executable are
preserved independently of the optimized builds. The following comparisons use
local loopback workloads on the same Apple M3 Pro (12 logical CPUs), Darwin
ARM64 and Go 1.27.2. All generated binaries, plans and raw profiles are stored
outside the checkout.

## Parallel TCP load generators

The capacity extension measures the SIPForge TCP OPTIONS server through the
public API with independently paced SIPForge peer processes. The target
build includes the two production optimizations above. Raw plans, results,
process and latency evidence, comparison reports and all pilot executables
are in `~/.local/share/sipforge/performance-baselines/2027-01-02-parallel-tcp/`.
The archived one-driver baseline remains independent of the changed driver.

### Choosing the pacing and generator topology

Several bounded pilot configurations exposed generator scheduling jitter on
the shared host. All these observations are retained. The uniform 20,000/s
pilot with one generator missed 1,146 of 40,000 slots. Two generators at the
same aggregate rate missed 69. Four generators at 40,000/s missed 439 of
80,000 slots. All attempted exchanges completed successfully. These trials
used two-second windows and the preliminary uniform driver.

Fixed 2 ms simultaneous microbatches reduced producer CPU cost. One four-driver
pilot completed all 120,000 exchanges at 60,000/s, but four-second repetitions
with the corrected simultaneous driver still had late slots at every offered
rate. At 80,000/s and 100,000/s the aggregate in-flight budget also became
occupied, and p99 rose above 50 ms. The sweep remains inconclusive for target
saturation. A 5 ms simultaneous pilot had greater latency at high rates.

The final driver staggers each generator's planned batches within the interval
and polls the clock for at most 750 microseconds near the deadline. The slot
count, unique global IDs and no-release rule past each generator's own next
boundary were preserved. The 2/5/10 ms staggered pilots retained distinct
cadence and binary identities. One 5 ms pilot completed 120,000/120,000
exchanges at 60,000/s, and a 10 ms pilot completed 40,000/40,000 at 20,000/s.
Ten milliseconds was selected for the repeated matrix because its larger
individual dispatch windows and lower generator CPU cost reduced timing
pressure. All failed or inconclusive pilot and capacity results remain in
the manifest. The final harness SHA-256 is
`d5b0caf214503d871023d0cc968c20b7d2ce8de434b2007a5d71fbff47d4c2c5`.

The criteria declared before execution are 1% unsuccessful, successful p99
at most 50 ms, at least ten successful samples, at most ten additional
outstanding flows during the steady window, zero generator misses and peer
capacity errors and no generator CPU fraction greater than 90%. Every step
uses three fresh unprofiled trials with increased finite endpoint limits and a
4,096 aggregate in-flight bound. Target CPU=4 is held constant across
comparison topologies. The two- and four-second windows are reported as
separate plans. CPU fractions use actual per-process steady sampling intervals.

### Repeated capacity matrix

The 22 steps and 66 independent capacity trials scheduled 6,180,000 arrivals.
All 6,010,202 attempted exchanges succeeded, with 169,798 generator misses
and no endpoint capacity events. The table includes those missed slots.
Generator CPU fractions are shown across all constituent processes and
repetitions. Target CPU cores are the observed process CPU consumed over
the steady metric interval, rather than configured slots.

| Generators × CPU | Target endpoints | Window s | Offered/s | Success/planned | Missed | p99 ms range | Generator CPU fraction range | Target CPU cores range | Assessment |
| --- | ---: | ---: | ---: | ---: | ---: | --- | --- | --- | --- |
| 1 × 4 | 1 | 2 | 10,000 | 60,000/60,000 | 0 | 6.816–7.078 | 0.344–0.378 | 0.909–0.997 | passing |
| 1 × 4 | 1 | 2 | 20,000 | 120,000/120,000 | 0 | 14.680–24.117 | 0.374–0.426 | 1.002–1.148 | passing |
| 2 × 4 | 1 | 2 | 10,000 | 60,000/60,000 | 0 | 5.505–6.029 | 0.180–0.200 | 0.954–1.069 | passing |
| 2 × 4 | 1 | 2 | 20,000 | 119,990/120,000 | 10 | 8.389–11.010 | 0.250–0.265 | 1.344–1.408 | inconclusive |
| 2 × 4 | 1 | 2 | 40,000 | 239,745/240,000 | 255 | 35.652–37.749 | 0.315–0.327 | 1.612–1.657 | inconclusive |
| 4 × 2 | 1 | 4 | 20,000 | 239,981/240,000 | 19 | 2.490–2.490 | 0.152–0.157 | 0.999–1.018 | inconclusive |
| 4 × 2 | 1 | 4 | 40,000 | 479,425/480,000 | 575 | 12.583–16.777 | 0.272–0.280 | 1.636–1.654 | inconclusive |
| 4 × 3 | 1 | 2 | 20,000 | 120,000/120,000 | 0 | 5.767–8.913 | 0.132–0.140 | 1.169–1.222 | passing |
| 4 × 3 | 1 | 2 | 40,000 | 239,501/240,000 | 499 | 19.923–26.214 | 0.216–0.233 | 1.691–1.751 | inconclusive |
| 4 × 3 | 1 | 2 | 60,000 | 358,402/360,000 | 1,598 | 35.652–67.109 | 0.379–0.399 | 2.681–2.702 | inconclusive |
| 4 × 3 | 2 | 2 | 20,000 | 120,000/120,000 | 0 | 5.243–7.864 | 0.128–0.137 | 1.097–1.147 | passing |
| 4 × 3 | 2 | 2 | 40,000 | 239,362/240,000 | 638 | 18.874–24.117 | 0.210–0.228 | 1.587–1.615 | inconclusive |
| 4 × 3 | 4 | 2 | 20,000 | 120,000/120,000 | 0 | 2.228–9.961 | 0.130–0.141 | 1.093–1.149 | passing |
| 4 × 3 | 4 | 2 | 40,000 | 239,431/240,000 | 569 | 20.972–26.214 | 0.212–0.228 | 1.569–1.583 | inconclusive |
| 8 × 1 | 1 | 4 | 40,000 | 479,773/480,000 | 227 | 12.583–16.253 | 0.225–0.234 | 1.703–1.706 | inconclusive |
| 8 × 1 | 1 | 4 | 60,000 | 719,164/720,000 | 836 | 35.652–48.234 | 0.351–0.373 | 2.450–2.491 | inconclusive |
| 8 × 1 | 1 | 4 | 80,000 | 894,888/960,000 | 65,112 | 62.915–71.303 | 0.595–0.620 | 3.201–3.242 | inconclusive |
| 8 × 2 | 1 | 2 | 10,000 | 60,000/60,000 | 0 | 1.114–1.376 | 0.070–0.079 | 0.651–0.680 | passing |
| 8 × 2 | 1 | 2 | 20,000 | 119,989/120,000 | 11 | 1.245–9.961 | 0.107–0.113 | 1.000–1.012 | inconclusive |
| 8 × 2 | 1 | 2 | 40,000 | 239,631/240,000 | 369 | 17.826–22.020 | 0.164–0.175 | 1.954–1.981 | inconclusive |
| 8 × 2 | 1 | 2 | 60,000 | 355,761/360,000 | 4,239 | 79.692–83.886 | 0.277–0.338 | 2.784–2.860 | inconclusive |
| 8 × 2 | 1 | 2 | 80,000 | 385,159/480,000 | 94,841 | 79.692–92.275 | 0.382–0.408 | 2.921–2.978 | inconclusive |

The accepted two-second lower bounds are 20,000/s on a single connection
and 20,000/s across four connections to one, two or four target endpoints.
The two- and eight-generator configurations repeatably pass 10,000/s. At the
40,000–80,000/s steps the high observed success counts describe achieved
exchange volume, while even a small generator miss invalidates a claim of
repeatably sustainable offered load. At 80,000/s with eight generators and
one target endpoint, 894,888 exchanges completed across three four-second
cohorts. Higher latency and the observed in-flight pressure indicate a
congested configuration; the report withheld a target-only saturation point.

The per-topology sweep JSON and Markdown files, `trials.jsonl`,
`final-summary.json` and the private executable reproduce these assessments.
Earlier simultaneous-batch and uniform pilot builds are retained alongside
the final driver, with no across-driver speedup attribution.

### Final target-only diagnostic captures

Two separate five-second 10 ms staggered TCP server diagnostic runs used
four generators, one endpoint and CPU=4. The 20,000/s profile completed
100,000/100,000 exchanges, and the 60,000/s profile completed 299,877/300,000
with 123 missed generator slots. All attempted exchanges were successful.
Both are excluded from capacity classifications. CPU, allocation, active
and cutoff heap, block and mutex profiles and execution traces were readable;
all 16 analysis commands completed successfully.

| Profile rate/s | CPU µs/success | B/attempt | Allocs/attempt | Successful p99 ms |
| ---: | ---: | ---: | ---: | ---: |
| 20,000 | 60.73 | 12,532 | 138.99 | 2.23 |
| 60,000 | 48.99 | 12,390 | 137.48 | 62.91 |

In the 60,000/s capture, cumulative sampled allocation was approximately
3,553 MiB over the measured window. The largest flat application allocations
included ordered header storage growth (7.96%), context cancellation
propagation (6.19%), address-header clones (5.43%) and Via access (4.65%).
CPU samples in native syscalls, kqueue and runtime waiting paths dominate
this local Darwin profile. The target's sampled live heap was approximately
3.5 MiB at the active capture and 3.0 MiB at cutoff. Runtime and profiling
metadata contribute to these samples. These are diagnostic observations,
not unprofiled capacity measurements or evidence of a leak.

The `profile-tcp-server-rate20000-*` and `profile-tcp-server-rate60000-*`
manifests and analysis directories identify the raw profile and trace files.

### Independent raw TCP peer diagnostic

To remove public SIPForge client preparation and scheduling cost as a
confounding variable, a separate local process probe uses the same public
SIPForge stateless server response API and explicit aggregate endpoint limits,
with lightweight raw TCP peers. Each peer establishes one connection,
constructs independently identified synthetic SIP OPTIONS, and writes a
bounded planned batch of counted messages. It validates status, Via and
branch, Call-ID, CSeq and response framing. The peers report distinct steady
and drain outcomes, exact nearest-rank p99, and process CPU and heap samples.
The server records received requests, encoded responses, live connections and
capacity or local failures before the peers close their sockets. A peer's
successful connection setup and lack of read/write errors corroborate the
server connection count. Every child was reaped. The private source and
controller were independently protocol-reviewed and the smoke run passed
500/500 at 1,000/s over two endpoints.

This diagnostic uses a different traffic source and exact latency samples.
Its results are kept separate from the public-peer harness capacity sweep.
The same unsuccessful fraction, p99, outstanding-growth and generator
headroom criteria determine each raw observation. Three fresh four-second
repetitions per configuration use target CPU=4, aggregate in-flight=4,096,
no warm-up, two-second drain and increased finite target limits. The table
reports eventual cohort successes, throughput from actual steady completion
counts, generator CPU fraction across processes, and the number still
outstanding at the steady end. No valid claim attributes a generator miss
or failed/partial batch to the measured server.

| Connections × generator CPU | Target endpoints | Batch ms | Offered/s | Eventual success/planned | Late / in-flight misses | Steady success/s range | Exact p99 ms range | Generator CPU fraction range | Target CPU fraction range | Outstanding end range | Assessment |
| --- | ---: | ---: | ---: | ---: | ---: | --- | --- | --- | --- | --- | --- |
| 1 × 2 | 1 | 5 | 40,000 | 480,000/480,000 | 0 / 0 | 40000.000–40000.000 | 4.215–15.075 | 0.254–0.263 | 0.469–0.479 | 0.000–0.000 | passing |
| 1 × 2 | 1 | 5 | 80,000 | 13,492/960,000 | 0 / 0 | 1094.000–1185.000 | 46.005–46.753 | 0.008–0.008 | 0.015–0.015 | 24.000–60.000 | inconclusive |
| 4 × 1 | 1 | 5 | 60,000 | 720,000/720,000 | 0 / 0 | 59992.500–59999.000 | 1.807–10.884 | 0.132–0.138 | 0.512–0.522 | 4.000–30.000 | failing |
| 4 × 1 | 1 | 5 | 80,000 | 960,000/960,000 | 0 / 0 | 79992.750–79996.500 | 14.586–20.049 | 0.164–0.169 | 0.630–0.633 | 14.000–29.000 | failing |
| 4 × 1 | 1 | 5 | 100,000 | 1,200,000/1,200,000 | 0 / 0 | 99987.500–99989.750 | 24.588–28.208 | 0.218–0.222 | 0.699–0.700 | 41.000–50.000 | failing |
| 4 × 1 | 1 | 5 | 120,000 | 1,438,054/1,440,000 | 0 / 1,946 | 119761.750–119867.500 | 31.676–33.797 | 0.283–0.300 | 0.764–0.768 | 87.000–122.000 | inconclusive |
| 4 × 1 | 1 | 10 | 40,000 | 480,000/480,000 | 0 / 0 | 39995.250–40000.000 | 3.144–3.392 | 0.127–0.136 | 0.496–0.510 | 0.000–19.000 | failing |
| 4 × 1 | 1 | 10 | 60,000 | 720,000/720,000 | 0 / 0 | 60000.000–60000.000 | 8.846–13.724 | 0.127–0.130 | 0.495–0.502 | 0.000–0.000 | passing |
| 4 × 1 | 1 | 10 | 80,000 | 960,000/960,000 | 0 / 0 | 79992.250–79996.250 | 3.431–22.364 | 0.155–0.160 | 0.631–0.639 | 15.000–31.000 | failing |
| 4 × 1 | 4 | 5 | 100,000 | 1,199,904/1,200,000 | 0 / 96 | 99962.250–99991.500 | 19.085–27.158 | 0.177–0.190 | 0.639–0.671 | 34.000–55.000 | inconclusive |
| 4 × 1 | 4 | 5 | 120,000 | 1,439,091/1,440,000 | 0 / 908 | 119868.500–119959.750 | 26.672–30.061 | 0.218–0.226 | 0.724–0.740 | 62.000–72.000 | inconclusive |

At one connection, 40,000/s passed all three four-second trials with no
misses or outstanding work. Four connections to one endpoint at a 10 ms
cadence passed all three 60,000/s trials, finishing 720,000/720,000 exchanges
inside their steady windows with p99 8.846–13.724 ms. At 80,000/s the same
cadence delivered all 960,000 exchanges with no generator misses but failed
the steady-end outstanding threshold (15–31); the 40,000/s step with this
cadence also had one observation exceeding that threshold. Consequently,
these results show a repeatably passing 60,000/s configuration and do
not establish one monotonic saturation bracket.

At four connections with a 5 ms cadence, each 100,000/s trial completed
every planned exchange. Steady completions were 99,987.5–99,989.75/s,
with 41–50 remaining at the steady boundary and all subsequently drained.
The target consumed about 2.8 CPU cores while each generator consumed
about 0.22 cores of its configured one. The p99 range was 24.59–28.21 ms.
The strict outstanding-growth criterion failed, but the observed volume
provides direct evidence that the earlier generator scheduling ceiling was
removed. At 120,000/s all missed slots were caused by the bounded in-flight
window rather than timing; the one-endpoint plan missed a total of 1,946 of
1,440,000 arrivals and the four-endpoint plan missed 908, with one unresolved
exchange in the latter. The four-endpoint 120,000/s group also recorded one
server capacity error in its first repetition (479,652 received requests and
479,651 encoded responses). The other 32 raw trials recorded zero server
capacity or local errors. The target saturation point remains dependent on
cadence, target resource settings and permitted in-flight backlog. The
one-connection 80,000/s group is inconclusive due to an early partial/failed
batch write (946,400 unattempted slots and 108 unresolved exchanges over the
three trials), despite low subsequent average CPU.

Private source, controller, binary, latency vectors and 33 repeated-trial
results are in `~/.local/share/sipforge/performance-baselines/2027-01-02-parallel-tcp/raw-probe/`.
The binary SHA-256 is `fa9a95928a125686cebb668a246459105964be6c253e0d83c72abc4a49502c66`,
Go source `07016095d848c760d3b7c3a1ecf061ec0bd77616404d0584a97c619bc2bc9e80`,
and controller `773604ab7ac4539f6bd8237afd2c6396dbde11bb332e5eccbb73de314d0d6380`.
`matrix.jsonl` and `summary.json` preserve all repetitions and classifications,
including unsuccessful trials. Exact latency vectors are sorted and hashed.
