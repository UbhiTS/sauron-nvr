# Sauron NVR — Design System & Visual Architecture

**Sauron** is a 100% local Network Video Recorder and LG webOS TV companion experience designed around video-first clarity, low-glare dark surfaces, and crisp 10-foot TV ergonomics.

### Brand Emblem: The Fiery Eye of Sauron
- **Iconography**: Almond silhouette with a molten-gold → fiery-orange → deep-ember radial iris (`#fef08a → #f59e0b → #ea580c → #991b1b`) and a vertical slit pupil (`#050507`) rimmed in gold.
- **Usage**: Rendered in the Desktop `56px` rail emblem (`web/assets/sauron-eye-logo.png`), browser favicon, and the `#000000` OLED LG webOS Connect Splash Screen (`tv-webos/assets/sauron-eye-logo.png`).

---

## 1. Visual Design Principles

1. **Video First, Chrome Second**: Live and recorded video feeds occupy 90–100% of the viewport. Floating controls use dark obsidian HUD glass (`--hud-bg`) that recedes during passive viewing and appears on hover, pointer movement, or remote input.
2. **Architectural Restraint**: Elevation relies on subtle luminance steps (`#07090d` → `#0f131a` → `#161c26`) and precision `1px` hairlines (`--v-border`) rather than heavy borders or drop shadows.
3. **Semantic Clarity Under Glance**: Detection classes (Face, Person, Vehicle, Package, Pet) each map to one distinct accent color shared consistently across bounding brackets, timeline markers, and event filters.
4. **Honest Hardware Capability Gating**: UI controls only display capabilities that the host and camera actually support. If a browser lacks HEVC decoding for an H.265 stream, the tile displays a clear unsupported-codec notice rather than silently degrading.
5. **Dual Editorial Polarity**: **Obsidian Cinema** (default dark theme) optimizes low-glare monitoring and OLED contrast; **Daylight Studio** (`[data-theme="light"]`) uses clean light surfaces for daytime desktop review while keeping video HUD overlays dark for contrast over footage.

---

## 2. Color Token System

All desktop/web tokens are defined in [design-tokens.css](../web/styles/design-tokens.css), with Chromium 38-safe static equivalents in [tv-styles.css](../tv-webos/tv-styles.css) for the LG webOS TV app.

### Core Surfaces, Borders & Video HUD

| Token | Obsidian Cinema (`:root`) | Daylight Studio (`[data-theme="light"]`) | Usage |
| :--- | :--- | :--- | :--- |
| `--v-canvas` | `#07090d` | `#f2f4f8` | Primary application canvas |
| `--v-surface` | `#0f131a` | `#ffffff` | Cards, sidebars, settings panels |
| `--v-surface-2` | `#161c26` | `#e9edf4` | Nested panels and secondary controls |
| `--v-border` | `rgba(255, 255, 255, 0.08)` | `rgba(15, 23, 42, 0.085)` | Precision `1px` card & rail dividers |
| `--border-focus` | `rgba(56, 189, 248, 0.58)` | `rgba(2, 132, 199, 0.56)` | Keyboard & Magic Remote focus halos |
| `--hud-bg` | `rgba(8, 12, 19, 0.84)` | `rgba(8, 12, 19, 0.84)` | Floating camera HUDs & timeline dock over video |
| `--hud-bg-strong` | `rgba(8, 12, 19, 0.92)` | `rgba(8, 12, 19, 0.92)` | High-contrast video overlays & tooltips |
| `--hud-text` | `#f8fafc` | `#f8fafc` | Text and icons rendered over video HUDs |

### Text Hierarchy & Tonal Controls

| Token | Obsidian Cinema | Daylight Studio | Role |
| :--- | :--- | :--- | :--- |
| `--v-text` | `#f3f6fb` | `#0f172a` | Titles, camera names, primary metrics |
| `--v-text-2` | `#9aa7bc` | `#475569` | Descriptions, timestamps, filter labels |
| `--v-muted` | `#647187` | `#64748b` | Secondary metadata, keyboard hints |
| `--v-tonal-well` | `rgba(255, 255, 255, 0.06)` | `rgba(15, 23, 42, 0.06)` | Segmented control wells |
| `--v-tonal-btn` | `rgba(255, 255, 255, 0.08)` | `rgba(15, 23, 42, 0.07)` | Soft tonal action tiles |
| `--v-tonal-btn-hover` | `rgba(255, 255, 255, 0.15)` | `rgba(15, 23, 42, 0.13)` | Hover state for tonal tiles |
| `--v-tonal-active` | `rgba(56, 189, 248, 0.22)` | `rgba(2, 132, 199, 0.16)` | Active selected control state |
| `--v-tonal-menu` | `rgba(14, 19, 27, 0.96)` | `rgba(255, 255, 255, 0.98)` | Popovers and dropdown menus |

### Brand, Live Status & AI Detection Accents

| Token | Dark Hex | Light Hex | Semantic Meaning |
| :--- | :--- | :--- | :--- |
| `--v-primary` | `#38bdf8` | `#0284c7` | Primary interactive chrome, focus halo, active nav |
| `--v-live` | `#10b981` | `#059669` | Live stream indicator, healthy status |
| `--v-face` | `#a78bfa` | `#7c3aed` | Face detections & Face Vault |
| `--v-person` | `#38bdf8` | `#0284c7` | Person detections & person zones |
| `--v-vehicle` | `#f59e0b` | `#d97706` | Vehicle detections |
| `--v-package` | `#34d399` | `#059669` | Package / parcel detections |
| `--v-pet` | `#fb7185` | `#e11d48` | Pet detections |

---

## 3. Typography & Telemetry Precision

Sauron ships zero external font CDN dependencies and uses local system stacks:

- **UI Sans (`--v-font-sans`)**: `"SF Pro Display", "SF Pro Text", "Inter", -apple-system, BlinkMacSystemFont, "Segoe UI Variable", "Segoe UI", Roboto, Helvetica, Arial, sans-serif`
- **Technical Mono (`--v-font-mono`)**: `"JetBrains Mono", "SF Mono", "Cascadia Code", ui-monospace, Menlo, Monaco, Consolas, monospace`

All live timecodes, bitrates, FPS counters, and timeline timestamps use `font-variant-numeric: tabular-nums` so values never jitter horizontally during real-time updates.

---

## 4. Control Hierarchy, Compositing & Motion

- **Radius Tokens**:
  - `--v-r-ctrl: 7px` — soft tonal action buttons (`Export`, `LIVE`, `Cameras`, `Search`)
  - `--v-r-seg: 6px` — joined segmented layout & zoom switches (`1 | 2×2 | 3×3 | 4×4`, `24h | 6h | 1h | 15m`)
  - `--v-r-well: 9px` — outer wells around segmented controls
  - `--v-r-menu: 10px` — popovers, calendar picker, and floating menus
- **Hardware-Safe TV Compositing (Zero `backdrop-filter`)**:
  - LG webOS TV overlays strictly avoid `backdrop-filter: blur()` over `<video>` elements so hardware video planes stay zero-copy at 60 fps on TV ARM SoCs. Fast alpha translucency (`rgba(8, 12, 19, 0.84)`) with subtle borders keeps text legible without GPU readback stalls.
- **Motion & Accessibility**:
  - `--v-spring: cubic-bezier(0.22, 1, 0.36, 1)` drives smooth drawer and overlay transitions.
  - `@media (prefers-reduced-motion: reduce)` collapses animation and transition durations across the desktop UI.
  - Live scrub playhead updates and zoom/pan transforms animate via GPU-composited `transform` and `opacity` inside `requestAnimationFrame` without rebuilding the video grid DOM.

---

## 5. Desktop & LG webOS TV Surface Ergonomics

### Desktop & Web NVR (`web/`)
- **Slim `56px` Icon Rail (`--v-rail-w`)**: Three core views (`Cameras`, `Search`, `Settings`), plus on-demand `Diagnostics` (`Shift+D`), theme toggle, and TV companion shortcut (`/tv/`).
- **Four Grid Layouts**: `1` (Single 4K focus), `2×2`, `3×3`, and `4×4` with remembered preferred grid and custom camera ordering synced across clients.
- **Full-Width Canvas Timeline**: Color-coded motion/event markers rendered onto canvas for 60 fps panning and zooming (`24h | 6h | 1h | 15m`, wheel zoom anchored to cursor, drag-to-zoom range selection, frame stepping `,` / `.`, calendar day navigation, and Event Focus).
- **Cursor-Anchored Wheel Zoom & Drag Pan**: In single-camera view, scroll the wheel to zoom directly at the cursor (up to 8×), drag to pan, and use the corner mini-map or click/`Esc` to reset to 1×.

### LG webOS TV Companion (`tv-webos/`)
- **Read-Only Viewer & Exporter**: All server, storage, camera, and AI administration remains desktop-only. On-TV settings are limited to a compact local display preferences popover (`TV Stream Mode`, `AI Outlines`, `OLED Auto-Patrol`, `Start single-camera views with sound`, and `Switch Server`).
- **True-Black OLED Launch (`#000000`)**: Launches edge-to-edge (`100vw × 100vh`) with the bottom Cinema Bar hidden by default and a discreet bottom-right `Timeline` summon button.
- **10-Foot Hit Targets & Dual Input**: Controls maintain `>= 40–44px` hit targets for LG Magic Remote Air-Mouse pointers alongside full D-Pad (`Arrow` + `OK`), `Back` (`461`), wheel zoom/scrub, `CH ▲/▼` camera switching, and color shortcut keys (`Red` Live Wall, `Green` Search, `Yellow` Export, `Blue` AI Outlines).
- **Auto-Fading Live Controls**: Single-camera speaker, Light, and Siren controls fade cleanly after 3 seconds and reappear on pointer/remote movement.

---

## 6. Capability-Driven Controls & Hardware Discovery

Sauron queries `GET /api/v1/system/hardware` at startup and exposes only compute modes and controls backed by physically detected hardware:
- **Zero-Transcode Recorder-Only Hosts**: Hide server-side AI compute modes and irregular server polygon zones when no compatible local AI compute is available; rely on camera-native ONVIF/CGI motion detection.
- **Optional Local AI Hosts**: Dynamically surface detected **NVIDIA CUDA**, **AMD Radeon ROCm**, **Google Coral Edge TPU**, **Hailo NPU**, **Apple Silicon**, or **AVX2/NEON CPU** workers when connected.
- **Camera Capabilities**: Two-way **Talk**, **Light**, **Siren**, and **Listen** buttons appear dynamically based on probed camera and viewer capabilities.

---

## 7. Production File Architecture

- `web/styles/design-tokens.css` — Single source of truth for Obsidian Cinema dark and Daylight Studio light tokens.
- `web/index.html`, `web/app.js`, `web/stream-player.js`, `web/camera-controls.js`, `web/styles.css` — Production Desktop & Web NVR SPA consuming `/api/v1/*` and `/api/stream/*`.
- `tv-webos/index.html`, `tv-webos/tv-app.js`, `tv-webos/tv-stream-player.js`, `tv-webos/tv-styles.css`, `tv-webos/webOSTV.js` — Production LG webOS TV Companion App (strict ES5 / Chromium 38 compatible).
