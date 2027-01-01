# Sauron NVR — Deployment Guide

Sauron NVR runs as a single self-contained multi-arch (`linux/amd64` & `linux/arm64`) Docker container bundling the Go recorder/API server, web UI, LG webOS companion UI, embedded `go2rtc v1.11.0`, modern `ffmpeg`, Intel QuickSync/VAAPI drivers (on `amd64`), and an optional local AI worker.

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

### Container Image Tags
- `ghcr.io/ubhits/sauron-nvr:latest` — latest released build (`linux/amd64`, `linux/arm64`)
- `ghcr.io/ubhits/sauron-nvr:vX.Y.Z` — immutable versioned release tag

---

## 2. Ports & Networking

`network_mode: host` is recommended so Sauron can discover LAN cameras via ONVIF WS-Discovery (`UDP 3702`) and mDNS (`UDP 5353`) and negotiate direct LAN WebRTC ICE candidates.

| Port | Protocol | Purpose |
| :--- | :--- | :--- |
| `8090` | TCP | Sauron Web UI (`/`), TV companion (`/tv/`), REST/WS API, and Home Assistant `go2rtc` proxy (configurable via `SAURON_PORT`) |
| `1984` | TCP | Internal `go2rtc` HTTP API (bound to `127.0.0.1:1984` by default) |
| `8554` | TCP | `go2rtc` RTSP restream |
| `8555` | TCP / UDP | `go2rtc` WebRTC ICE media |

Keep port `8090` private to your trusted LAN. If you expose Sauron through an authenticated HTTPS reverse proxy, see **Using an authenticated HTTPS site** in the [README](../README.md).

---

## 3. Storage Layout & Split-Drive Tuning

Sauron separates its SQLite WAL catalog from bulk video files:

- **`/config`** — `sauron.json` and generated `go2rtc.yaml`
- **`/data/db/sauron.db`** — SQLite WAL catalog (keep on local SSD/ext4/system drive; **never** place SQLite WAL on an SMB/NFS share)
- **`/data/recordings`**, **`/data/saved`**, **`/data/sprites`** — continuous 5-minute `fMP4` recordings, protected exports, and preview sprites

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

## 4. Hardware Acceleration & Low-Power Hosts

- **Intel QuickSync / VAAPI (`amd64`):** Pass `- /dev/dri:/dev/dri` in Compose. The image includes both `i965-va-driver-shaders` (Gen8 Braswell/Broadwell) and `intel-media-va-driver` (Gen9+ iHD). Sauron runs an automatic `h264_vaapi` self-test at startup.
- **Pre-AVX2 / Low-Power NAS Hosts:** Hosts without AVX2 or a dedicated AI accelerator automatically run in zero-transcode `recorder-only` mode (`-c copy` recording + camera-native ONVIF/CGI motion detection), keeping container memory lean (`GOMEMLIMIT=140MiB`–`256MiB`, `pids_limit: 1024`).
- **Optional AI Accelerators:** Uncomment `/dev/apex_0`, `/dev/apex_1` (Google Coral TPU) or `/dev/hailo0` in Compose if present on your host.

---

## 5. Home Assistant Integration

With `SAURON_HA_ENABLED=true` (enabled by default), Sauron exposes a hardened `go2rtc` proxy on `:8090` (`/api/streams`, `/api/ws`, `/api/webrtc`, `/api/stream.mp4`, `/api/frame.jpeg`) and derives camera-slug aliases automatically:

- `<snake_case_name>_camera` → sub-stream
- `<snake_case_name>_camera_hd` → main 4K stream

Point Home Assistant's `go2rtc` integration at `http://<sauron-host>:8090`.

---

## 6. LG webOS TV App Installation

Each [GitHub Release](https://github.com/UbhiTS/sauron-nvr/releases) attaches the matching `com.sauron.nvr.tv_<version>_all.ipk` package and `SHA256SUMS.txt`.

1. Enable Developer Mode (or Homebrew Channel on rooted TVs) on your LG webOS TV.
2. Install with the `@webos-tools/cli`:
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
   - `GET http://<host>:8090/api/v1/ping` (check `ok: true` and expected `version`)
   - `GET http://<host>:8090/api/v1/readyz`
   - Open `/` and `/tv/` in a browser and confirm all cameras are online and recording.
