# Dispatch experiment

Use three test-only execution shapes from the [roadmap](../../../docs/roadmap.md#dispatch-experiment). A uses one shared worker. B uses one endpoint and bounded workers with owner-local ordering. C partitions the same workload between two B endpoints. Compare B at more than one worker or batch setting. Use the same codec, event generation, lifecycle and test protocol state for every shape.

## Trial budgets

Use four CPU slots and aggregate limits of 128 queued events, 128 live owners and 256 KiB of charged frames. B and C use four workers in the main comparison, with C assigning two workers and half the queue/byte limits to each endpoint. A is the deliberate single-worker control. Ramp from 500 to 2,000 offered events/s during the steady test and add an independent burst beyond admission limits. Account for all attempted, rejected and completed work and verify zero retained queue items and pending frames after drain. At the 500/s steady trial, require at least 95 percent completed on B and C, p99 queue and timer delay no more than 50 ms, and no overload drops. Under saturation require bounded resource use and observable refusal, while allowing throughput and tail delay to vary by mode. Use a two-second bounded isolation wait for the test with a deliberately stalled callback. A should demonstrate head-of-line blocking, and B should deliver the unrelated owner and timer before releasing the callback. These are local trial budgets for the comparison.

## Workload and results

Use actual encoded SIP OPTIONS and an INVITE, 200, ACK, BYE sequence over the in-memory path. Include a local UDP OPTIONS run. Use deterministic dropped-response/cached-reply retry, canceled timer, duplicate event, startup failure, and simulated handshake decision and cancellation. Record queue-delay and timer-lag p50, p95 and p99, offered and completed OPTIONS/s and calls/s, CPU and goroutine observations, allocation counts, peak charged bytes and queue depth, drops, post-drain state, and isolation latency. Repeat measurements on the same toolchain and hardware. Keep test strategy and trial data here, and summarize the resulting endpoint scheduling decision in ADR 0002.

## Measured results

Go 1.27.5 on Apple M3 Pro, darwin/arm64. The coordinator built the repository test binary once with `go test -c` and ran each combination in three independent processes with `GOMAXPROCS=4`, `-test.cpu=4`, `-test.benchtime=1x` and an exact selection under `BenchmarkDispatchExperiment`. Each steady window covered about 250 ms. The pace counts SIP frame events, with two frames per OPTIONS and five per call. Periodic timer events enter independently. Each burst holds all available workers with 8 KiB frame references before offering 512 flows. All 75 trials ended with zero queued events, live owners and charged bytes.

Each cell reports the range across the three processes. OPTIONS and calls show offered followed by completed rates. Latency triples show p50, p95 and p99 in microseconds. A and all B variants run one endpoint. C runs two endpoints with the same aggregate worker and frame budgets as B-4x1. All steady traffic completed without refused flows or events. The burst rates measure the short independent admission burst and the subsequent drain.

| Shape | Target frames/s | Offered frames/s | OPTIONS/s offered / completed | Calls/s offered / completed | Queue p50 / p95 / p99 µs | Timer p50 / p95 / p99 µs | Refused flows / events |
| --- | ---: | ---: | --- | --- | --- | --- | --- |
| A | 500 | 499.0–499.5 | 159.7–159.8 / 159.6–159.8 | 35.9–36.0 / 35.9–36.0 | 14.8–35.7 / 109.2–148.7 / 149.0–204.4 | 286.8–377.7 / 656.2–972.0 / 753.5–1171.7 | 0 / 0 |
| A | 1000 | 999.0–999.1 | 319.7 / 319.6–319.7 | 71.9 / 71.9 | 5.0–9.3 / 21.0–66.5 / 30.8–119.1 | 175.7–228.5 / 480.4–510.2 / 601.7–636.2 | 0 / 0 |
| A | 1500 | 1497.4–1498.1 | 459.2–459.4 / 459.0–459.3 | 115.8–115.9 / 115.8 | 6.7–27.1 / 53.9–106.0 / 79.4–162.4 | 113.2–141.8 / 280.9–339.6 / 343.2–370.3 | 0 / 0 |
| A | 2000 | 1998.8–1999.1 | 619.6–619.7 / 619.4–619.7 | 151.9 / 151.9 | 4.1–26.7 / 18.9–123.8 / 36.6–221.0 | 96.0–156.9 / 245.5–335.0 / 308.9–355.4 | 0 / 0 |
| A | burst | 5870953.7–7305623.3 | 1788806.2–2225932.1 / 92480.6–97797.4 | 458668.3–570751.8 / 22495.3–23788.6 | 195.8–201.1 / 326.3–334.7 / 329.5–336.6 | 73.8–90.0 / 74.4–90.8 / 74.4–90.8 | 150 / 393 |
| B-2x1 | 500 | 499.1 | 159.7 / 159.6–159.7 | 35.9 / 35.9 | 4.7–15.0 / 22.5–90.9 / 26.0–144.9 | 297.5–354.9 / 713.0–1048.7 / 853.0–1093.5 | 0 / 0 |
| B-2x1 | 1000 | 999.1–999.4 | 319.7–319.8 / 319.7 | 71.9–72.0 / 71.9 | 5.0–29.8 / 21.7–117.2 / 29.7–153.3 | 178.8–216.5 / 419.5–533.9 / 431.1–620.4 | 0 / 0 |
| B-2x1 | 1500 | 1497.6 | 459.3 / 459.2 | 115.8 / 115.8 | 4.5–4.9 / 19.3–25.1 / 23.7–59.7 | 74.2–111.6 / 279.2–279.9 / 319.7–323.7 | 0 / 0 |
| B-2x1 | 2000 | 1999.1 | 619.7 / 619.7 | 151.9 / 151.9 | 4.7–5.5 / 17.8–20.6 / 26.5–43.1 | 93.5–95.6 / 243.4–249.5 / 294.4–308.4 | 0 / 0 |
| B-2x1 | burst | 5375328.1–5890745.1 | 1637795.3–1794836.4 / 124126.5–130091.1 | 419947.5–460214.5 / 30192.9–31643.8 | 145.5–160.0 / 222.1–238.4 / 225.6–242.2 | 87.0–97.7 / 91.3–99.6 / 91.3–99.6 | 150 / 393 |
| B-4x1 | 500 | 499.1–499.5 | 159.7–159.8 / 159.7–159.8 | 35.9–36.0 / 35.9–36.0 | 6.7–13.0 / 39.5–57.2 / 43.4–93.8 | 324.3–329.3 / 854.1–1181.4 / 1025.1–3465.3 | 0 / 0 |
| B-4x1 | 1000 | 999.1–999.9 | 319.7–320.0 / 319.7–320.0 | 71.9–72.0 / 71.9–72.0 | 6.7–9.5 / 24.5–38.2 / 32.3–70.0 | 176.3–189.4 / 438.4–486.4 / 491.4–602.0 | 0 / 0 |
| B-4x1 | 1500 | 1497.5–1497.6 | 459.2–459.3 / 459.2 | 115.8 / 115.8 | 15.5–23.0 / 58.0–65.7 / 70.8–91.7 | 114.4–170.2 / 319.5–1116.7 / 331.4–1525.0 | 0 / 0 |
| B-4x1 | 2000 | 1998.6–1999.1 | 619.6–619.7 / 619.5–619.7 | 151.9 / 151.9 | 10.2–19.5 / 48.5–57.8 / 61.9–81.0 | 81.6–118.2 / 249.2–450.8 / 329.7–2900.8 | 0 / 0 |
| B-4x1 | burst | 4911271.0–5807161.4 | 1496402.9–1769369.5 / 110819.9–136008.9 | 383693.0–453684.5 / 26956.2–33083.2 | 122.8–168.5 / 172.8–254.8 / 203.0–261.7 | 86.5–104.7 / 93.1–107.4 / 93.1–107.4 | 150 / 393 |
| B-4x4 | 500 | 499.0–499.1 | 159.7 / 159.7 | 35.9 / 35.9 | 14.9–20.2 / 52.0–117.7 / 62.2–169.1 | 270.1–345.3 / 729.3–1008.3 / 1015.5–1136.1 | 0 / 0 |
| B-4x4 | 1000 | 998.9–999.0 | 319.6–319.7 / 319.5–319.6 | 71.9 / 71.9 | 13.0–34.2 / 103.9–138.9 / 159.0–236.2 | 182.7–267.4 / 547.2–590.7 / 683.9–856.8 | 0 / 0 |
| B-4x4 | 1500 | 1497.3–1497.5 | 459.2 / 459.0–459.1 | 115.8 / 115.7–115.8 | 35.2–36.8 / 134.0–169.2 / 164.2–539.4 | 165.5–171.5 / 295.5–354.8 / 352.8–399.5 | 0 / 0 |
| B-4x4 | 2000 | 1998.7–1998.9 | 619.6–619.7 / 619.4–619.5 | 151.9 / 151.8–151.9 | 29.3–33.0 / 122.4–141.4 / 174.5–240.2 | 124.8–146.5 / 307.1–321.5 / 318.3–451.1 | 0 / 0 |
| B-4x4 | burst | 2481930.9–5567759.2 | 756213.3–1696426.6 / 83380.3–162073.1 | 193900.8–434981.2 / 20281.7–39423.2 | 113.0–202.8 / 154.6–282.2 / 159.7–287.6 | 91.9–203.3 / 96.7–212.7 / 96.7–212.7 | 150 / 393 |
| C | 500 | 499.0–499.8 | 159.7–159.9 / 159.6–159.9 | 35.9–36.0 / 35.9–36.0 | 21.7–51.2 / 130.0–159.8 / 191.0–202.7 | 314.5–406.8 / 857.4–1088.2 / 1090.2–1187.9 | 0 / 0 |
| C | 1000 | 998.8–998.9 | 319.6–319.7 / 319.5 | 71.9 / 71.9 | 41.0–47.8 / 152.5–178.3 / 196.1–238.9 | 232.4–249.8 / 542.2–591.6 / 543.1–676.7 | 0 / 0 |
| C | 1500 | 1497.3–1497.6 | 459.2–459.3 / 458.9–459.2 | 115.8 / 115.7–115.8 | 4.8–40.4 / 21.7–148.5 / 65.6–183.3 | 110.5–153.4 / 279.5–383.5 / 322.5–385.6 | 0 / 0 |
| C | 2000 | 1998.8–1999.1 | 619.6–619.7 / 619.3–619.6 | 151.9 / 151.8–151.9 | 6.8–17.4 / 43.8–112.2 / 69.4–176.4 | 109.1–132.1 / 247.2–314.8 / 299.5–336.4 | 0 / 0 |
| C | burst | 2354466.8–5217834.4 | 717376.6–1589808.9 / 100491.9–137931.0 | 183942.7–407643.3 / 20098.4–27586.2 | 149.2–244.4 / 223.1–289.5 / 230.7–304.9 | 102.5–223.4 / 110.6–232.0 / 110.6–232.0 | 148 / 392 |

CPU shows actual process user and system milliseconds from `getrusage` around the prebuilt binary invocation, including fixture construction and benchmark setup. Allocation counters measure the workload's Go memory deltas. Goroutine counts show the start, observed peak during offering and after drain. C reports sums of per-shard peaks as upper bounds for the aggregate. Peak charged bytes refer to managed frames.

| Shape | Target frames/s | CPU user / system ms | Goroutines start / peak / after | Allocation count / bytes | Peak queue / owners / charged bytes |
| --- | ---: | --- | --- | --- | --- |
| A | 500 | 13.38–15.56 / 9.94–16.12 | 4 / 8 / 4 | 3208–3215 / 447584–452864 | 5 / 2 / 1291 |
| A | 1000 | 5.65–9.15 / 3.08–6.23 | 4 / 8 / 4 | 6131–6136 / 837656–842656 | 5 / 2 / 1291 |
| A | 1500 | 9.72–22.86 / 5.27–16.01 | 4 / 8 / 4 | 9051–9057 / 1229848–1230552 | 5 / 2 / 1301 |
| A | 2000 | 13.49–29.93 / 7.06–20.68 | 4 / 8 / 4 | 11976–11985 / 1620528–1625920 | 5 / 2 / 1301 |
| A | burst | 4.74–5.00 / 1.74–2.09 | 4 / 8 / 4 | 3754–3761 / 524720–530056 | 127 / 55 / 37778 |
| B-2x1 | 500 | 4.00–8.27 / 2.59–6.13 | 4 / 9 / 4 | 3216–3219 / 449096–449432 | 5–6 / 2 / 1291 |
| B-2x1 | 1000 | 5.67–21.20 / 3.57–19.59 | 4 / 9 / 4 | 6137–6141 / 838952–839376 | 5–6 / 1–2 / 1291 |
| B-2x1 | 1500 | 6.60–7.15 / 3.63–3.94 | 4 / 9 / 4 | 9059–9063 / 1231464–1231912 | 5 / 2 / 1301 |
| B-2x1 | 2000 | 8.23–8.80 / 4.18–4.64 | 4 / 9 / 4 | 11985–11987 / 1622160–1622248 | 5 / 1–2 / 1301 |
| B-2x1 | burst | 5.17–5.34 / 2.10–2.22 | 4 / 9 / 4 | 3767–3768 / 534528–534640 | 127 / 56 / 45970 |
| B-4x1 | 500 | 5.01–7.43 / 3.33–5.04 | 4 / 11 / 4 | 3225–3233 / 451208–456848 | 5–7 / 1–2 / 1291–1778 |
| B-4x1 | 1000 | 6.41–7.87 / 4.53–6.16 | 4 / 11 / 4 | 6149–6158 / 841528–847176 | 5 / 1–2 / 1291 |
| B-4x1 | 1500 | 12.19–14.52 / 7.64–9.83 | 4 / 11 / 4 | 9069–9079 / 1233840–1239464 | 5–7 / 2 / 1301–1792 |
| B-4x1 | 2000 | 13.29–20.56 / 7.75–11.00 | 4 / 11 / 4 | 11994 / 1624320–1624424 | 5–7 / 2 / 1301–1764 |
| B-4x1 | burst | 5.46–6.26 / 2.48–3.28 | 4 / 11 / 4 | 3797–3800 / 556568–556624 | 127 / 58 / 62354 |
| B-4x4 | 500 | 6.53–8.76 / 3.94–6.13 | 4 / 11 / 4 | 3157–3164 / 450792–456016 | 5–6 / 2 / 1291 |
| B-4x4 | 1000 | 13.57–22.99 / 11.54–22.23 | 4 / 11 / 4 | 6012–6016 / 840128–840480 | 5 / 2 / 1291 |
| B-4x4 | 1500 | 26.39–27.93 / 22.78–29.23 | 4 / 11 / 4 | 8868–8879 / 1232384–1238080 | 5 / 2 / 1301 |
| B-4x4 | 2000 | 33.41–35.14 / 27.24–33.52 | 4 / 11 / 4 | 11726–11736 / 1622432–1628080 | 5 / 2 / 1301 |
| B-4x4 | burst | 8.41–14.34 / 3.56–12.97 | 4 / 11 / 4 | 3791–3799 / 555488–560952 | 127 / 58 / 62354 |
| C | 500 | 11.54–20.51 / 10.56–25.15 | 4 / 11 / 4 | 3239–3247 / 453144–458632 | 10 / 3–4 / 2582 |
| C | 1000 | 23.31–25.90 / 28.26–28.99 | 4 / 11 / 4 | 6165–6169 / 843984–849072 | 10 / 2–3 / 2582 |
| C | 1500 | 7.62–28.77 / 5.15–31.72 | 4 / 11 / 4 | 9085–9086 / 1237856–1238032 | 10 / 2 / 2602 |
| C | 2000 | 11.48–20.81 / 6.66–17.55 | 4 / 11 / 4 | 12006–12016 / 1627720–1633304 | 10 / 2–4 / 2602 |
| C | burst | 7.89–15.51 / 3.53–11.99 | 4 / 11 / 4 | 3832–3833 / 559224–559240 | 128 / 60 / 62524 |

Three correctness repetitions on the same binary covered fixed replay, a held callback, independently scheduled timers, a dropped final response and cached reply, live UDP, canceled timer delivery, a simulated handshake decision and cancellation, and rejection during startup and saturation. A held callback delayed both unrelated events until barrier release in A. All B variants and C delivered both before release and kept related owner callbacks ordered. UDP completed 24 of 24 OPTIONS exchanges per shape in every repetition, with registration before send and no additional inline callback.

| Shape | Unrelated OPTIONS response (µs) | Independent timer (µs) | Both before releasing held callback |
| --- | ---: | ---: | --- |
| A | 21128.6–21311.8 | 21122.5–21293.2 | No |
| B-2x1 | 29.0–80.4 | 24.0–67.9 | Yes |
| B-4x1 | 48.9–181.0 | 28.5–66.6 | Yes |
| B-4x4 | 50.7–83.7 | 21.0–60.0 | Yes |
| C | 83.4–193.2 | 69.8–167.7 | Yes |

All B and C trials at the 500-frame target met the trial budget. Their largest queue p99 was 0.203 ms and their largest timer p99 was 3.465 ms. Saturated bursts refused 393 events for each A and B repetition and 392 events for each C repetition. The pure loop and UDP replay exercise encoded SIP frames, matching and callback ordering. The transaction and handshake logic belongs to the test harness and will be re-measured on the implemented paths in later changes.
