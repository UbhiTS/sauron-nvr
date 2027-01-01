// Run with node --test tests/web-navigation.browser.cjs and Playwright's Chromium installed.
const test = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const { chromium } = require("playwright");

async function navigationPage(t, getCameras, sets = {}) {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1480, height: 800 }, serviceWorkers: "block" });
  page.setDefaultTimeout(5000);
  await page.clock.setFixedTime(new Date("2026-12-10T12:00:00"));
  const errors = [], writes = [];
  page.on("pageerror", e => errors.push(e.message));
  await page.addInitScript(() => {
    localStorage.setItem("sauron-web-layout", "1");
    localStorage.setItem("sauron-web-unmuted", "false");
    localStorage.setItem("sauron-web-selected-cams", '["f"]');
    window.EventSource = class extends EventTarget {
      constructor() { super(); this.readyState = 1; window.source = this; }
      close() {}
    };
    window.live = new Set();
    window.SauronStreamPlayer = {
      attachLive(_, camId, { streamSrc, muted, onAutoplayMuted }) {
        const ctrl = { kind: "live", camId, streamSrc, muted, setMuted(m) { this.muted = m; },
          blockAudio() { this.muted = true; onAutoplayMuted(); },
          setSuspended() {}, catchUpLive() {}, destroy() { live.delete(this); } };
        live.add(ctrl);
        return ctrl;
      },
      attachPlayback(_, opts) {
        const { camId, dateIso, startSec, playing, speed, tier } = opts;
        window.playback = { camId, dateIso, startSec, playing, speed, tier, muted: opts.muted };
        queueMicrotask(() => opts.onSeekReady?.(opts.seekEpoch));
        return { kind: "playback", camId, setPlaying() {}, setMuted(m) { playback.muted = m; }, setSpeed() {}, loadAt() {}, destroy() {} };
      },
    };
  });
  await page.route("**/*", route => {
    const req = route.request(), { pathname, searchParams } = new URL(req.url());
    if (req.method() !== "GET") writes.push(pathname);
    if (pathname === "/stream-player.js") return route.fulfill({ body: "", contentType: "text/javascript" });
    if (pathname === "/api/v1/timeline") {
      const events = searchParams.get("cameras").split(",").map((cameraId, i) => ({ cameraId, title: "Event " + cameraId, startSec: 100 + i * 3600 }));
      return route.fulfill({ json: { events, segments: {} } });
    }
    const layoutPrefs = { layoutCameraSets: sets, updatedAtMs: 1 };
    if (pathname === "/api/v1/layout-prefs") return route.fulfill({ json: layoutPrefs });
    if (pathname.startsWith("/api/")) return route.fulfill({ json: {
      cameras: getCameras(), layoutPrefs, events: [{ id: "motion", cameraId: "f", dateIso: "2026-01-02", startSec: 5050 }],
    } });
    return route.fulfill({ path: join(__dirname, "../web", pathname === "/" ? "index.html" : pathname) });
  });
  return { page, errors, writes };
}

test("solo browsing uses a frozen wall order and returns to the local preferred grid", async t => {
  const preferred = ["c", "a", "g", "f", "e", "b", "d"];
  const sets = { 4: ["g", "missing", "b", "e", "g"], 9: ["e", "a", "b"], 16: preferred };
  let cameras = [..."abcdefg"].map(id => ({ id, status: id === "b" ? "offline" : "online", audioEnabled: id !== "b", subUrl: "rtsp://test/sub" }));
  const { page, errors, writes } = await navigationPage(t, () => cameras, sets);
  const tiles = page.locator(".cam-tile:not(.is-parked)");
  const check = async (size, ids) => {
    await page.locator("#video-grid.grid-" + size).waitFor();
    assert.deepEqual(await tiles.evaluateAll(els => els.map(el => el.dataset.cam)), ids);
  };
  const pick = async size => {
    await page.locator("#btn-cam-picker").click();
    await page.locator('[data-cam-layout="' + size + '"]').click();
  };
  const next = page.getByRole("button", { name: "Next camera" });
  const prev = page.getByRole("button", { name: "Previous camera" });
  const audible = () => page.evaluate(() => [...live].filter(c => !c.muted).map(c => c.streamSrc));
  const audioLabel = () => page.locator("#btn-audio-toggle").getAttribute("aria-label");
  await page.goto("http://sauron.test/");
  await check(16, preferred);
  assert.deepEqual(await audible(), []);
  await pick(4);
  await check(4, ["g", "b", "e"]);
  await tiles.first().click();
  await check(1, ["g"]);
  assert.deepEqual(await audible(), ["g"], "fresh solo ignores a stale saved mute");
  assert.equal(await audioLabel(), "Mute audio");
  await page.keyboard.press("m");
  assert.deepEqual(await audible(), []);
  await page.locator("#btn-tl-back").click();
  assert.equal(await page.evaluate(() => playback.muted), true);
  await page.locator("#btn-tl-live").click();
  assert.deepEqual(await audible(), [], "manual mute lasts across playback and return to live");
  const updateAudio = async enabled => {
    cameras.find(c => c.id === "g").audioEnabled = enabled;
    await page.evaluate(() => source.dispatchEvent(new Event("camera_health")));
    await page.locator("#btn-audio-toggle").waitFor({state: enabled ? "visible" : "hidden"});
  };
  await updateAudio(false);
  await updateAudio(true);
  assert.deepEqual(await audible(), [], "health refresh preserves mute");
  assert.equal(await next.evaluate(el => getComputedStyle(el).opacity), "0");
  await next.hover();
  await page.waitForFunction(() => getComputedStyle(document.querySelector(".solo-step:last-child")).opacity === "1");
  assert.equal(await prev.evaluate(el => getComputedStyle(el).opacity), "0");
  await next.click();
  await check(1, ["b"]); // offline
  await page.keyboard.press("m");
  assert.deepEqual(await audible(), [], "video-only camera stays muted");
  assert.ok(await page.locator("#btn-audio-toggle").isHidden());
  await page.evaluate(() => source.dispatchEvent(new MessageEvent("layout_prefs", {
    data: JSON.stringify({ layoutCameraSets: { 4: ["c", "d"] }, updatedAtMs: 2 }),
  })));
  await next.click();
  await check(1, ["e"]);
  assert.deepEqual(await audible(), ["e"]);
  await page.evaluate(() => [...live].find(c => c.streamSrc === "e").blockAudio());
  assert.equal(await audioLabel(), "Unmute audio");
  await page.locator("#btn-tl-back").click();
  assert.equal(await page.evaluate(() => playback.muted), true);
  await page.locator("#btn-tl-live").click();
  assert.deepEqual(await audible(), [], "autoplay fallback belongs to this visit");
  await next.focus();
  await page.keyboard.press("ArrowRight");
  await check(1, ["g"]);
  assert.deepEqual(await audible(), ["g"]);
  await page.keyboard.press("Shift+Tab");
  assert.ok(await prev.evaluate(el => el.matches(":focus-visible")));
  await page.keyboard.press("Space");
  await check(1, ["e"]);
  assert.equal(await page.evaluate(() => [...live].filter(c => !c.streamSrc.endsWith("_sub")).length), 1);
  await tiles.click();
  await check(16, preferred);
  assert.deepEqual(await audible(), []);

  // The local playback preference only applies at the start of a solo visit.
  const sound = page.getByRole("switch", { name: "Start single-camera views with sound" });
  const playbackSettings = async () => {
    await page.locator('[data-view="settings"]').click();
    await page.locator('[data-stab="streaming"]').click();
    await sound.waitFor();
  };
  await playbackSettings();
  assert.ok(await sound.isChecked(), "manual mute and browser fallback leave the default on");
  await sound.click();
  assert.ok(!await sound.isChecked());
  await page.locator('[data-view="cameras"]').click();
  await tiles.first().click();
  assert.deepEqual(await audible(), [], "sound preference applies to the next solo visit");
  await page.keyboard.press("m");
  assert.deepEqual(await audible(), ["c"]);
  await next.click();
  await check(1, ["a"]);
  assert.deepEqual(await audible(), [], "manual unmute does not change the default");
  await page.reload();
  await check(16, preferred);
  await page.locator("#btn-tl-back").click();
  await tiles.first().click();
  assert.equal(await page.evaluate(() => playback.muted), true, "recorded video uses the same default");
  await page.locator("#btn-tl-live").click();
  assert.deepEqual(await audible(), [], "start muted persists across reloads");
  await playbackSettings();
  assert.ok(!await sound.isChecked());
  await sound.press("Space");
  assert.ok(await sound.isChecked());
  await page.reload();
  await check(16, preferred);
  await tiles.first().click();
  assert.deepEqual(await audible(), ["c"], "enabling sound persists across reloads");
  await tiles.click();

  await pick(9);
  await page.keyboard.press("Escape");
  await check(16, preferred);
  await page.locator("#btn-cam-picker").click();
  await page.locator('[data-preferred-grid="9"]').click();
  await check(16, preferred);
  await page.keyboard.press("Escape");
  await page.reload();
  await check(9, sets[9]);
  await pick(1);
  await page.locator("#btn-rail-home").click();
  await check(9, sets[9]);

  await pick(4);
  await page.getByRole("button", { name: /^Event g/ }).press("Enter");
  await check(1, ["g"]);
  await page.locator("#btn-tl-play").click();
  await page.locator("#btn-tl-speed").click();
  await next.click();
  await check(1, ["b"]);
  const playback = await page.evaluate(() => window.playback);
  assert.ok(playback.muted, "video-only playback stays muted");
  assert.deepEqual([playback.startSec, playback.speed, playback.playing, playback.tier], [100, 2, false, "main"]);
  await page.getByText("Back to 3×3").click();
  await check(9, sets[9]);
  assert.equal(await page.evaluate(() => window.playback.startSec), 100);

  await page.locator('[data-view="search"]').click();
  await page.locator(".clip-card").click();
  await page.locator("#btn-clip-timeline").click();
  await check(1, ["f"]);
  await prev.click(); // search result outside the source wall
  await check(1, ["b"]);
  assert.deepEqual(await page.evaluate(() => [window.playback.dateIso, window.playback.startSec]), ["2026-01-02", 5050]);
  await page.keyboard.press("Escape");
  await check(9, sets[9]);
  await page.locator("#btn-tl-live").click();

  await tiles.first().click();
  await tiles.hover();
  await page.mouse.wheel(0, -120);
  await page.locator(".zoom-hud").waitFor();
  await tiles.click();
  await check(1, ["e"]);
  assert.equal(await page.locator(".zoom-hud").count(), 0);
  await page.locator("#btn-fullscreen").click();
  await tiles.hover();
  await page.mouse.wheel(0, -120);
  await page.locator(".zoom-hud").waitFor();
  await page.keyboard.press("Escape");
  assert.equal(await page.locator(".zoom-hud").count(), 0);
  assert.equal(await page.locator(".is-fullscreen").count(), 1);
  await page.keyboard.press("Escape");
  await check(1, ["e"]);
  assert.equal(await page.locator(".is-fullscreen").count(), 0);
  await page.keyboard.press("Escape");
  await check(9, sets[9]);
  await tiles.first().click();
  cameras = cameras.filter(c => c.id !== "e" && c.id !== "b");
  await page.evaluate(() => source.dispatchEvent(new Event("camera_health")));
  await page.locator('.single-zoomable[data-cam="a"]').waitFor();
  assert.equal(await next.count(), 0);
  await tiles.click();
  await check(9, ["a"]);
  await tiles.click(); // a one-tile wall is still a wall
  await check(1, ["a"]);
  await page.keyboard.press("Escape");
  await check(9, ["a"]);
  assert.deepEqual(writes, []);
  assert.deepEqual(errors, []);
});

test("Remote Controls saves normalized settings locally and checks a read-only HTTPS connection without capture", async t => {
  const { page, writes, errors } = await navigationPage(t, () => [{ id: "a", status: "online" }]);
  const endpoint = "/api/v1/system/control-proxy", local = "http://sauron.test", remote = "https://nvr.example.test";
  const requests = [], sockets = [];
  let proxy = { address: "", origin: "", talk: false, warnings: false };
  await page.route("**" + endpoint, route => {
    const req = route.request(), site = new URL(req.url()).origin, editable = site === local;
    requests.push([site, req.method()]);
    if (req.method() === "PUT" && editable) proxy = req.postDataJSON();
    else if (req.method() !== "GET") return route.fulfill({ status: 403 });
    return route.fulfill({ json: { editable, proxy } });
  });
  const testSocket = "wss://nvr.example.test" + endpoint + "/test";
  await page.routeWebSocket("**/*", socket => {
    sockets.push(socket.url());
    if (socket.url() !== testSocket) return socket.close();
    socket.onMessage(() => errors.push("Unexpected diagnostic payload"));
    socket.send(JSON.stringify({ ready: true }));
  });
  await page.addInitScript(worklet => {
    window.captureAttempts = 0;
    Object.defineProperty(navigator, "mediaDevices", { value: {
      async getUserMedia() { window.captureAttempts++; throw Error("Unexpected microphone capture"); },
    } });
    // Chromium's AudioWorklet loader bypasses page routes. Run the same source offline.
    window.AudioContext = class extends AudioContext {
      get audioWorklet() {
        return { addModule: async () => {
          const src = URL.createObjectURL(new Blob([worklet], { type: "text/javascript" }));
          try { await super.audioWorklet.addModule(src); } finally { URL.revokeObjectURL(src); }
        } };
      }
    };
  }, readFileSync(join(__dirname, "../web/camera-controls.js"), "utf8"));
  const address = page.locator("#proxy-address"), origin = page.locator("#proxy-origin");
  const talk = page.locator("#proxy-talk"), warnings = page.locator("#proxy-warnings");
  const save = page.locator("#proxy-save"), probe = page.locator("#proxy-test");
  const settings = async site => {
    await page.goto(site);
    await page.locator('[data-view="settings"]').click();
    await page.locator('[data-stab="remote"]').click();
    await address.waitFor();
  };
  await settings(local);
  assert.equal(await address.inputValue(), "");
  assert.equal(await origin.inputValue(), "");
  assert.ok(!await talk.isChecked() && !await warnings.isChecked());
  await address.fill("10.0.0.9");
  await origin.fill(remote + "/");
  await talk.click();
  assert.ok(await talk.isChecked() && !await warnings.isChecked());
  await warnings.click();
  assert.ok(await talk.isChecked() && await warnings.isChecked());
  const [put] = await Promise.all([
    page.waitForResponse(r => r.url() === local + endpoint && r.request().method() === "PUT"),
    save.click(),
  ]);
  assert.equal(put.status(), 200);
  assert.match(put.request().headers()["content-type"], /^application\/json/);
  assert.deepEqual(proxy, { address: "10.0.0.9", origin: remote, talk: true, warnings: true });
  await page.locator("#proxy-status").filter({hasText: /saved/i}).waitFor();
  assert.equal(await origin.inputValue(), remote);
  assert.equal(await page.evaluate(() => window.captureAttempts), 0);
  await settings(remote);
  assert.equal(await address.inputValue(), proxy.address);
  assert.equal(await origin.inputValue(), remote);
  assert.ok(await talk.isChecked() && await warnings.isChecked());
  assert.ok(!await address.isEditable() && !await origin.isEditable());
  assert.ok(await talk.isDisabled() && await warnings.isDisabled());
  assert.equal(await save.count(), 0);
  assert.deepEqual(sockets, []);
  await probe.click();
  await page.locator("#proxy-status").filter({ hasText: /verified|failed/i }).waitFor();
  assert.match(await page.locator("#proxy-status").textContent(), /connection and audio processor verified/i);
  assert.equal(await page.evaluate(() => window.captureAttempts), 0);
  assert.deepEqual(sockets, [testSocket]);
  assert.deepEqual(requests, [[local, "GET"], [local, "PUT"], [remote, "GET"]]);
  assert.deepEqual(writes, []);
  assert.deepEqual(errors, []);
});
