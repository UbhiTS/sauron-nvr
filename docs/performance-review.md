# Sauron NVR performance and resilience review

This review separates recording playback and startup measurements on a low-power x86 NAS (4-core Celeron N3160) from earlier workstation benchmarks. See the [deployment guide](deployment.md) for container and hardware configuration.

## v1.15.0 playback and grid startup

Measured on a 4-core Celeron N3160 NAS with 14 cameras. The recorder, web client and a webOS 5.6 LG TV app were verified on v1.15.0.

### Findings on the live system

| Measurement | Result |
| --- | --- |
| Initial indexing | The API responded at 3 seconds of reported uptime. The file index held 15,844 entries at 6 seconds. |
| Main MP4 metadata, one recent closed recording per camera | 14.3–72.9 ms, median 34.9 ms. Ten disk cache hits and four memory hits. |
| Edge, first matching 4K frame | 231, 307, 324, 399, 342 and 564 ms on six distinct recently closed recordings. Median 333 ms. No manual preparation. |
| Edge, older recording after using the 14-camera wall | 3.478 s to first decoded frame, including 2.928 s for the initial HEAD. The 14 streams advanced again after returning to live. |
| LG webOS 5.6 player on the previous build | 3.111–4.380 s for three first requests. Retesting the same clips took 1.161–2.126 s. |
| LG webOS 5.6 player on v1.15.0 | Three prepared clips reached the requested frame in 1.028, 1.508 and 1.130 s. The first observed time advance beyond 0.1 s took 2.829, 3.031 and 2.843 s. A separate full-screen seek was ready at 1.695 s. 4K playback advanced, then Back restored all 14 tiles. |
| Native LG video element | Six muted tests using two prepared recordings, opening at the start, seeking after metadata or using an MP4 time fragment. Readiness took 1.126–1.594 s even without Sauron's playback controller. |
| Predictive preparation | A request made near a segment boundary prepared the following segment in 1.708 s. The following HEAD took 14.2 ms. |
| Rolling index | 71 headers saved, 18 disk hits, no disk errors or drops and an empty work queue after the next rollover. |
| Decoding neighboring previews | Three forward requests for a recorded H.264 substream took 667, 451 and 84 ms. The third reused the prefetched JPEG. Repeating it took 23 ms. A separate 4K preview timed out at 8 s. Its retry succeeded. |

The Edge timing used the served player in a fresh context with a video frame callback within 250 ms of the target timestamp. The LG measurements used media events and the player readiness callback. They do not measure physical screen scan-out. The clips and load differed between runs, so these are observations, not a speedup guarantee.

### Grid startup

The app prioritizes empty tiles over refreshed posters and allows five initial image requests for large grids. It returns to two concurrent requests for routine refreshes. It retains the normal snapshot cadence and the playback grid's existing limit. No continuous multi-camera streams were added.

On a fresh LG webOS 5.6 TV launch with cached NAS images, the first decoded tile was ready at 523 ms and all 14 at 724 ms from page navigation. In a separate scheduler comparison with the server cache warm, four trials each gave nearly identical medians, 243 ms before and 242 ms after. Those timings exclude application startup.

A heavier test requested separate main-source snapshots while the normal substream wall kept refreshing. Within 11 seconds the old scheduler filled 2 of 14 test images and the new one filled 11 of 14. The first main-source test image took longer with the new scheduler, 2.56 s versus 1.21 s. There was only one run per version under this load. The visible wall accumulated six additional failed requests during this stress test. All 14 tiles were updating again during final verification with no further failures. A cold launch with every camera uncached still needs a separate measurement.

### FFmpeg comparison

The release kept FFmpeg 5.1.9 in production. A separate network-disabled, read-only container compared the current Debian build with an FFmpeg 9.0.2-based candidate using the same seven-second in-memory camera samples. The container had one CPU and 384 MiB. Timings include process startup. Each median covers four alternating runs after warming up.

| Task | FFmpeg 5.1.9 | FFmpeg 9.0.2 candidate |
| --- | ---: | ---: |
| Copy compressed packets to fragmented MP4 | 561 ms | 276 ms |
| 384 px substream JPEG | 704 ms | 258 ms |
| 480 px main-stream JPEG | 3,922 ms | 4,108 ms |

The remuxed video packet hashes matched. JPEG bytes differed. This short test leaves sustained RTSP stability, hardware acceleration compatibility and image equivalence on the NAS unproven. The Windows comparison on generated clips favored the newer build across all three cases. It used different builds and hardware.

### Cache limits and validation

- Retain the existing 8 MiB in-memory header budget and up to 256 MiB on disk for closed main recordings. File identity, timestamps, size and a checksum guard reuse. Growing recordings keep per-seek snapshots.
- At startup, queue approximately the last 15 minutes, then prepare closed files after rollover. One worker yields to foreground requests. A stable solo player can request the adjacent segment with up to ten seconds remaining. The server skips gaps and unsupported layouts.
- For compatible fragmented recordings, consecutive small forward previews can reuse one FFmpeg process for a second timestamp. Isolated requests, remuxed files and large previews keep their existing paths. No idle decoder is retained.
- Local checks passed for Go tests, vet, race detection on the four affected packages, 37 JavaScript tests, FFmpeg 5.1.2 and 9.0.2 fixture decoding, and the release consistency check. A disposable test bump validated the package builder. Deliberately changing any version or packaging stale TV CSS failed the check.

## v1.14.2 recording playback and startup

The recorder indexes the newest main and substream files first, then checks for growth every three seconds. Historical scans and the stall watchdog run independently. Matching SQLite rows let the scanner skip opening unchanged recordings. A manual rebuild still probes the files and can detect replacements that preserve the same path, size and recorded time range.

For supported fragmented MP4 recordings, the server builds a seekable MP4 header and serves byte ranges from the original file. It shares up to 64 headers within an 8 MiB cache. Preview extraction can read a single video fragment from a closed recording. Unsupported layouts still use the slower FFmpeg paths.

### NAS and Edge measurements

| Operation | v1.14.1 | v1.14.2 |
| --- | --- | --- |
| Cold seek in Edge, first decoded frame | 9.45–12.20 s on successful attempts, plus one timeout | 2.199, 2.631 and 2.857 s on three distinct clips. Playback advanced at 2.386, 2.819 and 3.041 s respectively. |
| Main recording metadata (`HEAD`) | 13.77 s on one cold request | 1.057–2.538 s across 14 cameras. All used indexed playback. Repeated requests took 1–5 ms. |
| Uncached JPEG previews | Some requests returned 404 under load | All 14 substreams returned frames in 459–2,076 ms. One main-stream frame took 5.421 s during startup. |
| Recorder startup | Scanning 13,881 files took about nine minutes. Some timelines fell minutes behind. | The index cache held 14,223 entries at eight seconds of uptime. By 25 seconds all 14 timelines were within two seconds of server time. |

The slowest timeline lagged by 1–5 seconds in 27 of 28 samples from 25 to 97 seconds of uptime. The other sample reached six seconds. Two additional Edge seeks took 3.966 seconds to decode during startup and 3.745 seconds during a camera wall test. These are individual observations under varying load. They do not establish tail latency, physical TV decode time or live camera-to-screen delay.

## v1.14.1 changes by impact

| Priority | Failure or bottleneck | Change and coverage |
| --- | --- | --- |
| High | Returning to the desktop wall after a long solo view could leave 13 of 14 players suspended. | Reconcile the active players on return and after tab visibility changes. The browser test exercises 46 seconds in solo view, startup failure and return to live. |
| High | Rapid seeks, late callbacks and repeated disconnects could restart stale media or stall playback. | Retire stale work, honor pause and speed during seeks, retry the same fragment after quota eviction and back off repeated failures. Mocked camera switches check teardown of listeners, timers, sockets and controllers. |
| High | An inaccessible recording volume could leave a rebuild with no usable index. One healthy stream could conceal a stalled sibling. | Reconcile only after a successful, nonempty scan. Check each recording tier independently, preserve failed write probes and skip overlapping indexing cycles. |
| High | Dense motion days forced thousands of elements through layout during dragging. | Paint the timeline on canvas. Reuse desktop controls and keep keyboard access, event hit testing and overlapping event selection. The TV track has six descendants in the 4,800-event fixture, down from 4,810. |
| Medium | Repeated updates, abandoned frame requests and background tabs consumed work. | Merge in-flight refreshes, pair cached days with their validators, retry failed refreshes and invalidate on server restart. Share frame extraction and cancel it when the last viewer leaves, including queued requests. |
| Medium | Historical event cards could show live images and trigger unnecessary camera calls. | A missing thumbnail now returns an uncached SVG placeholder. An unknown event still returns 404. A later request can retrieve the recorded JPEG. |
| Medium | Large temporary allocations increased pressure on garbage collection. | Stream compact timeline rows, reuse WebSocket and MP4 buffers and avoid cloning RGB data and creating an empty mask for unmasked AI requests. At 3840 × 2160 the two avoided arrays would total about 31.6 MiB. |

## LG timeline behavior

Drag right to see earlier footage and left to see later footage. The track and event lane both support panning. A 10-pixel movement threshold filters remote jitter. Zoomed panning stays within the selected day and does not issue seeks or refresh the cameras. At 24 hours a drag of at least 4% of the track previews an adjacent day and switches on release. Navigation stops at today.

The wheel zooms around the pointer. Clicking seeks or focuses an event. Dragging the white playhead seeks on release. The web range selection and the LG multi-camera wall's existing snapshot delivery and cadence are unchanged.

## v1.14.1 local measurements

These comparisons used `7de9014` as the baseline, with synthetic streams, mock cameras and temporary data on a Windows workstation.

| Workload | Before | After | Allocated bytes per operation, before → after |
| --- | ---: | ---: | ---: |
| TV timeline, moving six-hour window | 9.3 ms | 0.3 ms | — |
| TV timeline, 24 hours | 13.9 ms | 1.0 ms | — |
| Desktop timeline, moving window | 67 ms | 6 ms | — |
| Desktop timeline, changing zoom | 70 ms | 6 ms | — |
| Desktop timeline, unchanged markers | 45 ms | 1 ms | — |
| Uncached compact timeline, 8,064 segments | 13.80 ms | 8.03 ms | 8,242,246 → 805,402 |
| Loopback WebSocket, 260,000-byte message | 146.4 µs | 84.2 µs | 655,492 → 173 |
| Local MP4 inspection, 128 KiB metadata | 59.5 µs | 48.6 µs | 131,760 → 521 |

Browser measurements cover synchronous redraw and forced layout in headless Chromium with 14 simulated cameras. They exclude video decoding, network and physical display time.

- TV at 1920 × 1080 used 4,800 ten-second events spaced 16 seconds apart and 14 recording segments. The table shows the upper median of 16 runs of `patchTimelineTrackOnly` followed by a track bounds read. The six-hour window advanced by 20 seconds each run.
- Desktop at 1680 × 980 used 10,000 five-second events spaced eight seconds apart, with 6,876 visible in the 55,000-second window. The table shows medians of 11 calls to `refreshTimelineTrackDom` followed by a layout read. The first dense render still took 23 ms in one run, above the 16.7 ms budget for 60 Hz.
- Go numbers are medians of three 500 ms runs per version on an AMD Ryzen 9 9950X3D using the same benchmark functions. The timeline fixture has 14 cameras, two tiers, 288 segments per tier and no events. Allocation counts measure bytes allocated per operation. Resident memory, garbage collection pauses and end-to-end camera latency remain unmeasured.

## v1.14.1 verification

All 20 JavaScript tests and 17 AI tests passed. Go tests, vet, race checks for the four changed packages and Linux builds for amd64 and arm64 passed. All six TV browser tests ran again on files extracted from the 1.14.1 IPK. The three packaged scripts parsed as ES5. The Windows race run used temporary test executables with ASLR disabled to accommodate the race detector's address space. Application binaries and system settings were unchanged by that workaround.

Run the following from the repository root with Node 22 or later, Python with NumPy and Pillow, and Go. The race detector requires a supported host and C toolchain.

```powershell
npm install --prefix tmp/local --no-save --no-package-lock playwright@1.65.1 acorn@8.19.0
node tmp/local/node_modules/playwright/cli.js install chromium
$env:NODE_PATH = (Resolve-Path tmp/local/node_modules).Path
node --test tests/*.cjs
python -m unittest discover -s ai -q
Set-Location server
go test ./...
go vet ./...
go test -race ./internal/api ./internal/db ./internal/go2rtc ./internal/recorder
go test -p 1 -run '^$' -bench '^(BenchmarkCompactTimeline|BenchmarkMSEProxy|BenchmarkInspectMP4)$' -benchmem -benchtime 500ms -count=3 ./internal/api ./internal/go2rtc ./internal/recorder
```

## Rollout and remaining risks

1. Back up the SQLite catalog before upgrading the server. Startup adds `segments.scan_id` with a default of zero. A successful rebuild prunes stale index rows in batches of 256. A failed scan can retain completed upserts. Index reconciliation does not delete media files. A partially mounted volume that appears healthy and nonempty still warrants checking camera and day counts before rebuilding.
2. Verify drag sensitivity, day edges, overlapping events, Home and Back, paused seeks and wheel anchoring with a Magic Remote. Check native HLS on older webOS and MSE on newer models. ES5 parsing cannot validate device APIs or hardware decoding.
3. Run a live soak on the target network, including a camera outage, a server restart and a slow storage interval. Compare time to first frame, camera-to-screen delay and seek latency at the median and 95th percentile. Track CPU, resident memory, Go heap and GC pauses, open sockets, FFmpeg children and recording gaps across repeated wall and solo changes.
4. Watch high-bitrate feeds for reconnects under sustained backpressure. The 16 MiB per-player queue cap excludes the browser's media buffer and decoder memory. The TV day cache targets seven days and 20,000 items, retaining the active day even when larger. Hardware AI providers still need validation on the target host.
