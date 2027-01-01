const test = require("node:test");
const assert = require("node:assert/strict");
const { join } = require("node:path");
const { readFileSync } = require("node:fs");
const { runInNewContext } = require("node:vm");
const { chromium } = require("playwright");

function microphoneFrames(samples, sampleRate, boostDb) {
  const script = readFileSync(join(__dirname, "../web/camera-controls.js"), "utf8");
  let Processor;
  runInNewContext(script, { sampleRate, AudioWorkletProcessor: class {}, registerProcessor(_, P) { Processor = P; } });
  const processor = new Processor({ processorOptions: { boostDb } }), frames = [];
  processor.port = { postMessage: bytes => frames.push(Buffer.from(bytes)) };
  for (let i = 0; i < samples.length; i += 128) processor.process([[samples.subarray(i, i + 128)]]);
  return frames;
}

test("0 dB preserves 20 ms of signed 16 kHz PCM16LE at common capture rates", () => {
  for (const sampleRate of [8000, 16000, 44100, 48000]) {
    const samples = new Float32Array(sampleRate).fill(0.5);
    samples.fill(-1, sampleRate / 2);
    const frames = microphoneFrames(samples, sampleRate, 0);
    assert.equal(frames.length, 50);
    for (const [i, bytes] of frames.entries()) {
      assert.equal(bytes.length, 640);
      assert.equal(bytes.readInt16LE(0), i < 25 ? 16384 : -32768);
    }
  }
});

test("Talk boosts quiet speech after resampling and soft-limits peaks without delaying frames", () => {
  const samples = new Float32Array(960);
  // Three input samples per output. The last group averages to zero before limiting.
  [0, 1/32, -1/32, 0.5, -0.5, 1, -1].forEach((v, i) => samples.fill(v, i * 3, i * 3 + 3));
  samples.set([1, -0.5, -0.5], 21);
  for (const db of [undefined, 6, 12, 18]) {
    const frames = microphoneFrames(samples, 48000, db);
    assert.equal(frames.length, 1);
    assert.equal(frames[0].length, 640);
    const pcm = i => frames[0].readInt16LE(2 * i);
    assert.equal(pcm(0), 0);
    assert.equal(pcm(1), Math.round(1024 * 10 ** ((db ?? 12) / 20)));
    assert.equal(pcm(2), -pcm(1));
    assert.ok(pcm(3) > 0.75 * 32768 && pcm(3) < pcm(5) && pcm(5) < 0.98 * 32768);
    assert.equal(pcm(4), -pcm(3));
    assert.equal(pcm(6), -pcm(5));
    assert.equal(pcm(7), 0);
  }
});

test("Talk, Light and Siren can overlap and stop independently, including during microphone setup", async t => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(4500);
  const posts = [], errors = [];
  page.on("pageerror", err => errors.push(err.message));
  page.on("dialog", async dialog => { errors.push(dialog.message()); await dialog.dismiss(); });
  await page.addInitScript(worklet => {
    window.EventSource = class extends EventTarget { close() {} };
    window.SauronStreamPlayer = {
      attachLive(_, camId, opts) {
        queueMicrotask(() => opts.onState?.("live"));
        return { kind: "live", camId, setMuted(m) { window.muted = m; }, setSuspended() {}, catchUpLive() {}, destroy() {} };
      },
      attachPlayback(_, { camId }) {
        return { kind: "playback", camId, setPlaying() {}, setMuted() {}, setSpeed() {}, loadAt() {}, destroy() {} };
      },
    };
    window.stops = window.sends = window.socketCloses = 0;
    window.WebSocket = class {
      static OPEN = 1;
      readyState = 1;
      bufferedAmount = 0;
      constructor(url) { window.ws = this; this.url = url.href; }
      close() { window.socketCloses++; }
      send(data) {
        if (data.byteLength !== 640) return;
        window.sends++;
        window.sample = new DataView(data).getInt16(638, true);
      }
    };
    if (!navigator.mediaDevices) return;
    navigator.mediaDevices.enumerateDevices = async () => [{ kind: "audioinput" }, { kind: "audiooutput" }];
    navigator.mediaDevices.getUserMedia = ({ audio }) => new Promise(resolve => {
      window.requestedAGC = audio.autoGainControl;
      const tracks = [{ stop() { window.stops++; } }];
      window.permit = () => resolve({ getTracks: () => tracks, getAudioTracks: () => tracks });
    });
    window.AudioContext = class extends AudioContext {
      // Chromium fetches worklets outside Playwright's route interception. Use the same source offline.
      get audioWorklet() {
        return { addModule: async () => {
          const src = URL.createObjectURL(new Blob([worklet], { type: "text/javascript" }));
          try { await super.audioWorklet.addModule(src); } finally { URL.revokeObjectURL(src); }
        } };
      }
      createMediaStreamSource() {
        const signal = this.createConstantSource();
        signal.offset.value = 1 / 32;
        signal.start();
        return signal;
      }
    };
    const schedule = window.setTimeout;
    window.setTimeout = (fn, ms, ...args) => {
      if (ms === 10000) window.endPulse = fn;
      if (ms === 30000) window.endTalk = fn;
      return schedule(fn, ms, ...args);
    };
  }, readFileSync(join(__dirname, "../web/camera-controls.js"), "utf8"));
  await page.route("**/*", route => {
    const req = route.request(), path = new URL(req.url()).pathname;
    if (path === "/stream-player.js") return route.fulfill({ body: "", contentType: "text/javascript" });
    if (path.endsWith("/controls")) return route.fulfill({ json: path.endsWith("/a/controls") ? { talk: true, light: true, siren: true } : {} });
    if (path.endsWith("/deterrence")) {
      posts.push([path, req.postDataJSON()]);
      return route.fulfill({ json: {} });
    }
    if (path.startsWith("/api/")) return route.fulfill({ json: {
      cameras: [{ id: "a", name: "Studio", audioEnabled: true }, { id: "b", name: "Driveway", audioEnabled: false }], events: [], segments: {},
    } });
    return route.fulfill({ path: join(__dirname, "../web", path === "/" ? "index.html" : path) });
  });
  const dock = page.locator("#camera-controls button");
  const talk = page.locator('[data-kind="talk"]');
  await page.goto("https://sauron.test/");
  await page.locator(".cam-tile").first().waitFor();
  assert.equal(await dock.count(), 0);
  await page.locator('[data-view="settings"]').click();
  await page.locator('[data-stab="streaming"]').click();
  const boost = page.getByLabel("Talk microphone boost");
  assert.equal(await boost.inputValue(), "12");
  assert.deepEqual(await boost.locator("option").evaluateAll(opts => opts.map(o => o.value)), ["0", "6", "12", "18"]);
  await boost.selectOption("6");
  await page.reload();
  await page.locator('.cam-tile[data-cam="a"]').click();
  await talk.waitFor();
  assert.equal(await dock.count(), 4);
  const strip = page.locator("#camera-controls");
  const box = await strip.boundingBox();
  await page.mouse.move(box.x + box.width / 2, box.y + 210);
  const fade = opacity => page.waitForFunction(value =>
    [...document.querySelectorAll("#camera-controls, .solo-step")].every(el => getComputedStyle(el).opacity === value), opacity);
  await fade("1");
  const revealed = performance.now();
  await page.waitForFunction(() => [".solo-step", "#camera-controls"].every(s => {
    const opacity = Number(getComputedStyle(document.querySelector(s)).opacity);
    return opacity >= 0.4 && opacity <= 0.55;
  }));
  assert.ok(performance.now() - revealed > 1700);
  await fade("0");
  const elapsed = performance.now() - revealed;
  assert.ok(elapsed >= 2600 && elapsed < 3600, `preview faded after ${Math.round(elapsed)} ms`);
  await page.mouse.move(box.x + box.width / 2, box.y + 2);
  await page.waitForFunction(() => getComputedStyle(document.querySelector("#camera-controls")).opacity === "1");
  const speaker = page.locator("#solo-speaker");
  await speaker.click();
  assert.equal(await page.evaluate(() => muted), true);
  assert.equal(await page.locator("#btn-audio-toggle").getAttribute("aria-label"), "Unmute audio");
  await speaker.click();
  assert.equal(await page.evaluate(() => muted), false);
  for (const [kind, manual] of [["siren", true], ["light", true], ["siren", false]]) {
    const button = page.locator('[data-kind="' + kind + '"]');
    const sent = page.waitForResponse(r => r.url().endsWith("/deterrence"));
    await button.click();
    await sent;
    assert.equal(await button.getAttribute("aria-pressed"), "true");
    await page.mouse.move(box.x, box.y + 210);
    assert.equal(await strip.evaluate(el => el.classList.contains("is-active")), true);
    if (manual) await button.click();
    else await page.evaluate(() => endPulse());
    await page.locator('[data-kind="' + kind + '"][aria-pressed="false"]').waitFor();
    const expected = manual ? [true, false] : [true];
    assert.deepEqual(posts.splice(0), expected.map(active => ["/api/v1/cameras/a/deterrence", { kind, active }]));
  }
  const light = page.locator('[data-kind="light"]'), siren = page.locator('[data-kind="siren"]');
  const pressed = () => dock.evaluateAll(bs => bs.filter(b => b.getAttribute("aria-pressed") === "true").map(b => b.dataset.kind));
  const warning = async button => {
    const response = page.waitForResponse(r => r.url().endsWith("/deterrence"));
    await button.click();
    await response;
  };
  await warning(light);
  await talk.click();
  await warning(siren);
  assert.deepEqual(await pressed(), ["talk", "light", "siren"]);
  await talk.click();
  await page.evaluate(() => permit());
  await page.waitForFunction(() => stops === 1);
  assert.equal(await page.evaluate(() => !!window.ws), false);
  assert.deepEqual(await pressed(), ["light", "siren"]);
  await talk.focus();
  await page.keyboard.press("Space");
  assert.equal(await speaker.isDisabled(), true);
  await page.evaluate(() => permit());
  await page.waitForFunction(() => !!window.ws);
  assert.equal(await page.evaluate(() => ws.url), "wss://sauron.test/api/v1/cameras/a/talk");
  assert.deepEqual(await page.evaluate(() => [sends, muted]), [0, true]);
  await page.evaluate(() => ws.onmessage({ data: '{"ready":true}' }));
  await page.waitForFunction(() => sends > 0);
  assert.deepEqual(await page.evaluate(() => [requestedAGC, sample]), [true, Math.round(1024 * 10 ** (6 / 20))]);
  assert.equal(await talk.getAttribute("aria-label"), "Stop talking");
  await warning(light);
  assert.deepEqual(await pressed(), ["talk", "siren"]);
  const sentWhileTalking = await page.evaluate(() => sends);
  await warning(siren);
  await page.waitForFunction(n => sends > n, sentWhileTalking);
  assert.deepEqual(await pressed(), ["talk"]);
  await warning(siren);
  await warning(light);
  assert.deepEqual(await pressed(), ["talk", "light", "siren"]);
  assert.deepEqual(posts.splice(0).map(([, x]) => [x.kind, x.active]), [
    ["light", true], ["siren", true], ["light", false], ["siren", false], ["siren", true], ["light", true],
  ]);
  const cleanup = Promise.all(["siren", "light"].map(kind => page.waitForResponse(r =>
    r.url().endsWith("/deterrence") && r.request().postDataJSON().kind === kind)));
  await page.keyboard.press("ArrowRight");
  await cleanup;
  assert.deepEqual(posts.splice(0).map(([, x]) => [x.kind, x.active]).sort(), [["light", false], ["siren", false]]);
  assert.equal(await dock.count(), 0);
  assert.deepEqual(await page.evaluate(() => [stops, socketCloses]), [2, 1]);
  await page.keyboard.press("ArrowLeft");
  await strip.waitFor();
  assert.equal(await page.locator(".solo-intro").count(), 1);
  await talk.click();
  await page.evaluate(() => { permit(); window.dispatchEvent(new Event("blur")); });
  await page.waitForFunction(() => stops === 3);
  await talk.focus();
  await page.keyboard.press("Enter");
  await page.evaluate(() => { permit(); endTalk(); });
  await page.waitForFunction(() => stops === 4);
  await page.getByText("Talk stopped after 30 seconds.").waitFor();
  assert.equal(await page.evaluate(() => muted), false);
  const closed = await page.evaluate(() => { window.ws = null; return socketCloses; });
  await talk.click();
  await page.evaluate(() => permit());
  await page.waitForFunction(() => !!window.ws?.onmessage);
  await page.evaluate(() => {
    ws.onmessage({ data: '{"ready":true}' });
    navigator.mediaDevices.enumerateDevices = async () => [{ kind: "audiooutput" }];
    navigator.mediaDevices.dispatchEvent(new Event("devicechange"));
  });
  await talk.waitFor({ state: "detached" });
  assert.deepEqual(await page.evaluate(() => [stops, socketCloses, muted]), [5, closed + 1, false]);
  assert.deepEqual(await dock.evaluateAll(bs => bs.map(b => b.dataset.kind)), ["speaker", "light", "siren"]);
  await page.locator("#btn-tl-play").click();
  assert.equal(await dock.count(), 0);
  await page.goto("http://sauron.test/");
  await page.locator('.cam-tile[data-cam="a"]').click();
  await page.locator('[data-kind="siren"]').waitFor();
  assert.deepEqual(await dock.evaluateAll(bs => bs.map(b => b.dataset.kind)), ["speaker", "light", "siren"]);
  assert.deepEqual(errors, []);
});

test("warning timers, failed starts and delayed stops affect only their own control", async t => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage();
  await page.setContent('<div><div id="controls"></div></div>');
  await page.addScriptTag({ path: join(__dirname, "../web/camera-controls.js") });
  await page.evaluate(() => {
    const timers = [], actions = [];
    const schedule = window.setTimeout;
    window.setTimeout = (fn, ms, ...args) => {
      if (ms === 10000) timers.push(fn);
      return schedule(fn, ms, ...args);
    };
    window.state = { timers, actions };
    window.SauronCameraControls(document.getElementById("controls"), {
      id: "a", controls: { light: true, siren: true },
    }, {
      post: async (_, { kind, active }) => {
        actions.push([kind, active]);
        if (kind === "light" && !active) await new Promise(r => { state.stopped = r; });
        if (kind === "siren" && state.rejectSiren) throw { status: 409 };
      },
    }, () => {}).firstFrame();
  });
  const light = page.locator('[data-kind="light"]'), siren = page.locator('[data-kind="siren"]');
  await light.click();
  await siren.click();
  await page.evaluate(() => state.timers[1]());
  assert.equal(await light.getAttribute("aria-pressed"), "true");
  assert.equal(await siren.getAttribute("aria-pressed"), "false");
  await page.evaluate(() => { state.rejectSiren = true; });
  await siren.click();
  assert.equal(await siren.getAttribute("aria-pressed"), "false");
  assert.equal(await light.getAttribute("aria-pressed"), "true");
  await light.click();
  assert.ok(await light.isDisabled());
  await page.evaluate(() => { state.rejectSiren = false; });
  await siren.click();
  await page.evaluate(() => state.stopped());
  assert.equal(await light.getAttribute("aria-pressed"), "false");
  assert.equal(await siren.getAttribute("aria-pressed"), "true");
  await siren.click();
  assert.deepEqual(await page.evaluate(() => state.actions), [
    ["light", true], ["siren", true], ["siren", true], ["light", false], ["siren", true], ["siren", false],
  ]);
});

test("the camera list supplies actions independently of listening and local capture support", async t => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(5000);
  const full = { light: true, siren: true, talk: true };
  const none = { light: false, siren: false, talk: false };
  const cameras = [full, none, none, { ...none, light: true }, full].map((controls, i) => ({
    id: String(i + 1), name: "Camera " + (i + 1), controls, recording: { audio: i < 2 || i === 4 },
  }));
  let lookups = 0;
  await page.addInitScript(() => {
    window.EventSource = class extends EventTarget { close() {} };
    Object.defineProperty(navigator, "mediaDevices", { value: undefined });
    window.SauronStreamPlayer = { attachLive(_, camId, opts) {
      queueMicrotask(() => opts.onState?.("live"));
      return { kind: "live", camId, setMuted() {}, setSuspended() {}, catchUpLive() {}, destroy() {} };
    } };
  });
  await page.route("**/*", route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/stream-player.js") return route.fulfill({ body: "", contentType: "text/javascript" });
    if (path.endsWith("/controls")) { lookups++; return route.abort(); }
    if (path.startsWith("/api/")) return route.fulfill({ json: { cameras, events: [], segments: {} } });
    return route.fulfill({ path: join(__dirname, "../web", path === "/" ? "index.html" : path) });
  });
  await page.goto("https://sauron.test/");
  await page.locator('.cam-tile[data-cam="1"]').click();
  const expected = [["speaker", "light", "siren"], ["speaker"], [], ["light"], ["speaker", "light", "siren"]];
  for (let i = 0; i < expected.length; i++) {
    if (i) await page.keyboard.press("ArrowRight");
    await page.locator('.cam-tile.single-zoomable[data-cam="' + (i + 1) + '"]').waitFor();
    assert.deepEqual(await page.locator("#camera-controls button").evaluateAll(bs => bs.map(b => b.dataset.kind)), expected[i]);
  }
  assert.equal(lookups, 0);
});

test("touching a hidden siren only reveals the controls", async t => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage({ hasTouch: true, viewport: { width: 360, height: 700 } });
  await page.setContent('<div><div id="camera-controls"></div></div>');
  await page.addStyleTag({ path: join(__dirname, "../web/styles.css") });
  await page.addScriptTag({ path: join(__dirname, "../web/camera-controls.js") });
  await page.evaluate(() => {
    window.actions = [];
    window.SauronCameraControls(document.querySelector("#camera-controls"), { id: "test" }, {
      get: async () => ({ siren: true }),
      post: async (_, action) => actions.push(action.active),
    }).firstFrame();
  });
  const siren = page.locator('[data-kind="siren"]');
  await page.waitForFunction(() => !document.querySelector(".solo-intro") &&
    getComputedStyle(document.querySelector("#camera-controls")).opacity === "0", undefined, { timeout: 4500 });
  await siren.tap();
  assert.deepEqual(await page.evaluate(() => actions), []);
  await page.locator(".touch-open").waitFor({ timeout: 1500 });
  await siren.tap();
  await siren.tap();
  assert.deepEqual(await page.evaluate(() => actions), [true, false]);
});

test("live audio controls follow local microphones and speakers without starting capture", async t => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(4500);
  const posts = [], errors = [];
  page.on("pageerror", err => errors.push(err.message));
  await page.addInitScript(() => {
    window.EventSource = class extends EventTarget { close() {} };
    window.SauronStreamPlayer = { attachLive(_, camId, opts) {
      if (camId === "a") window.muted = opts.muted;
      queueMicrotask(() => opts.onState?.("live"));
      return { kind: "live", camId, setMuted(m) { if (camId === "a") window.muted = m; },
        setSuspended() {}, catchUpLive() {}, destroy() {} };
    } };
    const devices = {
      mic: { kind: "audioinput", label: "MacBook Pro Microphone", deviceId: "builtin-mic", groupId: "builtin" },
      speaker: { kind: "audiooutput", label: "MacBook Pro Speakers", deviceId: "builtin-speakers", groupId: "builtin" },
      webcam: { kind: "videoinput", label: "FaceTime HD Camera", deviceId: "facetime-hd", groupId: "camera" },
    };
    let connected = Object.values(devices);
    window.micPermission = Object.assign(new EventTarget(), { state: "prompt" });
    navigator.permissions.query = async () => window.micPermission;
    window.captures = 0;
    navigator.mediaDevices.getUserMedia = async () => { window.captures++; throw new Error("unexpected capture"); };
    navigator.mediaDevices.enumerateDevices = async () => connected;
    window.connect = ids => {
      connected = ids.map(id => devices[id]);
      navigator.mediaDevices.dispatchEvent(new Event("devicechange"));
    };
  });
  const cameras = [
    { id: "a", name: "Studio", audioEnabled: true, controls: { talk: true, light: true, siren: true } },
    { id: "b", name: "Driveway", audioEnabled: false, controls: {} },
  ];
  await page.route("**/*", route => {
    const req = route.request(), path = new URL(req.url()).pathname;
    if (path === "/stream-player.js") return route.fulfill({ body: "", contentType: "text/javascript" });
    if (path.endsWith("/deterrence")) posts.push(req.postDataJSON());
    if (path.startsWith("/api/")) return route.fulfill({ json: { cameras, events: [], segments: {} } });
    return route.fulfill({ path: join(__dirname, "../web", path === "/" ? "index.html" : path) });
  });
  await page.goto("https://sauron.test/");
  await page.locator('.cam-tile[data-cam="a"]').click();
  const verify = async (ids, ...audio) => {
    if (ids) await page.evaluate(ids => connect(ids), ids);
    await page.waitForFunction(expected =>
      [...document.querySelectorAll("#camera-controls button")].map(b => b.dataset.kind).join() === expected.join(),
    [...audio, "light", "siren"]);
    assert.equal(await page.locator("#btn-audio-toggle").isVisible(), audio.includes("speaker"));
  };
  await verify(null, "speaker", "talk");
  await page.evaluate(() => {
    micPermission.state = "denied";
    micPermission.dispatchEvent(new Event("change"));
  });
  await verify(null, "speaker");
  await page.evaluate(() => {
    micPermission.state = "granted";
    micPermission.dispatchEvent(new Event("change"));
  });
  await verify(null, "speaker", "talk");
  const light = page.locator('#camera-controls [data-kind="light"]');
  await light.click();
  await verify(["speaker", "webcam"], "speaker");
  await verify(["mic", "webcam"], "talk");
  assert.equal(await light.getAttribute("aria-pressed"), "true");
  const before = await page.evaluate(() => muted);
  await page.keyboard.press("m");
  assert.equal(await page.evaluate(() => muted), before);
  await verify(["webcam"]);
  await verify(["mic", "speaker"], "speaker", "talk");
  await verify([]);
  await verify(["speaker", "mic"], "speaker", "talk");
  const restored = await page.evaluate(() => muted);
  await page.keyboard.press("m");
  assert.equal(await page.evaluate(() => muted), !restored);
  assert.equal(await page.evaluate(() => captures), 0);
  assert.deepEqual(posts, [{ kind: "light", active: true }]);
  await page.evaluate(() => {
    navigator.mediaDevices.enumerateDevices = () => new Promise(resolve => { window.finishScan = resolve; });
    navigator.mediaDevices.dispatchEvent(new Event("devicechange"));
  });
  await page.keyboard.press("ArrowRight");
  await page.locator('.cam-tile.single-zoomable[data-cam="b"]').waitFor();
  await page.evaluate(() => finishScan([{ kind: "audioinput" }, { kind: "audiooutput" }]));
  assert.equal(await page.locator("#camera-controls button").count(), 0);
  assert.deepEqual(errors, []);
});
