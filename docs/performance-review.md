# Sauron NVR performance and resilience review

This review separates recording playback and startup measurements on a low-power 4-core x86 NAS from synthetic workstation benchmarks. See the [deployment guide](deployment.md) for container and hardware configuration.

## v1.15.0 playback and grid startup

Measured on a low-power 4-core x86 NAS running a 14-camera test fleet. The recorder, web client, and a webOS 5.6 LG TV app were verified on v1.15.0.

### Findings on the live system

| Measurement | Result |
| --- | --- |
| Initial indexing | The API responded at 3 seconds of reported uptime. The file index held 15,844 entries at 6 seconds. |
| Main MP4 metadata, one recent closed recording per camera | 14.3–72.9 ms, median 34.9 ms. Ten disk cache hits and four memory hits. |
| Edge, first matching 4K frame | 231, 307, 324, 399, 342, and 564 ms on six distinct recently closed recordings. Median 333 ms. No manual preparation. |
| Edge, older recording after using the 14-camera wall | 3.478 s to first decoded frame, including 2.928 s for the initial HEAD. All 14 streams advanced again after returning to live. |
| LG webOS 5.6 player on the previous build | 3.111–4.380 s for three first requests. Retesting the same clips took 1.161–2.126 s. |
| LG webOS 5.6 player on v1.15.0 | Three prepared clips reached the requested frame in 1.028, 1.508, and 1.130 s. The first observed time advance beyond 0.1 s took 2.829, 3.031, and 2.843 s. A separate full-screen seek was ready at 1.695 s. 4K playback advanced, then Back restored all 14 tiles. |
| Native LG video element | Six muted tests using two prepared recordings, opening at the start, seeking after metadata, or using an MP4 time fragment. Readiness took 1.126–1.594 s even without Sauron's playback controller. |
| Predictive preparation | A request made near a segment boundary prepared the following segment in 1.708 s. The following HEAD took 14.2 ms. |
| Rolling index | 71 headers saved, 18 disk hits, no disk errors or drops, and an empty work queue after the next rollover. |
| Decoding neighboring previews | Three forward requests for a recorded H.264 substream took 667, 451, and 84 ms. The third reused the prefetched JPEG. Repeating it took 23 ms. A separate 4K preview timed out at 8 s; its retry succeeded. |

The Edge timing used the served player in a fresh context with a video frame callback within 250 ms of the target timestamp. The LG measurements used media events and the player readiness callback; they do not measure physical screen scan-out. Clips and load differed between runs, so these are observations rather than guaranteed bounds.

### Grid startup

The app prioritizes empty tiles over refreshed posters and allows five initial image requests for large grids before returning to two concurrent requests for routine refreshes. It retains the normal snapshot cadence and the playback grid's existing limit without adding continuous multi-camera live video streams.

On a fresh LG webOS 5.6 TV launch with cached server images, the first decoded tile was ready at 523 ms and all 14 at 724 ms from page navigation. In a separate scheduler comparison with the server cache warm, four trials each gave nearly identical medians (243 ms before and 242 ms after), excluding application startup.

A heavier test requested separate main-source snapshots while the normal substream wall kept refreshing. Within 11 seconds the old scheduler filled 2 of 14 test images and the new one filled 11 of 14, with the first main-source test image taking 2.56 s versus 1.21 s. All 14 tiles updated normally during final verification with no further failures.

### FFmpeg comparison

An isolated network-disabled, read-only container (1 CPU, 384 MiB RAM) compared Debian Bookworm's FFmpeg 5.1.9 against an FFmpeg 9.x candidate using the same seven-second in-memory camera samples. Timings include process startup (median of four alternating runs after warm-up).

| Task | FFmpeg 5.1.9 | FFmpeg 9.x candidate |
| --- | ---: | ---: |
| Copy compressed packets to fragmented MP4 | 561 ms | 276 ms |
| 384 px substream JPEG | 704 ms | 258 ms |
| 480 px main-stream JPEG | 3,922 ms | 4,108 ms |

Remuxed video packet hashes matched across builds. Subsequent releases moved the production container to a minimal custom-built FFmpeg 9.1 (dropping VAAPI and unused codecs/libraries) to combine faster packet remuxing and substream preview extraction with a significantly smaller image footprint.

### Cache limits and validation

- Retain the 8 MiB in-memory header budget and up to 256 MiB on disk for closed main recordings, guarded by file identity, timestamps, size, and checksum. Growing recordings use per-seek snapshots stored in a private `active-play` directory under `SAURON_DATA_DIR`.
- At startup, queue approximately the last 15 minutes, then prepare closed files after rollover with one background worker that yields to foreground requests. A stable solo player can request the adjacent segment with up to ten seconds remaining.
- For compatible fragmented recordings, consecutive small forward previews can reuse one FFmpeg process for a second timestamp. Isolated requests, remuxed files, and large previews keep their existing paths, with no idle decoder retained.

## v1.14.2 recording playback and startup

The recorder indexes the newest main and substream files first, then checks for growth every three seconds. Historical scans and the stall watchdog run independently. Matching SQLite rows let the scanner skip opening unchanged recordings, while a manual rebuild re-probes files.

For supported fragmented MP4 recordings, the server builds a seekable MP4 header and serves byte ranges directly from the original file, sharing up to 64 headers within an 8 MiB cache. Preview extraction can read a single video fragment from a closed recording.

### Low-power NAS and Edge measurements

| Operation | v1.14.1 | v1.14.2 |
| --- | --- | --- |
| Cold seek in Edge, first decoded frame | 9.45–12.20 s on successful attempts, plus one timeout | 2.199, 2.631, and 2.857 s on three distinct clips (playback advanced at 2.386, 2.819, and 3.041 s) |
| Main recording metadata (`HEAD`) | 13.77 s on one cold request | 1.057–2.538 s across 14 cameras using indexed playback (repeated requests: 1–5 ms) |
| Uncached JPEG previews | Some requests returned 404 under load | All 14 substreams returned frames in 459–2,076 ms |
| Recorder startup | Scanning 13,881 files took about nine minutes | Index cache held 14,223 entries at 8 s of uptime; all 14 timelines within 2 s of server time by 25 s |

## v1.14.1 changes by impact

| Priority | Failure or bottleneck | Change and coverage |
| --- | --- | --- |
| High | Returning to the desktop wall after a long solo view could leave sibling players suspended. | Reconcile active players on return and tab visibility changes (covered by browser tests). |
| High | Rapid seeks, late callbacks, and repeated disconnects could restart stale media or stall playback. | Retire stale work, honor pause/speed during seeks, retry fragments after quota eviction, and back off repeated failures. |
| High | An inaccessible recording volume could leave a rebuild with no usable index; one healthy stream could conceal a stalled sibling. | Reconcile only after a successful nonempty scan, check each recording tier independently, preserve failed write probes, and skip overlapping indexing cycles. |
| High | Dense motion days forced thousands of DOM elements through layout during dragging. | Paint the timeline on canvas while keeping keyboard access, hit testing, and overlapping event selection. The TV track dropped from 4,810 DOM descendants to 6 on the 4,800-event fixture. |
| Medium | Repeated updates, abandoned frame requests, and background tabs consumed redundant work. | Merge in-flight refreshes, pair cached days with validators, invalidate on server restart, and cancel queued frame extractions when the last viewer leaves. |
| Medium | Historical event cards could show live images and trigger unnecessary camera calls. | Missing thumbnails return an uncached sandboxed SVG placeholder; unknown events return 404. |
| Medium | Large temporary allocations increased GC pressure. | Stream compact timeline rows, reuse WebSocket/MP4 buffers, and skip unnecessary RGB clones and empty masks for unmasked AI requests. |

## LG timeline behavior

Drag right to see earlier footage and left to see later footage. Both the track and event lane support panning with a 10-pixel deadzone to filter remote jitter. Zoomed panning stays within the selected day without issuing seeks; at 24 hours a drag of at least 4% previews and switches to an adjacent day on release (stopping at today). Wheel scrolls zoom around the pointer, clicks seek or focus events, and dragging the playhead seeks on release.

## Synthetic benchmark measurements

Measured against the prior baseline with synthetic streams, mock cameras, and temporary data on a desktop x86 workstation:

| Workload | Before | After | Allocated bytes per operation (before → after) |
| --- | ---: | ---: | ---: |
| TV timeline, moving six-hour window | 9.3 ms | 0.3 ms | — |
| TV timeline, 24 hours | 13.9 ms | 1.0 ms | — |
| Desktop timeline, moving window | 67 ms | 6 ms | — |
| Desktop timeline, changing zoom | 70 ms | 6 ms | — |
| Desktop timeline, unchanged markers | 45 ms | 1 ms | — |
| Uncached compact timeline (8,064 segments) | 13.80 ms | 8.03 ms | 8,242,246 → 805,402 |
| Loopback WebSocket (260,000-byte message) | 146.4 µs | 84.2 µs | 655,492 → 173 |
| Local MP4 inspection (128 KiB metadata) | 59.5 µs | 48.6 µs | 131,760 → 521 |

Browser timings measure synchronous redraw and layout in headless Chromium on a 14-camera synthetic fixture (4,800 events on 1920 × 1080 TV; 10,000 events on 1680 × 980 Desktop), excluding video decode and network latency. Go benchmarks are medians of three 500 ms runs (`BenchmarkCompactTimeline`, `BenchmarkMSEProxy`, `BenchmarkInspectMP4`).

## Running local verification

From the repository root (with Go, Python + `ai/requirements.txt`, and Node.js 22+):

```bash
python3 scripts/release.py
npm install --prefix tmp/local --no-save --no-package-lock playwright@1.65.1 acorn@8.19.0
node tmp/local/node_modules/playwright/cli.js install chromium
NODE_PATH="$PWD/tmp/local/node_modules" node --test tests/*.cjs
python3 -m unittest discover -s ai -v
(cd server && go vet ./... && go test -race -count=1 ./...)
```

## Rollout and operational reminders

1. Back up the SQLite catalog before upgrading using SQLite's online backup API.
2. Verify drag sensitivity, day edges, overlapping events, `Home`/`Back`, paused seeks, and wheel anchoring on target LG webOS hardware (ES5 parsing verifies syntax but not device media pipelines).
3. Monitor resident memory, open sockets, FFmpeg child counts, and recording continuity during live soak tests after major upgrades.
4. Hardware AI providers (NVIDIA CUDA, AMD Radeon ROCm, Google Coral TPU, Hailo NPU) should be validated on the target accelerator host before enabling continuous inference.
