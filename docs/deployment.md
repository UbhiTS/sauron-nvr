# Sauron NVR — Deployment Guide

Sauron NVR runs as a lean, self-contained multi-arch (`linux/amd64` & `linux/arm64`) Docker container bundling the Go recorder/API server, web UI, LG webOS companion UI, embedded `go2rtc v1.11.0`, a minimal custom-built FFmpeg 9.1 (`ffmpeg` + `ffprobe`), and a built-in Go healthcheck (`sauron-nvr healthcheck`).

The default image (`core` target) omits Python, VAAPI drivers, `curl`, and the prebuilt LG `.ipk` archive to keep container footprint and attack surface small. Optional local AI inference is available either by building `--target ai` or by connecting the core container to an external GPU/AI worker over `SAURON_AI_URL`.

---

## 1. Docker Compose (Recommended)

Download [`docker-compose.yml`](../docker-compose.yml) and start the stack:

```bash
curl -fsSLO https://raw.githubusercontent.com/UbhiTS/sauron-nvr/main/docker-compose.yml
docker compose up -d
```

To upgrade to a new release later:

```bash
docker compose pull
docker compose up -d
```

### Container Image Tags & Build Targets
- `ghcr.io/ubhits/sauron-nvr:latest` — latest released lean `core` image (`linux/amd64`, `linux/arm64`)
- `ghcr.io/ubhits/sauron-nvr:vX.Y.Z` — immutable versioned release tag
- `docker build --target ai .` — optional source build adding slim Python 3 + NumPy/Pillow and `/app/ai/sauron_ai.py`

---

## 2. Ports & Networking

`network_mode: host` is recommended so Sauron can discover LAN cameras via ONVIF WS-Discovery (`UDP 3702`) and mDNS (`UDP 5353`) and negotiate direct LAN WebRTC ICE candidates.

| Port | Protocol | Default Bind | Purpose |
| :--- | :--- | :--- | :--- |
| `8090` | TCP | `:8090` | Sauron Web UI (`/`), TV companion (`/tv/`), REST/WS API, and Home Assistant `go2rtc` proxy (`SAURON_PORT`) |
| `1984` | TCP | `127.0.0.1:1984` | Internal `go2rtc` HTTP API (loopback-only by default via `SAURON_GO2RTC_API_LISTEN`) |
| `8554` | TCP | `:8554` | `go2rtc` RTSP restream for Home Assistant / LAN clients (set `SAURON_GO2RTC_RTSP_LISTEN=127.0.0.1:8554` to restrict to loopback) |
| `8555` | TCP / UDP | `:8555` | `go2rtc` WebRTC ICE media (`SAURON_GO2RTC_WEBRTC_PORT`) |

Keep port `8090` private to your trusted LAN. If you expose Sauron through an authenticated HTTPS reverse proxy, see **Using an authenticated HTTPS site** in the [README](../README.md).

---

## 3. Storage Layout & Split-Drive Tuning

Sauron separates its SQLite WAL catalog from bulk video files:

- **`/config`** — generated `go2rtc.yaml` and optional user overrides in `go2rtc.custom.yaml`
- **`/data/db/sauron.db`** — SQLite WAL catalog and settings store (keep on local SSD/ext4/system drive; **never** place SQLite WAL on an SMB/NFS share)
- **`/data/recordings`**, **`/data/saved`**, **`/data/sprites/thumbs`** — continuous 5-minute `fMP4` recordings, protected exports, and event thumbnails (`SAURON_THUMBS_DIR`)

On a multi-drive NAS or server, mount a dedicated surveillance volume onto `/data/recordings`, `/data/saved`, and `/data/sprites` so continuous 4K writes never contend with SQLite queries or other services:

```yaml
volumes:
  - /path/to/fast-disk/sauron-nvr/config:/config
  - /path/to/fast-disk/sauron-nvr/data:/data
  - /path/to/surveillance-drive/sauron/recordings:/data/recordings
  - /path/to/surveillance-drive/sauron/saved:/data/saved
  - /path/to/surveillance-drive/sauron/sprites:/data/sprites
  - /path/to/fast-disk/sauron-nvr/logs:/logs
```

---

## 4. Codecs, Low-Power Hosts & Optional Local AI

- **Zero-Transcode Recording & Native Playback:** Continuous recording (`-c copy`), live streaming, and clip exports preserve original camera bitstreams. Browsers and TVs must natively support the camera's video codec (H.264 or H.265/HEVC); Sauron does not run VAAPI or CPU H.264 playback transcoding.
- **Low-Power / Recorder-Only Hosts:** Hosts without local AI stay lean in `recorder-only` mode (camera-native ONVIF/CGI motion detection + zero-transcode recording), keeping container memory predictable (`GOMEMLIMIT=140MiB`–`256MiB`, `pids_limit: 1024`).
- **Optional Local AI Accelerators:** Build with `--target ai` or point `SAURON_AI_URL` at a dedicated AI worker container on the same host or LAN:
  - **NVIDIA CUDA:** enable the NVIDIA Container Toolkit `deploy.resources.reservations.devices` block in `docker-compose.yml`
  - **AMD Radeon ROCm:** pass `- /dev/kfd:/dev/kfd`
  - **Google Coral / Hailo NPU:** uncomment `/dev/apex_0`, `/dev/apex_1`, or `/dev/hailo0`

---

## 5. Home Assistant Integration

With `SAURON_HA_ENABLED=true` (enabled by default), Sauron exposes a hardened `go2rtc` proxy on `:8090` (`/api/streams`, `/api/ws`, `/api/webrtc`, `/api/stream.mp4`, `/api/frame.jpeg`) and derives camera-slug aliases automatically:

- `<snake_case_name>_camera` → sub-stream
- `<snake_case_name>_camera_hd` → main 4K stream

Point Home Assistant's `go2rtc` integration at `http://<sauron-host>:8090`. If Home Assistant does not pull raw RTSP from `:8554`, set `SAURON_GO2RTC_RTSP_LISTEN=127.0.0.1:8554`.

---

## 6. LG webOS TV App Installation

Each [GitHub Release](https://github.com/UbhiTS/sauron-nvr/releases) attaches the matching `com.sauron.nvr.tv_<version>_all.ipk` package and `SHA256SUMS.txt`.

1. Enable Developer Mode (or Homebrew Channel on rooted TVs) on your LG webOS TV.
2. Install with `@webos-tools/cli`:
   ```bash
   ares-install -d <tv-device> com.sauron.nvr.tv_<version>_all.ipk
   ares-launch  -d <tv-device> com.sauron.nvr.tv
   ```
3. On first launch, enter your Sauron server's LAN address (`<host>:8090`).

### Legacy webOS Compatibility
The packaged TV client (`tv-webos/`) is kept ES5- and Chromium 38-compatible so it runs smoothly across webOS 3.9+ TVs as well as modern webOS 5/6/22+ models (native HLS on webOS 3.x, 4K MSE on webOS 5+).

---

## 7. Safe Upgrade Checklist

1. Back up `/data/db/sauron.db` using SQLite's online backup API (avoid raw-copying a live WAL database).
2. Pull the new image while recording stays live: `docker compose pull`.
3. Recreate the container: `docker compose up -d`.
4. Verify live health:
   - `docker exec sauron-nvr /usr/local/bin/sauron-nvr healthcheck`
   - `GET http://<host>:8090/api/v1/ping` (check `ok: true` and expected `version`)
   - `GET http://<host>:8090/api/v1/readyz`
   - Open `/` and `/tv/` in a browser and confirm all cameras are online and recording.
