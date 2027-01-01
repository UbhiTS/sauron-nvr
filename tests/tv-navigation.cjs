const test = require("node:test");
const assert = require("node:assert/strict");
const { join } = require("node:path");
const { chromium } = require("playwright");

const tv = process.env.SAURON_TEST_TV_DIR || join(__dirname, "../tv-webos");
const { version } = require(join(tv, "appinfo.json"));
// Discovery, alphabetical, preferred and tapped grid orders deliberately differ.
const discovery = "PABCDGNMIKFLEJHO";
const walls = { 4: [..."DNBH"], 9: [..."KCAGMDHNF"], 16: [..."HFCDAELGKBIMNJOP"] };
const pref = key => `[data-action="preferred-grid"][data-layout="${key}"]`;
const arrow = dir => `#soloNav .solo-arrow[data-action="cycle-camera"][data-dir="${dir}"]`;

async function openTV(t, ids = discovery) {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1920, height: 1080 } });
  const errors = [], writes = [];
  page.on("pageerror", e => errors.push(e.message));
  t.after(() => {
    assert.deepEqual(errors, []);
    assert.deepEqual(writes, [], "navigation must not overwrite shared layout settings");
  });
  page.setDefaultTimeout(4000);
  const clock = { todayIso: "2026-12-24", serverNowSec: 64800 };
  const cameras = [...ids].map(id => ({ id, name: id }));
  const layoutPrefs = { layoutCameraSets: { ...walls }, updatedAtMs: 100 };
  let camerasRev = 1;
  await page.addInitScript(() => localStorage.setItem("sauron-tv-server", location.origin));
  await page.routeWebSocket("**/*", () => {});
  await page.route("**/*", route => {
    const req = route.request(), { pathname } = new URL(req.url());
    if (req.method() !== "GET" && req.method() !== "HEAD") writes.push([req.method(), pathname]);
    if (!pathname.startsWith("/api/")) return route.fulfill({ path: join(tv, pathname === "/" ? "index.html" : pathname) });
    switch (pathname) {
      case "/api/v1/bootstrap": return route.fulfill({ json: { ...clock, cameras, layoutPrefs, days: [clock.todayIso], storage: {} } });
      case "/api/v1/rev": return route.fulfill({ json: { ...clock, camerasRev, layoutRev: layoutPrefs.updatedAtMs, segmentsRev: 1 } });
      case "/api/v1/cameras": return route.fulfill({ json: { cameras } });
      case "/api/v1/layout-prefs": return route.fulfill({ json: layoutPrefs });
      case "/api/v1/timeline": return route.fulfill({ json: { segments: {}, events: [] } });
      case "/api/v1/recordings/frame":
      case "/api/stream/snapshot": return route.fulfill({ path: join(tv, "icon-v6.png") });
      default: return route.fulfill({ status: 404 });
    }
  });
  const ready = () => page.waitForSelector("#summonBarPill:not(.hidden)");
  await page.goto("http://localhost:8090/");
  await ready();
  const cells = page.locator("#videoStage .cam-cell");
  async function view(expected) {
    const ids = Array.isArray(expected) ? expected : [expected];
    assert.deepEqual(await cells.evaluateAll(list => list.map(el => el.dataset.camId)), ids);
    assert.equal(await page.locator("#videoStage video").count(), ids.length === 1 ? 1 : 0);
    if (ids.length === 1) assert.equal(await page.locator("#videoStage.grid-1").count(), 1);
  }
  async function menu() {
    await page.keyboard.press("t");
    await page.locator('[data-action="toggle-cameras"]').click();
  }
  async function done() {
    await page.locator('#camerasPopover [data-action="close-popovers"]').click();
    await page.keyboard.press("t");
  }
  async function back() {
    // The LG remote sends 461, while desktop keyboard tests normally send Escape.
    const handled = await page.evaluate(() => !document.body.dispatchEvent(new KeyboardEvent("keydown", { keyCode: 461, bubbles: true, cancelable: true })));
    assert.ok(handled);
  }
  async function refresh(endpoint, change) {
    const wake = () => page.evaluate(() => document.dispatchEvent(new Event("webOSRelaunch")));
    await wake();
    await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
    change();
    const changed = page.waitForResponse(r => r.url().endsWith("/api/v1/" + endpoint));
    await wake();
    await changed;
    await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  }
  const remove = id => refresh("cameras", () => {
    cameras.splice(cameras.findIndex(c => c.id === id), 1);
    camerasRev++;
  });
  const reorder = (key, ids) => refresh("layout-prefs", () => {
    layoutPrefs.layoutCameraSets[key] = ids;
    layoutPrefs.updatedAtMs++;
  });
  return { page, cells, ready, view, menu, done, back, remove, reorder };
}

// Keep the real grid, cached thumbnails, controls and transitions. Only the
// live decoder is controlled so events can arrive synchronously or out of order.
async function controlLive(page) {
  await page.evaluate(() => {
    window.visits = [];
    window.SauronTvStream.createLivePlayer = ({ onStatus, posterEl, videoEl }) => {
      const visit = { destroyed: false, hasPoster: !!posterEl, onStatus };
      visits.push(visit);
      onStatus("connecting");
      if (window.instantLive) {
        videoEl.classList.add("is-playing");
        onStatus("live");
      }
      return { destroy() { visit.destroyed = true; }, setMuted() {}, setPaused() {}, kickIfStalled() {} };
    };
  });
  return (index, status) => page.evaluate(([i, s]) => visits[i].onStatus(s), [index, status]);
}

async function checkPulse(target) {
  const image = target.locator("img.cam-lens-emblem");
  assert.equal(await image.count(), 1);
  assert.ok(await image.evaluate(async img => {
    await img.decode();
    return img.naturalWidth > 0 && img.currentSrc.endsWith("/assets/titanium-pulse.webp");
  }));
  assert.doesNotMatch(await target.locator(".cam-loading-placeholder").evaluate(el =>
    getComputedStyle(el, "::after").animationName), /eye-glow/);
}

test("TV Titanium Eye follows the selected tile and ignores stale visits during navigation and Back", async t => {
  const { page, cells, view, back } = await openTV(t);
  const emblems = page.locator("#videoStage.grid-16 .cam-lens-emblem");
  assert.equal(await emblems.count(), 32, "loading/offline and missing-recording placeholders on all 16 tiles");
  assert.ok(await emblems.evaluateAll(list => list.every(img => img.src.endsWith("/assets/titanium-lens.png"))));
  const status = await controlLive(page);
  const transition = page.locator(".solo-transition");
  const tile = cells.nth(5);
  await tile.locator(".cam-img.is-loaded").waitFor();
  const before = await tile.boundingBox();
  await tile.click();
  await view("E");
  const target = page.locator(".solo-transition.grid-16 .eye-target");
  assert.equal(await target.count(), 1);
  assert.equal(await transition.locator('img[src*="sauron-eye-logo"],img[src*="splash-"]').count(), 0);
  const box = await target.boundingBox();
  assert.ok(Math.abs(box.x + box.width / 2 - before.x - before.width / 2) < 6);
  assert.ok(Math.abs(box.y + box.height / 2 - before.y - before.height / 2) < 6);
  await checkPulse(target);
  assert.equal(await transition.evaluate(el => getComputedStyle(el).pointerEvents), "none");
  assert.equal(await transition.getAttribute("aria-hidden"), "true");
  assert.equal(await transition.locator("video, [data-tv-focusable]").count(), 0);
  assert.equal(await cells.locator(".cam-img").evaluate(img => getComputedStyle(img).opacity), "0");
  assert.equal(await page.evaluate(() => visits[0].hasPoster), false, "do not enlarge a wall thumbnail");
  await status(0, "live");
  await transition.waitFor({ state: "detached" });

  for (const [dir, id] of [[1, "L"], [-1, "E"]]) {
    await page.locator(arrow(dir)).click();
    await view(id);
    await checkPulse(page.locator(".solo-transition.grid-1 .eye-target"));
  }
  await status(0, "live"); // Same camera, different player.
  await status(1, "reconnecting");
  assert.equal(await transition.count(), 1);
  await back();
  await view(walls[16]);
  assert.equal(await transition.count(), 0);
  assert.equal(await page.locator('img[src$="/titanium-pulse.webp"]').count(), 0);
  assert.ok(await page.evaluate(() => visits.every(v => v.destroyed)));
  await status(2, "connecting");
  await status(2, "live");
  assert.equal(await transition.count(), 0);
  await view(walls[16]);
  assert.equal(await cells.nth(5).locator(".cam-img").evaluate(img => getComputedStyle(img).opacity), "1");
});

test("TV Titanium Eye releases on immediate live success or a failed connection", async t => {
  const { page, cells, view, back } = await openTV(t);
  const status = await controlLive(page);
  const transition = page.locator(".solo-transition");
  // Fail the first request too, before the browser caches a successful decode.
  await page.route("**/assets/titanium-pulse.webp", route => route.fulfill({ status: 404 }));
  await page.evaluate(() => { window.instantLive = true; });
  await cells.first().click();
  await view("H");
  assert.equal(await transition.count(), 0);
  await page.evaluate(() => { window.instantLive = false; });
  await page.keyboard.press("ArrowRight");
  await view("F");
  assert.equal(await transition.count(), 1);
  const fallback = transition.locator('.eye-target img.cam-lens-emblem[src$="/titanium-lens.png"]');
  assert.ok(await fallback.evaluate(async img => { await img.decode(); return img.naturalWidth > 0; }));
  await status(1, "reconnecting");
  assert.equal(await transition.count(), 0);
  await back();
  await view(walls[16]);
});

test("TV Titanium Eye releases on a decoded recording, missing clip and Back during lookup", async t => {
  const { page, cells, view, back } = await openTV(t);
  const transition = page.locator(".solo-transition");
  const playback = "**/api/v1/recordings/play?**";
  let pending;
  await page.route(playback, route => { pending = route; });
  await page.keyboard.press("t");
  await page.locator('[data-action="scrub"][data-delta="-15"]').click();
  async function select(id) {
    const request = page.waitForRequest(playback);
    if (id === "H") await cells.first().click();
    else await page.keyboard.press("PageUp");
    const req = await request;
    await view(id);
    assert.equal(req.method(), "HEAD");
    assert.ok(pending.request() === req);
    assert.equal(await transition.count(), 1);
    return pending;
  }

  const first = await select("H");
  // Keep the real HEAD, seek barrier and error handling. Stand in for the
  // hardware decoder only, so setting src doesn't trigger a network fetch.
  const video = page.locator("#videoStage video");
  await video.evaluate(v => {
    Object.defineProperties(v, {
      src: { value: "", writable: true }, currentTime: { value: 0, writable: true },
      videoWidth: { value: 1920 }, readyState: { value: 3 },
    });
    v.play = () => Promise.resolve();
  });
  const sec = Number(new URL(first.request().url()).searchParams.get("sec"));
  await first.fulfill({ status: 200, headers: { "X-Sauron-Segment-Start-Sec": String(sec - 10) } });
  await page.waitForFunction(() => document.querySelector("#videoStage video").src);
  assert.equal(await transition.count(), 1, "metadata alone must not uncover the video");
  await video.dispatchEvent("loadedmetadata");
  await video.dispatchEvent("loadeddata");
  await transition.waitFor({ state: "detached" });

  const missing = await select("F");
  await missing.fulfill({ status: 404 });
  await transition.waitFor({ state: "detached" });
  const next = await select("C");
  const aborted = page.waitForEvent("requestfailed", req => req === next.request());
  await back();
  await aborted;
  await view(walls[16]);
  assert.equal(await transition.count(), 0);
  assert.equal(await page.evaluate(() => window.SauronTvPerf.snapshot().mode), "playback");
});

test("TV preferred wall survives a solo reload and grid changes stay local", async t => {
  const { page, cells, ready, view, menu, done } = await openTV(t);
  await view(walls[16]);
  await menu();
  assert.equal(await page.locator(pref(16)).getAttribute("aria-pressed"), "true");
  await page.locator(pref(9)).click();
  assert.equal(await page.locator(pref(9)).getAttribute("aria-pressed"), "true");
  assert.equal(await page.locator(pref(16)).getAttribute("aria-pressed"), "false");
  await view(walls[16]);
  await page.locator('[data-action="preset-layout"][data-layout="4"]').click();
  await done();
  await view(walls[4]);
  await cells.first().click();
  await view("D");
  await page.reload();
  await ready();
  await view(walls[9]);
  await menu();
  assert.equal(await page.locator(pref(9)).getAttribute("aria-pressed"), "true");
  await page.locator(pref(4)).click();
  await done();
  await page.reload();
  await ready();
  await view(walls[4]);
});

test("TV edge arrows and remote cycle the tapped grid in order, Back and tap restore the preferred wall", async t => {
  const { page, cells, view, menu, done, back } = await openTV(t);
  await menu();
  await page.locator('[data-action="preset-layout"][data-layout="4"]').click();
  await done();
  assert.equal(await page.locator("#soloNav .solo-arrow:visible").count(), 0);
  await cells.first().click();
  await view("D");
  assert.equal(await page.locator("#soloNav .solo-arrow:visible").count(), 2);
  for (const dir of [-1, 1]) {
    assert.equal(await page.locator(arrow(dir)).evaluate(el => getComputedStyle(el).opacity), "0");
  }
  for (const [dir, id] of [[-1, "H"], [1, "D"], [1, "N"]]) {
    const button = page.locator(arrow(dir));
    const box = await button.boundingBox();
    assert.ok(box && Math.abs(box.y + box.height / 2 - 540) < 50, "arrows centered at screen edges");
    const x = box.x + box.width / 2;
    assert.ok(dir === -1 ? x < 140 : x > 1780);
    await page.mouse.move(x, 540);
    await page.waitForFunction(sel => Number(getComputedStyle(document.querySelector(sel)).opacity) > 0.5, arrow(dir));
    await page.mouse.click(x, 540);
    await view(id);
  }
  for (const [key, id] of [["ArrowRight", "B"], ["ArrowLeft", "N"], ["PageDown", "D"], ["PageUp", "N"]]) {
    await page.keyboard.press(key);
    await view(id);
  }
  await back();
  await view(walls[16]);
  assert.equal(await page.locator(".cam-cell.tv-focused").getAttribute("data-cam-id"), "N");
  await menu();
  await page.locator('[data-action="preset-layout"][data-layout="4"]').click();
  await done();
  await cells.last().click();
  await view("H");
  await cells.first().click();
  await view(walls[16]);
  await back();
  assert.ok(await page.locator("#exitModal").isVisible());
  const card = page.locator("#exitModal .exit-card");
  assert.equal(await card.locator(".exit-version").textContent(), "Sauron TV v" + version);
  assert.ok(await card.locator("img").evaluate(async img => { await img.decode(); return img.naturalWidth > 0; }));
  const logo = await card.locator(".exit-logo").boundingBox(), box = await card.boundingBox();
  assert.ok(logo.width >= box.width * 0.6);
  assert.ok(Math.abs(logo.x + logo.width / 2 - box.x - box.width / 2) < 1);
  assert.ok(await card.locator("#exitStayBtn.tv-focused").count());
  await back();
  assert.ok(await page.locator("#exitModal").isHidden());
});

test("TV camera menu and digital zoom take precedence over solo navigation", async t => {
  const { page, cells, view, menu, back } = await openTV(t);
  await cells.first().click();
  await view("H");
  await menu();
  assert.equal(await page.locator("#soloNav .solo-arrow:visible").count(), 0);
  await page.keyboard.press("ArrowRight");
  await back();
  assert.ok(await page.locator("#camerasPopover").isHidden());
  await page.keyboard.press("ArrowRight");
  await view("H");
  await page.keyboard.press("t");
  await page.mouse.move(960, 540);
  await page.mouse.wheel(0, -120);
  await page.waitForSelector(".cam-cell.is-zoomed");
  await page.keyboard.press("ArrowRight");
  await view("H");
  await back();
  assert.equal(await page.locator(".cam-cell.is-zoomed").count(), 0);
  await view("H");
  await back();
  await view(walls[16]);
});

test("TV deleting the active camera falls back to the preferred wall without stale tiles", async t => {
  const { cells, view, remove } = await openTV(t);
  await cells.first().click();
  await view("H");
  await remove("H");
  await view(walls[16].filter(id => id !== "H"));
});

test("TV keeps the current visit's order and picks up wall edits on return", async t => {
  const { page, cells, view, back, reorder } = await openTV(t);
  await cells.first().click();
  const reversed = walls[16].slice().reverse();
  await reorder(16, reversed);
  await view("H");
  await page.keyboard.press("PageUp");
  await view("F");
  await back();
  await view(reversed);
});

test("TV Back reaches the preferred live wall before offering exit", async t => {
  const { page, view, menu, done, back } = await openTV(t);
  await menu();
  await page.locator(pref(9)).click();
  await page.locator('[data-action="preset-layout"][data-layout="4"]').click();
  await done();
  await view(walls[4]);
  await back();
  await view(walls[9]);
  const exit = page.locator("#exitModal");
  assert.ok(await exit.isHidden());
  await page.keyboard.press("t");
  await page.locator('[data-action="scrub"][data-delta="-15"]').click();
  const status = () => page.evaluate(() => window.SauronTvPerf.snapshot().mode);
  assert.equal(await status(), "playback");
  for (let i = 0; i < 3; i++) {
    await back();
    assert.ok(await exit.isHidden(), "exit prompt opened before returning to live");
    if (await status() === "live" && await page.locator("#tvScreen.bar-hidden").count()) break;
  }
  await view(walls[9]);
  assert.equal(await status(), "live");
  assert.equal(await page.locator("#tvScreen.bar-hidden").count(), 1);
  await back();
  assert.ok(await exit.isVisible());
});

test("TV single-camera systems hide navigation and Back opens the exit prompt", async t => {
  const { page, view, back } = await openTV(t, "D");
  await view("D");
  assert.equal(await page.locator("#soloNav .solo-arrow:visible").count(), 0);
  await page.keyboard.press("PageUp");
  await view("D");
  await back();
  assert.ok(await page.locator("#exitModal").isVisible());
});
