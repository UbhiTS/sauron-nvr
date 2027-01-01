# Scarlet and FFmpeg in Sauron NVR

27 December 2026 · QNAP TS-253A · Sauron recorder v1.14.2

**Keep FFmpeg for recording. Test preparing the MP4 playback header in advance.** Across six matched pairs in Edge, median time to a frame near the selected timestamp fell from 2.644 s to 0.492 s when the header was ready. Preparing it cost a median 2.334 s. Including that work, the prepared path took a median 2.710 s. The opportunity is to move work out of the viewer’s wait.

## What Scarlet changes

Matthew Berman [described an experiment with an alternative to FFmpeg](https://forwardfuture.com/newsletter/originals/i-put-astra-6-3-to-work-its-biggest-upgrade-surprised-me). I reviewed [Scarlet at e7bbd3c](https://github.com/Forward-Future/scarlet/tree/e7bbd3cb070ea2e5858653a25d7e27082ec6a0ce). Its optional renderer composites edited video on Apple Silicon or NVIDIA hardware. The experimental Linux path requires NVIDIA and is excluded from the packaged app. FFmpeg remains the default and handles unsupported cases. [Renderer design](https://github.com/Forward-Future/scarlet/blob/main/docs/native-video-renderer.md)

On one Windows/NVIDIA PC, a layered 48-second 4K edit took 23.2–23.5 s for an FFmpeg preview and 3.7–4.0 s for Scarlet. A plain cuts export improved from 6.2 to 4.9 s in one trial. [Windows measurements](https://github.com/Forward-Future/scarlet/pull/1735)

Scarlet separately measured timeline responsiveness on an M5 Max. Under load, the 95th percentile for finding the selected frame fell from 10.11 to 4.23 s on 48 matched seeks. The 95th percentile for starting playback rose from 5.42 to 5.64 s. Those tests changed preview scheduling and source lookup. They do not predict a speedup on a NAS. [Native playback benchmarks](https://github.com/Forward-Future/scarlet/blob/main/docs/native-playback-benchmarks.md)

## What Sauron runs

The [container](../Dockerfile) installs Debian Bookworm FFmpeg. Three recent main recordings and their three substreams reported `Lavf59.27.100`, consistent with FFmpeg 5.1. The exact package revision remains unverified. [FFmpeg library versions](https://ffmpeg.org/download.html) · [Debian package](https://packages.debian.org/bookworm/ffmpeg)

Scarlet’s development tooling pins 9.0.2 for Mac and Windows and uses the distribution package on Linux. The GPU renderer is a separate component. The NAS reported a four-core Intel Celeron N3160 with Intel VAAPI and no NVIDIA device. [Scarlet media tooling](https://github.com/Forward-Future/scarlet/blob/main/apps/desktop/scripts/fetch-ffmpeg.mjs)

| Work | Sauron today | Implication |
| --- | --- | --- |
| Recording and standard export | [Recorder](../server/internal/recorder/recorder.go) and [exporter](../server/internal/exporter/exporter.go) copy compressed video. Recording can convert audio to AAC. | Keep [stream copy](https://ffmpeg.org/ffmpeg.html#Streamcopy) to preserve camera quality and avoid video encoding costs. |
| Live viewing | [Web](../web/stream-player.js) and [LG](../tv-webos/tv-stream-player.js) normally use native streams through go2rtc for solo video. | Scarlet’s compositor offers no demonstrated latency gain here. |
| Recorded playback | [Go](../server/internal/recorder/playback.go) builds a seekable header from fragment tables and serves ranges from the original file. The cache holds up to 64 headers within 8 MiB. | The measured indexed HEVC path bypasses FFmpeg on playback. An FFmpeg upgrade cannot remove this header scan. |
| Timeline images | [Frame extraction](../server/internal/api/frame.go) shares duplicate requests and invokes FFmpeg for uncached frames. | Test reusing a decoder during bursts of nearby requests. [Scarlet’s batching experiment](https://github.com/Forward-Future/scarlet/pull/1851) applies to runs of frames. A single arbitrary seek needs separate testing. |

## Read-only measurements on this NAS

Six separate closed recordings were requested sequentially over the LAN. Each opening used indexed playback. The first request had no deliberate warm-up. OS and NAS caches were left intact.

| Operation | First request, median | Immediate repeat, median |
| --- | ---: | ---: |
| Main MP4 metadata | 1,854.6 ms | 2.1 ms |
| 384-pixel substream JPEG | 1,389.5 ms | 2.7 ms |

All six JPEG requests reported a miss followed by a hit. The first 300 KiB of the prepared MP4 took a median 18.1 ms to transfer. Generated headers were 44–245 KiB. The JPEG timings include file access and decoding, so they cannot tell us how much process reuse alone would save.

### Time to a matching frame in Edge

The deployed web player ran in a fresh headless Edge context per trial, with a single muted video and no camera wall. Each pair used two distinct 4K HEVC recordings from the same camera ten minutes apart. The offsets within each pair matched. Test order alternated, and each condition used the earlier recording three times. The prepared condition received one extra HTTP `HEAD` before attaching the player. All 12 player requests used indexed HEVC.

Timing began at player attachment and ended on the first video frame callback within 250 ms of the requested media timestamp after seeking. The largest observed timestamp difference was 140 ms. All timings below are milliseconds except the offset.

| Pair | Offset (s) | Normal HEAD | Normal frame | Advance HEAD | Prepared player HEAD | Prepared frame |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 128 | 2009 | 2305 | 2366 | 77 | 229 |
| 2 | 133 | 2732 | 2983 | 2561 | 79 | 460 |
| 3 | 140 | 3713 | 3915 | 1772 | 89 | 799 |
| 4 | 146 | 2860 | 3169 | 2301 | 82 | 524 |
| 5 | 152 | 1722 | 1913 | 1758 | 77 | 450 |
| 6 | 158 | 1802 | 1966 | 3408 | 128 | 727 |

Frame times include the player’s own HEAD. The prepared frame column excludes the advance request. The combined figure above uses the median of per-trial sums. An earlier pilot with uneven offsets improved five of six pairs, with medians of 1.444 s and 0.359 s. Diagnostics before and after each pair showed 28 healthy recording workers, zero failing workers and unchanged restart counters.

These tests compare Sauron with and without preparation. They do not measure Scarlet on the NAS, physical LG display latency, live latency, sustained disk load or full-wall behavior. No recorder, TV, camera or application settings changed.

## Recommended next experiment

1. Prepare a header for the next closed segment during continuous playback using one low-priority job. Cancel it on a camera switch or seek. Give viewer requests priority and avoid speculative work while the pointer moves.
2. For arbitrary first seeks, test retaining headers for recent closed files under a disk budget. Verify identity, size, modification time and format version before reuse. Discard entries on replacement or deletion. Keep growing files on the current path. Saving all main headers uncompressed could add roughly 683 MiB per day at 14 cameras and five-minute segments, extrapolated from six samples.
3. Compare fresh and repeated seek latency on Edge and both LG sets, along with disk wait, CPU, memory, recording gaps and timeline lag. Test preview worker reuse independently. Keep the current fallback and verify the same target frame. Evaluate FFmpeg package upgrades separately with representative recordings before changing the shared recorder binary.
