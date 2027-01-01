// Run with node --test tests/desktop.browser.cjs and Playwright's Chromium installed.
const test = require("node:test");
const assert = require("node:assert/strict");
const { join } = require("node:path");
const { chromium } = require("playwright");

test("desktop recovers from startup failure and reuses live wall streams and the correct timeline", async t => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1680, height: 980 } });
  page.setDefaultTimeout(5000);
  const errors = [], timeline = [], days = ["2026-12-10", "2026-12-09"];
  let boots = 0, eventSearches = 0, revision = 0, startedAtMs = 1, dense = false;
  const cameras = Array.from({ length: 14 }, (_, n) => ({ id: "c" + n, subUrl: "rtsp://test/sub" }));
  page.on("pageerror", e => errors.push(e.message));
  await page.clock.install({ time: new Date("2026-12-10T12:00:00") });
  await page.addInitScript(() => {
    Object.defineProperty(document, "hidden", { value: true, configurable: true });
    localStorage.setItem("sauron-web-layout", "16");
    window.EventSource = class extends EventTarget {
      constructor() { super(); this.readyState = 1; window.source = this; }
      close() { this.readyState = 2; }
    };
    window.live = new Set();
    window.SauronStreamPlayer = {
      attachLive(video, camId, opts) {
        const ctrl = {
          kind: "live", camId, streamSrc: opts.streamSrc, suspended: false,
          setSuspended(flag) { this.suspended = flag; }, setMuted() {}, catchUpLive() {},
          destroy() { live.delete(this); },
        };
        live.add(ctrl);
        return ctrl;
      },
      attachPlayback: (_, opts) => {
        window.playbackSec = opts.startSec;
        return { kind: "playback", destroy() {}, setPlaying() {}, setMuted() {}, setSpeed() {}, loadAt() {} };
      },
      setGroupSuspended: (_, flag) => live.forEach(c => c.setSuspended(flag)),
      catchUpGroup() {},
    };
  });
  await page.route("**/*", async route => {
    const req = route.request(), { pathname, searchParams } = new URL(req.url());
    if (pathname === "/stream-player.js") return route.fulfill({ body: "", contentType: "text/javascript" });
    if (pathname === "/api/v1/bootstrap" && !boots++) return route.fulfill({ status: 503, json: { error: "Retry startup" } });
    if (pathname === "/api/v1/timeline") {
      const date = searchParams.get("date"), ids = searchParams.get("cameras").split(",");
      const etag = '"' + date + ids.join(",") + revision + '"', conditional = req.headers()["if-none-match"];
      timeline.push({ date, conditional });
      if (etag === conditional) return route.fulfill({ status: 304 });
      const events = dense
        ? Array.from({ length: 10000 }, (_, i) => ({ id: String(i), cameraId: ids[i % ids.length], startSec: i * 8, durationSec: 5 }))
        : ids.map((cameraId, i) => ({ cameraId, startSec: (i === 3 ? 2 : i) * 1800 + 100, title: date + " " + cameraId }));
      return route.fulfill({ headers: { etag }, json: { events, segments: {} } });
    }
    if (pathname === "/api/v1/events") eventSearches++;
    if (pathname === "/api/v1/recordings/days") return route.fulfill({ status: 503, json: { error: "Index unavailable" } });
    if (pathname.startsWith("/api/")) return route.fulfill({ json: { cameras, days, events: [{ id: "e", title: "Motion", tags: ["garage"] }] } });
    return route.fulfill({ path: join(__dirname, "../web", pathname === "/" ? "index.html" : pathname) });
  });
  const hidden = value => page.evaluate(v => {
    Object.defineProperty(document, "hidden", { value: v, configurable: true });
    document.dispatchEvent(new Event("visibilitychange"));
  }, value);
  const beat = (segmentsRev, eventsRev) => page.evaluate(data => {
    source.dispatchEvent(new MessageEvent("heartbeat", { data: JSON.stringify(data) }));
  }, { segmentsRev, eventsRev, startedAtMs });
  const suspended = () => page.evaluate(() => [...live].filter(c => c.suspended).length);
  const waitForWall = () => page.waitForFunction(() => document.querySelectorAll(".tl-event-rect").length === 14);

  await page.goto("http://sauron.test/");
  assert.equal(boots, 0, "tabs opened in the background defer camera startup");
  await hidden(false);
  await page.getByText("Retry startup").waitFor();
  await page.clock.fastForward(5100);
  await waitForWall();
  assert.equal(await page.evaluate(() => [...live].filter(c => c.streamSrc.endsWith("_sub")).length), 14);
  await beat(1, 1);
  await page.locator(".cam-tile").first().click();
  await page.waitForFunction(() => document.querySelectorAll(".tl-event-rect").length === 1);
  await page.clock.fastForward(46000);
  assert.equal(await suspended(), 13);
  await hidden(true);
  await page.clock.fastForward(31000);
  assert.equal(await suspended(), 14);
  await hidden(false);
  assert.equal(await suspended(), 13);
  await page.locator(".cam-tile").first().click();
  await waitForWall();
  assert.equal(await suspended(), 0);
  assert.equal(timeline.at(-1).conditional, undefined);

  await page.locator("#btn-prev-day").click();
  await page.locator('.tl-event-rect[aria-label^="2026-12-09"]').first().waitFor();
  await page.locator("#btn-next-day").click();
  await page.locator('.tl-event-rect[aria-label^="2026-12-10"]').first().waitFor();
  const count = timeline.length;
  await beat(2, 1);
  await beat(3, 2);
  const refreshed = page.waitForResponse(r => r.url().includes("/timeline?") && r.status() === 304);
  await page.clock.fastForward(1200);
  await refreshed;
  assert.equal(timeline.length, count + 1);
  const marker = await page.locator(".tl-event-rect").first().elementHandle();
  revision++;
  const changed = page.waitForResponse(r => r.url().includes("/timeline?") && r.status() === 200);
  await beat(4, 2);
  await page.clock.fastForward(1200);
  await changed;
  await page.waitForFunction(() => SauronPerf.apis.at(-1).status === 200);
  assert.ok(await marker.evaluate(el => el.isConnected), "unchanged event markers survive segment-only updates");
  const afterRestart = page.waitForResponse(r => r.url().includes("/timeline?"));
  startedAtMs++;
  await beat(4, 2);
  await page.clock.fastForward(1200);
  await afterRestart;
  assert.equal(timeline.at(-1).conditional, undefined, "a recorder restart invalidates matching revision counters");
  await page.locator("#btn-tl-hide").click();
  await beat(5, 2);
  await page.clock.fastForward(31000);
  assert.equal(timeline.length, count + 3);
  await page.locator("#btn-show-timeline").click();

  await page.locator('[data-view="search"]').click();
  await page.locator(".clip-card").waitFor();
  assert.equal(await page.evaluate(() => live.size), 0);
  await beat(6, 2);
  await page.clock.fastForward(1200);
  assert.equal(eventSearches, 1);
  await page.locator("#search-input").fill("GARAGE motion");
  assert.equal(await page.locator(".clip-card").count(), 1);
  const thumbnail = page.locator(".clip-thumb img");
  await thumbnail.waitFor({ state: "attached" });
  await thumbnail.waitFor({ state: "hidden" });
  assert.equal(await thumbnail.getAttribute("src"), "/api/v1/events/e/thumb", "a missing event image should never request a live snapshot");
  await page.locator('[data-view="cameras"]').click();
  await waitForWall();
  await page.clock.fastForward(12 * 3600 * 1000);
  await page.locator('.tl-event-rect[aria-label^="2026-12-11"]').first().waitFor();
  await page.locator("#btn-prev-day").click();
  await page.locator('.tl-event-rect[aria-label^="2026-12-10"]').first().waitFor();
  assert.equal(await page.locator("#date-pill-label").textContent(), "Yesterday");
  await page.locator("#btn-next-day").click();
  await page.locator('.tl-event-rect[aria-label^="2026-12-11"]').first().waitFor();
  await page.clock.fastForward(12 * 3600 * 1000);
  const choices = page.getByRole("button", { name: /^2026-12-11 c/ });
  assert.equal(await choices.count(), 14);
  await choices.first().focus();
  await page.keyboard.press("ArrowRight");
  assert.equal(await page.evaluate(() => document.activeElement.dataset.evIdx), "1");
  await page.keyboard.press("Enter");
  assert.equal(await page.locator(".cam-tile").count(), 1);
  await page.locator("#btn-tl-live").click();
  await page.setViewportSize({ width: 1500, height: 900 });
  const bounds = await page.locator("#tl-markers").boundingBox();
  const clusterX = bounds.x + 5 + (bounds.width - 10) * 3700 / 86400;
  await page.mouse.move(clusterX, bounds.y + 7);
  await page.locator("#event-hover-card:not(.hidden)").waitFor();
  assert.equal(await page.locator(".ehc-cluster-row").count(), 2);
  const row = await page.locator(".ehc-cluster-row").last().boundingBox();
  await page.mouse.move(clusterX, row.y + row.height / 2, { steps: 40 });
  await page.mouse.click(clusterX, row.y + row.height / 2);
  assert.deepEqual(await page.locator(".cam-tile").evaluateAll(tiles => tiles.map(tile => tile.dataset.cam)), ["c3"]);
  await page.locator("#btn-tl-live").click();
  await page.mouse.click(clusterX, bounds.y + 7);
  assert.equal(await page.locator(".cam-tile").count(), 2);
  await page.locator("#btn-tl-live").click();
  const { x, y, width, height } = await page.locator("#tl-track-rail").boundingBox();
  await page.mouse.move(x + width * 0.1, y + height * 0.8);
  await page.mouse.down();
  await page.mouse.move(x + width * 0.25, y + height * 0.8, { steps: 4 });
  await page.mouse.up();
  const previous = page.locator("#btn-tl-win-prev");
  assert.match(await previous.getAttribute("title"), /^Previous 3h/);
  await page.mouse.wheel(0, -120);
  await page.waitForFunction(() => document.querySelector("#btn-tl-win-prev").title.startsWith("Previous 1h"));
  await page.locator('[data-tl-zoom="1440"]').click();
  const sec = await page.evaluate(() => {
    const { x, width } = document.querySelector("#tl-track-rail").getBoundingClientRect();
    const head = document.querySelector("#tl-playhead");
    const send = (type, ratio, pointerId = 1) => head.dispatchEvent(new PointerEvent(type, { pointerId, bubbles: true, clientX: x + ratio * width }));
    send("pointerdown", 0.5);
    send("pointermove", 0.4);
    send("pointerup", 0.3, 2);
    send("pointerup", 0.25);
    return window.playbackSec;
  });
  assert.ok(Math.abs(sec - 21600) < 60, "release position is applied before the next animation frame");
  await page.locator("#btn-tl-live").click();
  dense = true; revision++;
  await beat(7, 3);
  await page.clock.fastForward(1200);
  await page.locator('.tl-event-rect[aria-label^="Motion Detected"]').first().waitFor();
  await page.mouse.move(x + width / 2, y + height / 2);
  await page.mouse.wheel(0, -120);
  await page.waitForFunction(() => document.getElementById("tl-ev-layer").childElementCount > 5000);
  assert.ok(await page.locator("#tl-markers").evaluate(canvas => {
    const pixels = canvas.getContext("2d").getImageData(0, 0, canvas.width, canvas.height);
    return pixels.data.some(channel => channel > 0);
  }));
  assert.deepEqual(errors, []);
});

test("diagnostics drawer displays Browser and NVR Fleet bandwidth, H.265 vs H.264 comparison, and 1m graph", async t => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1680, height: 980 } });
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  const cameras = [
    { id: "c0", name: "Front Left", subUrl: "rtsp://test/sub0" },
    { id: "c1", name: "Backyard", subUrl: "rtsp://test/sub1" },
  ];
  await page.addInitScript(() => {
    localStorage.setItem("sauron-web-layout", "4");
    window.EventSource = class extends EventTarget {
      constructor() { super(); this.readyState = 1; }
      close() { this.readyState = 2; }
    };
    const stats = [
      { kind: "live", camId: "c0", streamSrc: "c0_sub", tier: "sub", status: "live", transport: "MSE", codec: "H.264", width: 704, height: 480, fps: 15, droppedFrames: 0, bps: 900000, avg1mBps: 880000, windowBytes: 6600000, totalBytes: 6600000, seriesBps: [850000, 900000], ttfbMs: 320, bufferSec: 0.62, reconnects: 0 },
      { kind: "live", camId: "c1", streamSrc: "c1", tier: "main", status: "live", transport: "MSE", codec: "HEVC", width: 3840, height: 2160, fps: 15, droppedFrames: 2, bps: 5400000, avg1mBps: 5200000, windowBytes: 39000000, totalBytes: 39000000, seriesBps: [5000000, 5400000], ttfbMs: 410, bufferSec: 0.71, reconnects: 1 },
    ];
    window.telemetryEvents = [];
    window.SauronStreamPlayer = {
      attachLive: (_, camId) => ({ kind: "live", camId, setSuspended() {}, setMuted() {}, catchUpLive() {}, destroy() {} }),
      attachPlayback: () => ({ kind: "playback", destroy() {}, setPlaying() {}, setMuted() {}, setSpeed() {}, loadAt() {} }),
      setTelemetryEnabled: (v) => window.telemetryEvents.push(Boolean(v)),
      setGroupSuspended() {}, catchUpGroup() {},
      getAllStats: () => stats,
      getBandwidthSummary: () => ({
        windowSec: 60, windowSpanSec: 2,
        series: [
          { t: 1, totalBps: 5850000, h265Bps: 5000000, h264Bps: 850000, otherBps: 0, bytes: 731250 },
          { t: 2, totalBps: 6300000, h265Bps: 5400000, h264Bps: 900000, otherBps: 0, bytes: 787500 },
        ],
        sessionBytes: { total: 45600000, h265: 39000000, h264: 6600000, other: 0 },
        totals: { totalBps: 6300000, avg1mBps: 6080000, h265Bps: 5400000, h264Bps: 900000, otherBps: 0, windowBytes: 45600000, windowH265Bytes: 39000000, windowH264Bytes: 6600000 },
      }),
    };
  });
  let sysRequests = 0;
  await page.route("**/*", async route => {
    const { pathname } = new URL(route.request().url());
    if (pathname === "/stream-player.js") return route.fulfill({ body: "", contentType: "text/javascript" });
    if (pathname === "/api/v1/system/bandwidth") {
      sysRequests++;
      return route.fulfill({
        json: {
          available: true, warming: false, windowSec: 60, sampleIntervalSec: 2, sampledAtMs: Date.now(),
          totals: {
            ingestBps: 13200000, avg1mIngestBps: 12800000, h265Bps: 11200000, h264Bps: 2000000, otherBps: 0,
            egressBps: 19500000, viewerEgressBps: 6300000, windowBytes: 96000000, windowH265Bytes: 81000000, windowH264Bytes: 15000000,
            windowSpanSec: 60, estGbPerDay: 138.2, h265Streams: 2, h264Streams: 2, h265AvgBps: 5600000, h264AvgBps: 1000000,
            h265Pixels: 2 * 3840 * 2160, h264Pixels: 2 * 704 * 480, recorderConsumers: 4, viewerConsumers: 2,
          },
          series: [
            { t: 1000, dtMs: 2000, totalBps: 12400000, h265Bps: 10500000, h264Bps: 1900000, otherBps: 0, egressBps: 18000000 },
            { t: 3000, dtMs: 2000, totalBps: 13200000, h265Bps: 11200000, h264Bps: 2000000, otherBps: 0, egressBps: 19500000 },
          ],
          cameras: [
            { camId: "c0", name: "Front Left", main: { codec: "H.265", width: 3840, height: 2160, bps: 4800000 }, sub: { codec: "H.264", width: 704, height: 480, bps: 900000 }, totalBps: 5700000, avg1mBps: 5600000, windowBytes: 42000000, estGbPerDay: 60.5, recorders: 2, viewers: 1, seriesBps: [5400000, 5700000], mainSeriesBps: [4600000, 4800000], subSeriesBps: [800000, 900000] },
            { camId: "c1", name: "Backyard", main: { codec: "H.265", width: 3840, height: 2160, bps: 6400000 }, sub: { codec: "H.264", width: 704, height: 480, bps: 1100000 }, totalBps: 7500000, avg1mBps: 7200000, windowBytes: 54000000, estGbPerDay: 77.8, recorders: 2, viewers: 1, seriesBps: [7000000, 7500000], mainSeriesBps: [5900000, 6400000], subSeriesBps: [1100000, 1100000] },
          ],
          health: { recordersActive: 4, recordersHealthy: 4, diskFreeBytes: 2968681394995, diskTotalBytes: 7806532263936, diskUsedPct: 62.0, snapHitPct: 96.4, goroutines: 42, sseClients: 1 },
        },
      });
    }
    if (pathname === "/api/v1/system/recording-stats") {
      return route.fulfill({
        json: {
          disk: {
            path: "/data/recordings", valid: true, writable: true, fs: "posix",
            freeBytes: 2968681394995, totalBytes: 7806532263936, usedBytes: 4837850868941, usedPct: 62.0,
            sauronBytes: 1500000000000, mainBytes: 1280000000000, subBytes: 220000000000, otherBytes: 3337850868941,
            reservePct: 10, reserveBytes: 780653226393, headroomBytes: 2188028168602,
            retentionDaysTarget: 30, segmentMinutes: 5, estDaysLeft: 14.5,
          },
          diskIo: { device: "dm-2", readBps: 524288, writeBps: 11534336, readIops: 4, writeIops: 88, busyPct: 24.5, queueDepth: 2 },
          totals: {
            totalBytes: 1500000000000, mainBytes: 1280000000000, subBytes: 220000000000,
            totalSegments: 15844, mainSegments: 7922, subSegments: 7922,
            last24hBytes: 150000000000, last24hMainBytes: 128000000000, last24hSubBytes: 22000000000,
            events24h: 42, avgContinuity24hPct: 99.6, motionListeners: 2,
            avgDailyBytes: 150000000000, recordedDays: 10, oldestDate: "2026-12-01", newestDate: "2026-12-10",
          },
          recorder: { activeWorkers: 4, healthyWorkers: 4, failingWorkers: 0, totalRestarts: 0, stallRestarts: 0, lastPruneRemoved: 12 },
          playbackCache: { memoryEntries: 18, diskHits: 71, prewarmed: 21 },
          daily: [
            { date: "2026-12-09", segments: 1500, mainBytes: 120000000000, subBytes: 20000000000, totalBytes: 140000000000 },
            { date: "2026-12-10", segments: 1600, mainBytes: 128000000000, subBytes: 22000000000, totalBytes: 150000000000 },
          ],
          cameras: [
            { camId: "c0", name: "Front Left", mainBytes: 580000000000, subBytes: 100000000000, totalBytes: 680000000000, last24hBytes: 68000000000, continuity24hPct: 99.8, events24h: 15, totalSegments: 7200, recordedHours: 240, oldestDate: "2026-12-01", newestDate: "2026-12-10", workersTotal: 2, workersHealthy: 2, workerRestarts: 0 },
            { camId: "c1", name: "Backyard", mainBytes: 700000000000, subBytes: 120000000000, totalBytes: 820000000000, last24hBytes: 82000000000, continuity24hPct: 99.4, events24h: 27, totalSegments: 8644, recordedHours: 240, oldestDate: "2026-12-01", newestDate: "2026-12-10", workersTotal: 2, workersHealthy: 2, workerRestarts: 0 },
          ],
        },
      });
    }
    if (pathname === "/api/v1/system/metrics") {
      return route.fulfill({
        json: {
          system: {
            available: true, windowSec: 60, sampleIntervalSec: 2, cpus: 4,
            cpuPct: 44.5, userPct: 28, sysPct: 16.5, iowaitPct: 4.2, containerCpuPct: 19.5,
            load1: 2.34, load5: 2.1, load15: 1.9,
            hostMemTotal: 4128768000, hostMemAvail: 1717986918,
            cgroupMemRss: 545259520, cgroupMemCache: 760217600, cgroupMemLimit: 1342177280,
            pidsCurrent: 96, pidsMax: 1024,
            diskDevice: "dm-2", diskReadBps: 524288, diskWriteBps: 11534336, diskReadIops: 4, diskWriteIops: 88, diskBusyPct: 24.5, diskQueueDepth: 2,
            series: [
              { t: 1000, cpuPct: 41, containerCpuPct: 18, iowaitPct: 3.5, diskReadBps: 400000, diskWriteBps: 10500000, diskBusyPct: 22 },
              { t: 3000, cpuPct: 44.5, containerCpuPct: 19.5, iowaitPct: 4.2, diskReadBps: 524288, diskWriteBps: 11534336, diskBusyPct: 24.5 },
            ],
          },
          runtime: { version: "v1.18.0", uptimeSec: 3720, go2rtcRestarts: 0, motionListeners: 14, sseClients: 1, goroutines: 180, heapAllocMb: 25.4, sysMb: 158, numGc: 40, gcPauseTotalMs: 85.2 },
          viewers: [{ client: "192.168.1.50", remoteIp: "192.168.1.50", protocol: "RTSP", streamCount: 2, streams: ["Front Left (Sub)", "Backyard (Sub)"], egressBps: 2100000 }],
          caches: {
            db: { dbBytes: 16777216, walBytes: 2097152, writerWaits: 3, writerWaitMs: 420 },
            go2rtc: { snapCacheEntries: 27, snapCacheBytes: 5242880, snapHits: 40, snapStaleHits: 10, snapMisses: 5, snapNativeHTTP: 45, snapFFmpegFallback: 0 },
            playbackIndex: { memoryEntries: 18, diskHits: 71, prewarmed: 21 },
            timelineCache: { entries: 4, maxSize: 16, bytes: 3900000 },
            frameCache: { hits: 12, misses: 2 },
            semaphores: { frameInUse: 0, frameCap: 3, h264InUse: 0, h264Cap: 2 },
          },
          routes: [{ route: "GET /api/v1/timeline", count: 12, p50Ms: 120.4, p95Ms: 245.2, maxMs: 310.1, errors: 0 }],
        },
      });
    }
    if (pathname.startsWith("/api/")) return route.fulfill({ json: { cameras, days: ["2026-12-10"], events: [], segments: {} } });
    return route.fulfill({ path: join(__dirname, "../web", pathname === "/" ? "index.html" : pathname) });
  });

  await page.goto("http://sauron.test/");
  await page.locator(".cam-tile").first().waitFor();
  assert.equal(sysRequests, 0, "zero system telemetry requests while drawer is closed");
  assert.deepEqual(await page.evaluate(() => window.telemetryEvents), []);
  assert.equal(await page.locator("#btn-rail-diagnostics").getAttribute("aria-pressed"), "false");
  await page.locator("#btn-rail-diagnostics").click();
  await page.locator("#perf-drawer:not(.hidden)").waitFor();
  assert.equal(await page.locator("#btn-rail-diagnostics").getAttribute("aria-pressed"), "true");
  assert.deepEqual(await page.evaluate(() => window.telemetryEvents), [true]);

  // Browser tab: default sorted by bitrate desc (Backyard 5.4M above Front Left 900k)
  await page.locator("#perf-drawer svg.perf-chart-svg").waitFor();
  const browserRows = await page.locator("#perf-drawer tbody tr.perf-cam-row .perf-cam-name").allTextContents();
  assert.deepEqual(browserRows, ["Backyard", "Front Left"]);
  const drawerText = await page.locator("#perf-drawer").textContent();
  assert.match(drawerText, /6\.30 Mb\/s/);
  assert.match(drawerText, /3840x2160/);
  assert.match(drawerText, /Rec:\s*4\/4/);

  // Focus a camera row on the chart, then clear focus
  await page.locator('#perf-drawer tr[data-perf-cam="c1"]').click();
  assert.match(await page.locator("#perf-drawer .perf-chart-hdr").textContent(), /Focused:\s*Backyard/);
  await page.locator('#perf-drawer [data-perf-clear-focus]').click();
  assert.match(await page.locator("#perf-drawer .perf-chart-hdr").textContent(), /Last 60s Browser Rx/);

  // Switch to NVR Fleet tab and verify H.265 vs H.264 efficiency & sorting
  await page.locator('#perf-drawer [data-perf-tab="fleet"]').click();
  const fleetText = await page.locator("#perf-drawer").textContent();
  assert.match(fleetText, /13\.20 Mb\/s/);
  assert.match(fleetText, /H\.265 is \d+\.\dx more efficient\/px/);
  const fleetRows = await page.locator("#perf-drawer tbody tr.perf-cam-row .perf-cam-name").allTextContents();
  assert.deepEqual(fleetRows, ["Backyard", "Front Left"]);

  // Click Camera header to sort ascending alphabetically
  await page.locator('#perf-drawer th[data-perf-sort="name"]').click();
  const sortedByName = await page.locator("#perf-drawer tbody tr.perf-cam-row .perf-cam-name").allTextContents();
  assert.deepEqual(sortedByName, ["Backyard", "Front Left"]);
  await page.locator('#perf-drawer th[data-perf-sort="name"]').click();
  const sortedByNameDesc = await page.locator("#perf-drawer tbody tr.perf-cam-row .perf-cam-name").allTextContents();
  assert.deepEqual(sortedByNameDesc, ["Front Left", "Backyard"]);

  // Switch to Disk & Rec tab and verify volume bar, daily SVG chart, and per-camera recording stats
  await page.locator('#perf-drawer [data-perf-tab="disk"]').click();
  await page.locator('#perf-drawer svg[aria-label="Daily recording storage chart"]').waitFor();
  const diskText = await page.locator("#perf-drawer").textContent();
  assert.match(diskText, /2\.70 TB/);
  assert.match(diskText, /15,844 segs/);
  assert.match(diskText, /99\.6% cont/);
  assert.match(diskText, /42 ev/);
  assert.match(diskText, /W 11\.0 MB\/s/);
  assert.match(diskText, /4\/4 OK/);
  assert.match(diskText, /~14\.5d free/);
  const diskRows = await page.locator("#perf-drawer tbody tr .perf-cam-name").allTextContents();
  assert.deepEqual(diskRows, ["Backyard", "Front Left"]);

  // Switch to System tab and verify CPU/iowait chart, Disk I/O chart, viewers, caches, and routes
  await page.locator('#perf-drawer [data-perf-tab="system"]').click();
  await page.locator('#perf-drawer svg[aria-label="Last 60 seconds CPU and iowait chart"]').waitFor();
  await page.locator('#perf-drawer svg[aria-label="Last 60 seconds Disk IO chart"]').waitFor();
  const sysText = await page.locator("#perf-drawer").textContent();
  assert.match(sysText, /44\.5%/);
  assert.match(sysText, /520 MB RSS/);
  assert.match(sysText, /W 11\.0 MB\/s/);
  assert.match(sysText, /96\/1024/);
  assert.match(sysText, /192\.168\.1\.21/);
  assert.match(sysText, /GET \/api\/v1\/timeline/);

  // Closing the drawer disables client telemetry immediately and clears rail active state
  await page.locator("#btn-rail-diagnostics").click();
  await page.locator("#perf-drawer.hidden").waitFor({ state: "attached" });
  assert.equal(await page.locator("#btn-rail-diagnostics").getAttribute("aria-pressed"), "false");
  assert.deepEqual(await page.evaluate(() => window.telemetryEvents), [true, false]);

  assert.deepEqual(errors, []);
});
