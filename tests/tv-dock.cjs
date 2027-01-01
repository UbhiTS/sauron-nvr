const test = require("node:test");
const assert = require("node:assert/strict");
const { join } = require("node:path");
const { chromium } = require("playwright");

const tv = process.env.SAURON_TEST_TV_DIR || join(__dirname, "../tv-webos");
const cameras = [
  { id: "a", name: "Studio", model: "LNB8105X", recording: { audio: true } },
  { id: "b", name: "Hall", model: "LNB8105X", audioEnabled: true },
  { id: "c", name: "Garden", model: "Outdoor", recording: { audio: false }, audioEnabled: true },
];
const supported = { light: true, siren: true, talk: true };
const action = kind => `[data-action="solo-${kind}"]`;

async function openTV(t, overrides = {}) {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1920, height: 1080 }, serviceWorkers: "block" });
  const errors = [], writes = [], lookups = [];
  page.on("pageerror", error => errors.push(error.message));
  t.after(() => {
    assert.deepEqual(errors, []);
    assert.deepEqual(writes, [], "unexpected camera command or layout change");
  });
  page.setDefaultTimeout(4000);
  await page.addInitScript(() => {
    localStorage.setItem("sauron-tv-server", location.origin);
    if (!localStorage.getItem("sauron-tv-state")) localStorage.setItem("sauron-tv-state", JSON.stringify({ audioMuted: true })); // Earlier release.
  });
  await page.routeWebSocket("**/*", socket => socket.close());
  await page.route("**/*", route => {
    const req = route.request(), { pathname } = new URL(req.url());
    if (!["GET", "HEAD"].includes(req.method())) {
      writes.push([req.method(), pathname, req.postDataJSON()]);
      return route.fulfill({ json: req.postDataJSON() });
    }
    if (!pathname.startsWith("/api/")) return route.fulfill({ path: join(tv, pathname === "/" ? "index.html" : pathname) });
    if (pathname.endsWith("/controls")) {
      lookups.push(pathname);
      const allowed = /^\/api\/v1\/cameras\/[ab]\/controls$/.test(pathname);
      return route.fulfill({ json: allowed ? supported : { light: false, siren: false, talk: false } });
    }
    switch (pathname) {
      case "/api/v1/bootstrap": return route.fulfill({ json: {
        todayIso: "2026-12-24", serverNowSec: 64800, storage: {},
        cameras: cameras.map(c => ({ ...c, ...overrides[c.id] })),
        layoutPrefs: { layoutCameraSets: { 16: ["a", "b", "c"] }, updatedAtMs: 1 },
      } });
      case "/api/v1/rev": return route.fulfill({ status: 304 });
      case "/api/v1/timeline": return route.fulfill({ json: { segments: {}, events: [] } });
      case "/api/stream/snapshot": return route.fulfill({ path: join(tv, "icon-v6.png") });
      default: return route.fulfill({ status: 404 });
    }
  });
  await page.addInitScript(() => document.addEventListener("DOMContentLoaded", () => {
    window.SauronTvStream.createLivePlayer = ({ onStatus, videoEl, muted, onAutoplayMuted }) => {
      videoEl.muted = muted;
      window.forceMute = () => { videoEl.muted = true; onAutoplayMuted(); };
      window.reconnect = () => onStatus("reconnecting");
      onStatus("connecting");
      window.live = () => { videoEl.classList.add("is-playing"); onStatus("live"); };
      return { destroy() {}, setMuted(m) { videoEl.muted = m; }, kickIfStalled() {}, setPaused() {} };
    };
  }));
  await page.goto("http://sauron.test:8090/");
  await page.locator("#summonBarPill:not(.hidden)").waitFor();
  // Playwright's :visible includes elements with opacity 0, including faded
  // edge targets. Check the entire opacity chain instead.
  const shown = (arrows, warnings, speaker = warnings ? 1 : 0) => page.waitForFunction(([arrows, warnings, speaker]) => {
    const visible = selector => [...document.querySelectorAll(selector)].filter(el =>
      el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })).length;
    return visible("#soloNav .solo-arrow") === arrows && visible("#soloSpeaker") === speaker &&
      visible('#soloWarnings [data-action="solo-light"], #soloWarnings [data-action="solo-siren"]') === warnings;
  }, [arrows, warnings, speaker], { timeout: 4200 });
  const open = id => page.locator(`#videoStage [data-cam-id="${id}"]`).click();
  const live = async id => {
    assert.equal(await page.locator("#videoStage .cam-cell").getAttribute("data-cam-id"), id);
    await page.evaluate(() => window.live());
  };
  const top = () => page.mouse.move(960, 2);
  const center = () => page.mouse.move(960, 540);
  return { page, writes, lookups, shown, open, live, top, center };
}

test("TV uses embedded controls and keeps the speaker, player and timeline mute state in sync", async t => {
  const { page, open, live, shown, lookups } = await openTV(t, {
    a: { controls: supported }, b: { controls: { light: false, siren: false, talk: false } }, c: { controls: {} },
  });
  const speaker = page.locator("#soloSpeaker");
  const check = async muted => {
    assert.equal(await page.locator("#videoStage video").evaluate(video => video.muted), muted);
    assert.equal(await speaker.getAttribute("aria-label"), muted ? "Unmute audio" : "Mute audio");
    assert.equal(await speaker.getAttribute("aria-pressed"), String(muted));
    assert.doesNotMatch(await speaker.evaluate(el => getComputedStyle(el, "::after").content), /Stop/);
  };
  await open("a");
  await live("a");
  await shown(2, 2);
  await check(false);
  await speaker.click();
  await check(true);
  await page.evaluate(() => { window.oldFallback = window.forceMute; });
  await page.keyboard.press("PageUp");
  await live("b");
  await shown(2, 0, 1);
  await page.evaluate(() => window.oldFallback());
  await check(false);
  await page.locator(action("siren")).dispatchEvent("click"); // A hidden capability cannot fire.
  await speaker.click();
  await check(true);
  await page.keyboard.press("t");
  await page.locator("#cbAudioBtn").click();
  await check(false);
  await page.keyboard.press("m");
  await check(true);
  await page.keyboard.press("m");
  await check(false);
  await page.evaluate(() => window.forceMute());
  await check(true);
  assert.equal(await page.locator("#cbAudioBtn").getAttribute("aria-pressed"), "true");
  await page.keyboard.press("PageUp");
  await live("c");
  await shown(2, 0);
  await page.keyboard.press("m");
  assert.ok(await page.locator("#videoStage video").evaluate(video => video.muted));
  assert.deepEqual(lookups, []);
});

test("TV keeps built-in audio for incomplete device lists and hides only Listen when output is absent", async t => {
  const { page, open, live, shown } = await openTV(t, { a: { controls: supported } });
  await page.addInitScript(() => {
    const media = new EventTarget();
    let devices = [];
    media.enumerateDevices = async () => {
      if (!devices) throw new Error("Device enumeration blocked");
      return devices;
    };
    media.getUserMedia = () => { throw new Error("TV must never capture audio"); };
    Object.defineProperty(navigator, "mediaDevices", { value: media });
    HTMLMediaElement.prototype.setSinkId = () => { throw new Error("TV must keep its own audio route"); };
    window.outputs = list => { devices = list; media.dispatchEvent(new Event("devicechange")); };
  });
  await page.reload();
  await page.locator("#summonBarPill:not(.hidden)").waitFor();
  await open("a");
  await live("a");
  await shown(2, 2, 1);
  await page.keyboard.press("t");
  const timeline = page.locator("#cbAudioBtn");
  const videoMuted = () => page.locator("#videoStage video").evaluate(video => video.muted);
  const update = list => page.evaluate(next => window.outputs(next), list);
  const input = { kind: "audioinput", deviceId: "mic", label: "Microphone" };
  const output = { kind: "audiooutput" };
  assert.equal(await page.locator('#soloWarnings button').count(), 3);
  assert.equal(await page.locator('[data-action*="talk"]').count(), 0);
  for (const unknown of [[], [{ kind: "audioinput" }], null]) {
    await update(unknown);
    assert.equal(await timeline.count(), 1);
    assert.equal(await videoMuted(), false);
  }
  await update([input]);
  await shown(2, 2, 0);
  assert.equal(await timeline.count(), 0);
  await page.keyboard.press("m");
  assert.equal(await videoMuted(), true);
  await update([input, output]);
  await shown(2, 2, 1);
  assert.equal(await videoMuted(), false, "hidden shortcut had no effect");
  await timeline.click();
  await update([input]);
  await update([output]);
  assert.equal(await videoMuted(), true, "manual mute survives device changes");
});

test("TV saves the starting sound preference independently from the current camera's mute", async t => {
  const { page, open, live } = await openTV(t);
  const setting = page.getByRole("switch", { name: "Start single-camera views with sound" });
  const stored = () => page.evaluate(() => JSON.parse(localStorage.getItem("sauron-tv-state")));
  const checkSound = async on => {
    assert.equal(await page.locator("#videoStage video").evaluate(v => v.muted), !on);
    assert.equal(await page.locator("#soloSpeaker").getAttribute("aria-label"), on ? "Mute audio" : "Unmute audio");
  };
  const checkSetting = async on => {
    assert.equal(await setting.getAttribute("aria-checked"), String(on));
    assert.equal(await setting.locator(".pref-val").textContent(), on ? "On" : "Off");
    assert.ok(await setting.evaluate(el => el.scrollWidth <= el.clientWidth));
  };
  await page.keyboard.press("t");
  await page.locator("#cbDisplayBtn").click();
  await checkSetting(true);
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await checkSetting(false);
  assert.equal((await stored()).startSoloWithSound, false);
  await page.reload();
  await page.locator("#summonBarPill:not(.hidden)").waitFor();
  await open("a");
  await live("a");
  await checkSound(false);
  await page.locator("#soloSpeaker").click();
  await checkSound(true);
  assert.equal((await stored()).startSoloWithSound, false);
  assert.equal("audioMuted" in (await stored()), false);
  await page.keyboard.press("PageUp");
  await live("b");
  await checkSound(false);
  await page.keyboard.press("t");
  await page.locator("#cbDisplayBtn").click();
  await checkSetting(false);
  await setting.click();
  await checkSetting(true);
  await page.keyboard.press("Escape");
  await checkSound(false);
  await page.keyboard.press("PageDown");
  await live("a");
  await checkSound(true);
  await page.evaluate(() => window.forceMute());
  await checkSound(false);
  assert.equal((await stored()).startSoloWithSound, true);
  assert.equal("audioMuted" in (await stored()), false);
});

test("TV mute survives reconnects and seeks but never follows a new camera visit", async t => {
  const { page, open, live, shown } = await openTV(t);
  const muted = () => page.locator("#videoStage video").evaluate(video => video.muted);
  await page.evaluate(() => {
    window.seekMutes = [];
    window.SauronTvStream.createPlaybackPlayer = ({ videoEl, camId, muted, onSeekReady }) => {
      videoEl.muted = muted;
      return {
        loadAt() { window.seekMutes.push(videoEl.muted); onSeekReady(camId, true); },
        setMuted(m) { videoEl.muted = m; }, setPlaying() {}, destroy() {},
      };
    };
  });
  await open("a");
  await live("a");
  await shown(2, 2);
  assert.equal(await muted(), false);
  await page.locator("#soloSpeaker").click();
  await page.evaluate(() => window.reconnect());
  await live("a");
  assert.equal(await muted(), true);
  await page.keyboard.press("t");
  const seek = page.locator('[data-action="scrub"][data-delta="-15"]');
  await seek.click();
  await seek.click();
  assert.deepEqual(await page.evaluate(() => window.seekMutes), [true, true]);
  await page.locator("#cbLiveBtn").click();
  await live("a");
  assert.equal(await muted(), true);
  await page.keyboard.press("t");
  await page.locator("#soloNav .solo-arrow.next").click();
  await live("b");
  assert.equal(await muted(), false);
  await page.evaluate(() => window.forceMute());
  assert.equal(await muted(), true);
  await page.keyboard.press("Escape");
  assert.equal(await page.evaluate(() => "audioMuted" in JSON.parse(localStorage.getItem("sauron-tv-state"))), false);
  await open("b");
  await live("b");
  assert.equal(await muted(), false);
  await page.keyboard.press("m");
  await page.keyboard.press("Escape");
  await open("b");
  await live("b");
  assert.equal(await muted(), false);
});

test("TV only exposes the controls supported by the current camera", async t => {
  const { page, open, live, shown, lookups } = await openTV(t, {
    a: { recording: { audio: false }, controls: { light: true } },
    b: { audioEnabled: false, controls: { siren: true } },
  });
  await open("a");
  await live("a");
  await shown(2, 1, 0);
  assert.ok(await page.locator(action("siren")).isHidden());
  await page.keyboard.press("PageUp");
  await live("b");
  await shown(2, 1, 0);
  assert.ok(await page.locator(action("light")).isHidden());
  assert.deepEqual(lookups, []);
});

test("TV previews controls on each live switch and restores only the hovered controls", async t => {
  const { page, shown, open, live, top, center } = await openTV(t);
  await top();
  await shown(0, 0);
  await open("a");
  for (const id of ["a", "b"]) {
    if (id === "b") await page.locator("#soloNav .solo-arrow.next").click();
    await center();
    await shown(0, 0);
    await live(id);
    await shown(2, 2);
    const start = performance.now();
    await page.waitForFunction(() => [".solo-arrow", "#soloWarnings"].every(s => {
      const opacity = Number(getComputedStyle(document.querySelector(s)).opacity);
      return opacity >= 0.4 && opacity <= 0.55;
    }));
    assert.ok(performance.now() - start > 1850);
    await shown(0, 0);
    const elapsed = performance.now() - start;
    assert.ok(elapsed >= 2700 && elapsed < 3650, `preview faded after ${Math.round(elapsed)} ms`);
    await page.locator(action("siren")).dispatchEvent("click");
    await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  }
  await top();
  await shown(0, 2);
  await center();
  await shown(0, 0);
  for (const x of [8, 1912]) {
    await page.mouse.move(x, 540);
    await shown(1, 0);
    await center();
    await shown(0, 0);
  }
});

test("TV light and siren toggle on the same button without confirmation or hover activation", async t => {
  const { page, writes, open, live, top, center, shown } = await openTV(t);
  await open("b");
  await live("b");
  await shown(2, 2);
  assert.equal(await page.locator("#soloWarnings button").count(), 3);
  for (const kind of ["light", "siren"]) {
    await top();
    const button = page.locator(action(kind));
    await button.hover();
    assert.deepEqual(writes, []);
    await button.click();
    await center();
    await shown(0, 2);
    assert.equal(await button.getAttribute("aria-pressed"), "true");
    assert.equal(await button.getAttribute("aria-label"), "Stop " + kind);
    assert.match(await button.evaluate(el => getComputedStyle(el, "::after").content), /Stop/);
    assert.ok(await page.locator(action(kind === "light" ? "siren" : "light")).isEnabled());
    await button.click();
    await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
    assert.equal(await button.getAttribute("aria-pressed"), "false");
    assert.deepEqual(writes.splice(0), [true, false].map(active =>
      ["POST", "/api/v1/cameras/b/deterrence", { kind, active }]));
  }
});

test("TV can run both warnings, stop either independently and use Back to stop both", async t => {
  const { page, writes, open, live, shown } = await openTV(t, { a: { controls: supported } });
  const light = page.locator("#soloLight"), siren = page.locator("#soloSiren"), speaker = page.locator("#soloSpeaker");
  const check = async (lit, sounding, muted) => {
    await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
    assert.equal(await light.getAttribute("aria-pressed"), String(lit));
    assert.equal(await siren.getAttribute("aria-pressed"), String(sounding));
    assert.equal(await page.locator("#soloWarnings.is-busy").count(), Number(lit || sounding));
    assert.equal(await speaker.getAttribute("aria-pressed"), String(muted));
    assert.equal(await page.locator("#videoStage video").evaluate(v => v.muted), muted);
  };
  await open("a");
  await live("a");
  await shown(2, 2);
  await light.click();
  await siren.click();
  await check(true, true, false);
  await speaker.click();
  await check(true, true, true);
  await light.click();
  await check(false, true, true);
  await light.click();
  await siren.click();
  await check(true, false, true);
  await siren.click();
  await check(true, true, true);
  await page.keyboard.press("Escape");
  await check(false, false, true);
  assert.equal(await page.locator("#videoStage .cam-cell").getAttribute("data-cam-id"), "a");
  for (const kind of ["light", "siren"]) {
    assert.deepEqual(writes.filter(([, , body]) => body.kind === kind), [true, false, true, false].map(active =>
      ["POST", "/api/v1/cameras/a/deterrence", { kind, active }]));
  }
  assert.equal(writes.splice(0).length, 8);
});

test("TV Back stops a warning and switching before On completes stops only the original camera", async t => {
  const { page, writes, open, live, shown } = await openTV(t);
  await open("a");
  await live("a");
  await shown(2, 2);
  await page.locator(action("siren")).click();
  await page.keyboard.press("Escape");
  await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  assert.equal(await page.locator("#videoStage .cam-cell").getAttribute("data-cam-id"), "a");
  assert.deepEqual(writes.splice(0), [true, false].map(active =>
    ["POST", "/api/v1/cameras/a/deterrence", { kind: "siren", active }]));

  // Intercept just the first command. All subsequent writes use the usual mock.
  let start;
  await page.route("**/cameras/a/deterrence", route => { start = route; }, { times: 1 });
  const pending = page.waitForRequest("**/cameras/a/deterrence");
  const light = page.locator(action("light"));
  await light.click();
  const request = await pending;
  assert.equal(request.method(), "POST");
  assert.deepEqual(request.postDataJSON(), { kind: "light", active: true });
  await light.click();
  assert.ok(await light.isDisabled());
  assert.equal(await light.getAttribute("aria-label"), "Stopping light");
  const siren = page.locator(action("siren"));
  await siren.click();
  await page.waitForFunction(() => window.SauronTvPerf.snapshot().activeXhrs === 1);
  await page.keyboard.press("PageUp");
  await live("b");
  await shown(2, 2);
  await page.waitForFunction(() => window.SauronTvPerf.snapshot().activeXhrs === 1);
  assert.deepEqual(writes.splice(0), [true, false].map(active =>
    ["POST", "/api/v1/cameras/a/deterrence", { kind: "siren", active }]), "Only the pending light must wait for On");
  assert.equal(await light.getAttribute("aria-pressed"), "false");
  assert.ok(await light.isEnabled());
  await light.click();
  await page.waitForFunction(() => window.SauronTvPerf.snapshot().activeXhrs === 1);
  await start.fulfill({ json: { kind: "light", active: true } });
  await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  assert.deepEqual(writes.splice(0), [
    ["POST", "/api/v1/cameras/b/deterrence", { kind: "light", active: true }],
    ["POST", "/api/v1/cameras/a/deterrence", { kind: "light", active: false }],
  ]);
  assert.equal(await light.getAttribute("aria-pressed"), "true");
  await light.click();
  await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  assert.deepEqual(writes.splice(0), [["POST", "/api/v1/cameras/b/deterrence", { kind: "light", active: false }]]);
});

test("TV releases its warning indicator on rejection and cutoff without stopping another session", async t => {
  const { page, writes, open, live, shown } = await openTV(t);
  await open("b");
  await live("b");
  await shown(2, 2);
  const siren = page.locator(action("siren")), light = page.locator(action("light"));
  await page.evaluate(() => {
    const schedule = window.setTimeout;
    window.expirations = [];
    window.setTimeout = (fn, ms, ...args) => {
      if (ms === 10000) window.expirations.push(fn);
      return schedule(fn, ms, ...args);
    };
  });
  await light.click();
  await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  assert.deepEqual(writes.splice(0), [["POST", "/api/v1/cameras/b/deterrence", { kind: "light", active: true }]]);
  for (const [status, message] of [[403, "Recorder blocked siren on Hall"], [409, "Already in use on Hall"], [502, "Hall did not confirm siren"]]) {
    await page.route("**/cameras/b/deterrence", route => route.fulfill({ status }), { times: 1 });
    await siren.click();
    await page.getByText(message).waitFor();
    assert.equal(await siren.getAttribute("aria-pressed"), "false");
    assert.equal(await light.getAttribute("aria-pressed"), "true");
  }
  assert.deepEqual(writes, []);
  await siren.click();
  await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  await page.evaluate(() => {
    window.expirations[0](); // Light expires.
    window.expirations[1](); // A delayed timer for a previously rejected siren must do nothing.
  });
  assert.equal(await light.getAttribute("aria-pressed"), "false");
  assert.equal(await siren.getAttribute("aria-pressed"), "true");
  assert.equal(await page.locator("#soloWarnings.is-busy").count(), 1);
  await page.evaluate(() => window.expirations.at(-1)());
  assert.equal(await siren.getAttribute("aria-pressed"), "false");
  assert.equal(await page.locator("#soloWarnings.is-busy").count(), 0);
  assert.deepEqual(writes.splice(0), [["POST", "/api/v1/cameras/b/deterrence", { kind: "siren", active: true }]]);
});

test("TV hides warning actions on unsupported cameras and when switching to playback", async t => {
  const { page, shown, open, live, top } = await openTV(t);
  await open("c");
  await live("c");
  await top();
  await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  await shown(2, 0);
  await page.keyboard.press("PageUp");
  await live("a");
  await shown(2, 2);
  await page.keyboard.press("t");
  await page.locator('[data-action="scrub"][data-delta="-15"]').click();
  assert.equal(await page.evaluate(() => window.SauronTvPerf.snapshot().mode), "playback");
  await top();
  await shown(0, 0);
});

test("TV ignores delayed controls after navigating to a different camera", async t => {
  const { page, shown, open, live, top } = await openTV(t);
  let pending;
  await page.route("**/cameras/a/controls", route => { pending = route; });
  const requested = page.waitForRequest("**/cameras/a/controls");
  await open("a");
  await live("a");
  await requested;
  await shown(2, 0, 1);
  await page.keyboard.press("PageDown");
  await live("c");
  await pending.fulfill({ json: supported });
  await top();
  await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  await shown(2, 0);
});

test("TV hides the last camera's warning buttons when capability lookup fails", async t => {
  const { page, shown, open, live, top } = await openTV(t);
  await page.route("**/cameras/b/controls", route => route.fulfill({ status: 503 }));
  await open("a");
  await live("a");
  await shown(2, 2);
  const failed = page.waitForResponse("**/cameras/b/controls");
  await page.keyboard.press("PageUp");
  await live("b");
  await failed;
  await top();
  await page.waitForFunction(() => !window.SauronTvPerf.snapshot().activeXhrs);
  await shown(2, 0, 1);
});
