# Sauron NVR — Design System & Visual Architecture

**Sauron** is a 100% local Network Video Recorder and LG webOS TV companion experience engineered to replace the dense, utilitarian, legacy-YAML aesthetic of traditional open-source NVRs with the calm optical precision of **Dieter Rams, UniFi Protect, Apple VisionOS/tvOS, and Linear**.

### Brand Emblem: The Fiery Eye of Sauron
- **Iconography**: Movie-inspired almond silhouette with a molten-gold → fiery-orange → deep-ember radial iris (`#fef08a → #f59e0b → #ea580c → #991b1b`) and a razor-sharp pitch-black vertical slit pupil (`#050507`) rimmed in molten gold.
- **Usage**: Rendered as a crisp inline SVG in browser favicons and the Desktop `56px` rail emblem, and showcased cinematically via `web/assets/sauron-eye-logo.png` / `tv-webos/assets/sauron-eye-logo.png` blended seamlessly on pure `#000000` OLED inside the LG TV Connect Splash Screen.

---

## 1. Visual Design Rationale

### Why Legacy NVRs Feel Dated
Most open-source NVR dashboards treat camera feeds as secondary thumbnails inside crowded admin tables—relying on heavy opaque grey boxes, flat primary red/blue alert badges, cluttered configuration chrome, and abrupt layout jumps. On a living-room television, those interfaces become unreadable and fatiguing within seconds.

### The Sauron Aesthetic Principles
1. **Video First, Chrome Second**: Live 4K camera feeds own the visual hierarchy. Controls float in translucent obsidian glass (`--bg-glass`) that recedes during passive viewing and snaps into focus on hover, pointer movement, or remote input.
2. **Architectural Restraint**: Elevation is communicated through subtle luminance steps (`#07090d` → `#0f131a` → `#161c26`) and precision `1px` hairlines (`rgba(255, 255, 255, 0.08)`), never thick borders or muddy drop shadows.
3. **Semantic Clarity Under Glance**: Every AI class (Face, Person, Vehicle, Package, Pet) carries one dedicated luminous hue shared consistently across bounding brackets, timeline event pins, event filters, and TV PiP toasts.
4. **Honest Local-First Craft**: Hardware telemetry (auto-detected local compute, merged `go2rtc` zero-transcode streams, and LG webOS USB export capabilities) is surfaced cleanly without jargon or hidden caveats.
5. **Dual Editorial Polarity**: Default **Obsidian Cinema** dark mode optimizes low-glare security monitoring and OLED contrast, while **Daylight Studio** (`[data-theme="light"]`) uses warm alabaster and slate tones for crisp daytime desktop review.

---

## 2. Color Token System

All tokens are defined once in [design-tokens.css](../web/styles/design-tokens.css) for the Desktop/Web NVR (with explicit Chromium 38-safe equivalents in [tv-styles.css](../tv-webos/tv-styles.css) for the LG webOS TV Companion App).

### Core Surfaces & Borders

| Token | Obsidian Cinema (`:root`) | Daylight Studio (`[data-theme="light"]`) | Usage |
| :--- | :--- | :--- | :--- |
| `--bg-canvas` | `#07090d` | `#f2f4f8` | Primary application canvas |
| `--bg-canvas-oled` | `#000000` | `#090b10` | True-black 10-foot OLED TV backdrop |
| `--bg-surface` | `#0f131a` | `#ffffff` | Primary cards, sidebars, drawers |
| `--bg-surface-2` | `#161c26` | `#e9edf4` | Nested controls, active segmented pills |
| `--bg-glass` | `rgba(15, 19, 26, 0.72)` | `rgba(255, 255, 255, 0.78)` | Floating camera HUDs, docks, overlays |
| `--bg-glass-strong` | `rgba(11, 14, 21, 0.88)` | `rgba(255, 255, 255, 0.93)` | Sticky chrome, modals, TV PiP toasts |
| `--border-subtle` | `rgba(255, 255, 255, 0.08)` | `rgba(15, 23, 42, 0.085)` | Precision 1px card & rail dividers |
| `--border-strong` | `rgba(255, 255, 255, 0.16)` | `rgba(15, 23, 42, 0.16)` | Interactive hover borders, active controls |
| `--border-focus` | `rgba(56, 189, 248, 0.58)` | `rgba(2, 132, 199, 0.56)` | Keyboard & Magic Remote focus halos |

### Text Hierarchy

| Token | Obsidian Cinema | Daylight Studio | Role |
| :--- | :--- | :--- | :--- |
| `--text-primary` | `#f3f6fb` | `#0f172a` | Titles, camera names, primary metrics |
| `--text-secondary` | `#9aa7bc` | `#475569` | Descriptions, timestamps, filter pills |
| `--text-muted` | `#647187` | `#76859b` | Secondary metadata, keyboard hints |

### Brand, Live Status & AI Detection Accents

| Token | Dark Hex | Light Hex | Semantic Meaning |
| :--- | :--- | :--- | :--- |
| `--accent-primary` | `#38bdf8` | `#0284c7` | Primary interactive chrome, focus halo, active nav |
| `--accent-teal` | `#2dd4bf` | `#0d9488` | Secondary accent, walkway zones, highlights |
| `--accent-live` | `#10b981` | `#059669` | Live stream beacon, healthy TPU/storage, 100% local badge |
| `--accent-alert` | `#f43f5e` | `#e11d48` | Perimeter alerts, security warnings, destructive actions |
| `--accent-face` | `#a78bfa` | `#7c3aed` | Recognized / unidentified face detections & Face Vault |
| `--accent-person` | `#38bdf8` | `#0284c7` | Human silhouette detections & person zone triggers |
| `--accent-vehicle` | `#f59e0b` | `#d97706` | Vehicle detections, license plate badges, curb lanes |
| `--accent-package` | `#34d399` | `#059669` | Package/parcel drop-off detections & delivery alerts |
| `--accent-pet` | `#fb7185` | `#e11d48` | Pet detections (dogs, cats) |

---

## 3. Typography & Telemetry Precision

Sauron eliminates fragile external font CDN dependencies by shipping an engineered local system stack:

- **UI Sans (`--font-sans`)**: `"SF Pro Display", "SF Pro Text", "Inter", -apple-system, BlinkMacSystemFont, "Segoe UI Variable", "Segoe UI", Roboto, sans-serif`
- **Technical Mono (`--font-mono`)**: `"JetBrains Mono", "SF Mono", "Cascadia Code", ui-monospace, Menlo, Consolas, monospace`

### Type Scale & Rules
| Role | Token / Size | Weight | Tracking | Notes |
| :--- | :--- | :--- | :--- | :--- |
| Portal / Hero Display | `clamp(2rem, 4vw, 3.15rem)` | `650` | `-0.035em` | Tight display tracking |
| View Heading | `--text-2xl` (`1.625rem`) | `630` | `-0.025em` | Top context titles |
| Card Title | `--text-xl` (`1.25rem`) | `620` | `-0.02em` | Camera / section headers |
| Body Copy | `--text-base` (`0.9375rem`) | `450` | `0` | `1.5` line height |
| Control / Pill | `--text-sm` (`0.8125rem`) | `520` | `0.005em` | Buttons, tabs, metadata |
| Telemetry / Timecode | `--text-xs` (`0.72rem`) | `550` | `0.03em` | Always `font-variant-numeric: tabular-nums` |

**Mandatory Tabular Numerals**: All live timecodes (`14:16:08.42`), inference latencies (`16.4 ms`, `7.9 ms`), FPS counters (`58.2 FPS`), bitrates (`6.8 Mbps`), and timeline timestamps apply `.tabular-nums` so numbers never jitter horizontally during real-time updates.

---

## 4. Spatial, Elevation & Motion Language

- **Bespoke Control Hierarchy — Styles #1 + #2 + #4 (Zero `999px` Pill Buttons)**:
  - Sauron eliminates passe `999px` pill buttons everywhere across Portal, Desktop NVR, and LG webOS TV, assigning three complementary tactile styles strictly by UI role:
    1. **#4 Soft Tonal Tile (`--radius-control: 7px`, borderless flat tonal surfaces)** → Primary action buttons (`Export`, `LIVE`, `Save`, `Cameras`, `Search`), filter chips, camera corner tags, `▲ Timeline` summon tile, and floating dock containers (`--tonal-btn` → `--tonal-btn-hover` → `--tonal-active`).
    2. **#1 Precision Architectural (`--radius-segment: 6px` joined strips + `--arch-specular` top catch-light `inset 0 1px 0 rgba(255,255,255,0.12)` + `--arch-row-accent` `2px` left cyan accent bar on active popover rows)** → Segmented layout & zoom switches (`1 | 2×2 | 3×2`, `24h | 6h | 1h | 15m`), dropdown triggers (`Cameras`, `Today`), and dropdown/popover lists (Camera Picker, Display Prefs, Settings selects, dot-free Calendar header).
    3. **#2 Borderless Ghost + Razor `2px` Underline (zero box at rest, `--ghost-hover` tint on hover)** → Quiet transport & utility controls (`−15s`, `Prev Frame <|`, `Next Frame |>`, `+15s`, `1×`, `Hide Bar`, AI Eye / Fullscreen / Gear / Theme buttons) AND horizontal/sub-nav tabs (active tab gets a crisp `2px` bottom cyan indicator instead of a bulky pill box).
    - **Reserved Circles**: Only tiny live status dots and circular Face Avatars remain `50%` round.
  - **Container Scale**: `--radius-menu` (`10px`) for floating menus/popovers, `--radius-md` (`12px`) for nested panels, `--radius-lg` (`18px`) for cards, `--radius-xl` (`24px`) for showcase cards.
- **Translucency & Hardware-Safe TV Compositing**:
  - Desktop overlays use `.vesper-glass` (`blur(18px)`) / `.vesper-glass-strong` (`blur(28px)`).
  - **LG webOS TV Overlays (`Zero backdrop-filter`)**: To preserve zero-copy 4K HDR hardware video overlay compositing at locked 60fps on LG TV ARM SoCs, TV floating bars and popovers strictly use fast zero-blur alpha translucency (`rgba(8, 12, 18, 0.80)` + subtle elevation), never `backdrop-filter: blur()` over `<video>` planes.
- **Motion Curves**:
  - `--ease-spring: cubic-bezier(0.22, 1, 0.36, 1)` for card lifts, drawer slides, TV focus halos, and PiP alerts.
  - `--ease-snappy: cubic-bezier(0.16, 1, 0.3, 1)` for micro-interactions (toggles, pill switches, AI bounding box lock-on).
  - Full `prefers-reduced-motion` compliance automatically disables Ken-Burns ambient motion and pulse rings when requested by the OS.

---

## 5. 10-Foot LG webOS OLED & Magic Remote Guidelines

Designing for a 65" LG OLED viewed from 8–12 feet requires dedicated spatial ergonomics beyond scaling up a web page:

1. **True-Black OLED Canvas (`#000000`)**: Eliminates backlight bloom and blends camera walls seamlessly into the bezel of an LG OLED TV.
2. **Overscan Safe Margins**: Maintain `--tv-safe-x: 44px` and `--tv-safe-y: 32px` around all interactive chrome so no pill, PiP alert, or navigation rail ever clips near screen edges.
3. **Dual-Input Parity (Air-Mouse + D-Pad)**:
   - Every focusable TV card supports both spatial **D-Pad traversal** (`ArrowUp`/`Down`/`Left`/`Right` keyCodes `37–40`, `OK` `13`, `Back` `461`) and **LG Magic Remote Air-Mouse** magnetic snapping via `cursorStateChange`.
   - Focused tiles elevate with `--tv-focus-scale: 1.035` and `--shadow-tv-focus` (a luminous `2.5px` ice-cyan ring + soft outer glow) so focus state is unmistakable from across the room.
   - Because physical LG Magic Remotes omit dedicated Play/Pause buttons and reserve hardware Ch +/- for broadcast tuning in certain contexts, Sauron always renders clean, focusable on-screen transport & camera-switcher controls.
4. **Scroll Wheel Ergonomics**: The Magic Remote center wheel (DOM `wheel` `deltaY`) maps directly to horizontal shelf browsing in *Events Cinema* and second-by-second timeline scrubbing in the *Full-Screen Clip Player*.
5. **Iconic Color Shortcut Keys (`403 / 404 / 405 / 406`)**:
   - **Red (`403`)**: Live Multi-View Wall
   - **Green (`404`)**: AI Events Cinema
   - **Yellow (`405`)**: Instant Clip Export (webOS Homebrew USB Bridge / NVR Vault / Offline LAN QR)
   - **Blue (`406`)**: Toggle AI Bounding HUD / Preview Live Doorbell PiP Alert
6. **Auto-Fading Cinema HUD & OLED Care**: Stream status badges (`go2rtc v1.11.0 • MSE fMP4 4K AAC-LC • 138ms`, or `WebRTC • 68ms` in ultra-low-latency mode) fade gracefully during passive viewing; *Ambient Patrol Mode* cycles camera layouts periodically to prevent static HUD burn-in.

---

## 6. Draft 3: Video-First Simplicity & Maximum Screen Area

Following direct user refinement, **Draft 3** strips every redundant toolbar, permanent telemetry banner, outer TV bezel, and multi-row navigation header out of daily viewing—dedicating **90–100% of screen pixels to pure live and recorded video**.

### Desktop & Web NVR Simplification (≥88% Video Default, 100% Fullscreen)
- **Whisper-Slim `56px` 3-Icon Rail**:
  1. **`Cameras`** — Single unified canvas combining Live monitoring, synchronized 24-hour Playback, and Box Zoom for 1 camera or any chosen subset (`1`, `2×2`, `3×2`, or custom `Select Cameras` picker). No separate Live vs Timeline tabs.
  2. **`Search`** — One calm centered search bar, 5 instant object chips (`All`, `People`, `Cars`, `Packages`, `Pets`), and one row of circular **Face Avatars** (`Alex`, `Maya`, `Courier`, `Unknown`). Clicking any result plays immediately with Export & Cast to TV.
  3. **`Settings`** — All advanced configuration lives quietly here out of daily sight: *Cameras & Zones* (incl. `+ Add Camera` LAN auto-discover & single-IP fingerprinting + irregular click-to-draw privacy masks), *People & Faces*, *AI Compute* (dynamic runtime hardware discovery — strictly showing only detected local accelerators + `Pure CPU`), *Streaming (`go2rtc`) & Storage* (user-configurable recording directory), and *LG TVs & Appearance* (Trusted-LAN zero-login default + optional Settings PIN / Local Login).
- **Zero Permanent Top Header Bars**: All top toolbars collapse into one compact floating translucent glass pill at top-center (`1 · 2×2 · 3×2`, `Select Cameras`, `LIVE/PLAYBACK`, subtle `AI Boxes` eye toggle, `Timeline (T)`, `Fullscreen (F)` — with **no separate Zoom mode button** needed).
- **De-Cluttered Video Tiles**: Default tiles display only a whisper-quiet camera name and subtle green live dot (or playback date + timestamp) in the bottom-left—zero bitrates, codecs, latency counters, or TPU tags over live video. Hover fades in 3 minimal icons (`Focus`, `Export`, `Cast`).
- **Maximum-Width Full-Granularity Timeline + Rounded-Rectangle Event Blocks + Frame-by-Frame Stepping (Draft 5)**:
  - On BOTH Desktop and LG TV, the floating bottom timeline dock spans **edge-to-edge (~96–98% of viewport width)**, placing the clickable scrub track on its **own dedicated full-width top row** (zero buttons squeezing horizontal granularity) with compact transport (`−15s · Prev Frame (<|) · Play/Pause · Next Frame (|>) · +15s`, plus `,`/`.` shortcuts stepping cleanly by `1/30s` with `frameIndex 0..29` rollover), `◀ Today ▶` date picker (dot-free Calendar anchored directly above `Today`), `24h · 6h · 1h · 15m` zoom segmented well, and actions neatly below.
  - Every detected event renders as a **rounded-rectangle duration shape** (`border-radius: 4px`, width proportional to `durationSec` and active zoom window, clamped to a clean clickable minimum width, color-coded by AI class) instead of tiny dots.
  - **Floating Event Details Hover Card**: Hovering (or Air-Mouse / D-Pad focusing) any rounded-rectangle event block instantaneously anchors a crisp translucent preview card directly above it showing the camera thumbnail, category pill, event title, exact start–end time & duration, camera name, and recognized face/object tags. Clicking jumps straight to that moment.
- **60–120fps Zero-Jank UI Responsiveness**: All live interactions (playhead scrubbing, frame stepping, hover card positioning, Air-Mouse cursor, and marquee ROI zoom) animate exclusively via GPU-composited `transform: translate3d(...)` and `opacity` inside `requestAnimationFrame`, never rebuilding the video grid or timeline DOM on pointer movement.

### LG webOS TV Simplification — Read-Only Viewer, Exporter & Minimal Local Display Preferences (100% Edge-to-Edge Video)
- **Strict Control-Plane Separation**: The Desktop/Web app is the sole **Control Plane & NVR Configuration Studio** (100% of server/AI-compute/camera/zone/privacy-mask/storage/retention settings stay strictly Desktop-only), while the LG webOS TV app is a lean **Read-Only Viewer, Search Surface, and Clip Exporter** backed by read-only TV pairing tokens. On-TV customization is strictly limited to a discreet **3-row Local Display Preferences** popover stored purely in TV `localStorage`: **`TV Stream Mode`** (`4K MSE` / `WebRTC` / `HLS`), **`AI Outlines`** (`Off` / `On`), and **`OLED Auto-Patrol`** (`Off` / `On (8s)` / `On (15s)`).
- **Zero Wasted Showcase Chrome**: The live/recorded camera grid fills **`100vw × 100vh`** edge-to-edge on load with razor-thin `4px` OLED black dividers—no permanent outer TV bezel, no permanent right-hand remote sidebar, and no 6-tab navigation header.
- **Zero Visible Top-Right Corner Chrome**: Because real LG TV viewers hold the physical Magic Remote in hand, **zero `Magic Remote` or `Desktop` corner buttons** ever clutter the top-right of the video screen. All physical Magic Remote controls work directly on screen via pointer/Air-Mouse, scroll wheel, Arrow keys + `OK`, `Back`/`Esc`, `T`, `S`, `Y`, `D`, and `,`/`.` (with an optional hidden developer remote drawer toggleable via keyboard shortcut `R`).
- **10-Foot Couch Hit-Target Ergonomics (Draft 6)**: Every clickable LG TV Cinema Bar button (`◀`, `Today`, `▶`, `LIVE`, `−15s`, `<|`, `Play/Pause`, `|>`, `+15s`, `24h/6h/1h/15m`, `Cameras`, `Search`, `Export`, `Hide Bar`, `Gear`), `▲ Timeline` summon tile, and Calendar day cell maintains a generous **`>= 40–44px`** clickable hit target (`18–20px` crisp icons, `14–15px` labels, `36–40px` timeline scrub hit zone with `14px` tall rounded-rectangle event blocks) so wobbling Magic Remote Air-Mouse pointers hit cleanly from 10 feet away on a single horizontal row with zero wrapping.
- **Launch-Hidden Timeline Bar & Zero-Blur Hardware Translucency**: The LG webOS TV app starts with the bottom Cinema Bar **hidden by default** so it launches straight into **~99% unobstructed pure edge-to-edge OLED video**, with a discreet bottom-right `▲ Timeline` soft tonal tile (or `T` / `Down` / Remote button) smoothly gliding the full-width zero-blur translucent Cinema Bar (`rgba(8, 12, 18, 0.80)`) into view. When summoned, it presents:
  1. **Full-width timeline** — The wheel zooms around the pointer. Drag the track to pan, or drag the playhead to seek on release. At full-day zoom a deliberate swipe changes the displayed date. Motion markers show event details on hover or keyboard focus.
  2. **Compact Companion Action Row**: Live/Playback tile, **`◀ Today ▶` Date Selector** (with dot-free Calendar anchored directly above `Today`), `−15s · <| · Play · |> · +15s` frame-step transport, `24h/6h/1h/15m` zoom well, **4 Big Couch-Friendly Soft Tonal Tiles** (`Cameras`, `Search`, `Export` (`Yellow`), `Hide Bar` (`T`)), plus the discreet Gear icon opening ONLY the 3 local TV display toggles (`TV Stream Mode`, `AI Outlines`, `OLED Auto-Patrol` — zero NVR/server settings, zero Zoom Box button!).

### Direct Single-Camera Drag-to-Zoom & 1-Click Return Loop (Draft 4 & 5)
- **Zero Mode Switching — Single Camera Only**: Region zoom requires **no toolbar toggle** and is active **exclusively in Single Camera (`1`) view**.
- **Effortless 1-Click / 1-Drag Ergonomics Loop** (`>= 12px` drag threshold filters Magic Remote hand wobble):
  - `Multi-Cam Grid` —(single click tile)→ `Single 1×` —(drag >= 12px)→ `Zoomed ROI (up to 8×)` —(single click image)→ `Single 1×` —(single click image)→ `Multi-Cam Grid`.
  - No double-click required anywhere! While zoomed, users can re-drag for nested zoom up to `8×`, pan via draggable corner **Mini-Map Navigator** (or TV D-Pad), fine-adjust magnification via scroll wheel, or reset via single click / `Reset 1×` / `Esc` / `Back`. Leaving Single Camera view automatically resets zoom to `1×`.

---

## 7. Component Patterns & Shared Data Contract

### Bounding Box Overlays (Zero Clutter)
Instead of harsh solid rectangles obscuring faces and porches, Sauron renders thin **corner-bracket lock-on frames** tinted by the AI class accent (`--accent-face`, `--accent-person`, `--accent-vehicle`, `--accent-package`, `--accent-pet`) with a compact soft-tonal label tag (`Alex`, `Package`). Coordinates in `window.SAURON_DATA` (`window.VESPER_DATA`) use normalized `0–100%` values (`x, y, w, h`) measured directly against each photorealistic camera still.

### Capability-Driven Motion, Zones & Privacy Masks — Zero Phantom Options (Desktop Only)
Sauron strictly enforces a **Host × Camera Capability Matrix** inside `Settings → Cameras & Zones` so the UI NEVER displays controls that neither the local host hardware nor the camera supports:
- **Camera-Native ONVIF Motion Primary Wake Path**: On ONVIF-capable cameras (`cam.capabilities.onvifMotion === true`), **`Camera Native (ONVIF)`** handles idle motion monitoring at ~0% server CPU. When local AI compute is present (`hostSupportsLocalAi() === true`), Sauron unlocks **`Camera Native → Sauron AI`** (camera wakes local AI only on real motion), **`Sauron Sub-Stream Motion`**, and **`Always-On Local AI`**.
- **Strict Gating on Low-Power / No-AI Hosts (`Low-Power NAS`, `canRunLocalAi === false`)**:
  - **Motion Source**: Hides all server AI and server-motion options completely—showing **only `Camera Native (ONVIF)` + `Off`** on ONVIF cameras, or **`Continuous Only (No ONVIF Motion on Camera)` + `Off`** on basic RTSP-only cameras (`living-entry`).
  - **Zones & Privacy Masks**: When neither host compute (`canRunLocalAi === false`) nor the camera (`onvifIrregularZones === false`) supports irregular polygons, **`+ New Detection Zone` and irregular polygon drawing are completely hidden**. If the camera supports native ONVIF masks (`onvifPrivacyMask === true`), Sauron displays **only `+ Camera Privacy Block (Rect)`** (pushed natively to the camera at 0% server CPU); if not, mask creation buttons are hidden entirely with a calm zero-transcode recorder notice.
- **Irregular Click-to-Draw Authoring (When Host Compute Supports It)**: Inside `Settings → Cameras & Zones` (`Zones & Masks` tab), **`+ New Detection Zone`** and **`+ New Privacy Mask`** drop numbered glowing vertices (`3–20+` concave/convex points) with rubber-band tracking, magnetic start-vertex closing, and direct draggable vertex handles.
- **Hardware-Gated Recording & Quality (`Recording & Quality` tab)**: Splits cleanly via `#2` underline tabs for ONVIF camera-native encoder push + live `GB/day` & `30-day` storage estimator + `Apply to All Cameras`. Privacy Mask enforcement always offers `Live + AI + Export Burn-In (Zero-CPU)` and `Sync Native Camera Masks (ONVIF)`, while `Permanent Disk Burn-In (<hwEncoder.label>)` is **strictly gated** by `getDetectedHwEncoder()`—completely hidden on `CPU Only` / `Low-Power NAS` hosts (`hwEncoder === null`) and dynamically naming the detected encoder (`Intel QuickSync / VAAPI`, `NVIDIA NVENC`, or `Apple VideoToolbox`) when present.

### Honest Multi-Target Clip Export & User-Configurable Storage Directory
- **Configurable Recording & Export Paths**: Users define their own local or mounted recording folder (e.g. `/var/lib/sauron/recordings`, `/mnt/recordings/sauron`, `D:\SauronRecordings`, or `/Volumes/SauronVault/recordings`) inside `Settings → Streaming & Storage` with live disk free-space and read/write permission verification alongside continuous/smart-event retention rules.
- **Honest 3-Target LG webOS TV Export**: Engineering verification confirms stock LG Content Store and Dev Mode IPK apps run inside the webOS `jailer` sandbox, which blocks direct writes to `/tmp/usb/sda/sda1` (`EACCES`). Rooted TVs running **webOS Homebrew (`webosbrew`)** allow full R/W via `luna://org.webosbrew.hbchannel.service/exec` (FAT32/NTFS/exFAT on `HDD IN 5V 1A`). Sauron surfaces all three local targets cleanly:
  1. **NVR Storage Directory / Server USB** — 1-click direct server-side MP4 save into the user's configured export directory; works universally on **every stock non-rooted LG TV**.
  2. **TV USB Drive (`/tmp/usb/sda/sda1`)** — clearly badged `webOS Homebrew Bridge (Rooted)` with a concise stock-TV note.
  3. **Instant Phone Download (Offline LAN QR Code)** — renders a 100% local-network QR code directly on the TV screen to pull the MP4 clip straight to a phone with zero cloud transit.

### Dynamic Runtime Hardware Discovery (Zero Hardcoded Hardware)
Sauron never hardcodes specific user GPUs, TPUs, or NAS hostnames into the UI. On startup (and via **`Rescan Hardware`**), the **Sauron Compute Router** (`window.SAURON_DATA.hardwareDiscovery` / `window.VESPER_DATA.hardwareDiscovery`) probes whatever accelerators are physically present on the host machine—**CPU SIMD** (`AVX2`/`AVX-512`/`VNNI`/`ARM NEON`), **Intel QuickSync / OpenVINO iGPU**, **NVIDIA CUDA / TensorRT / NVDEC**, **Edge TPU / Hailo NPU**, **AMD ROCm**, or **Apple Silicon Metal / Neural Engine**—and renders **ONLY** the detected devices and valid compute modes for that host:
- **CPU-Only Machine**: Shows **only** Host CPU + `Pure CPU (Zero Accelerator)` mode (zero-decode `-c copy` 4K recording + motion-gated INT8 ONNX/OpenVINO inference; heavy VLM auto-paused).
- **Integrated GPU Host (e.g. Intel iGPU + CPU)**: Shows QuickSync/OpenVINO iGPU + CPU modes only.
- **Workstation w/ Discrete GPU + Edge TPU**: Dynamically unlocks `Hybrid (Edge TPU + GPU)`, `GPU Full Local AI` (NVDEC + TensorRT + local `Gemma 4` VLM & `SigLIP 2` semantic search), `Edge TPU Low-Power`, `Pure CPU`, and per-stage `Custom Routing` restricted strictly to detected hardware.
- **Apple Silicon Host**: Shows Apple Neural Engine / Metal (`CoreML`/`MLX`/`VideoToolbox`) + CPU modes only.
- **Merged Streaming Core**: `go2rtc v1.11.0` with zero-transcode video pass-through (`<150ms` RAM keyframe preroll live/seek start) and pure-Go `AAC-LC` audio bridging for LG webOS MSE compatibility.

### Production Surface File Architecture
- `web/styles/design-tokens.css` — Single source of truth for Obsidian Cinema dark & Daylight Studio light tokens, semantic colors, and motion primitives on Desktop/Web.
- `web/index.html`, `web/app.js`, `web/stream-player.js`, `web/styles.css` — Production Desktop & Web NVR SPA consuming live `/api/v1/*` and `/api/stream/*` endpoints.
- `tv-webos/index.html`, `tv-webos/tv-app.js`, `tv-webos/tv-stream-player.js`, `tv-webos/tv-styles.css` — Production LG webOS TV Companion App (strict ES5 / Chromium 38 safe Flexbox).
