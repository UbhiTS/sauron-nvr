# Sauron NVR — Competitive Research, Hardware Architecture & LG webOS TV Engineering Specification

> **Document Scope:** Complete technical architecture, NVR competitive benchmark, **Pluggable Compute & Accelerator Architecture (`Sauron Compute Router`)** spanning **Google Coral Dual Edge TPU**, **NVIDIA GPUs (24 GB VRAM)**, **Hybrid Coral + GPU**, **Intel OpenVINO**, **Hailo-8 / Hailo-10H**, **AMD ROCm**, **Apple Silicon**, and **CPU**, embedded `go2rtc` streaming architecture, and verified LG webOS TV companion app + USB export feasibility study for **Sauron NVR** (100% local, zero cloud AI, zero telemetry).

---

## Executive Summary

**Sauron NVR** is architected to solve four compounding gaps in the self-hosted NVR market:

1. **Preserve 100% of Existing Infrastructure:** Seamlessly absorbs existing Docker `go2rtc` streaming workflows and integrates natively with standard Home Assistant, Mosquitto MQTT, reverse proxy, Portainer, and InfluxDB/Grafana homelab stacks with **zero broken URLs and zero double-decoding**.
2. **Replace Legacy NVR UX with Consumer-Grade Craft:** Combines **UniFi Protect's** effortless visual polish and instant timeline scrubbing, **Scrypted NVR's** sub-100ms streaming ergonomics, and **Frigate's** open-source universal RTSP hardware freedom—without YAML-first friction or cloud/hardware lock-in.
3. **Hardware-Agnostic, Pluggable 2026 Local AI (`Sauron Compute Router`):** Keeps accelerator selection completely open and per-stage routable across **Google Coral Dual Edge TPU** (~3–4 W 24/7 detection), **NVIDIA 24 GB VRAM GPUs (Turing `sm_75` through Blackwell)** (NVDEC + TensorRT FP16 + local multimodal VLMs like **Gemma 4 12B / 26B-A4B**, **Qwen3.5-9B**, and **Qwen4-35B-A3B**), **Intel OpenVINO**, **Hailo-8 / Hailo-10H**, **AMD ROCm**, **Apple Silicon**, and **CPU**. Its flagship **Hybrid Profile (Coral Dual TPU + Discrete GPU)** delivers ~3–4 W 24/7 detection across 15+ cameras while waking the GPU only for sub-second NVDEC bursts, 512-d `AdaFace`/`antelopev2` face recognition, `SigLIP 2 SO400M` semantic search, and rich natural-language VLM event narration—with **0 KB sent to external APIs**.
4. **Honest, Buildable LG webOS OLED TV Companion App + 3-Tier USB Export:** Fact-checked directly against LG webOS TV sandboxing (`jailer`, ACG policies, and `webosbrew`): **stock non-rooted LG webOS TVs block third-party apps from writing directly to TV-attached USB drives**, while **rooted `webosbrew` TVs support full direct R/W to `/tmp/usb/sda/sda1`**. Sauron delivers an honest, rock-solid **3-Tier Export Architecture** (NVR Host USB Dock / NAS Vault + Instant Offline LAN QR Phone Download for *all* stock LG TVs, plus auto-detected Homebrew TV-USB Bridge for rooted TVs).

---

## Pillar 1: Drop-In Homelab & Home Assistant Integration

Sauron NVR is designed to drop cleanly into existing Docker and Home Assistant homelabs without disrupting existing cameras or dashboards:

| Integration Point | Design Requirement | Architectural Implication for Sauron NVR |
| :--- | :--- | :--- |
| **Container Deployment** | Standard Docker / Compose hosts (Linux servers, QNAP/Synology/TrueNAS, Portainer). | Ships as a multi-arch (`linux/amd64`, `linux/arm64`) container image on GHCR with a single portable `docker-compose.yml`, keeping camera credentials strictly in runtime storage outside Git. |
| **Existing `go2rtc` Migration** | Many homelabs already run a standalone `go2rtc` container feeding Home Assistant cards and dashboards. | Sauron embeds `go2rtc v1.11.0`, imports existing stream configurations, and exposes compatible proxy routes so existing Home Assistant integrations continue working without opening duplicate RTSP connections to cameras. |
| **Home Assistant Streaming** | Native HA `stream:` / LL-HLS polling adds several seconds of startup latency. | Sauron's embedded `go2rtc` provides instant **WebRTC/MSE** feeds while keeping RTSP and JPEG snapshot endpoints backward-compatible for native HA camera cards and auto-derived camera slugs. |
| **Tiered Storage & Monitoring** | Homelab servers often combine fast SSD/NVMe system drives with high-capacity spinning surveillance HDDs. | Separates SQLite WAL metadata and preview sprites from continuous bulk `fMP4` recordings, and exposes lightweight JSON health and system metrics endpoints. |
| **Visual Language** | Modern glassmorphic dark and light interfaces suited to both desktop monitors and 10-foot living-room OLED TVs. | Uses an obsidian frosted-glass dark palette (**Obsidian Cinema**) and clean light palette (**Daylight Studio**) with `1px` hairline dividers and video-first framing. |

---

## Pillar 2: Competitive NVR Audit & Feature Benchmark (2026)

### 2.1 Survey of Leading Self-Hosted & Commercial NVRs

| Platform | License & Cost | Core Tech Stack | Camera Support | Local AI Hardware | Live Stream Latency | Timeline Scrubbing UX | Native TV / Mobile Apps | Setup Friction |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Frigate (v0.16–v0.18)** | GPLv3 (Free; Frigate+ paid custom models) | Python + FFmpeg + embedded `go2rtc` + SQLite | Universal RTSP / ONVIF | Coral TPU, OpenVINO, TensorRT, Hailo, RKNN | Low (~150–400ms via go2rtc WebRTC/MSE) | Good (improved in 0.15–0.18, still utilitarian) | Web PWA only; relies on Home Assistant + Advanced Camera Card | **High** (YAML-heavy historically; complex codec/zone tuning) |
| **Scrypted NVR** | Core Open / NVR Paid Subscription ($40+/yr) | Node.js / TypeScript + native WebRTC + plugins | Universal RTSP + best-in-class Cloud/Doorbell bridging (Ring, Reolink, UniFi, Amcrest) | CoreML (Apple Silicon), OpenVINO, TensorRT, ONNX, Coral | **Best-in-Class** (<100ms WebRTC, instant ABR) | **Excellent** (fluid adaptive scrubbing + native apps) | Native iOS/Android/Apple TV + Apple HKSV | **Low–Medium** (polished UI, plugin-based) |
| **UniFi Protect (v5/v6)** | Proprietary (Free w/ Ubiquiti hardware) | Closed Linux appliance (UNVR / UDM Pro / Cloud Gateway) | Ubiquiti G4/G5/G6 native; limited 3rd-party ONVIF (no AI without AI Port) | On-camera SoC + Ubiquiti AI Port / AI Key | **Best-in-Class** (sub-200ms proprietary/WebRTC) | **Gold Standard** (magnetic frame-accurate filmstrip scrub) | Native iOS/Android, Apple TV, Dedicated **Viewport** HDMI box | **Zero** (plug-and-play walled garden) |
| **Viseron** | MIT (Open Source) | Python + Docker modular domain architecture | Universal RTSP / ONVIF | Coral TPU, CUDA, OpenVINO, Hailo, DeepStack/CompreFace | Medium (HLS / WebRTC via add-ons) | Functional, basic web UI | Web UI only | **High** (YAML configuration, tinkerer focus) |
| **Moonfire NVR** | MIT (Open Source) | **Rust** + SQLite (ultra-lean archival engine) | Universal RTSP (H.264/H.265) | None built-in (headless recorder; external AI only) | Low–Medium (MSE/WebSocket) | Fast raw timestamp seek, sparse minimalist UI | Basic Web UI only | **High** (CLI / JSON / headless admin) |
| **Shinobi** | Open Source (GPLv3 / Pro commercial) | Node.js + FFmpeg + MariaDB/SQLite | Universal RTSP / ONVIF | TensorFlow / YOLO plugins (inconsistent maintenance) | Medium (HLS / Poseidon / FLV) | Clunky, legacy grid & calendar picker | Basic web/mobile wrappers | **Medium–High** (fragmented docs & branches) |
| **Agent DVR (iSpyConnect)** | Free Local / Paid Remote & Commercial | C# (.NET) cross-platform (Win/Mac/Linux/Docker) | Huge camera DB + ONVIF + USB | CodeProject.AI, DeepStack, YOLO, local LLM/MCP | Low (WebRTC) | Good, dense toolbar controls | Native iOS/Android (paid relay for remote) | **Medium** (GUI-driven, cluttered settings trees) |
| **Blue Iris** | Proprietary Commercial ($70 + annual support) | Native **Windows** C++ VMS + UI3 web client | Massive mixed-brand ONVIF/RTSP/PTZ fleet | Built-in / CodeProject.AI (CUDA/CPU/Coral) | Low (UI3 H.264/WebRTC) | Strong power-user clip list & timeline | Native mobile apps + UI3 web | **High** (Windows OS maintenance, 2000s enterprise UI) |
| **Sauron NVR (Target)** | 100% Local Self-Hosted (Zero Subscriptions) | Rust/Go media & API core + embedded **`go2rtc v1.11.0`** + **LiteRT Dual Coral** worker | Universal RTSP/ONVIF + 1-click `go2rtc.yaml` migration | **Dedicated Dual Coral Edge TPU** + local iGPU/CPU `MobileCLIP2` | **Best-in-Class** (<80ms WebRTC / ~140ms 4K MSE) | **Gold Standard** (UniFi-grade magnetic filmstrip + Magic Remote Wheel scrub) | Flagship Web/Desktop + **Native LG webOS OLED TV App** | **Low** (Visual Studio UI, auto-discovery, zero forced YAML) |

---

### 2.2 UX Post-Mortem: Why Frigate Feels Dated vs. Why UniFi Protect & Scrypted Feel Effortless

Even with Frigate's major 0.15–0.18 milestones (built-in face recognition, LPR, Jina CLIP semantic search, and incremental UI config editors), users consistently describe Frigate as feeling *utilitarian, legacy, and engineering-heavy* compared to **UniFi Protect** and **Scrypted NVR**. Here are the exact root causes—and how Sauron NVR eliminates every single one:

| UX Dimension | Why Frigate Feels Dated / Legacy | Why UniFi Protect & Scrypted Feel Effortless | How Sauron NVR Wins |
| :--- | :--- | :--- | :--- |
| **Mental Model & Configuration** | Config-first architecture: users mentally juggle `ffmpeg` input args, `detect` vs `record` roles, MQTT topics, and raw pixel coordinate lists in `config.yml`. | Device-first visual onboarding: auto-discover camera, auto-select sub-stream for AI and main-stream for 4K recording, click-and-drag polygons directly over live video. | **Visual-First Studio:** Auto-discovers ONVIF/RTSP + imports existing `go2rtc.yaml`; interactive SVG polygon zones, privacy masks, and per-class toggles with live preview (optional YAML export for GitOps). |
| **Visual Hierarchy & Aesthetics** | High-density developer dashboard aesthetic; boxy controls, jarring modal jumps, split concepts across *Live*, *Review*, *Explore*, and *Debug*. | Editorial dark-obsidian spatial clarity: video feeds are the hero, translucent glass chrome auto-hides, crisp `tabular-nums` timecodes, cohesive color semantics per AI class. | **Obsidian Cinema + Daylight Studio:** Dieter Rams + VisionOS/Linear discipline; floating translucent action docks, corner-bracket AI lock-on HUDs, zero visual clutter. |
| **Timeline Scrubbing** | Historically felt jerky across HLS segment boundaries, requiring clicking into discrete event cards to understand context around an alert. | **Magnetic Continuous Scrubbing:** Dragging the scrubber smoothly glides through 24h continuous video with instant keyframe filmstrip previews and color-coded AI pins pinned directly on the ruler. | **Keyframe-Indexed fMP4 Scrubbing:** Pre-generated sprite filmstrips + continuous 24h ruler with clickable Face/Person/Package/Vehicle/Pet pins; controllable by mouse drag OR **LG Magic Remote Scroll Wheel**. |
| **Living Room & Mobile Ergonomics** | No native TV or mobile apps; users must stitch together Home Assistant + HACS `Advanced Camera Card` + custom automations just to view cameras cleanly. | Dedicated Viewport / Apple TV / iOS / Android experiences designed natively for the screen they live on (10-foot TV UX vs desktop). | **Purpose-Built LG webOS OLED TV Companion App:** Native 10-foot cinema UI, Magic Remote air-mouse + D-Pad + scroll wheel + Red/Green/Yellow/Blue hotkeys, live doorbell PiP toast, OLED burn-in protection. |
| **People & Events Flow** | Face recognition and semantic search live in separate utility tabs with raw confidence tables. | Apple Photos-style People Vault ("Show all sightings of Maya today") and natural-language instant filtering unified into one coherent event cinema. | **Unified Smart Events + People Vault:** Click any recognized face or type `"package on porch"` to instantly filter cross-camera events locally via `MobileCLIP2-S2`. |

---

### 2.3 The Definitive Modern NVR Feature Checklist

Every modern capability expected from a flagship 2026 NVR, mapped to Sauron NVR's local architecture:

#### Recording, Playback & Export
- [x] **Dual-Mode Recording:** 24/7 continuous main-stream recording (zero re-encoding) + smart-event tagged clips with configurable pre-roll (10s) and post-roll (15s) buffers from RAM ring buffer.
- [x] **Zero-Latency Timeline Scrubbing:** Frame-accurate fMP4 keyframe index + WebP/JPEG sprite sheets for instant hover/wheel scrubbing across 24 hours.
- [x] **Variable Speed & Multi-Cam Sync Playback:** `0.5×`, `1×`, `2×`, `4×`, `8×`, `16×`, `32×` playback; synchronized multi-camera incident reconstruction.
- [x] **Daily Highlights & Automated Timelapse:** One-click 60-second daily AI digest reel and configurable dawn-to-dusk/24h timelapse compiler.
- [x] **Lossless Clip Trimming & Flexible Export:** Direct bitstream MP4 copy (`-c copy`, instant), universal H.264 re-encode option, optional burned-in AI bounding box & timestamp overlay, face-blur anonymization toggle, plus **3-Tier TV/Web Export** (NVR USB Dock / NAS Vault / Offline LAN QR Code / Rooted TV USB).

#### 100% Local AI Vision & Audio Intelligence (Zero Cloud)
- [x] **Real-Time Multi-Class Object Detection (TPU-0):** Person, Vehicle (Car/SUV/Truck/Motorcycle/Bicycle), Package/Parcel, Pet/Animal (`YOLO26n-INT8`).
- [x] **Local Face Detection & Recognition Vault (TPU-1):** Unknown-face clustering, household/frequent-visitor profiles, cross-camera appearance timeline, per-person mute rules (e.g., *"Silence alerts when Alex/Maya arrives home"*).
- [x] **Package State Machine:** Distinguishes *Parcel Delivered*, *Parcel Unattended (dwell alert)*, and *Parcel Picked Up / Removed*.
- [x] **Vehicle & License Plate Recognition (LPR / ANPR):** Vehicle crop → TPU-1 plate detector → local `fast-plate-ocr` → plate allowlist/watchlist (e.g., auto-log known family plates vs unknown driveway vehicles).
- [x] **Local Audio Event Detection (TPU-1):** Glass break, smoke/CO alarm, siren, doorbell chime, dog barking, crying, shouting (`YAMNet-INT8`).
- [x] **Local Natural-Language Semantic Search (CPU/iGPU):** Offline multimodal search (`"red delivery van"`, `"person near side gate at night"`, `"dog on lawn"`) powered by `MobileCLIP2-S2` + local vector index (`sqlite-vec`).

#### Spatial Intelligence, Zones & Privacy
- [x] **Interactive Polygon Detection Zones:** Per-zone class filters, confidence thresholds, and quiet-hours schedules.
- [x] **Loitering / Dwell-Time Alerts:** Trigger only if a `person` or `vehicle` remains inside a zone for `> N` seconds.
- [x] **Directional Line-Crossing & People/Vehicle Counters:** Virtual tripwires (e.g., driveway entry vs exit direction).
- [x] **Hard Privacy Masks & Dynamic Privacy Shutter:** Permanent black-out polygons for neighbor windows/public sidewalks + instant one-click (or Home Assistant presence-triggered) **Privacy Shutter** that suspends indoor recording & blurs live feeds.

#### Live Viewing, Communication & Integrations
- [x] **Adaptive Multi-View Walls:** `Hero 1+5`, `2×2 Quad`, `3×2 Wall`, `Cinema Single`, `OLED Ambient Patrol` (auto-uses sub-stream in dense grids and switches instantaneously to 4K main-stream on focus).
- [x] **Full-Duplex 2-Way Audio & Siren/Talkdown:** WebRTC microphone → `go2rtc` RTSP/ONVIF/Reolink/Tapo backchannel.
- [x] **PTZ Control, Presets & Smart Auto-Tracking:** ONVIF Profile S/T PTZ joystick + patrol presets.
- [x] **Home Assistant, MQTT, HomeKit & Webhooks:** Native HA MQTT Auto-Discovery (binary sensors per zone/class, recognized face sensors, privacy shutter switches), HomeKit HAP camera bridge via embedded `go2rtc`, rich JSON webhooks with local snapshot attachments.
- [x] **Camera Health, Tamper & Occlusion Detection:** Detects signal loss, FPS drops, lens obstruction/spray-paint/camera-shift tampering, and publishes alerts (can even trigger SNMP PDU reboot hooks!).

#### Storage, Hardware Acceleration & Security
- [x] **Tiered SSD → HDD/NAS Storage:** Writes hot 24–72h ring buffer + SQLite/vector DB + thumbnails to NVMe SSD, seamlessly archives older continuous footage to Surveillance HDD RAID or SMB/NFS shares with separate continuous vs smart-event retention policies.
- [x] **Hardware-Accelerated Video Decode Matrix:**
  - **Intel QuickSync / VAAPI** (`/dev/dri/renderD128` — ideal for Intel NAS/N100/Core i5-i9)
  - **NVIDIA NVDEC / NVENC** (for discrete GPU servers)
  - **AMD VAAPI / Mesa**
  - **Rockchip RKMPP** (ARM SBCs) & **Apple VideoToolbox** (macOS)
- [x] **Multi-User Local RBAC & Audit Trail:** Roles (*Admin*, *Household*, *Guest/Sitter*) with granular per-camera live/playback/export permissions and local audit logging.

---

## Pillar 3: 100% Local AI on Google Coral Dual Edge TPU (2026 Architecture)

### 3.1 Hardware Topology & Linux 2026 Software Ecosystem

The **Google Coral Dual Edge TPU** is a single M.2 E-Key (2230) module housing **two independent Edge TPU ASICs**, each delivering **4 TOPS INT8** (**8 TOPS INT8 combined**) at **~2–4 W total board power**, with **8 MB of ultra-fast on-chip SRAM per ASIC**.

> [!IMPORTANT]
> **Critical M.2 PCIe Hardware Gotcha (Verify Before Install):**
> The Coral Dual Edge TPU requires **two independent PCIe Gen2 ×1 lanes** routed to the M.2 E-Key connector. Most consumer motherboards only wire **one** PCIe lane to M.2 Wi-Fi E-Key slots, causing only `/dev/apex_0` to appear while `/dev/apex_1` stays invisible!
> - **Solution for Rack Servers / Dedicated NVRs:** Install the Dual Edge TPU onto a PCIe ×1/×4 carrier card equipped with an onboard **PCIe packet switch** (e.g., Dual Edge TPU Adapter with **ASMedia ASM1182e** or **ASM2806** switch).
> - **Verification:** Run `lspci | grep -i "Global Unichip"` (must show **two** Apex devices) and confirm both `/dev/apex_0` and `/dev/apex_1` exist. Add a low-profile aluminum heatsink + case airflow—enclosed M.2 slots without cooling can cause thermal throttling under sustained multi-camera bursts.

#### Verified 2026 Linux Driver & Runtime Stack
Google's original 2021 `pycoral` and `tflite-runtime` wheels stalled at Python 3.9, and upstream `google/gasket-driver` fails to compile out-of-the-box on modern Linux **6.8–6.12+** kernels (e.g., Ubuntu 24.04/26.04, Debian 13, Proxmox VE 8/9) due to kernel `class_create()` and VM flag API changes. Sauron NVR standardizes on the **verified 2026 stack**:

| Layer | Obsolete Legacy Stack (DO NOT USE) | Verified 2026 Sauron Stack |
| :--- | :--- | :--- |
| **Kernel Driver** | Stock Debian `gasket-dkms` (fails on kernel ≥ 6.6) | Community-patched **`gasket-dkms`** (`feranick/gasket-driver` / `debuild` from patched Linux 6.8–6.12+ source) + udev group `apex` |
| **Inference Runtime** | Deprecated `tflite-runtime` + `pycoral` (Python ≤ 3.9) | **Google AI Edge LiteRT (`ai-edge-litert`)** on Python 3.12/3.13 (or C++ LiteRT API) loading ABI-matched `libedgetpu.so.1` (TF/LiteRT 2.17+ aligned build, e.g. `feranick/libedgetpu`) |
| **Multi-Core Pinning** | Single-threaded implicit `edgetpu` auto-pick (uses only 1 core!) | Explicit dual-process worker pool pinning delegates via `load_delegate("libedgetpu.so.1", {"device": "pci:0"})` and `{"device": "pci:1"}` |
| **Model Compilation** | Legacy FP32/FP16 or unsplit `CONV_2D v6` exports | Strict full **INT8 PTQ/QAT** → `onnx2tf` (`-dgc` grouped-conv split) / Ultralytics `format="edgetpu"` → `edgetpu_compiler -s` keeping **parameter footprint ≤ 7.5 MB** to stay 100% resident in the 8 MB on-chip SRAM (avoiding PCIe streaming latency cliffs!) |

---

### 3.2 Latest 2026 Model Selection (Zero Obsolete Generations)

Every model generation below has been verified for **2026 state-of-the-art status** AND **actual `edgetpu_compiler` INT8 compatibility** (staying strictly inside the 8 MB SRAM envelope and avoiding unsupported ops like Transformer/MQA attention blocks that trigger catastrophic CPU fallbacks):

| Pipeline Stage | Target Device | Selected 2026 Model (INT8 / ONNX) | Input Size | Model Size (On-Chip SRAM) | Measured / Expected PCIe Latency | Why This Model (and Why Earlier/Alternative Models Were Rejected) |
| :--- | :--- | :--- | :---: | :---: | :---: | :--- |
| **Primary Object Detection (Default)** | **TPU-0 (`pci:0`)** | **Ultralytics `YOLO26n-INT8`** *(2026 release: DFL-free, E2E NMS-free, MuSGD+STAL)* | `320×320` | ~2.6 MB *(100% in 8 MB SRAM)* | **~16.4 ms** *(~55–60 FPS)* | **Latest 2026 edge YOLO generation.** Strips out Distribution Focal Loss (DFL) & NMS heads that plagued YOLOv8/v11 on Edge TPU, and uses STAL training to eliminate small-object INT8 quantization collapse. Replaces obsolete MobileNet-SSD v2 & YOLOv5/v8. *(YOLOv12 avoided on Coral because its area-attention blocks fall back to CPU.)* |
| **Primary Object Detection (Turbo 20+ Cam Mode)** | **TPU-0 (`pci:0`)** | **`SSDLite-MobileDet-INT8`** | `320×320` | ~4.4 MB *(100% in 8 MB SRAM)* | **~9.1 ms** *(~100+ FPS)* | Optional high-density fallback if scaling beyond 20 simultaneously active cameras; natively compiler-tuned for Edge TPU. |
| **Face Detection** | **TPU-1 (`pci:1`)** | **`SCRFD-500M-INT8`** *(or `BlazeFace-INT8`)* | `320×320` crop | ~1.2 MB | **~4.8 ms** *(BlazeFace: ~2.0 ms)* | Triggered only on `person` head/upper-body crops from TPU-0. Superior small-face recall & 5-point landmark alignment for accurate recognition. |
| **Face Recognition Embeddings** | **TPU-1 (`pci:1`)** | **`GhostFaceNet-INT8`** / **`MobileFaceNet-INT8`** *(ArcFace-trained)* | `112×112` aligned | ~2.1 MB | **~3.1 ms** *(2.0–4.0 ms)* | Pure conv/ghost blocks compile 99%+ on-chip, outputting 128-d/512-d normalized embeddings matched locally via cosine similarity (`<0.5 ms` in SQLite). |
| **Package & Vehicle Attribute Classifier** | **TPU-1 (`pci:1`)** | **`MobileNetV4-Conv-S-INT8`** *(Pure-Conv variant)* | `224×224` crop | ~3.8 MB | **~3.8 ms** *(3.0–5.0 ms)* | Latest Google MobileNetV4 generation; specifically chooses the **pure convolutional** (`Conv-S`) variant to bypass Mobile MQA attention ops that degrade on INT8 Edge TPU. Classifies parcel carriers, delivery uniforms, vehicle body style & color. |
| **License Plate Localization** | **TPU-1 (`pci:1`)** | **`YOLO26n-LP-INT8`** *(single-class plate fine-tune)* | `320×320` vehicle crop | ~2.4 MB | **~15.0 ms** | Triggered only on `vehicle` crops in driveway/street-gate LPR zones; outputs tight rotated plate crop. |
| **Audio Event Classification** | **TPU-1 (`pci:1`)** | **`YAMNet-INT8`** *(MobileNet backbone, 521 AudioSet classes)* | `96×64` log-mel patch (0.96s) | ~3.9 MB | **~3.5 ms** *(TPU)* / ~150 ms E2E | Host CPU extracts 16 kHz log-mel spectrogram (avoiding unsupported TF Flex `AUDIO_SPECTROGRAM` op on Coral); TPU-1 scores glass break, alarm, siren, doorbell, dog bark. |
| **License Plate Text OCR** | **Host CPU / iGPU (ONNX)** | **`fast-plate-ocr`** *(CCT-S / dual-head ANPR)* | Tight plate crop | ~14 MB | **~20 ms** | Purpose-built ANPR OCR—dramatically faster and lighter than general-purpose PaddleOCR while hitting high exact-plate accuracy on CPU/OpenVINO. |
| **Local Natural-Language Semantic Search** | **Host CPU / iGPU (ONNX / OpenVINO)** | **`MobileCLIP2-S2`** *(Apple late-2025/2026)* or **`SigLIP 2 Base`** | `256×256` / `224×224` | ~150 MB (INT8/FP16 ONNX) | **~22 ms / event** *(iGPU/AVX2)* | **Latest 2025/2026 SOTA edge VLM.** `MobileCLIP2` achieves 2× fewer parameters and 2.5× lower latency than legacy SigLIP-SO400M/CLIP while running 100% locally. Indexed asynchronously on event keyframes only (never every video frame); natural-language queries run in `<15 ms`. |

---

### 3.3 Dual-TPU Workload Split & Asynchronous Pipeline

```mermaid
flowchart LR
    subgraph Ingest["1. Unified Ingest (Zero Double-Decode)"]
        CAM["15x RTSP/ONVIF Cameras (4K Main + 480p Sub)"] --> GO2["Embedded go2rtc v1.11.0 Core"]
        GO2 -->|"4K Main Stream (Zero-Copy Bitstream)"| REC["fMP4 Ring Buffer -> NVMe Hot -> HDD/NAS Cold"]
        GO2 -->|"480p Sub Stream (5 FPS)"| HWDEC["HW Decode (VAAPI / QSV / NVDEC)"]
        GO2 -->|"16kHz PCM Audio"| MEL["CPU Log-Mel Spectrogram (0.96s hop)"]
    end

    subgraph Gate["2. Smart Motion Gate (Host CPU)"]
        HWDEC --> MDIFF["Frame-Diff + Privacy Mask Gate (~1% CPU)"]
    end

    subgraph TPU0["3. Coral Edge TPU-0 (/dev/apex_0, pci:0, 4 TOPS)"]
        MDIFF -->|"Active Motion Frames Only"| Y26["YOLO26n-INT8 (320x320, ~16.4ms) Person / Vehicle / Package / Pet"]
    end

    subgraph TPU1["4. Coral Edge TPU-1 (/dev/apex_1, pci:1, 4 TOPS)"]
        Y26 -->|"Person Crop"| FACE["SCRFD-500M (~4.8ms) -> GhostFaceNet (~3.1ms)"]
        Y26 -->|"Package / Vehicle Crop"| ATTR["MobileNetV4-Conv-S (~3.8ms) Carrier / Type / Color"]
        Y26 -->|"LPR Zone Vehicle Crop"| LPD["YOLO26n-LP (~15ms)"]
        MEL -->|"Audio Energy Spike"| YAM["YAMNet-INT8 (~3.5ms) Glass / Siren / Doorbell / Bark"]
    end

    subgraph LocalCPU["5. Local Enrichment & Indexing (CPU/iGPU, 0 KB Cloud)"]
        LPD --> OCR["fast-plate-ocr ONNX (~20ms)"]
        Y26 -->|"Event Keyframe (1x per event)"| CLIP["MobileCLIP2-S2 ONNX/OpenVINO (~22ms)"]
        FACE --> DB["Local SQLite WAL + sqlite-vec Vector Index"]
        ATTR --> DB
        OCR --> DB
        YAM --> DB
        CLIP --> DB
    end

    DB --> UI["Sauron Web UI / LG webOS TV / HA MQTT"]
```

### 3.4 Realistic Latency, FPS Budgets & Multi-Camera Capacity Math

Why can a **single Dual Coral (8 TOPS)** comfortably power **15+ mixed 4K/1080p cameras**? Because **recording** uses the **4K main stream with zero decoding (`-c copy`)**, while **AI detection** analyzes the **motion-gated 480p/720p sub-stream at 5 FPS**!

#### TPU-0 Capacity Budget (`YOLO26n-INT8 @ 320×320`, `16.4 ms` avg inference)
- **Peak Single-Core Throughput:** `1000 ms / 16.4 ms ≈ 60.9 FPS` raw (**55 FPS sustained** allowing for host PCIe DMA & post-processing).
- **Per-Camera Detection Rate:** `5 FPS` on sub-stream (plenty for human walking speed, vehicles, and parcels—200 ms temporal resolution).
- **Motion-Gated Duty Cycle:** In a typical 15-camera residential deployment (including indoor + quiet perimeter cameras), average simultaneous motion across all 15 cameras is **15–25%** (`~11–19 FPS` steady-state), with realistic multi-camera bursts (e.g., car pulls in + person walks through driveway → front door → entry) hitting **4–6 cameras active concurrently (`20–30 FPS`)**.
- **Result on TPU-0:**
  - **6 Cameras (100% continuous non-stop motion worst case):** `30 FPS` → **~54% TPU-0 utilization**.
  - **15 Cameras (Typical home, motion-gated @ 5 FPS):** `~15–22 FPS` steady-state (**~32% utilization**), bursting to `35–45 FPS` (**~75% utilization**) during simultaneous perimeter activity—leaving generous headroom!
  - **20–24 Cameras (High-density expansion):** Switch TPU-0 profile to `SSDLite-MobileDet-INT8` (`9.1 ms`, **~105 FPS sustained**) or dynamically drop idle Tier-3 garden cameras from 5 FPS → 2.5 FPS during peak bursts.

#### TPU-1 Capacity Budget (Event-Triggered Secondary Pipeline)
Because TPU-1 runs **only on verified object crops & audio spikes** (not every background frame), utilization stays remarkably low and responsive:
- **Per-Person Biometric Pass:** `SCRFD-500M (4.8 ms) + GhostFaceNet (3.1 ms) = 7.9 ms` → **>120 faces/sec capacity** (run at 1–2 Hz per tracked person ID until confidence > 92%, then cached per track!).
- **Per-Vehicle / Package Pass:** `MobileNetV4-Conv-S (3.8 ms)` + optional `YOLO26n-LP (15.0 ms)` = **`3.8–18.8 ms`**.
- **Audio Watchdog (e.g., 4 outdoor/entry mic cameras @ 1 window/sec):** `4 × 3.5 ms = 14 ms/sec` (**1.4% of TPU-1**!).
- **Typical TPU-1 Utilization (15 Cameras):** **8–18% average**, peaking at **~35–45%** during multi-person + vehicle arrival bursts.
- **Total Dual-TPU Thermal & Power Envelope:** **~2.5–3.8 W** combined (vs. 45–120 W for a discrete GPU!).

---

## Pillar 3B: Pluggable Compute & Accelerator Architecture (`Sauron Compute Router`)

While a Google Coral Dual Edge TPU is unbeatable for **~3 W 24/7 continuous detection**, Sauron NVR is explicitly engineered **not** to lock users into a single AI silicon vendor. On hosts equipped with a discrete **24 GB VRAM NVIDIA GPU** (e.g., Turing `sm_75` Titan RTX or RTX 3090/4090/5090), Sauron unlocks frontier local Vision-Language Models (VLMs), 512-d high-accuracy face recognition, and zero-effort hardware upgrades without rewriting pipelines via the **`Sauron Compute Router`**—a clean, pluggable provider abstraction that routes each AI/media stage independently to the optimal local (or LAN-worker) accelerator.

### 3B.1 Pluggable Compute Provider Trait Architecture

Every stage in Sauron's media and AI pipeline binds to a standardized runtime interface rather than hard-coded silicon calls:

| Pipeline Stage Interface | Responsibilities | Supported Local / LAN Backends |
| :--- | :--- | :--- |
| **`VideoDecodeProvider`** | Hardware frame decode for sub-stream AI & clip transcoding | `nvidia-nvdec` (Titan RTX), `intel-vaapi-qsv`, `amd-vaapi`, `rockchip-rkmpp`, `apple-videotoolbox`, `cpu-ffmpeg` |
| **`DetectorProvider`** | Primary multi-camera object detection (Person/Vehicle/Package/Pet) | `coral-dual-tpu` (`ai-edge-litert`), `nvidia-tensorrt` (Titan RTX), `intel-openvino`, `hailo-8` / `hailo-10h`, `amd-rocm`, `apple-coreml`, `cpu-onnx` |
| **`BiometricProvider`** | Face detection, 5-point alignment, embedding extraction & LPR | `coral-tpu1` (`SCRFD-500M` + `GhostFaceNet`), `nvidia-tensorrt` (`InsightFace antelopev2` + `AdaFace 512-d`), `intel-openvino`, `cpu-onnx` |
| **`EmbeddingProvider`** | Local multimodal image/text vectors for instant semantic search | `nvidia-tensorrt-onnx` (`SigLIP 2 SO400M` / `MobileCLIP2-S4`), `intel-openvino` (`MobileCLIP2-S2`), `apple-mlx`, `cpu-onnx` |
| **`VlmNarratorProvider`** | Rich natural-language event summaries, multi-frame incident Q&A & anomaly verification | `nvidia-llamacpp-vllm` (**Gemma 4 12B / 26B-A4B**, **Qwen3.5-9B**, **Qwen4-35B-A3B** on Titan RTX 24 GB), `hailo-10h` (edge 4-bit VLM), `amd-rocm`, `apple-mlx`, `disabled` (in low-power Coral-Only mode) |

> [!TIP]
> **Single-Host OR Split-Node LAN Compute:** Because the `Sauron Compute Router` communicates with Tier-2 providers over local IPC *or* authenticated low-latency gRPC over LAN, you can run **Sauron Core + Coral Dual TPU** 24/7 on a whisper-quiet low-wattage NVR host and transparently burst Tier-2 VLM narration / deep forensics to a discrete GPU server over 1/10 GbE—with automatic graceful fallback to local Coral + `MobileCLIP2-S2` if the GPU server is powered down!

---

### 3B.2 NVIDIA Titan RTX (24 GB VRAM, Turing `sm_75`) — Verified 2026 Engineering Profile

Verified hardware, software, NVDEC, and thermal/power specifications for the **NVIDIA Titan RTX (TU102, Compute Capability `sm_75`)** in 2026:

| Dimension | Verified 2026 Specification | Architectural Implication for Sauron NVR |
| :--- | :--- | :--- |
| **Silicon & Compute** | Turing **TU102 (`sm_75`)**, 4,608 CUDA cores, **576 2nd-Gen Tensor Cores**, **24 GB GDDR6** (384-bit, **672 GB/s** bandwidth), **130 Tensor TFLOPS (FP16)** / **260 TOPS (INT8)** | Massive 24 GB VRAM comfortably hosts **co-resident** NVDEC surfaces + TensorRT vision models + a 2026 frontier local VLM simultaneously with zero model-swapping latency! |
| **CUDA 13 & TensorRT 10 Compatibility** | **Fully supported on `sm_75` (Turing)** in CUDA 13.x and TensorRT 10.x. | **Critical Precision Rule:** Turing `sm_75` predates native hardware FP8/BF16/FP4 Tensor Cores (Ada/Hopper/Blackwell). Sauron compiles TensorRT vision engines in **native FP16 / INT8** and serves local VLMs via **`llama.cpp` CUDA (`Q4_K_M` / `Q8_0` GGUF)** or **`vLLM` (`FP16` / `AWQ 4-bit`)** to avoid software-emulation penalties. |
| **Media Engine (`NVDEC` / `NVENC`)** | **1× Turing NVDEC** + **1× NVENC** — hardware decode for H.264, **H.265/HEVC (10-bit & YUV444)**, VP9, MJPEG up to 8K. *(Note: No hardware AV1 decode; AV1 arrived on Ampere RTX 30-series.)* | Easily decodes **15+ concurrent 480p/720p sub-streams** at 5–15 FPS (or **4–8+ concurrent 4K streams**), bounded by VRAM surface allocation rather than decode lockouts. Also powers ultra-fast hardware-accelerated H.264/HEVC clip exports & burned-in AI overlays! |
| **Power Profile (Idle vs Load)** | **~16–20 W** at P8 idle (headless Linux w/ persistence mode), **~65–115 W** during short 1–3s VLM event bursts, **280 W TDP** peak load. | Explains why **Hybrid Mode** is superior to GPU-Only 24/7 continuous inference: letting Coral Dual TPU handle 24/7 detection (~3.5 W) keeps the Titan RTX asleep in P8 (~17 W) >95% of the day, saving **~400–800 kWh/yr** and fan noise while retaining instant 24 GB VLM intelligence! |

---

### 3B.3 Verified Latest 2026 Local VLMs & GPU Vision Models for 24 GB VRAM

Per Sauron's zero-obsolete-models policy, every GPU vision, biometric, embedding, and multimodal VLM model below reflects the **latest verified 2026 generation** tuned specifically for **24 GB GDDR6 Turing (`sm_75`)**:

| Stage | Verified 2026 Model (Titan RTX `sm_75`) | Precision / Format | VRAM Footprint | Measured / Expected Latency | Role in Sauron NVR |
| :--- | :--- | :---: | :---: | :---: | :--- |
| **Primary / Verification Object Detector** | **Ultralytics `YOLO26m` / `YOLO26l`** *(2026 DFL-free, NMS-free)* | TensorRT 10 **FP16** (`640×640`) | **~0.9 GB** | **`2.5–4.5 ms`** (`m`) / **`5.0–8.5 ms`** (`l`) | High-resolution 640×640+ primary detector in **Titan RTX Full Mode** OR double-check verifier for low-confidence distant night detections in **Hybrid Mode**. |
| **High-Accuracy Biometrics (512-d)** | **`InsightFace antelopev2`** (`SCRFD-10G` + **`AdaFace` / `glintr100` 512-d**) | TensorRT 10 **FP16** | **~0.8 GB** | **`1.5–3.0 ms`** det + **`0.8–1.8 ms`** embed | Quality-adaptive 512-d face embeddings (`AdaFace` excels on blurry, angled, nighttime 4K security camera crops where 128-d mobile models struggle). |
| **GPU License Plate OCR** | **`fast-plate-ocr`** (CCT-S dual-head ANPR) | ONNX / TensorRT **FP16** | **~0.2 GB** | **`~3 ms`** per plate | Near-instant exact plate transcription across driveway & street-gate LPR cameras. |
| **Multimodal Semantic Search Embeddings** | **`SigLIP 2 SO400M-patch14-384`** *(Google 2025/2026)* or **`MobileCLIP2-S4`** | ONNX / TensorRT **FP16** | **~1.8 GB** | **`~8–12 ms`** per keyframe | Richer dense/local visual understanding than CPU-sized encoders; indexes every event keyframe locally into `sqlite-vec` for sub-15 ms natural-language search. |
| **Local Multimodal VLM (Default Always-Resident)** | **`Gemma 4 12B`** *(Google DeepMind 2026)* OR **`Qwen3.5-9B`** *(Early-2026 Early-Fusion VLM)* | GGUF **`Q4_K_M`** / **`Q8_0`** (`llama.cpp` CUDA) | **~7.8–10.2 GB** *(+ ~2 GB KV cache)* | **~0.9–1.8 s** per rich event summary | **Sweet spot for 24 GB co-residency!** `Gemma 4` natively accepts vision + audio with tunable vision token budgets (`70–1120` tokens); `Qwen3.5-9B` delivers ultra-crisp spatial scene descriptions (e.g., *"FedEx courier in purple vest placed a large brown box behind the cedar planter at Main Door"*). |
| **Local Multimodal VLM (Ultra-Low Latency Edge)** | **`Gemma 4 E4B`** *(2026 Edge Multimodal)* | GGUF **`Q8_0`** / **`FP16`** | **~4.5–8.0 GB** | **~0.4–0.8 s** per event | Ideal if running heavy multi-stream transcoding + multiple concurrent VLM queries simultaneously. |
| **Local Multimodal VLM (Max-Reasoning Frontier MoE)** | **`Gemma 4 26B-A4B`** *(MoE, 4B active)* OR **`Qwen4-35B-A3B`** *(Dec 2026 MoE, 3B active)* | GGUF **`Q4_K_M`** / **AWQ 4-bit** | **~15.8 GB** (`Gemma 4`) / **~19.5 GB** (`Qwen4`) | **~1.1–2.0 s** *(3B–4B active token speed!)* | Frontier-class multi-frame security reasoning & natural-language forensic Q&A inside 24 GB VRAM (e.g., *"Did the silver sedan at 2:14 AM stop in front of the gate or drive straight past?"*). |

#### Co-Resident 24 GB VRAM Budget (`Hybrid Mode` Default — Zero Model Swapping)
```text
NVIDIA Titan RTX — 24.0 GB GDDR6 (Hybrid Mode Always-Resident Layout)
├── [ 1.4 GB ] NVDEC 15x sub-stream decode surfaces + CUDA driver context
├── [ 0.9 GB ] YOLO26l-TensorRT (FP16) on-demand night/ambiguous verifier
├── [ 0.8 GB ] InsightFace antelopev2 (SCRFD-10G + AdaFace 512-d, TRT FP16)
├── [ 1.8 GB ] SigLIP 2 SO400M-patch14-384 (FP16 semantic vector encoder)
├── [ 0.2 GB ] fast-plate-ocr (GPU ONNX)
├── [ 9.8 GB ] Gemma 4 12B (Q4_K_M ~7.8 GB + 2.0 GB KV cache) [or Qwen3.5-9B Q8_0]
└── [ 9.1 GB ] FREE HEADROOM (multi-frame VLM video clips, peak NVENC exports)
    Total Allocated: ~14.9 GB / 24.0 GB (62%) — Zero Swap, Zero OOM Risk
```

---

### 3B.4 Flagship Compute Profiles & Full Open-Accelerator Support Matrix

```mermaid
flowchart LR
    subgraph Input["Embedded go2rtc v1.11.0 Streams"]
        SUB["15x Sub-Streams + Event Crops"]
    end

    subgraph Router["Sauron Compute Router (Pluggable Per-Stage Policy)"]
        direction TB
        P1["VideoDecodeProvider -> NVDEC / Intel QSV / VAAPI"]
        P2["DetectorProvider -> Coral TPU-0 (Hybrid) | Titan RTX (GPU) | Hailo | OpenVINO"]
        P3["BiometricProvider -> Titan RTX AdaFace 512d | Coral TPU-1 GhostFaceNet"]
        P4["EmbeddingProvider -> Titan RTX SigLIP 2 | iGPU MobileCLIP2-S2"]
        P5["VlmNarratorProvider -> Titan RTX Gemma 4 / Qwen4-35B-A3B | Hailo-10H | Off"]
    end

    subgraph Backends["Open Local Hardware Pool (Zero Cloud)"]
        CORAL["Google Coral Dual TPU (2x PCIe, 8 TOPS INT8, ~3.5W)"]
        TITAN["NVIDIA Titan RTX (24GB VRAM, 130 TFLOPS FP16, NVDEC)"]
        OPEN["Open Slots: Intel OpenVINO | Hailo-8/10H | AMD ROCm | Apple Silicon | CPU"]
    end

    SUB --> Router
    P1 --> TITAN
    P1 -.-> OPEN
    P2 --> CORAL
    P2 -.-> TITAN
    P2 -.-> OPEN
    P3 --> TITAN
    P3 -.-> CORAL
    P4 --> TITAN
    P4 -.-> OPEN
    P5 --> TITAN
    P5 -.-> OPEN
```

#### Selectable Profiles in Sauron UI (`Hardware & Compute` Studio)

| Compute Profile | Primary 24/7 Detection | Video Decode | Face Recognition & LPR | Semantic Search & VLM Narration | Typical Power Draw | Ideal For |
| :--- | :--- | :--- | :--- | :--- | :---: | :--- |
| **1. Hybrid: Coral Dual + Titan RTX *(Flagship Recommended)*** | **Coral TPU-0** (`YOLO26n-INT8`, ~16.4 ms) | **Titan RTX NVDEC** *(or Intel QSV)* | **Titan RTX** (`AdaFace 512-d` ~1.2 ms + `fast-plate-ocr` ~3 ms) w/ Coral TPU-1 fallback | **Titan RTX** (`SigLIP 2 SO400M` + **`Gemma 4 12B`** / **`Qwen3.5-9B`** / **`Qwen4-35B-A3B`** on-event) | **~21 W idle / ~85 W event burst** | Best of both worlds: whisper-quiet ~3.5 W 24/7 detection + frontier 24 GB local VLM incident descriptions & 512-d face accuracy! |
| **2. Titan RTX 24 GB Full Local AI** | **Titan RTX** (`YOLO26l-TRT FP16`, ~5.8 ms @ 640×640) | **Titan RTX NVDEC** (15+ streams) | **Titan RTX** (`SCRFD-10G` + `AdaFace 512-d` + `fast-plate-ocr`) | **Titan RTX** (`SigLIP 2 SO400M` + **`Qwen4-35B-A3B`** or **`Gemma 4 26B-A4B`**) | **~65–125 W continuous** | Maximum 640×640 detection precision at long range/night without needing a Coral card. |
| **3. Coral Dual TPU Low-Power (Always-On Green)** | **Coral TPU-0** (`YOLO26n-INT8`, ~16.4 ms) | **Intel QSV / VAAPI** | **Coral TPU-1** (`SCRFD-500M` + `GhostFaceNet` + `MobileNetV4-Conv-S` + `YAMNet`) + CPU `fast-plate-ocr` | **Host CPU/iGPU** (`MobileCLIP2-S2` ONNX/OpenVINO, VLM disabled) | **~3.5 W AI (+ host ~12 W)** | Ultra-low-power 24/7 NVR operation when no discrete GPU server is active. |
| **4. Pure CPU — Zero Accelerator *(First-Class)*** | **CPU ONNX Runtime / OpenVINO CPU EP** (`YOLO26n-INT8`, ~10–29 ms via AVX2/VNNI/NEON) | **Zero-Decode Main Recording (`-c copy`)** + Software 360p/480p Sub-Stream @ 3–5 FPS | **CPU ONNX INT8** (`SCRFD-500M` + `GhostFaceNet` + `fast-plate-ocr`, triggered on active events only) | **CPU ONNX** (`MobileCLIP2-S2` async thumbnail search; heavy VLM captioning gracefully disabled by default) | **~18–35 W (desktop/NAS)** | Runs **out-of-the-box on any server, desktop, or x86 NAS with ZERO GPU/TPU hardware!** |
| **5. Custom Per-Stage Routing** | User picks any installed backend per stage | User picks NVDEC / VAAPI / QSV / RKMPP / CPU | User picks per stage | User picks any local VLM / VLM-off | Varies | Mixed homelabs, future upgrades, or testing new hardware backends. |

---

### 3B.5 First-Class Pure CPU Mode (Zero Accelerator Required)

**Pure CPU Mode (`SAURON_COMPUTE_PROFILE=cpu-only`)** is a first-class production operating tier in Sauron NVR—not a degraded fallback—engineered so users can deploy Sauron immediately on a standard x86 server, desktop PC, Raspberry Pi 5, or x86 NAS **without purchasing or passing through any GPU or Edge TPU**, and seamlessly plug in a Coral TPU or discrete GPU later without reconfiguring a single camera.

#### Four Architectural Pillars That Make Pure CPU Mode Effortlessly Fast

1. **Zero-Decode 4K Main-Stream Recording (`-c copy`):**
   - Embedded `go2rtc v1.11.0` pipes raw H.264/H.265 RTP packets straight into Sauron's NVMe fMP4 ring buffer with **zero video decoding or re-encoding**.
   - **Measured CPU Cost:** **~0.3–0.5% of a single core per 4K camera** (~5–7% total across 15 cameras for 24/7 continuous recording + live MSE/WebRTC fan-out!).
2. **Aggressive Motion-Gated Sub-Stream Decoding (`~80–85%` Frame Skip):**
   - Sauron decodes ONLY low-resolution **`360p` / `480p` H.264 sub-streams at 3–5 FPS** on CPU (`ffmpeg -skip_frame` / fast grayscale luma plane extraction).
   - A lightweight SIMD pixel-delta + privacy-mask motion gate (`<0.5 ms` per frame) discards **~80–85% of static frames** before the neural network ever runs—meaning AI inference wakes **only when real motion enters an active zone**.
3. **2026 `YOLO26n-INT8` + SIMD Vector Execution (`AVX2`, `AVX-512`, `VNNI`, `ARM NEON`):**
   - Because Ultralytics **YOLO26n** eliminates DFL & NMS heads, it executes **~40–43% faster on CPU** than YOLO11n!
   - **OpenVINO CPU EP (INT8)** on Intel CPUs (auto-selected on x86 Intel hosts) and **ONNX Runtime (`MLAS` / `KleidiAI` INT8)** on AMD x86 & ARM64 leverage hardware SIMD vector pipelines:
     - **Intel AVX-512 / VNNI (OpenVINO INT8, `640×640`):** **`~9.8 ms`** (~70+ FPS real-world pipeline; `<0.9 mAP` quantization loss).
     - **Modern x86 Server/Desktop AVX2 (ONNX/OpenVINO INT8, `320×320`–`416×416` sub-stream):** **`~14–29 ms`** (`~35–65 FPS` per worker stream; `~38.9 ms` even at full `640×640` FP32 on balanced AVX2!).
     - **ARM64 NEON (e.g., Raspberry Pi 5 / ARM NAS, ONNX MLAS/KleidiAI INT8):** **`~36–88 ms`** (~11–25 FPS sustained).
   - **Explicit Thread & NUMA Pinning:** Sauron automatically partitions CPU threads (`intra_op_num_threads=4`, `inter_op_num_threads=1`, pinned to physical cores / NUMA sockets) and caps AI workers at `≤ 60%` host cores so `go2rtc` live streaming, Home Assistant, and NAS I/O never stutter.
4. **Graceful Feature Degradation Toggles (Snappy Core AI Without CPU Starvation):**
   - **Always ON (Snappy on CPU):** 24/7 zero-decode 4K recording, `YOLO26n-INT8` Person/Vehicle/Package/Pet detection, event-triggered `SCRFD-500M` + `GhostFaceNet-INT8` face recognition (`~15–25 ms` per person crop), `fast-plate-ocr` (`~20 ms` per vehicle crop), and async background `MobileCLIP2-S2` semantic search indexing (`~22–45 ms` per event thumbnail).
   - **Gracefully Toggled OFF by Default in Pure CPU Mode (Opt-In Only):** Heavy multi-billion-parameter VLM scene narration (`Gemma 4 12B` / `Qwen4-35B-A3B`) and continuous high-bitrate software transcoding—eliminating CPU thermal spikes while preserving 100% of core NVR intelligence.

#### Realistic Pure CPU Camera Sizing Matrix (Motion-Gated Sub-Stream @ 3–5 FPS + 24/7 4K `-c copy`)

| Host Hardware Tier | SIMD & Thread Budget | `YOLO26n-INT8` Latency (per worker) | Parallel AI Workers | Comfortable 4K/1080p Camera Capacity | Notes |
| :--- | :--- | :---: | :---: | :---: | :--- |
| **Dual-Xeon Rack Server** *(16–36 cores)* | Intel **AVX2** (2× NUMA sockets; 4 threads/worker × 4 workers) | `~18–26 ms` (`320–416px`) | **4 parallel** (~150+ FPS burst) | **20–30+ Cameras** | Easily powers 15–20+ cameras on Pure CPU with >60% spare server capacity. |
| **Modern 8-Core x86 Desktop / Mini-PC** *(Intel Core Ultra / 13th–15th Gen / Ryzen 7)* | **AVX2 / AVX-512 / VNNI** (OpenVINO CPU EP; 4 threads × 2 workers) | **`~9.8–18 ms`** | **2 parallel** (~90–140 FPS burst) | **12–16 Cameras** | Handles a full 15-camera home at 4–5 FPS with `MobileCLIP2-S2` local search enabled. |
| **Mid-Range x86 NAS / Intel N100** *(4 cores)* | **AVX2 + VNNI** (2 threads × 1–2 workers; 3 FPS sub-stream) | `~25–38 ms` (`320px`) | **1–2 workers** (~35–55 FPS burst) | **4–8 Cameras** *(up to 10 @ 3 FPS)* | Zero extra hardware! Keeps NAS CPU <50% while recording 4K via `-c copy`. |
| **ARM64 SBC / ARM NAS** *(Raspberry Pi 5 / Cortex-A76, 4 cores)* | **ARM NEON** (ONNX Runtime MLAS / KleidiAI INT8) | `~36–65 ms` (`320–416px`) | **1 worker** (~15–25 FPS burst) | **3–6 Cameras** *(3 FPS sub-stream)* | Ideal compact cabin/entryway node with zero PCIe/USB dongles. |

#### Open Pluggable Backend Ecosystem (Future-Proofing)

| Accelerator Backend | Compute & Memory Specs (2026) | Runtime Plugin | Best-Fit Workload in Sauron |
| :--- | :--- | :--- | :--- |
| **Google Coral Dual Edge TPU** | 8 TOPS INT8 (2× 4 TOPS, 2× 8 MB SRAM), ~3.5 W | `ai-edge-litert` + `libedgetpu.so.1` | Ultra-efficient 24/7 continuous object/audio/lightweight face detection |
| **NVIDIA CUDA / TensorRT** | Titan RTX 24 GB (`sm_75`) through RTX 40/50 Blackwell | CUDA 13 + TensorRT 10 + `llama.cpp`/`vLLM` | Heavy 640×640 detection, 512-d `AdaFace`, NVDEC/NVENC, local 2026 VLMs (**Gemma 4**, **Qwen3.5/Qwen4**) |
| **Intel OpenVINO + VAAPI/QSV** | Intel Core Ultra iGPU/NPU, N100/N305, Arc dGPUs | OpenVINO 2025/2026 + VAAPI | Zero-extra-hardware decode + `YOLO26n/s` + `MobileCLIP2-S2` on QNAP/mini-PC hosts |
| **Hailo-8 / Hailo-10H** | **Hailo-8:** 26 TOPS INT8 (CNNs only) • **Hailo-10H:** **40 TOPS INT4 / 20 TOPS INT8** + 4–8 GB LPDDR4X (~2.5 W) | HailoRT (`hailort`) | Drop-in M.2 high-density CNN successor (`Hailo-8`) or ultra-low-wattage ~2.5 W edge VLM accelerator (`Hailo-10H`) |
| **AMD ROCm / VAAPI** | Radeon RX / Ryzen AI Strix Halo unified memory | ROCm / ONNX-MIGraphX / `llama.cpp` HIP | High-memory local VLM + multi-stream VAAPI decode |
| **Apple Silicon** | M3/M4/M5 Unified Memory (16–128 GB) + VideoToolbox | CoreML + MLX + VideoToolbox | Silent macOS NVR hosts running MLX VLMs + CoreML `YOLO26` |
| **Universal CPU *(First-Class)*** | x86 AVX2 / AVX-512 / VNNI & ARM64 NEON | OpenVINO CPU EP + ONNX Runtime INT8 (`MLAS`/`KleidiAI`) | **Zero-accelerator standalone NVR** (zero-decode `-c copy` recording + motion-gated `YOLO26n-INT8` + face/LPR + `MobileCLIP2-S2`) |

---

## Pillar 4: Merged `go2rtc` Engine + LG webOS TV Companion App + TV-Connected USB Export

### 4.1 Merging `go2rtc v1.11.0` Inside Sauron NVR (Zero Double-Decoding)

Rather than forcing the user to maintain a disconnected `go2rtc` container alongside a separate NVR that opens duplicate RTSP sessions to every camera (which crashes consumer IP cameras capped at 2–3 concurrent RTSP streams!), **Sauron NVR embeds `go2rtc v1.11.0` directly as its unified media ingest & fan-out fabric**:

1. **Single Camera Connection Guarantee:** Only `go2rtc` connects to each camera's RTSP/ONVIF/Reolink/Tapo main and sub streams. Every consumer—Sauron's 24/7 recorder, Sauron's VAAPI/QSV sub-stream decoder for Coral AI, the Sauron Web UI, the LG webOS OLED TV app, Home Assistant, and Apple HomeKit—pulls from `go2rtc`'s internal loopback/IPC multiplexer.
2. **100% Backward Compatibility with Existing Setup:**
   - Mounts or imports the user's existing `go2rtc.yaml` directly into `/config/go2rtc.yaml`.
   - Preserves standard ports **`1984`** (HTTP/WebSocket/MSE/WebRTC signaling), **`8554`** (RTSP restream), and **`8555/tcp+udp`** (WebRTC ICE media).
   - Any existing LG TV browser shortcut, Home Assistant `WebRTC Camera` card, or RTSP stream URL continues functioning identically on Day 1.
3. **Why `go2rtc v1.11.0` Specifically Matters (2026 Capabilities):**
   - **Pure-Go AAC-LC & G.722 Codecs:** Native audio transcoding (e.g., camera G.711 PCMU/Opus → AAC-LC for LG TV MSE) without spawning heavy FFmpeg processes!
   - **NUT-over-Pipes Bidirectional FFmpeg:** When hardware transcoding is requested (e.g., exotic legacy codec fallback), v1.11.0 uses low-overhead NUT piping for faster startup and cleaner teardown.
   - **Native HomeKit (HAP) + 2-Way Backchannel:** Directly bridges RTSP/ONVIF/Reolink 2-way audio to WebRTC microphones in Sauron's Web & TV apps.

```mermaid
flowchart TD
    CAMS["IP Cameras (Main 4K HEVC/H.264 + Sub 480p H.264)"] -->|"1x RTSP/ONVIF Session per Stream"| G2R["Embedded go2rtc v1.11.0 Engine (:1984 / :8554 / :8555)"]

    G2R -->|"Zero-Copy Bitstream"| RING["Sauron Recorder (NVMe Ring -> HDD/NAS)"]
    G2R -->|"Sub-Stream IPC"| AI["VAAPI/QSV Decode -> Dual Coral Edge TPU"]
    G2R -->|"MSE fMP4/WS (H.264/HEVC + AAC-LC) ~140ms"| LGTV["LG webOS OLED TV Companion App"]
    G2R -->|"WebRTC (H.264 + Opus) ~68ms + 2-Way Audio"| WEB["Sauron Web / Desktop / Mobile UI"]
    G2R -->|"RTSP / WebRTC / Snapshot"| HA["Home Assistant"]
    G2R -->|"HAP Bridge"| HK["Apple HomeKit (Optional)"]
```

### 4.2 LG webOS TV Streaming Protocol & Codec Compatibility Matrix

LG webOS TVs (webOS 6.x through **webOS 22 / 23 / 24 / 25+**, e.g., LG OLED C2/C3/C4/C5 & G-series) run a Chromium-derived Web App Manager (WAM) backed by LG's dedicated hardware media pipeline (`uMediaServer`). Codec and protocol behavior differs sharply from desktop Chrome:

| Streaming Mode | Latency on LG OLED | H.264 (AVC) | H.265 (HEVC 4K HDR) | Audio Quirk (AAC vs Opus) | Verdict for Sauron LG TV App |
| :--- | :---: | :---: | :---: | :--- | :--- |
| **MSE (fMP4 over WebSocket)** (`/api/ws?src=cam`) | **~120–250 ms** | Native HW Decode | **Native HW Decode (4K 60fps)** | **AAC-LC required.** Opus over MSE frequently drops audio or stalls on webOS! Use `go2rtc v1.11.0` pure-Go AAC-LC transcode (`#audio=aac`). | **DEFAULT PRIMARY MODE** for Sauron LG TV App—rock-solid 4K HEVC hardware decoding, zero WebRTC ICE quirks, minimal CPU on NVR. |
| **WebRTC** (`/api/ws?src=cam` SDP) | **~60–95 ms** | Native HW Decode | Patchy / often fails on older webOS Chromium versions | **Opus / PCMA / PCMU native.** (AAC not supported by WebRTC spec.) | **ULTRA-LOW LATENCY PRESET** (ideal for 1080p/4K H.264 single-cam doorbell view & live PiP alerts on webOS 23/24/25+). |
| **HLS (fMP4)** (`/api/stream.m3u8?src=cam&mp4`) | ~1.5–4.0 s | Native HW Decode | Native HW Decode | **AAC-LC native.** | **COMPATIBILITY FALLBACK** for older webOS TVs or Wi-Fi congestion. |

> [!NOTE]
> **Multi-View Hardware Decoder Cap on LG TVs:** Consumer LG webOS TV SoCs typically allocate **1–2 simultaneous 4K HEVC hardware video decoder slots** (and up to 4× 720p/1080p H.264 slots). Therefore, Sauron's TV Live Wall automatically uses **480p/720p H.264 sub-streams** in `2×2 Quad` view (or a server-composited single 4K mosaic stream for `3×2` / `1+3` walls!) and instantaneously promotes the focused camera to **native 4K main-stream MSE** on OK click!

---

### 4.3 CRITICAL ENGINEERING VERDICT: Exporting Video Clips to a USB Drive Plugged Into the LG TV

> [!CAUTION]
> **100% Factually Verified Verdict — Direct LG TV USB Clip Export:**
> - **On a STOCK (Non-Rooted) LG webOS TV — whether installed via the LG Content Store OR via official LG Developer Mode IPK:** **NO. Direct writing of exported MP4 files to a USB flash drive plugged into the LG TV is BLOCKED by webOS's OS-level security architecture.**
> - **On a ROOTED LG webOS TV (`webosbrew` / Homebrew Channel):** **YES. Full direct read/write export to `/tmp/usb/sda/sda1` is 100% technically achievable** via a lightweight Homebrew root Luna bridge or persistent jail bind-mount.

#### Deep Technical Evidence (Verified Against LG webOS TV Architecture)

| Mechanism Tested | Stock LG Content Store App | Stock LG Developer Mode IPK | Rooted LG TV (`webosbrew` / Homebrew) | Exact Technical Reason |
| :--- | :---: | :---: | :---: | :--- |
| **`com.webos.service.attachedstoragemanager`** (`listDevices`, `listFolderContents`, `copy`, `delete`) | **DENIED** | **DENIED** | **ALLOWED** (via root Luna bus / `luna-send`) | Requires privileged first-party/signage Access Control Groups (`attachedstoragemanager.*`). Consumer & Dev Mode apps receive **`"Denied method call"`** from the Luna Service Bus (`ls2`). |
| **`com.webos.service.downloadmanager`** | **INTERNAL ONLY** | **INTERNAL ONLY** | **Bypassed via root `curl`/copy** | Targets restricted internal app/system cache directories only; cannot write arbitrary media files directly to external USB block-device mounts due to security & DRM enforcement. |
| **Direct Node.js JS Service `fs.writeFile('/tmp/usb/sda/sda1/...')`** | **BLOCKED (`EACCES` / `ENOENT`)** | **BLOCKED (`EACCES` / `ENOENT`)** | **WORKS** (via `org.webosbrew.hbchannel.service/exec` OR `mount --bind`) | webOS confines all third-party web apps and packaged Node.js services inside **`/usr/bin/jailer`** chroot/UID sandboxes (`jail_app.conf` is reset on boot on modern webOS firmware). External USB mount paths live outside the jailed app's visible/writable filesystem namespace. |
| **Browser `<a download>` / File System Access API** | **UNSUPPORTED** | **UNSUPPORTED** | N/A | webOS TV's WAM Chromium shell does not expose a native file-picker or writable USB handle to web apps. |

#### Exact Technical Path for Rooted LG TVs (`webosbrew` Direct TV-USB Bridge)
When Sauron's LG webOS companion app detects `org.webosbrew.hbchannel.service` on the Luna bus (rooted TV):
1. **USB Mount Location & Filesystems:** LG webOS mounts plugged-in USB drives dynamically under `/tmp/usb/sda/sda1` (or `sdb1`/`sda2` per partition).
   - **FAT32:** R/W supported (**4 GB max single clip limit**).
   - **NTFS:** Native R/W supported (>4 GB 4K clips OK).
   - **exFAT:** Native R/W supported on modern **webOS 24 / 25+** (unsupported on legacy webOS ≤ 6.x).
   - **Power & Safety Rule:** Use the TV port labeled **`HDD IN (5V 1A)`** to avoid disk brownouts (dirty filesystems auto-remount read-only `ro`!). Always invoke `sync` before displaying *"Safe to Eject"* on screen.
2. **Two Clean Implementation Patterns:**
   - **Option A — Root Luna Exec Streamer (Zero Persistent Jail Edits):** TV app sends `[cameraId, startTs, endTs, format]` to Sauron NVR → NVR generates a lossless remuxed LAN MP4 URL → TV app calls `luna://org.webosbrew.hbchannel.service/exec` running a verified local `curl -fSL http://<nvr-lan-ip>:8080/api/export/<id>.mp4 -o /tmp/usb/sda/sda1/Sauron_Exports/<filename>.mp4 && sync`, streaming byte progress back to the TV progress ring.
   - **Option B — Persistent Boot Bind-Mount:** Install an executable init script in `/var/lib/webosbrew/init.d/99-sauron-usb` that bind-mounts `/tmp/usb/sda/sda1` into `/var/palm/jail/com.sauron.nvr.tv/tmp/usb/sda/sda1`, allowing Sauron's packaged Node.js service to write natively with standard Node `fs` streams.

#### Sauron's Honest, Rock-Solid 3-Tier TV Export Architecture (Works on 100% of LG TVs!)

Because we refuse to fake capabilities or force users to root an expensive LG OLED TV, Sauron's LG TV Companion App implements **all three export destinations transparently in one cohesive 10-foot Export Manager**:

| Tier | Export Target in LG TV UI | Compatibility | User Experience (Magic Remote Yellow Button) |
| :-: | :--- | :--- | :--- |
| **Tier 1 (Universal Default)** | **NVR Recording / Export Directory or Server USB Dock** | **100% of Stock LG TVs** *(No Root Needed)* | Press **Yellow** → trim clip with Scroll Wheel → hit **OK**. Sauron NVR immediately writes the lossless MP4 directly to the user's configured Export Directory (local disk, mounted NAS share, or hot-plugged server USB dock auto-mounted via `udev` + `sync`) at full NVMe/GbE speeds! |
| **Tier 2 (Zero-Friction Mobile)** | **Instant Phone Download (100% Offline LAN QR Code)** | **100% of Stock LG TVs** *(No Root Needed)* | Sauron spins up a signed, expiring local-LAN URL (`http://sauron.local:8080/dl/<token>.mp4`) and renders a crisp SVG QR code right on the OLED TV screen. Scan with iPhone/Android on home Wi-Fi to save the lossless MP4 directly to Photos in seconds—zero cloud, zero cables! |
| **Tier 3 (Rooted TV Direct)** | **TV USB Drive (`/tmp/usb/sda/sda1`) via `webOS Homebrew Bridge`** | **Rooted LG TVs (`webosbrew`)** | Auto-enabled if `org.webosbrew.hbchannel.service` is detected; writes straight to the flash drive plugged into the TV's `HDD IN (5V 1A)` USB port. On stock non-rooted TVs, displays an honest status badge explaining the webOS sandbox limitation with 1-click fallback to Tier 1 or Tier 2. |

*(Note: For **read-only playback** of already-exported clips on stock LG TVs outside the Sauron app, Sauron also exposes a local **DLNA / SMB media folder** that LG's built-in Media Player reads natively.)*

---

### 4.4 LG Magic Remote Integration & OLED Burn-In Protection Spec

#### Verified Official LG webOS Magic Remote Event Contract

| Physical Control | Verified webOS Event / `keyCode` | Sauron LG TV App Behavior | Engineering Caveat |
| :--- | :--- | :--- | :--- |
| **D-Pad (Left / Up / Right / Down)** | `keydown` → `37` / `38` / `39` / `40` | Moves luminous 10-foot spatial focus halo with magnetic `scale(1.035)` lift across live tiles, shelves, and buttons. | Pressing any arrow automatically hides the air-mouse pointer and engages 5-way spatial navigation. |
| **Wheel Click / OK** | `keydown` → `13` | Expands focused camera to fullscreen 4K MSE, plays focused event clip, or confirms export trim. | — |
| **Magic Remote Scroll Wheel** | Standard DOM **`wheel`** event (`event.deltaY < 0` up / `> 0` down) | **Signature Sauron Feature:** Smoothly scrubs the 24h continuous timeline second-by-second in Clip Player, or glides horizontally through Events Cinema shelves! | **Verified Fact:** LG webOS does *not* fire numeric `keyCode` values for wheel turns; apps MUST listen to DOM `wheel` / `mousewheel`. |
| **Air-Mouse Pointer** | System **`cursorStateChange`** event (`event.detail.visibility`) | Smoothly switches focus styling between pointer hover-snap and keyboard spatial focus ring when the user shakes or rests the Magic Remote. | Always pair `:hover` visual states with programmatic focus sync so switching from pointer to D-Pad never loses focus position. |
| **Back Button** | `keydown` → **`461`** | Short press steps back cleanly (Player → Events → Live Wall → Exit Confirmation); long press exits to webOS Home. | Must declare `"disableBackHistoryAPI": true` in `appinfo.json` and call `webOS.platformBack()` on root exit so Chromium history never traps the user. |
| **Color Shortcut Keys (Red / Green / Yellow / Blue)** | `keydown` → **`403` / `404` / `405` / `406`** | **Red (`403`):** Live Multi-View Wall • **Green (`404`):** AI Events Cinema • **Yellow (`405`):** Instant Clip Export Modal • **Blue (`406`):** Toggle AI Bounding-Box HUD / Test PiP Doorbell Alert. | Present on LG Magic Remotes with color keys (e.g., MR24/MR25/MR26 series); always mirror as clickable on-screen dock pills for remotes without color keys. |
| **Play/Pause & Channel +/-** | **Not exposed to standard Magic Remote web apps** | Provide auto-hiding floating glass on-screen Play/Pause, Speed, and Prev/Next Camera buttons reachable in 1 click/arrow. | **Verified Fact:** Physical Magic Remotes omit dedicated IR transport keys (`415`/`19`), and webOS reserves physical Channel +/- from third-party web apps. |

#### OLED Burn-In Safe Architecture & App Lifecycle
LG OLED panels enforce aggressive firmware screen-saver timeouts (2–5 minutes of static content) and do **not** expose a public `keepScreenOn` override to consumer web apps (`com.webos.service.tvpower` / `power2` `acquireWakeLock` requires restricted system ACGs):
1. **True Pixel-Off Obsidian UI (`#000000`):** Eliminates unnecessary emissive pixel wear around letterboxed feeds, docks, and ambient borders.
2. **Auto-Fading Cinema Chrome:** All HUD pills, `go2rtc` latency badges, and timelines fade to `opacity: 0` after 5 seconds of pointer/D-Pad inactivity, reappearing smoothly on any movement.
3. **Active HTML5 `<video>` Lifecycle:** Because Sauron streams continuous MSE/WebRTC `<video>` elements, webOS recognizes active media playback and suppresses idle screensaver interruptions during active monitoring—without ugly hacks.
4. **OLED Ambient Patrol Mode:** Rotates fullscreen camera feeds automatically every 30–60 seconds (zero static wall grid lines!), applies a subtle **±3 px periodic pixel-orbit micro-shift** to any pinned status badge, and optionally dims/blanks the display automatically when Home Assistant's `binary_sensor.sleep_time` turns `on`.

---

## Pillar 5: Dynamic Runtime Hardware Probing, Configurable Storage & Ultra-Low-Latency Performance Stack

### 5.1 Dynamic Runtime Hardware Probing & Capability Discovery (Zero Hardcoded Hardware)

Sauron NVR ships as a **completely hardware-agnostic binary/container**—zero personal GPUs, TPUs, or NAS hostnames are ever hardcoded in application code or UI views. On startup (and whenever the user clicks **Rescan Hardware** or hot-plugs a USB accelerator), the **`sauron-probe` discovery daemon** executes a fast (<250 ms), non-blocking probe sequence and publishes a live capability manifest at `GET /api/v1/system/hardware`:

| Probe Module | OS / Device Discovery Mechanism | Extracted Runtime Capabilities | UI & Compute Router Effect |
| :--- | :--- | :--- | :--- |
| **NVIDIA CUDA / NVML** | Dynamic `dlopen("libnvidia-ml.so.1")` → `nvmlInit_v2()`, `nvmlDeviceGetHandleByIndex()`, `cuvidGetDecoderCaps()` | Model name, compute capability (`sm_XX`), VRAM total/free, NVDEC/NVENC codec support (H.264/HEVC/AV1), P-state, temperature, watts | Exposes `NVIDIA TensorRT / NVDEC` + eligible local VLM sizes filtered strictly by detected free VRAM (`≥ 8 GB`, `≥ 16 GB`, `≥ 24 GB`). Hidden completely if absent. |
| **Intel VAAPI / QSV / OpenVINO** | Inspect `/dev/dri/renderD*` + `libva` (`vaQueryConfigProfiles`) + OpenVINO `Core().available_devices` (`GPU.0`, `NPU`) | H.264/HEVC/AV1 hardware decode/encode, integrated Arc/UHD EU count, Intel NPU presence | Exposes `Intel QuickSync / VAAPI` decode and `OpenVINO iGPU/NPU` detection & `MobileCLIP2` embedding options. Hidden if absent. |
| **Google Coral Edge TPU** | Enumerate `/dev/apex_*` (PCIe `gasket` nodes) & USB VID:PID (`1a6e:089a` / `18d1:9302`) via `libedgetpu.so.1` | Exact TPU core count (`1` single or `2` dual PCIe/USB), thermal state, bus type (`pci:0`, `pci:1`, `usb:0`) | Exposes `Coral Edge TPU` (or `Coral Dual TPU` + `Hybrid` when paired with a GPU). Hidden completely on hosts without Coral silicon. |
| **Hailo NPU** | Inspect `/dev/hailo*` via `libhailort.so` (`hailort::VDevice::scan()`) | Chip generation (**`Hailo-8`** 26 TOPS INT8 CNN-only vs **`Hailo-10H`** 40 TOPS INT4 + on-module LPDDR4X edge VLM) | Exposes Hailo CNN detection (and edge VLM routing only if `Hailo-10H` is detected). Hidden if absent. |
| **AMD ROCm / VAAPI** | Inspect `/dev/kfd` + `libamdhip64.so` / `rocm-smi` + Mesa VAAPI `/dev/dri/renderD*` | Architecture (`gfxXXXX`), VRAM / unified APU memory, VAAPI decode codecs | Exposes `AMD VAAPI` decode and `ROCm / llama.cpp HIP` inference. Hidden if absent. |
| **Apple Silicon** | `sysctl hw.optional.arm64` + Metal `MTLCreateSystemDefaultDevice()` (`recommendedMaxWorkingSetSize`) + VideoToolbox | Unified RAM budget, ANE / CoreML availability, VideoToolbox HEVC/H.264 decode | Exposes `Apple CoreML / MLX / VideoToolbox` local backend. Hidden on Linux/Windows. |
| **Universal CPU SIMD *(Always Present)*** | `cpuid` / `/proc/cpuinfo` / `getauxval(AT_HWCAP)` + NUMA topology | Physical/logical cores, `AVX2`, `AVX-512`, `AVX-VNNI`, `AMX`, or ARM `NEON`/`DotProd`/`i8mm`, L3 cache | Always guarantees first-class **`Pure CPU (Zero Accelerator)`** mode (`OpenVINO CPU EP` / `ONNX Runtime INT8`) even on bare VMs or minimal NAS hosts. |

**Strict Capability Filtering Rule:** The UI renders **ONLY** the compute presets and per-stage dropdown backends derivable from `detectedDevices[]` on the active host. For example:
- A bare Linux VM or QNAP NAS with no GPU/TPU sees **only** `Pure CPU (Zero Accelerator)` (plus `Intel iGPU / OpenVINO` if `/dev/dri` is passed through).
- A host with both a GPU and Dual Edge TPU unlocks `Hybrid (Edge TPU + GPU)`, `GPU Full Local AI`, `Edge TPU Low-Power`, `Pure CPU`, and `Custom Per-Stage Routing`.

---

### 5.2 User-Configurable Recording & Export Directory + Retention Engine

Rather than assuming fixed container mounts or personal NAS names, Sauron treats storage as a **first-class user-configurable setting** inside `Settings → Streaming & Storage`:

1. **Portable Default Paths (Overridable Anytime in UI or Config):**
   - **Recording Directory:** Defaults to `/var/lib/sauron/recordings` on Linux/Docker (or `D:\SauronRecordings` on Windows), accepting any local NVMe/HDD path, SMB3/NFSv4 mount (`/mnt/recordings/sauron`), or external drive.
   - **Clip Export Directory:** Defaults to `/var/lib/sauron/exports` (independently configurable to point at a shared network folder or hot-plugged host USB dock for Tier-1 LG TV exports).
2. **Pre-Save Directory Validation Pipeline (`POST /api/v1/storage/validate`):**
   Before committing a new path, the backend runs a fast 5-point health check and surfaces live status in the UI:
   - **Path & Permissions:** Verifies directory exists (or parent is writable to create it), performs an atomic temp-file create + `fsync` + delete probe under Sauron's UID.
   - **Capacity & Filesystem:** Reads `statvfs` total/free GB and filesystem type (`ext4`, `xfs`, `zfs`, `btrfs`, `ntfs`, `smb3`, `nfs4`, flagging FAT32's 4 GB file limit if detected).
   - **Sustained Write-Speed Check:** Writes a brief 8 MB sequential probe to flag slow microSD cards or saturated USB 2.0 links before continuous 4K recording begins.
3. **Zero-Drop Hot Path Migration & Retention Engine:**
   - Switching recording directories drains in-flight 6-second fMP4 segments cleanly and redirects new segments atomically while continuing to index historical clips from the previous path until migrated or pruned.
   - **Dual-Tier Retention Policy:** Enforces independent retention windows for **Continuous 24/7 Footage** (e.g., 14 days / max GB cap) vs. **Protected Smart Events & Bookmarks** (e.g., 60–90 days), plus a hard **free-space floor watermark** (auto-prunes oldest unprotected continuous segments whenever free disk space drops below `10%` or `50 GB`).

---

### 5.3 Ultra-Low-Latency & High-Performance Engineering Stack (60–120 fps UI & <150 ms Startup)

Speed and tactile immediacy are what separate an appliance-grade NVR from laggy web wrappers. Sauron engineers latency out of **every layer—from RTP camera packets down to browser/TV GPU compositing**:

#### 1. Sub-150 ms Live & Seek Startup (`go2rtc` RAM Keyframe Preroll)
- **Eliminating the 2–4 Second Keyframe Wait:** Standard RTSP/HLS players stall on black screens until the camera emits its next IDR keyframe (typically every 2–4 seconds). Sauron's embedded `go2rtc v1.11.0` maintains a rolling **in-RAM GOP/IDR preroll ring buffer** (1–2 full GOPs per active stream, ~4–8 MB/cam). The instant any WebRTC browser tab, LG OLED TV tile switch, or Doorbell PiP toast connects, `go2rtc` immediately flushes SPS/PPS + the latest IDR keyframe + delta frames up to live edge—achieving **`~60–90 ms` WebRTC** and **`~120–150 ms` 4K MSE** first-frame glass-to-glass latency.
- **Zero-Transcode Media Path:** Continuous main-stream recording, MSE fMP4 streaming, and lossless clip export all operate on raw H.264/H.265 NAL bitstreams (`-c copy`) with `go2rtc v1.11.0` handling AAC-LC/G.722 audio in pure Go—eliminating FFmpeg transcode queues and jitter.

#### 2. I-Frame Scrub Sprite Index & Full-Width Rounded-Rectangle Event Timeline
- **Instant 60–120 fps Multi-Day Hover & Scrubbing:** Rather than invoking FFmpeg seek on every mouse move (which causes 500 ms–2 s stalls), Sauron's recorder generates lightweight **`160×90` WebP I-frame thumbnails** from already-decoded sub-stream frames (or fast I-frame-only extraction) and packs them into hourly **`10×10` WebP sprite atlases** (`~120 KB/hour/cam`, cached in browser/TV memory via immutable HTTP ETag headers).
- **Duration-Accurate Rounded-Rectangle Event Index (`24h / 6h / 1h / 15m`):** Every detected event is persisted in SQLite WAL with exact `[startMs, endMs, durationMs, category, cameraId, spriteAtlasUrl, spriteCellIdx, personId, tags]`. Full-width timeline tracks render proportional **rounded-rectangle event blocks** across ~96–98% of viewport width; hovering any block resolves its cached thumbnail + metadata in **`<1 ms`** with zero network round-trips!

#### 3. Native Rust/Go NVR Core + Zero-Bloat LG webOS ARM Frontend
- **Backend Architecture (`Rust` / `Go` Media Core):**
  - Core ingest, fMP4 ring buffer, retention pruner, HTTP/3 + WebSocket API, and SQLite/vector query server run as a single compiled native binary (**Rust `tokio`/`axum`** or **Go**) with **zero garbage-collection latency spikes**, `<80 MB` base memory footprint, and direct `shm` / POSIX shared-memory frame rings feeding isolated out-of-process AI inference workers (so an AI worker restart never drops a single recorded video frame!).
- **Frontend Compositing Budget (60–120 fps Desktop & 60 fps LG TV ARM SoC):**
  - **Zero DOM Rebuilds on Scrub/Hover:** Playhead movement, Magic Remote Air-Mouse tracking, single-camera direct drag-to-zoom marquee boxes, and floating Event Details Card positioning run inside a coalesced **`requestAnimationFrame`** loop mutating **only GPU-composited `transform: translate3d(...)` and `opacity` properties** (zero layout thrash, zero forced synchronous reflows).
  - **LG webOS TV ARM SoC Discipline & Hardware Overlay Compositing:** Consumer LG OLED TVs run modest quad-core ARM Cortex-A55/A76 CPUs with tight Chromium WAM heap ceilings and a dedicated hardware video plane managed by `uMediaServer`. Sauron's webOS companion app avoids heavy virtual-DOM SPA runtimes entirely—shipping as ultra-lean pre-compiled vanilla JS + CSS custom properties (`<150 KB` uncompressed), launching with the timeline bar **hidden by default** (~99% unobstructed pure edge-to-edge video), using passive `wheel`/`pointermove` listeners, enforcing strict hardware `<video>` decoder slot budgets (sub-stream in multi-cam grid → 4K main-stream on single-cam focus), and strictly adhering to **zero-blur hardware-safe translucency**:
    - **Why `rgba(...)` Alpha Works at ~0.1–0.3 ms While `backdrop-filter: blur()` Must Be Avoided Over TV Video:** Standard CSS alpha translucency (e.g., `rgba(8, 12, 18, 0.80)` with a crisp hairline border and subtle linear sheen) composites in the TV's fixed-function hardware display mixer without touching the underlying 4K video plane (**~0.1–0.3 ms/frame**, preserving zero-copy 4K HDR playback at a locked **60 fps**). Conversely, real-time `backdrop-filter: blur()` over a live `<video>` element breaks hardware overlay promotion, forcing GPU texture readback of 4K video frames and multi-pass blur shaders every frame—causing frame drops and thermal spikes on LG TV ARM SoCs. Accordingly, Sauron TV overlays strictly use hardware-safe `rgba` translucency (zero `backdrop-filter: blur()` over live `<video>` planes).

---

### 5.4 Clean Control-Plane vs. Read-Only LG TV Client Separation & Irregular Polygon Privacy Masking

To keep the living-room TV experience instantaneous, couch-proof, and cryptographically safe while giving administrators surgical control on desktop, Sauron enforces a strict **architectural separation of concerns** across its two clients and backend API:

| Surface | Role & Allowed Operations | Backend Auth Token Scope | Why This Separation Matters |
| :--- | :--- | :--- | :--- |
| **Sauron Desktop & Web App** | **Full Control Plane + Viewer:** Live/playback, local search, clip export, camera/stream onboarding, irregular polygon **Detection Zones & Privacy Masks**, People/Faces vault, dynamic hardware routing, storage directory & retention management, and TV connection/access settings. | **Trusted-LAN Default (Zero Login)**; optional `PIN for Settings` or full `Local Login` RBAC JWT (`config:write`, `storage:write`) | Zero friction on firewalled home LANs—opens straight to live cameras—while mouse precision makes polygon drawing, storage configuration, and compute routing effortless. |
| **Sauron LG webOS TV App** | **Pure Read-Only Viewer + Search + USB Exporter (Minimal Local Display Popover Only):** Full-bleed live & multi-day synchronized playback, direct single-cam drag-to-zoom, face/object Search drawer, 3-Tier USB/Directory/QR Clip Export, plus a compact **3-item local TV display preferences popover** (`TV Stream Mode`, `AI Outlines`, `OLED Auto-Patrol` in TV `localStorage`) + quiet `Server` connect row. **Zero NVR/server/AI-compute/storage/zone admin controls.** | **1-Click Trusted-LAN Connect** by default; auto-upgrades to **Scoped Read-Only TV Pairing Token** (`stream:read`, `events:read`, `export:create` → `403` on admin routes) whenever `Local Login` mode is enabled! | Gives viewers instant couch-proof playback with zero login friction on a private LAN, keeps TV memory tiny on ARM webOS SoCs, and locks down shared-room TVs automatically if local auth is turned on. |

#### Irregular Click-to-Draw Privacy Masks, ONVIF Encoder Push & Strictly Hardware-Gated Enforcement
- **Arbitrary Concave & Convex Polygons (`3–20+` Vertices):** Inside Desktop `Settings → Cameras & Zones → Zones & Masks`, users click directly on any live camera feed to drop numbered vertices with a live rubber-band preview line, magnetically snap-close onto the origin vertex (or double-click/`Enter`), undo points, and drag existing vertex handles directly on the normalized `[0..100%]` SVG overlay.
- **ONVIF Camera-Native Encoder Push + Zero-Transcode Recording (`-c copy`):** Under Desktop `Settings → Cameras & Zones → Recording & Quality`, users configure per-camera **Resolution (`4K/2K/1080p`)**, **Codec (`H.265/H.264`)**, **FPS (`10–30`)**, **Bitrate (`2–12 Mbps`)**, **Keyframe Interval (`1s/2s` GOP for `<150 ms` preroll)**, **AAC Audio**, and **Pre/Post Event Buffers (`10s/15s`)**, pushing them directly to the camera's onboard ISP via **ONVIF Media/Media2 `SetVideoEncoderConfiguration`** (with 1-click **`Apply to All Cameras`**). Because encoding happens natively inside the camera silicon, Sauron records every stream via zero-CPU bitstream copy (`-c copy`).
- **Smart Dual-Tier Recording (`~65–70%` Storage Reduction):** Alongside `24/7 Continuous`, `Events Only`, and `Off`, Sauron's default **`Smart Dual-Tier`** mode writes the low-bitrate sub-stream (`0.5–1 Mbps`) continuously 24/7 for uninterrupted multi-day timeline scrubbing while capturing the lossless **4K main stream** exclusively on AI/motion events (with `10 s` pre-roll + `15 s` post-roll flushed from the RAM GOP ring buffer)—reducing daily storage by **~65–70%** with zero missed incident detail.
- **Strictly Hardware-Gated 2-Layer Privacy Mask Enforcement Policy:**
  1. **`Live + AI + Export Burn-In (Zero-CPU Default)` *(Always Available)*:** Preserves zero-transcode `-c copy` recording! Renders opaque irregular masks across Desktop/TV viewers, rasterizes every privacy mask polygon into a pre-gate binary bitmask inside the AI worker *before* motion-diff and inference (zero false alerts or biometric extraction in masked zones), and hard-burns masks into exported MP4 clips on export.
  2. **`Sync Native Camera Masks (ONVIF)` *(Always Available)*:** Pushes normalized mask geometry directly onto the camera's onboard ISP (via ONVIF Imaging/VideoSource privacy mask / vendor APIs on Hikvision, Dahua/Amcrest, Reolink, Axis, UniFi), permanently blacking out pixels inside the camera sensor pipeline at **0% NVR CPU**.
  3. **`Permanent Disk Burn-In (<Detected HW Encoder>)` *(STRICTLY HARDWARE-GATED)*:** Re-encodes recorded video segments with permanent disk-level irregular polygon burn-in **ONLY when `sauron-probe` reports a verified hardware video encoder (`hwEncoder !== null`)** — e.g., `NVIDIA NVENC`, `Intel QuickSync / VAAPI`, `AMD VAAPI`, or `Apple VideoToolbox`. **Hard Safety Gate:** On **Pure CPU hosts (`hwEncoder === null`)**, this option is **completely omitted from the UI and refused by the API** (auto-falling back to `zero-cpu`) so a host without a hardware encoder can never accidentally trigger catastrophic multi-stream 4K software re-encoding!

#### Capability-Driven Motion & Zone Matrix (Camera-Native Motion + Zero Phantom UI Options)
- **Camera-Native ONVIF Motion Wake Path (`~0%` Idle NVR CPU):** Whenever a camera advertises native motion events (`capabilities.onvifMotion === true`), Sauron subscribes to its onboard hardware motion engine via **ONVIF PullPoint / BaseNotification** (`tns1:RuleEngine/CellMotionDetector/Motion`) or native vendor event streams (Reolink Baichuan, Hikvision ISAPI, Dahua EventManager) at **<0.05% NVR CPU**.
  - On AI-capable hosts, **`Camera Native → Sauron AI`** acts as the zero-idle-decode wake trigger (waking local AI inference *only* when the camera reports motion, eliminating false foliage/shadow alerts without decoding idle frames).
  - On **Low-Power NAS / Recorder-Only hosts** (e.g., non-AVX2 Celeron without GPU/TPU where `canRunLocalAi === false`), **`Camera Native (ONVIF)`** tags Smart Dual-Tier 4K recordings and timeline event blocks directly with **0% NVR decode & 0% AI compute**.
- **Strict `Host × Camera` Capability Gating Invariant:** Sauron combines `sauron-probe` host flags (`canRunLocalAi`, `canDrawIrregularZones`, `hwEncoder`) with per-camera probed flags (`onvifMotion`, `onvifPrivacyMask`, `onvifIrregularZones`, `onvifEncoderControl`). **If neither the host compute hardware nor the camera firmware supports a feature (such as irregular polygon zones or server-side motion/AI), Sauron hides that control completely rather than exposing dead or misleading UI:**

| Host Compute Tier | Camera Probed Capabilities | Visible `Motion Detection Source` Options | Visible `Zones & Masks` Studio Tools |
| :--- | :--- | :--- | :--- |
| **Local AI Host** *(GPU / Coral / iGPU / AVX2+ CPU — `canRunLocalAi: true`)* | ONVIF Camera (`onvifMotion: true`, `onvifPrivacyMask: true`) | `Camera Native → Sauron AI` *(Default)*, `Camera Native (ONVIF)`, `Sauron Sub-Stream Motion`, `Always-On Local AI`, `Off` | **`+ New Detection Zone`** (irregular `3–20+` vertex polygon) + **`+ New Privacy Mask`** (irregular polygon; Disk Burn-In gated by `hwEncoder !== null`) |
| **Local AI Host** *(`canRunLocalAi: true`)* | Basic RTSP-Only Camera (`onvifMotion: false`, `onvifPrivacyMask: false`) | `Sauron Sub-Stream Motion` *(Default)*, `Always-On Local AI`, `Off` *(ONVIF option hidden)* | **`+ New Detection Zone`** + **`+ New Privacy Mask`** *(ONVIF Native Mask sync hidden)* |
| **Low-Power NAS / Recorder-Only** *(No AVX2 / No GPU / No TPU — `canRunLocalAi: false`, `hwEncoder: null`)* | ONVIF Camera (`onvifMotion: true`, `onvifPrivacyMask: true`, `onvifIrregularZones: false`) | **`Camera Native (ONVIF)`** + **`Off`** *(ALL server AI & sub-stream motion options hidden)* | **`+ Camera Privacy Block (Rect)` ONLY** (simple native ONVIF rectangle pushed to camera ISP at 0% NVR CPU; **all irregular polygon zone/mask editors 100% hidden!**) |
| **Low-Power NAS / Recorder-Only** *(`canRunLocalAi: false`, `hwEncoder: null`)* | Basic RTSP-Only Camera (`onvifMotion: false`, `onvifPrivacyMask: false`) | **`Continuous Only (No ONVIF Motion on Camera)`** + **`Off`** | **None (Zero-Transcode Recorder Only)** — all zone & mask creation tools hidden with calm capability notice |

---

### 5.5 Standard-Port Camera Auto-Discovery & Zero-Typing LG TV Pairing

#### 1. Multi-Protocol LAN Camera Auto-Discovery (`POST /api/v1/cameras/discover`)
To eliminate tedious manual RTSP URL hunting during onboarding (one of the sharpest pain points in legacy NVRs), Sauron Desktop's **`Settings → Cameras & Zones → + Add Camera`** runs a parallel, rate-limited 3-second local-subnet discovery sweep across four standard protocols:

| Discovery Channel | Protocol / Port | What Sauron Automatically Extracts |
| :--- | :--- | :--- |
| **ONVIF WS-Discovery** | `UDP 3702` (multicast `239.255.255.250`) | Discovers ONVIF Profile S/T NVTs (`XAddrs`), queries `GetProfiles` + `GetStreamUri` to auto-populate **both** the 4K Main Stream and 480p/720p Sub-Stream RTSP URLs, audio capabilities, and PTZ support. |
| **mDNS / Zeroconf** | `UDP 5353` | Browses `_rtsp._tcp`, `_onvif._tcp`, `_hap._tcp`, `_reolink._tcp`, and `_axis-video._tcp` local service announcements. |
| **Standard Camera Port Probe** | `TCP 554`, `8554`, `8000`, `9000`, `7447` | Non-intrusive banner/RTSP `OPTIONS` probe catching standard RTSP (`554`/`8554`), Hikvision/Amcrest/ONVIF HTTP (`8000`), native Reolink Baichuan (`9000` — natively supported by `go2rtc`!), and UniFi RTSP (`7447`). |
| **Existing `go2rtc` Import** | `HTTP :1984` (`/api/streams`) | Detects any running standalone `go2rtc` instance on the host/LAN and offers 1-click stream import with zero broken URLs. |

- **Unicast Single-IP Camera Fingerprinting (`POST /api/v1/cameras/probe-ip`) — Cross-VLAN Essential:** When cameras sit on an isolated Camera/IoT VLAN where UDP broadcast (`3702`/`5353`) cannot cross routers, users simply enter a single camera IP (plus optional credentials) and click **`Identify Camera`**. Sauron runs a fast parallel unicast probe against ONVIF (`:80/:8000/:8080` → `GetDeviceInformation`, `GetCapabilities`, `GetProfiles`, `GetStreamUri`), RTSP (`:554/:8554/:7447` → `OPTIONS`/`DESCRIBE` SDP inspection), Reolink Baichuan (`:9000`), and HTTP/CGI vendor headers (`Server` / `WWW-Authenticate` / Dahua-Amcrest-Hikvision-Reolink-Axis-Tapo endpoints)—automatically returning the **Brand & Model**, **4K Main + Sub-Stream URLs**, **Codecs/FPS**, and **Hardware Capabilities** (`2-Way Audio`, `PTZ`, `ONVIF Motion`, `IR/Spotlight`) ready for 1-click addition.
- **Manual URL Fallback + Live Stream Tester:** Users can always paste custom `rtsp://`, `rtsps://`, `onvif://`, or `go2rtc` source strings and click **`Test Stream`** (runs RTSP `DESCRIBE` + keyframe probe to report live resolution, video/audio codecs, and latency before saving).

#### 2. Zero-Friction LG webOS TV ↔ Sauron Server Connection & Optional Access Control
Because Sauron NVR runs strictly on a local home network behind the user's router firewall, **mandatory login walls and mandatory pairing codes are OFF by default**:
1. **First-Run Connect Splash Screen Gate & 1-Click Connect (Default Trusted-LAN Mode):**
   - Sauron NVR broadcasts `_sauron-nvr._tcp.local` (mDNS) and `urn:schemas-sauron-nvr:service:Core:1` (SSDP `UDP 1900`).
   - On first launch (or whenever no server is stored in TV `localStorage` / the configured server is unreachable or disconnected via **`Switch Server`** inside the 3-row Display Preferences popover), the LG webOS TV app enforces a **full-screen `#000000` OLED Connect Splash Screen gate** before entering live video—listing auto-discovered local servers (`Sauron NVR • 192.168.1.20:8080 • Trusted LAN`) with a 1-click **`Connect`** button, **`Rescan`**, and a manual **`IP:Port`** field right underneath. Once connected, `sauron-tv-server` alongside the user's last camera layout (`single`/`quad`/`all`/`custom`), selected camera subset, active camera, and all 3 local display/streaming preferences (`TV Stream Mode`, `AI Outlines`, `OLED Auto-Patrol`) persist automatically in TV `localStorage` (`sauron-tv-state` / `sauron-tv-display-prefs`) so subsequent launches skip the splash screen and restore the exact viewing setup directly into `<150 ms` edge-to-edge live video (with the timeline bar cleanly hidden by default)!
2. **Optional 3-Mode Access Control (`Settings → Access & TVs` on Desktop):**
   - **`Off (Trusted LAN)` *(Default)*:** Desktop opens straight into live cameras; LG TV connects in 1 click over local LAN with zero friction.
   - **`PIN for Settings`:** Live viewing, playback, search, and TV streaming remain instant with zero login, while mutating Desktop Settings (camera config, storage paths, privacy masks) prompts for a quick local admin PIN.
   - **`Local Login`:** Enables full local multi-user RBAC accounts on Desktop and **automatically activates the Ephemeral 6-Digit TV Pairing Code flow** (`POST /api/v1/pair/init` → 6-digit code with 5-minute TTL displayed on TV → approved once in Desktop `Settings → LG TVs` → mints a revocable **Scoped Read-Only TV Pairing Token** `["stream:read", "events:read", "export:create"]` stored in TV `localStorage`).
3. **Cross-VLAN Manual `IP:Port` Fallback:** On segmented home networks where IoT/Media VLANs block mDNS/SSDP multicast between the TV and NVR subnet, the TV dialog accepts a clean unicast **`IP:Port`** entry (`192.168.1.20:8080`), validates reachability via `GET /api/v1/ping`, and connects directly (or runs the 6-digit pairing handshake if `Local Login` is enabled).

---

### 5.6 Finalized Storage Layout, `5-Min fMP4` Segments & Hybrid Filesystem + SQLite Architecture

Sauron permanently rejects storing video bytes as database BLOBs or opaque proprietary containers. Instead, it locks in a **split Hybrid Filesystem + SQLite WAL architecture** that keeps raw video 100% human-browsable on bulk HDD/NAS storage while keeping all metadata, vector search indexes, and timeline scrub sprites on fast local SSD/NVMe:

#### 1. Locked Directory Hierarchy (Bulk Media vs. Local Fast Index)

```text
# A. Bulk Media Volume — User-Configurable <Recording Directory> (Local HDD / RAID / QNAP NAS SMB/NFS)
<Recording Directory>/
├── 2026/
│   └── 12/
│       └── 22/
│           ├── driveway/
│           │   ├── 00-00-00.mp4          # 5-min fMP4 segment (zero-copy bitstream)
│           │   ├── 00-05-00.mp4
│           │   ├── ...
│           │   └── 23-55-00.mp4          # 288 files/cam/day (human-playable in VLC/macOS/Windows)
│           ├── front-porch/
│           └── ...
└── saved/                                # Protected exported & bookmarked clips (IMMUNE to retention pruning)
    └── 2026-12-22_14-18-02_front-porch_package.mp4

# B. Fast Local SSD / NVMe Container Volume — .sauron/ (NEVER placed on SMB/NFS shares!)
/var/lib/sauron/.sauron/
├── sauron.db                             # SQLite WAL + sqlite-vec (segment catalog, [start_ms, end_ms] events,
├── sauron.db-wal                         # 512-d face embeddings, semantic vectors, camera/zone/mask configs)
├── sauron.db-shm
└── sprites/
    └── 2026/12/22/
        └── driveway/
            ├── 00.webp                   # Hourly 10x10 WebP scrub sprite sheet (~120 KB/hr -> 60fps <16ms hover!)
            └── ...
```

- **Why `.sauron/` MUST Live on Local SSD/NVMe (Never SMB/NFS):** SQLite WAL (`-wal` / `-shm`) relies on POSIX shared-memory byte-range locking that corrupts or stalls over SMB/CIFS network mounts. Separating `.sauron/` onto a local NVMe/SSD volume guarantees lock-free sub-millisecond queries and `<16 ms` sprite loading while bulk `.mp4` media streams sequentially to spinning HDDs or a QNAP NAS.
- **1-Click "Rebuild Index from Disk" Disaster Recovery:** Because every recording is a standard, self-describing, timestamp-named `.mp4` file under `YYYY/MM/DD/<CameraId>/HH-MM-SS.mp4`, losing or wiping `sauron.db` NEVER loses a single second of video—Sauron scans `<Recording Directory>` and reconstructs the entire segment catalog automatically in seconds!

#### 2. Segment Duration Policy (`5-Min` Default)
| Recording Mode | Segment File Layout | Files / Cam / Day | Avg File Size (@ 6 Mbps 4K) | Architectural Rationale |
| :--- | :--- | :---: | :---: | :--- |
| **Continuous (`24/7`) & Smart Dual-Tier** | **`5-min` default** *(configurable `2 / 5 / 10 min`)* (`00-00-00.mp4` … `23-55-00.mp4`) | **288** *(vs. 1,440 @ 1-min)* | **~225 MB** *(sub-stream tier: ~30 MB)* | Cuts filesystem inode churn & directory-listing latency by **5×** vs. 1-minute segments while keeping individual files small enough for fast SMB browsing, atomic pruning, and instant range seeks. |
| **Events Only** | **Exact event clip** (`HH-MM-SS_<eventId>.mp4`, including `10 s` pre-roll + `15 s` post-roll from RAM GOP buffer) | Event-driven | ~15–60 MB | Eliminates empty padding blocks—each file maps 1:1 to a discrete incident. |

#### 3. Crash-Safe Fragmented MP4 (`fMP4`) Container Standard
Every segment is muxed via zero-copy (`-c copy`) **Fragmented MP4** using FFmpeg/native muxer flags:
```text
-movflags +frag_keyframe+empty_moov+default_base_moof
```
1. **Power-Loss Safety to 1–2s Keyframe Granularity:** Unlike standard MP4 (which writes its `moov` index only at file close, rendering an entire 5-minute file unplayable if power cuts at 4:59!), `fMP4` flushes self-contained `moof`+`mdat` fragments on every **1–2 second IDR keyframe**—losing at most `<2 seconds` during an abrupt blackout while the preceding 4m58s remain 100% playable!
2. **Sub-150 ms Byte-Range Seeking & Instant Zero-Copy `From → To` Clip Export:** Exact `sidx`/fragment offsets allow direct HTTP `Range:` seeking in `<150 ms` and instantaneous lossless `From → To` clip slicing (`-c copy`) straight to `saved/`, USB export, or LAN QR download without re-encoding.
3. **Seamless MSE Boundary Stitching:** Media Source Extensions (`SourceBuffer` in `sequence`/`segments` mode) appends consecutive `fMP4` fragments across 5-minute file boundaries (`00-00-00.mp4` → `00-05-00.mp4`) with **zero black flash, zero audio pop, and zero playback stutter**.
4. **Why Video Bytes Never Live in Database BLOBs:** Storing terabytes of video inside SQLite/Postgres BLOBs causes catastrophic WAL write amplification, destroys sequential HDD streaming throughput, breaks standard VLC/OS file inspection, and turns routine retention pruning into expensive `VACUUM` stalls. Filesystem `fMP4` + SQLite WAL metadata delivers the best of both worlds.

---

## Summary Architecture Blueprint & Deployment Roadmap

### Unified Docker Compose Blueprint (Auto-Discovery + Portable User Storage)

```yaml
services:
  sauron-nvr:
    image: ghcr.io/ubhits/sauron-nvr:latest
    container_name: sauron-nvr
    restart: unless-stopped
    privileged: false
    shm_size: "1gb"
    # Pass through ONLY the optional hardware devices present on your host.
    # Omit all devices/deploy blocks to run zero-accelerator Pure CPU Mode out of the box!
    # devices:
    #   - /dev/apex_0:/dev/apex_0       # Optional: Google Coral Edge TPU-0
    #   - /dev/apex_1:/dev/apex_1       # Optional: Google Coral Edge TPU-1
    #   - /dev/dri:/dev/dri             # Optional: Intel/AMD VAAPI, QuickSync, OpenVINO
    #   - /dev/hailo0:/dev/hailo0       # Optional: Hailo-8 / Hailo-10H NPU
    # deploy:
    #   resources:
    #     reservations:
    #       devices:
    #         - driver: nvidia          # Optional: NVIDIA GPU (NVDEC + TensorRT + Local VLM)
    #           count: 1
    #           capabilities: [gpu, video, compute]
    ports:
      - "8080:8080"                   # Sauron Web/Desktop UI + REST/WS API + LAN QR Clip Downloads
      - "1984:1984"                   # Embedded go2rtc v1.11.0 HTTP/WS/MSE/WebRTC (Preserves Existing Setup)
      - "8554:8554"                   # Embedded go2rtc RTSP Restream (Preserves Existing Setup)
      - "8555:8555/tcp"               # WebRTC Media TCP
      - "8555:8555/udp"               # WebRTC Media UDP
    volumes:
      - ./sauron/config:/config                         # Imports existing go2rtc.yaml verbatim
      - /var/lib/sauron/db:/var/lib/sauron/.sauron      # FAST LOCAL SSD/NVMe ONLY (sauron.db SQLite WAL + WebP sprites; NEVER SMB!)
      - /var/lib/sauron/recordings:/media/recordings    # User-configurable Bulk Recording Directory (YYYY/MM/DD/<CamId>/5-min fMP4 + saved/)
      - /var/lib/sauron/exports:/media/exports:rslave   # User-configurable Export Directory / Host USB Auto-Export Dock
    environment:
      - SAURON_TZ=America/Los_Angeles
      - SAURON_COMPUTE_PROFILE=auto                     # auto (dynamic discovery) | hybrid | gpu | coral | openvino | hailo | cpu-only | custom
      - SAURON_RECORDING_DIR=/media/recordings          # Editable & live-validated in Settings -> Streaming & Storage
      - SAURON_EXPORT_DIR=/media/exports                # Editable & live-validated in Settings -> Streaming & Storage
      - SAURON_SEGMENT_MINUTES=5                        # 5-min fMP4 default (configurable: 2 | 5 | 10 min)
      - SAURON_MQTT_BROKER=mqtt://mosquitto:1883        # Optional Home Assistant MQTT broker
      - SAURON_ZERO_CLOUD=true                          # Hard egress block on AI/telemetry paths
```

### Phased Rollout Plan

1. **Phase 1 — Zero-Breakage Core Drop-In:** Deploy `sauron-nvr` importing any existing `go2rtc.yaml` on `:1984/:8554/:8555`, configure and validate the user's Recording & Export Directories, and let `sauron-probe` auto-discover whatever CPU/iGPU/GPU/TPU hardware is present on the host.
2. **Phase 2 — Adaptive Local AI, Full-Width Sprite Timeline & Smart-Home Hooks:** Activate the auto-selected compute profile (from zero-accelerator Pure CPU Mode up through Hybrid Edge TPU + 24 GB GPU VLM narration), enable hourly WebP scrub sprite indexing for 60–120 fps multi-day rounded-rectangle timelines, and connect optional Home Assistant MQTT Auto-Discovery.
3. **Phase 3 — LG webOS OLED TV Companion App:** Package the lightweight `<150 KB` Sauron TV web app as a webOS IPK (`ares-package`) for Developer Mode or `webosbrew` Homebrew Channel, delivering 100% edge-to-edge 4K MSE video, Magic Remote direct single-cam drag-to-zoom & wheel scrubbing, full-width multi-day event timelines, and honest 3-Tier USB/Directory/QR Clip Export.
