<div align="center">
  <img src="web/assets/sauron-eye-logo.png" alt="Sauron NVR" width="128" />
  <h1>Sauron NVR</h1>
  <p><strong>A home security recorder and LG TV app that runs entirely on your own hardware.</strong></p>
  <p><em>No cloud. No monthly fees. Cameras switch instantly.</em></p>

  <p>
    <img alt="v1.19.0" src="https://img.shields.io/badge/release-v1.19.0-f59e0b" />
    <img alt="100% Local" src="https://img.shields.io/badge/100%25-local-22c55e" />
    <img alt="Zero Subscriptions" src="https://img.shields.io/badge/subscriptions-zero-22c55e" />
    <img alt="LG TV App" src="https://img.shields.io/badge/LG%20TV-app-A50034" />
    <img alt="Docker" src="https://img.shields.io/badge/Docker-ready-2496ED?logo=docker&logoColor=white" />
  </p>
</div>

---

## Why Sauron?

- **Private, with no subscription.** Your footage stays in your home and never goes to anyone's cloud. There are no accounts and no monthly fees. Recording continues even if your internet goes down.
- **Built for your TV.** A real LG TV app, designed around the Magic Remote. It runs smoothly even on LG TVs from 2017.
- **Fast.** Switching cameras feels instant, and returning from one camera to the full wall takes milliseconds. 4K usually starts in a second or two.
- **Runs on hardware you already own.** Sauron records multi-camera 4K feeds on a modest 4-core home NAS or mini-PC using zero-transcode bitstream copy (`-c copy`). You don't need a graphics card or a new computer.
- **Works with the cameras you have.** It finds ONVIF and RTSP cameras on your home network on its own, including cameras on a separate camera network (VLAN).

---

## Visual Tour

| | |
| :---: | :---: |
| ![Multi-camera wall with the color-coded motion timeline](docs/screenshots/desktop-wall-timeline.png) | ![A single camera in full 4K](docs/screenshots/desktop-single-focus.png) |
| **Your whole property on one screen.** Every camera live, with a color-coded timeline showing who moved where, and when. | **One click for full 4K.** Click any camera to open it in crisp 4K with sound. Scroll the wheel to zoom in right at your cursor. |
| ![Light theme with search](docs/screenshots/desktop-search-light.png) | ![Settings and camera setup](docs/screenshots/desktop-settings-hardware.png) |
| **Find any moment.** Search and filter clips, shown here in the bright Daylight theme. | **Setup in minutes.** Sauron detects your hardware and only shows options that will actually work on it. |
| ![LG TV video wall](docs/screenshots/tv-cinema-wall.png) | ![LG TV clip export](docs/screenshots/tv-export-qr.png) |
| **Made for the couch.** Nearly the whole TV screen is video. Pull up the timeline with the Magic Remote. | **Save clips from the couch.** Trim the exact From -> To range and save full-quality clips straight to NVR storage. |

---

## What Makes It a Joy to Use

### Pure video, no clutter
- **Four layouts.** Single, 2×2, 3×3 or 4×4.
- **Preferred grid.** Choose 2×2, 3×3 or 4×4 under Cameras. Each TV and browser remembers its own choice, initially 4×4. You can try other layouts without changing the default.
- **Switch cameras.** In single view, move the pointer to the middle of either side to reveal the arrows. They cycle through the grid you opened, wrapping around at each end. On TV you can also use Channel Up and Down while the playback controls are hidden.
- **Return to your grid.** Select the camera again to return to your preferred grid. TV Back dismisses open controls and zoom first. Keep pressing Back to reach your preferred live grid, then press Back once more for the exit prompt.
- **Full quality, automatically.** Click any camera for full 4K with sound. In grids, Sauron uses lighter streams so everything stays smooth.
- **Fit each camera your way.** Choose Stretch, Fit or Crop per camera.
- **Same order everywhere.** Your camera order follows you to the desktop and to every TV in the house.
- **Two looks.** Obsidian Cinema (dark) and Daylight Studio (light).
- **Health at a glance.** Green, amber and red dots show the state of each camera.

### Timeline and playback
- **See activity at a glance.** Color-coded motion events sit on top of your continuous recording bar. Each camera has its own color. Hover over overlapping activity to see every camera involved.
- **Zoom where you point.** Scroll your mouse or Magic Remote wheel over the timeline, and it zooms in on the exact spot under your cursor, from a full day down to a single minute.
- **On LG TV**, drag the timeline right to see earlier footage or left to see later footage. At 24 hours, a longer drag changes the day. A click seeks, and dragging the white playhead previews the time until you release it.
- **On the web**, drag across the timeline to zoom into a range. Both apps support frame stepping and calendar navigation.
- **Event Focus.** Click an event to show only the cameras that saw it. One click takes you back to your wall.
- **Synchronized playback.** All cameras play back in lockstep, so you can follow someone from the driveway to the back door.

### Cursor-anchored wheel zoom and drag pan
- Scroll your mouse or LG Magic Remote wheel over any single camera to zoom right at the cursor (up to 8× on desktop, native fluid video zoom on LG TV). A mini-map shows where you are.
- Drag directly on the zoomed picture (or use D-pad arrows / the mini-map) to pan around. Scroll back down, click once, or press `BACK` to reset to 1×.

### Save clips in seconds
- Trim the exact **From → To** moment you need. Exports use lossless `-c copy` and finish quickly.
- Save directly to your NVR's protected storage folder (immune to auto-pruning), or download the trimmed MP4 straight to your computer from the Desktop Web UI.

### Simple setup and peace of mind
- **Finds cameras for you.** Sauron finds cameras on your network, or you can add one by IP address or by its stream URL.
- **No dead options.** It adapts to your hardware and never shows features your setup can't support.
- **Native codec playback, zero server transcoding.** Live feeds and recordings play directly in browsers and TVs that support your camera's codec (H.264 or H.265/HEVC). If a browser lacks HEVC support, Sauron displays a clear notice instead of burning CPU on server-side video transcoding.
- **Motion detection uses your cameras' built-in sensors,** so your recorder stays cool and quiet. Optional local AI runs via a separate `--target ai` build or external worker (`SAURON_AI_URL`) on NVIDIA CUDA, AMD Radeon ROCm, Google Coral TPU, Hailo NPU, or AVX2/NEON CPUs.
- **Zero login friction on your home LAN.** Trusted LAN architecture means your desktop browsers and LG TVs connect instantly with zero cloud accounts.
- **Built to run 24/7** without slowing down, on both the recorder and the TV.

---

## Quick Start

You need a computer or NAS that runs Docker (Linux, `amd64` or `arm64`).

Pull the lean published multi-arch image (`core` target: Go recorder, `go2rtc`, custom minimal FFmpeg 9.1, web & TV UI) from GitHub Container Registry using [`docker-compose.yml`](docker-compose.yml):

```bash
curl -fsSLO https://raw.githubusercontent.com/UbhiTS/sauron-nvr/main/docker-compose.yml
docker compose up -d
```

Or pull directly:

```bash
docker pull ghcr.io/ubhits/sauron-nvr:latest
```

Then open:

| | |
| :--- | :--- |
| **Desktop and phone** | `http://<host>:8090/` |
| **Any TV browser** | `http://<host>:8090/tv/` |
| **Native iPhone client** | [Build the SwiftUI app in Xcode](ios/README.md) |

Click **+ Add Camera** and Sauron will look for cameras on your network.

**LG TV app** — Download [`com.sauron.nvr.tv_1.19.0_all.ipk`](tv-webos/dist/com.sauron.nvr.tv_1.19.0_all.ipk) (also attached to each [GitHub Release](https://github.com/UbhiTS/sauron-nvr/releases)) and install it on an LG TV in Developer Mode (or a rooted TV). Launch it and enter your Sauron server's LAN address (`<host>:8090`).

```bash
ares-install -d <tv> tv-webos/dist/com.sauron.nvr.tv_1.19.0_all.ipk
ares-launch  -d <tv> com.sauron.nvr.tv
```

---

## Handy Controls

**On your computer**

| Action | How |
| :--- | :--- |
| Zoom the timeline right where you point | Scroll wheel over the timeline |
| Zoom into a time range | Drag across the timeline |
| Zoom into a single camera at cursor | Scroll wheel over the video (drag to pan, click to reset) |
| Play or pause | `Space` |
| Step one frame back or forward | `,` / `.` |
| Mute or unmute (single camera) | `M` |
| Hide the timeline / go fullscreen | `T` / `F` |
| Cameras / Search / Settings | `1` / `2` / `3` |
| Close or go back | `Esc` |

**Talk and warning controls**

Adjust **Talk microphone boost** under **Settings → Streaming & Storage → Playback** on the web. Each browser starts at +12 dB and saves its own choice. Choose 0 dB for no boost or +18 dB for a very quiet microphone. The boost affects only outgoing speech. It leaves recording levels and siren volume unchanged.

On the web or iPhone, open a Lorex LNB8105X in single-camera live view. Tap the microphone to start **Talk** and grant microphone access if prompted. Tap it again to stop or cancel setup. The microphone stays on after you release the button, for up to 30 seconds. To prevent feedback, listening pauses during Talk and resumes with your previous setting. Web Talk needs HTTPS or localhost. The recorder’s plain HTTP LAN address supports viewing, listening and the warning buttons.

Single-camera views start with sound when the camera has audio and the browser allows playback. Grids stay silent. Change **Start single-camera views with sound** under **Settings → Streaming & Storage → Playback** on the web, **Display Preferences** on LG, or the gear on the iPhone grid. Each browser and device saves its own preference. The speaker button changes only the current visit.

When the live picture starts, the buttons stay visible for 1.5 seconds, then fade over the next 1.5 seconds. Hover at the top center for controls or at the sides for camera arrows. On a touchscreen, tap the top center to reveal hidden controls. The speaker button toggles listening.

In single-camera live view, **Talk** appears when the camera supports it and the viewer has an available microphone. The web app needs HTTPS or localhost for Talk. The LG app has no Talk button. **Listen** appears when the camera provides audio and the viewer has a speaker, headphones or another audio output. Where the browser or TV cannot report its outputs, Sauron keeps the default playback control available. Connecting or disconnecting an audio device updates the controls on supported viewers. Device detection never activates the microphone.

**Light** and **Siren** appear on the web, LG TV and iPhone whenever the camera supports them, even on viewers with no microphone or speaker.

Tap **Light** or **Siren** to start it immediately. Tap the same button again to stop just that output. Light and Siren have separate 10-second limits. You can use both while Talk is active. The camera determines how it plays overlapping audio. Switching cameras stops your active controls. On LG, pressing **Back** with either warning active stops both warnings and keeps the current camera open.

Keep the recorder on a trusted private network. Direct LAN clients can operate the controls without a separate login. Browser requests must come from the same origin. The packaged LG app can check available controls and operate the light and siren. Keep the recorder port private.

**Using an authenticated HTTPS site**

Forwarded controls are off by default. Configure the reverse proxy to require sign-in on every route, including WebSocket upgrades. Replace the upstream Host and X-Forwarded-Host with the public host, X-Forwarded-Proto with https, and both X-Real-IP and X-Forwarded-For with the single client IP. Do not append to forwarded headers. Sauron relies on the proxy for authentication. Every signed-in user gets the selected controls.

Open the recorder’s direct LAN address and go to **Settings → Remote Controls**. Enter the proxy’s private IP as seen by the recorder and the exact HTTPS site without a path. Enable **Talk** and **Light and Siren** independently and save. On the signed-in site, refresh and use **Test Talk connection** in the same panel to verify the connection without capturing or transmitting sound. To revoke access, switch both options off and save on the LAN. Clear both fields as well to remove the proxy.

**With the LG Magic Remote**

| Action | How |
| :--- | :--- |
| Zoom a single camera at cursor | Scroll Magic Remote wheel over the video (drag or arrows to pan, click or `BACK` to reset) |
| Zoom the timeline where you point | Scroll wheel over the timeline |
| Browse without seeking | Drag the track left or right. At 24h, drag to change days. |
| Seek or focus a motion event | Click the track or a marker, or drag the white playhead and release |
| Move around and select | Arrow buttons and `OK` (press Down on the video to open the timeline) |
| Next or previous camera | `CH ▲` / `CH ▼` |
| Show live camera controls | The buttons start fading after 1.5 seconds and disappear at 3 seconds. Point near either side for the camera arrows or at the top center for the speaker, **Light** and **Siren** on supported cameras. |
| Stop a warning | Select the active button again or press `BACK`. Switching cameras also requests a stop. |
| Back to the live wall | `HOME` or the **Red** button |
| Search / Export a clip | **Green** / **Yellow** button |
| Show or hide AI outlines | **Blue** button |
| Play or pause, rewind or skip 15 seconds, jump to live | `▶ ⏸` / `⏪ ⏩` / `⏹` |
| Mute or unmute | `M` |
| Close, go back one step, or exit on main screen | `BACK` (opens Exit confirmation on the main screen) |

---

## Under the Hood (For Tinkerers)

The host, web client, LG app and iPhone project share one version. Run `python scripts/release.py --set X.Y.Z` from the repository root to update them together. This renders the native LG startup screen with the new version using Node.js and Playwright Chromium, then rebuilds the LG package with the webOS CLI. Run `python scripts/release.py` to check the versions, startup artwork and packaged files. The Docker build runs this check too and needs no browser.

- [Performance review and local tests](docs/performance-review.md)
- **[Architecture & Research](docs/research-and-architecture.md):** how Sauron records, streams and stores video.
- **[Design System](docs/design-system.md):** themes, layout rules and TV ergonomics.
- **[Deployment Guide](docs/deployment.md):** Docker Compose, hardware acceleration, storage layout, ports, and LG TV installation.
