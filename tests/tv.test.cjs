const test = require("node:test");
const assert = require("node:assert/strict");
const { join } = require("node:path");
const { chromium } = require("playwright");

const today = "2026-12-24";
const cameras = [{ id: "A", name: "Front" }, { id: "B", name: "Back" }];
const tv = process.env.SAURON_TEST_TV_DIR || join(__dirname, "../tv-webos");
const segments = { A: [{ startSec: 0, endSec: 64800 }] };
const events = [{ id: "e", cameraId: "B", startSec: 43200, durationSec: 180, title: "Delivery" }];

async function openTV(t, opts = {}) {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1920, height: 1080 } });
  const errors = [], days = [], seeks = [];
  const rev = { camerasRev: 1, eventsRev: 1, segmentsRev: 1, startedAtMs: 1 };
  page.on("pageerror", error => errors.push(error.message));
  t.after(() => assert.deepEqual(errors, []));
  page.setDefaultTimeout(4000);
  await page.addInitScript(() => {
    localStorage.setItem("sauron-tv-server", location.origin);
    window.close = () => {};
  });
  await page.route("**/*", route => {
    const { pathname, searchParams, hostname } = new URL(route.request().url());
    const other = hostname === "other.test";
    const headers = { "access-control-allow-origin": "*" };
    if (!pathname.startsWith("/api/")) return route.fulfill({ path: join(tv, pathname === "/" ? "index.html" : pathname) });
    const date = searchParams.get("date");
    const clock = { todayIso: today, serverNowSec: 64800 };
    switch (pathname) {
      case "/api/v1/bootstrap":
        return route.fulfill({ headers, json: { ...clock, cameras, storage: {}, days: [today, "2026-12-23"], layoutPrefs: { layoutCameraSets: {} } } });
      case "/api/v1/ping":
        return route.fulfill({ headers, json: { ...clock, cameraCount: 2, name: hostname } });
      case "/api/v1/cameras":
        return route.fulfill({ headers, json: { cameras } });
      case "/api/v1/rev":
        if (opts.unchanged) return route.fulfill({ status: 304 });
        return route.fulfill({ headers, json: { ...clock, ...rev } });
      case "/api/v1/timeline":
        days.push({ date, hostname, validator: route.request().headers()["if-none-match"] });
        if (opts.failure) return route.fulfill({ status: 503 });
        return route.fulfill({ json: { date, segments, events: date === today && !other ? opts.events || events : [] }, headers: { ...headers, etag: '"' + date + '"' } });
      case "/api/v1/recordings/frame":
        seeks.push([date, Number(searchParams.get("sec"))]);
        break;
      case "/api/stream/snapshot": break;
      default: return route.fulfill({ status: 404 });
    }
    return route.fulfill({ path: join(tv, "icon-v6.png") });
  });
  await page.goto("http://localhost:8090/");
  await page.waitForSelector("#summonBarPill:not(.hidden)");
  await page.keyboard.press("t");
  await page.waitForFunction(() => {
    const c = document.querySelector("#cbEvLayer");
    return c && c.getContext("2d").getImageData(c.width / 2, 8, 1, 1).data[3];
  });
  const track = page.locator("#cbTrack");
  await track.waitFor({ state: "visible" });
  await page.waitForFunction(() => !document.querySelector("#cinemaBar").getAnimations().length);
  const box = await track.boundingBox(), x = fraction => Math.round(box.x + box.width * fraction), y = box.y + 21;
  const drag = async (a, b, row = y) => {
    await page.mouse.move(x(a), row);
    await page.mouse.down();
    await page.mouse.move(x(b), row, { steps: 5 });
    await page.mouse.up();
  };
  const ticks = () => page.locator("#cbRuler span").allTextContents();
  const idle = () => page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  const wake = async () => {
    await page.evaluate(() => document.dispatchEvent(new Event("webOSRelaunch")));
    await idle();
  };
  return { page, x, y, drag, ticks, days, seeks, idle, wake, rev };
}

test("TV wheel zoom, event drag, fast release, reversal, cancellation and seek", async t => {
  const { page, x, y, drag, ticks, days, seeks } = await openTV(t);
  await page.mouse.move(x(0.5), y);
  await page.mouse.wheel(0, -120);
  await page.waitForFunction(() => document.querySelector("#cbRuler span").textContent !== "12 AM");
  const zoomed = await ticks();
  assert.equal(zoomed[3], "12 PM");
  await page.mouse.move(x(0.5), y - 12);
  await page.waitForSelector("#eventHoverCard:not(.hidden)");
  await drag(0.5, 0.75, y - 12);
  assert.notDeepEqual(await ticks(), zoomed);
  assert.equal(await page.locator("#cbTimeReadout").textContent(), "LIVE");
  assert.equal(await page.locator(".cam-cell").count(), 2);
  await drag(0.75, 0.5);
  assert.deepEqual(await ticks(), zoomed);
  await page.locator("#cbTrack").evaluate(el => {
    const r = el.getBoundingClientRect(), clientY = r.bottom - 2;
    el.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, clientX: r.left + 10, clientY }));
    window.dispatchEvent(new MouseEvent("mouseup", { clientX: r.right + 20, clientY: r.top - 35 }));
  });
  assert.equal((await ticks())[0], "12 AM");
  await page.mouse.move(x(0.2), y);
  await page.mouse.down();
  await page.evaluate(() => window.dispatchEvent(new Event("blur")));
  await page.mouse.up();
  assert.equal(days.length, 1);
  assert.equal(seeks.length, 0);
  await page.mouse.click(x(0.3), y);
  await page.waitForSelector("#cbLiveBtn");
  await page.keyboard.press("Space"); // Avoid counting normal playback refreshes as seek requests.
  assert.equal(await page.locator(".cam-cell").count(), 2);
  await page.waitForFunction(() => document.querySelector("#cbSeekingTag").style.display === "none");
  assert.equal(seeks.length, 2);
  assert.ok(Math.abs(seeks[0][1] - 0.3 * 47520) < 30);
  const h = await page.locator("#cbPlayhead").boundingBox();
  await page.mouse.move(h.x + 1, y);
  await page.mouse.down();
  await page.mouse.move(x(0.4), y, { steps: 5 });
  assert.equal(seeks.length, 2);
  await page.mouse.up();
  await page.waitForFunction(() => document.querySelector("#cbSeekingTag").style.display === "none");
  assert.ok(Math.abs(seeks.at(-1)[1] - 0.4 * 47520) < 30);
  const before = await page.locator("#cbTimeReadout").textContent(), requests = seeks.length;
  await drag(0.7, 0.35);
  assert.equal(seeks.length, requests);
  assert.equal(await page.locator("#cbTimeReadout").textContent(), before);
  assert.equal(await page.locator("#cbPlayBtn").textContent(), "▶");
});

test("TV motion events have keyboard access through a single tab stop", async t => {
  const { page } = await openTV(t, { events: [...events, { cameraId: "A", title: "Visitor", startSec: 45000 }] });
  const track = page.locator("#cbEvLayer");
  await track.focus();
  assert.match(await track.getAttribute("aria-label"), /Delivery on Back/);
  await page.keyboard.press("ArrowRight");
  assert.match(await track.getAttribute("aria-label"), /Visitor on Front/);
  await page.keyboard.press("ArrowLeft");
  await page.keyboard.press("Enter");
  await page.waitForSelector("#cbExitEventFocusBtn");
  assert.equal(await page.locator("#videoStage .cam-cell").getAttribute("data-cam-id"), "B");
});

test("TV retries failed refreshes, defers hidden updates and invalidates restarted servers", async t => {
  const opts = {};
  const { page, days, rev, wake, idle } = await openTV(t, opts);
  await wake();
  assert.equal(days.length, 1);
  rev.segmentsRev++;
  rev.eventsRev++;
  opts.failure = true;
  await wake();
  assert.equal(days.length, 2);
  opts.failure = false;
  opts.unchanged = true;
  await wake();
  assert.equal(days.length, 3);
  assert.equal(days.at(-1).validator, '"' + today + '"');
  opts.unchanged = false;
  await page.keyboard.press("t");
  rev.segmentsRev++;
  await wake();
  assert.equal(days.length, 3);
  await page.keyboard.press("t");
  await idle();
  assert.equal(days.length, 4);
  rev.startedAtMs++;
  await wake();
  assert.equal(days.length, 5);
  assert.equal(days.at(-1).validator, undefined);
});

test("TV browser exit fallback and a server switch with reused camera IDs", async t => {
  const { page, days, idle } = await openTV(t);
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  await page.locator('[data-action="confirm-exit-app"]').click();
  assert.equal(await page.locator(".cam-cell").count(), 2);
  await page.keyboard.press("t");
  await page.locator("#cbDisplayBtn").click();
  await page.locator('[data-action="open-server-splash"]').click();
  await idle();
  await page.locator("#tvServerAddrInput").fill("http://other.test:8090");
  await page.locator('[data-action="connect-manual-server"]').click();
  await page.waitForSelector("#summonBarPill:not(.hidden)");
  await page.keyboard.press("t");
  await idle();
  assert.equal(days.at(-1).hostname, "other.test");
  assert.equal(days.at(-1).validator, undefined);
  const motion = await page.locator("#cbEvLayer").evaluate(c => c.getContext("2d").getImageData(c.width / 2, 8, 1, 1).data[3]);
  assert.equal(motion, 0, "previous server's event cleared");
});

test("TV merges changes that arrive during a refresh and keeps panning local", async t => {
  const { page, days, idle, wake, rev, drag, seeks } = await openTV(t);
  await wake();
  const blocked = Promise.withResolvers();
  await page.route("**/api/v1/timeline?*", route => blocked.resolve(route), { times: 1 });
  const poll = async () => {
    const next = page.waitForResponse(r => r.url().endsWith("/api/v1/rev"));
    await page.evaluate(() => document.dispatchEvent(new Event("webOSRelaunch")));
    await next;
    await page.waitForFunction(() => window.SauronTvPerf.snapshot().activeXhrs === 1);
  };
  rev.segmentsRev++;
  await poll();
  const request = await blocked.promise;
  await page.locator('[data-win="3600"]').click();
  await drag(0.2, 0.6);
  rev.eventsRev++;
  await poll();
  rev.segmentsRev++;
  await poll();
  assert.equal(days.length, 1);
  assert.equal(seeks.length, 0);
  const next = page.waitForResponse(r => r.url().includes("/timeline?") && r.status() === 200);
  await request.fulfill({ status: 304 });
  await next;
  await idle();
  assert.equal(days.length, 2, "all newer revisions share a single follow-up");
  assert.equal(await page.locator(".cb-zoom-btn.active").textContent(), "1h");
});

test("TV day swipes keep live playback, evicted days refetch, and event clicks focus", async t => {
  const { page, y, drag, days, seeks } = await openTV(t);
  await drag(0.3, 0.1);
  assert.equal(days.length, 1);
  for (let i = 0; i < 8; i++) {
    await drag(0.35, 0.55);
    await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  }
  assert.equal(days[8].date, "2026-12-16");
  for (let i = 0; i < 8; i++) {
    await drag(0.55, 0.35);
    await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  }
  assert.equal(days.at(-1).date, today);
  assert.equal(days.at(-1).validator, undefined);
  assert.equal(seeks.length, 0);
  assert.equal(await page.locator("#cbTimeReadout").textContent(), "LIVE");
  await drag(0.5, 0.502, y - 12);
  await page.waitForSelector("#cbExitEventFocusBtn");
  assert.equal(await page.locator("#videoStage .cam-cell").getAttribute("data-cam-id"), "B");
});
