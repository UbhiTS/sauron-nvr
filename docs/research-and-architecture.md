# Sauron NVR — Architecture, Media Pipeline & Local AI Design

> **Implementation Scope:**
> - **Implemented & Production-Ready:** Go NVR server (`:8090`), SQLite WAL catalog, crash-safe 5-minute fragmented MP4 (`fMP4`) zero-transcode recording (`-c copy`), embedded `go2rtc v1.11.0`, minimal custom FFmpeg 9.1, Home Assistant hardened proxy, ONVIF/RTSP discovery & unicast IP fingerprinting, Desktop Web UI, ES5 LG webOS TV app + `.ipk` packaging, native iOS client, and optional HTTP local AI worker (`ai/sauron_ai.py`).
> - **Optional / Pluggable Roadmap Extensions:** Multi-tier GPU VLM event narration (`Gemma 4`, `Qwen4`), license-plate OCR (`fast-plate-ocr`), audio event classification (`YAMNet`), and split-node LAN AI routing via `SAURON_AI_URL`.

---

## 1. Core Architectural Principles

1. **Zero-Transcode Media Path (`-c copy`):** Continuous recording, live streaming, faststart playback preparation, and `From → To` clip exports operate directly on camera H.264/H.265 bitstreams. Sauron intentionally omits VAAPI and server-side H.264 playback transcoding; browsers and TVs play native codecs directly (and display a clear codec notice if a browser lacks HEVC decoding).
2. **Single Camera Connection Guarantee:** Only the embedded `go2rtc v1.11.0` engine connects to each camera's RTSP/ONVIF streams. The recorder, web clients, LG TVs, iOS app, and Home Assistant all fan out from `go2rtc`, avoiding connection caps on consumer IP cameras.
3. **Hybrid Filesystem + SQLite WAL Storage:** Raw video stays as human-playable `YYYY/MM/DD/<camera>/<HH-MM-SS>.mp4` fragmented MP4 files on bulk surveillance disks, while the SQLite WAL catalog (`/data/db/sauron.db`) and thumbnails stay on fast local SSD/system storage.
4. **Lean Default Container + Decoupled Local AI:** The default `core` Docker image contains only the compiled Go binary, verified `go2rtc`, minimal stripped FFmpeg 9.1 (`ffmpeg` + `ffprobe`), and web/TV assets. Optional local AI runs either via `--target ai` or as a separate GPU container connected over `SAURON_AI_URL`.
5. **100% Local, Zero Cloud:** Zero cloud accounts, zero telemetry, and zero external API dependencies.

---

## 2. Media & Streaming Pipeline

```mermaid
flowchart TD
    CAMS["IP Cameras (Main 4K HEVC/H.264 + Sub H.264)"] -->|"1x RTSP/ONVIF Session per Tier"| G2R["Embedded go2rtc v1.11.0 (API 127.0.0.1:1984 / RTSP :8554 / WebRTC :8555)"]

    G2R -->|"Zero-Copy fMP4 (-c copy)"| REC["Sauron Recorder (5-min fMP4 segments)"]
    G2R -->|"MSE fMP4 / WebRTC / HLS"| WEB["Sauron Desktop & Mobile Web UI (:8090)"]
    G2R -->|"4K MSE (webOS 5+) / HLS (webOS 3.x)"| TV["LG webOS TV App (:8090/tv/ & IPK)"]
    G2R -->|"Hardened Proxy (:8090/api/*) + RTSP"| HA["Home Assistant"]
    REC -->|"SQLite WAL Index + Exports"| DB["/data/db/sauron.db + /data/saved"]
```

### Embedded `go2rtc v1.11.0` & Minimal FFmpeg 9.1
- **Config Generation:** Sauron generates `/config/go2rtc.yaml` automatically from the SQLite camera catalog and merges optional user overrides from `/config/go2rtc.custom.yaml`.
- **Loopback API Isolation:** `go2rtc`'s raw HTTP API stays bound to `127.0.0.1:1984` (`SAURON_GO2RTC_API_LISTEN`). All external browser, TV, and Home Assistant traffic goes through Sauron's hardened `:8090` server with SSRF, WebSocket origin, and credential-redaction guards.
- **Pure-Go Audio Bridging:** `go2rtc v1.11.0` handles non-AAC main audio conversion (`#audio=aac`) and Home Assistant WebRTC audio (`#audio=opus`) cleanly without unnecessary video transcoding.
- **Minimal FFmpeg 9.1 Build:** Compiled from verified official source with only the exact decoders, encoders, muxers, demuxers, filters, parsers, BSFs, and TLS/RTSP/RTMP protocols required by Sauron and `go2rtc` (`libssl3`, `libopus0`, `zlib1g`)—eliminating LLVM, Mesa, X11, VAAPI, libx264, libx265, SVT-AV1, and Perl bloat.

### LG webOS TV Streaming Matrix
| Streaming Mode | Typical Latency | H.264 | H.265 (4K HEVC) | Audio | Role |
| :--- | :---: | :---: | :---: | :--- | :--- |
| **MSE (fMP4 over WS)** | ~120–250 ms | Native HW | Native HW | AAC-LC | Primary single-camera 4K mode on webOS 5+ |
| **WebRTC** | ~60–100 ms | Native HW | Varies by webOS | Opus / G.711 | Low-latency option on newer webOS Chromium builds |
| **HLS (fMP4)** | ~1.5–4.0 s | Native HW | Native HW | AAC-LC | Compatibility mode for legacy webOS 3.x/4.x TVs |

---

## 3. Storage Layout & Crash-Safe `fMP4` Segments

```text
# Bulk Media Volume (local disk or dedicated surveillance drive)
/data/recordings/
├── YYYY/MM/DD/<camera-id>/
│   ├── 00-00-00.mp4          # 5-min fMP4 segment (-c copy, frag_keyframe+empty_moov+default_base_moof)
│   ├── 00-05-00.mp4
│   └── ...
└── saved/                    # Protected clips saved from Web/TV UI (excluded from retention pruning)

# Fast Local SSD / System Volume (NEVER place SQLite WAL on SMB/NFS)
/data/db/
├── sauron.db                 # SQLite WAL catalog (cameras, segments, events, exports, settings)
├── sauron.db-wal
└── sauron.db-shm
/data/saved/                  # Default clip export directory
/data/sprites/thumbs/         # Event preview thumbnails
```

- **Power-Loss Resilience:** Each segment flushes self-contained `moof` + `mdat` fragments at keyframe intervals (`-movflags +frag_keyframe+empty_moov+default_base_moof`), preserving playback up to the last keyframe even on abrupt power loss.
- **Fast Seeking & Instant Lossless Export:** Closed segments support indexed MP4 header preparation for sub-second HTTP `Range:` seeking, and `From → To` clip exports concatenate and slice segments losslessly with `-c copy -movflags +faststart` (tagging HEVC streams as `hvc1` for Safari/iOS/QuickTime compatibility).
- **Disaster Recovery:** Because every segment lives on disk with a standard timestamp path, `Rebuild Index` reconstructs the SQLite catalog directly from existing `.mp4` files without losing footage.

---

## 4. Camera Discovery, Controls & Security Model

### Multi-Protocol Discovery & Unicast Fingerprinting
- **LAN Sweep (`POST /api/v1/cameras/discover`):** Runs bounded parallel discovery across ONVIF WS-Discovery (`UDP 3702`), mDNS (`UDP 5353`), standard camera ports (`554`, `8554`, `8000`, `9000`, `7447`), and local `go2rtc` import, restricted strictly to private LAN/loopback ranges.
- **Cross-VLAN Unicast Probe (`POST /api/v1/cameras/probe-ip`):** Probes a single private IP over ONVIF, RTSP `OPTIONS`/`DESCRIBE`, Reolink Baichuan (`:9000`), and vendor HTTP/CGI headers to identify brand, model, main/sub streams, and capabilities.
- **Stream Verification (`POST /api/v1/cameras/test-stream`):** Runs hardened `ffprobe` with strict protocol whitelists and timeouts (plus a pure-Go RTSP `DESCRIBE` fallback) to confirm codecs, resolution, and audio before saving.

### Trusted LAN & Optional Authenticated HTTPS Reverse Proxy
- **Trusted LAN Default:** Direct LAN browsers, LG TVs, and the iOS app connect with zero cloud logins. Same-origin enforcement protects mutating APIs and WebSockets, and camera credentials are redacted before reaching API responses or logs.
- **Forwarded Controls:** Two-way Talk, Light, and Siren controls are disabled for forwarded requests by default and can be enabled independently in **Settings → Remote Controls** only for an explicitly configured private reverse-proxy IP and exact HTTPS origin.

---

## 5. LG webOS TV Sandbox & 3-Tier Export Architecture

Third-party webOS apps (both LG Content Store and Developer Mode `.ipk` builds) run inside the `/usr/bin/jailer` sandbox and cannot write directly to external USB drives mounted under `/tmp/usb/sda/sda1` (`EACCES`). Sauron handles this transparently:

1. **NVR Protected Storage (`/data/recordings/saved` or `/data/saved`):** Works on 100% of stock non-rooted LG TVs; trims losslessly on the server in seconds.
2. **Offline LAN QR Download:** Generates a local-LAN download link on screen so any phone on home Wi-Fi can pull the exported MP4 straight to Photos with zero cloud transit.
3. **Rooted TV USB Bridge (Optional):** On rooted TVs running `webosbrew`, clips can be written to TV-attached USB storage via the Homebrew service bridge when detected.

### Magic Remote & OLED Ergonomics
- **Navigation:** Supports both Air-Mouse pointer (`cursorStateChange`) and 5-way D-Pad (`37–40`, `OK` `13`, `Back` `461` with `"disableBackHistoryAPI": true`), plus DOM `wheel` events for cursor-anchored zoom and timeline scrubbing, `CH ▲/▼` camera cycling, and color shortcut keys (`403–406`).
- **Legacy ES5 Discipline:** `tv-webos/*.js` stays strictly ES5 / Chromium 38 compatible (enforced in CI with `acorn --ecma5`) so older webOS 3.9+ TVs work alongside modern OLED models.

---

## 6. Pluggable Local AI Architecture (Optional)

Sauron separates video recording from AI inference so recording remains lightweight and unaffected by AI worker restarts or upgrades.

### Supported Accelerator Backends (Runtime Probed via `GET /api/v1/system/hardware`)
| Backend | Detection Mechanism | Recommended Runtime | Role |
| :--- | :--- | :--- | :--- |
| **NVIDIA CUDA GPU** | `nvidia-smi` / CUDA runtime | ONNX Runtime CUDA / TensorRT + `llama.cpp` / `vLLM` | High-resolution object detection, 512-d face embeddings, semantic search, and optional local VLMs (**Gemma 4**, **Qwen4**) |
| **AMD Radeon ROCm** | `/dev/kfd` / `rocm-smi` | ONNX Runtime ROCm (`ROCMExecutionProvider`) / `llama.cpp` HIP | GPU-accelerated local detection, embeddings, and local VLMs on Radeon / Ryzen AI hardware |
| **Google Coral Edge TPU** | `/dev/apex_*` / USB Coral | `ai-edge-litert` + `libedgetpu.so.1` | Ultra-low-power (~3–4 W) 24/7 INT8 object detection |
| **Hailo-8 / Hailo-10H NPU** | `/dev/hailo*` | HailoRT | High-density M.2 CNN / edge VLM inference |
| **Apple Silicon** | macOS ARM64 / CoreML | CoreML / MLX | Silent macOS local AI execution |
| **Universal CPU SIMD** | AVX2 / AVX-512 / VNNI / ARM NEON | ONNX Runtime INT8 (`CPUExecutionProvider`) | Motion-gated sub-stream detection with zero extra hardware |
| **Recorder-Only (Default Core)** | No AI worker / pre-AVX2 NAS | None (0 MB Python RAM) | Zero-transcode `-c copy` recording + camera-native ONVIF/CGI motion detection |

### Reference Local Model Families (Latest Generation)
When running the optional AI worker or an external GPU sidecar (`SAURON_AI_URL`):
- **Object Detection:** `YOLO26n` / `YOLO26m` / `YOLO26l` (INT8 on Edge TPU/CPU, FP16 TensorRT/ROCm on discrete GPU)
- **Face Detection & Embeddings:** `SCRFD` + `GhostFaceNet` (edge) or `InsightFace antelopev2` / `AdaFace` (GPU)
- **Multimodal Semantic Search:** `MobileCLIP2-S2` (edge/CPU) or `SigLIP 2 SO400M` (GPU)
- **Optional Local VLM Narration (Discrete 16–24 GB+ NVIDIA CUDA / AMD ROCm GPUs):** **Gemma 4** (`E4B`, `12B`, `26B-A4B`) or **Qwen4** (`Qwen4-35B-A3B`) running 100% locally via `llama.cpp` or `vLLM`

---

## 7. Production Deployment Summary

See [`docker-compose.yml`](../docker-compose.yml) and the [Deployment Guide](deployment.md) for the live Compose stack, split-drive volume layout, `SAURON_GO2RTC_RTSP_LISTEN` lockdown option, and `--target ai` / `SAURON_AI_URL` configuration.
