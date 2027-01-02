const test = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const { getEventListeners } = require("node:events");
const { runInNewContext } = require("node:vm");

function player(tv, overrides) {
  const timers = new Set(), requests = [], sockets = [], sources = [];
  function schedule(fn, ms, repeat) {
    const timer = { fn, ms, repeat };
    timers.add(timer);
    return timer;
  }
  function tick(maxMs) {
    for (const timer of [...timers]) if (timer.ms <= maxMs && timers.has(timer)) {
      if (!timer.repeat) timers.delete(timer);
      timer.fn();
    }
  }
  class Xhr {
    open(method, url) { requests.push(this); this.method = method; this.url = url; }
    send() {}
    abort() { this.aborted = true; }
    getResponseHeader(key) { return this.headers?.[key] || null; }
    finish(status, headers) { Object.assign(this, { status, headers, readyState: 4 }); this.onreadystatechange?.(); }
  }
  class Socket {
    constructor() { sockets.push(this); }
    close() { this.closed = true; }
    receive(data) { this.onmessage?.({ data }); }
  }
  class MS extends EventTarget {
    static isTypeSupported() { return true; }
    constructor() { super(); sources.push(this); this.readyState = "open"; }
    addSourceBuffer() {
      this.sb = Object.assign(new EventTarget(), {
        buffered: { length: 1, start: () => 0, end: () => 4 },
        appendBuffer() {}, abort() {}, remove() {},
      });
      return this.sb;
    }
    endOfStream() {}
  }
  const video = Object.assign(new EventTarget(), {
    style: {}, paused: true, currentTime: 1, duration: 300, videoWidth: 1920, readyState: 3,
    play() { this.paused = false; return Promise.resolve(); },
    pause() { this.paused = true; }, load() {}, removeAttribute(name) { delete this[name]; },
    canPlayType: () => "",
  });
  const env = {
    AbortController, ArrayBuffer, performance, location: { host: "example" },
    navigator: { userAgent: "Chrome/68.0" }, document: { createElement: () => video },
    URL: { createObjectURL: () => "blob:video", revokeObjectURL() {} },
    MediaSource: MS, WebSocket: Socket, XMLHttpRequest: Xhr, setTimeout: schedule,
    setInterval: (fn, ms) => schedule(fn, ms, true),
    clearTimeout: (t) => timers.delete(t), clearInterval: (t) => timers.delete(t), ...overrides,
  };
  env.window = env;
  const path = tv ? "tv-webos/tv-stream-player.js" : "web/stream-player.js";
  runInNewContext(readFileSync(join(__dirname, "..", path), "utf8"), env, { filename: path });
  function openBuffer(codec = "avc1.640029") {
    sockets.at(-1).receive(JSON.stringify({ type: "mse", value: codec }));
    sources.at(-1).dispatchEvent(new Event("sourceopen"));
    return sources.at(-1).sb;
  }
  return { api: env.SauronTvStream || env.SauronStreamPlayer, video, sockets, requests, tick, timers, openBuffer };
}

test("TV fills empty live tiles before refreshing warm ones and releases the startup burst", () => {
  const { api, requests, timers } = player(true);
  const grid = api.createGridFrameScheduler({
    tiles: Array.from({ length: 14 }, (_, i) => ({ camId: i, streamSrc: "c" + i, posterEl: { className: "" } })),
    frameBank: { get: i => i < 4 ? { blobUrl: "blob:existing" } : null }
  });
  assert.equal(requests.length, 5);
  for (let i = 0; i < 10; i++) {
    assert.match(requests[i].url, new RegExp("src=c" + (4 + i) + "&"));
    requests[i].finish(503);
  }
  assert.equal(grid.getActiveCount(), 2);
  grid.setPaused(true);
  assert.equal(grid.getActiveCount(), 0);
  grid.destroy();
  assert.equal(timers.size, 0);
});

test("TV playback settles failed frames once per seek without retry storms", () => {
  const { api, requests, timers } = player(true);
  const grid = api.createGridFrameScheduler({
    mode: "playback", tiles: [{ camId: "a", posterEl: {} }],
    getPlaybackParams: () => ({ dateIso: "2026-01-01", sec: 120 }),
  });
  requests[0].finish(503);
  assert.equal(requests.length, 1);
  grid.seekNow();
  assert.equal(requests.length, 2);
  grid.destroy();
  assert.ok(requests[1].aborted);
  assert.equal(timers.size, 0);
});

test("TV quota eviction retries the same fragment and stall detection survives timeupdate", () => {
  const { api, video, sockets, timers, openBuffer, tick } = player(true);
  const statuses = [];
  const ctrl = api.createLivePlayer({ videoEl: video, streamSrc: "a", onStatus: (s) => statuses.push(s) });
  const sb = openBuffer(), data = new ArrayBuffer(20), attempts = [];
  sb.appendBuffer = (chunk) => { if (attempts.push(chunk) === 1) throw { name: "QuotaExceededError" }; };
  sockets[0].receive(data);
  sb.dispatchEvent(new Event("updateend"));
  assert.equal(attempts.length, 2);
  assert.equal(attempts[0], attempts[1]);
  video.onplaying(new Event("playing"));
  for (let i = 0; i < 3; i++) { video.ontimeupdate?.(); tick(4000); }
  assert.deepEqual(statuses, ["connecting", "live", "reconnecting"]);
  ctrl.destroy();
  assert.equal(timers.size, 0);
});

test("TV live readiness requires pixels and ignores late events after a camera switch", () => {
  const { api, video, sockets, timers } = player(true);
  const statuses = [];
  const ctrl = api.createLivePlayer({ videoEl: video, streamSrc: "a", onStatus: s => statuses.push(s) });
  const playing = video.onplaying, fail = video.onerror;
  video.videoWidth = 0;
  playing(new Event("playing"));
  assert.deepEqual(statuses, ["connecting"]);
  video.videoWidth = 1920;
  playing(new Event("playing"));
  assert.deepEqual(statuses, ["connecting", "live"]);
  ctrl.destroy();
  playing(new Event("playing")); fail();
  assert.deepEqual(statuses, ["connecting", "live"]);
  assert.ok(sockets[0].closed);
  assert.equal(timers.size, 0);
});

test("TV Chromium 38 retains native HLS and does not open MSE", () => {
  const { api, video, sockets } = player(true, { navigator: { userAgent: "Chrome/38.0" } });
  const ctrl = api.createLivePlayer({ videoEl: video, streamSrc: "a" });
  assert.match(video.src, /stream\.m3u8/);
  assert.equal(sockets.length, 0);
  ctrl.destroy();
});

function recording(tv, { group = "grid", tier = "main", actual = tier } = {}) {
  let now = 1000;
  const document = Object.assign(new EventTarget(), { hidden: false, createElement: () => ({ canPlayType: () => "probably" }) });
  const { api, requests, timers, video } = player(tv, {
    document, Date: { now: () => now }, navigator: { userAgent: "Chrome/38.0" },
    fetch: (url, opts) => new Promise((finish, reject) => {
      const req = { url, method: opts.method || "GET", finish };
      requests.push(req);
      opts.signal.addEventListener("abort", () => { req.aborted = true; reject(new Error("aborted")); });
    }),
  });
  const dateIso = "2026-01-01", camId = "a + b";
  const ctrl = tv ? api.createPlaybackPlayer({ videoEl: video, camId, tier }) : api.attachPlayback(video, {
    group, tier, camId, dateIso, startSec: 320, speed: 2,
    findSegment: () => ({ startSec: 300, endSec: 600, tier: actual, codec: "hevc" }),
  });
  function seek(sec) {
    if (tv) ctrl.loadAt(dateIso, sec, 2, true);
    else ctrl.loadAt(dateIso, sec, true);
  }
  if (tv) {
    seek(320);
    requests.shift().finish(200, { "X-Sauron-Segment-Start-Sec": "300", "X-Sauron-Segment-End-Sec": "600", "X-Sauron-Segment-Tier": actual });
    video.onloadeddata();
  } else video.dispatchEvent(new Event("canplay"));
  function update(offset = 286.5, delay = 1100) {
    now += delay; video.currentTime = offset;
    if (tv) video.ontimeupdate();
    else video.dispatchEvent(new Event("timeupdate"));
  }
  function hide(flag) {
    document.hidden = flag;
    if (tv) ctrl.setPaused(flag);
    else document.dispatchEvent(new Event("visibilitychange"));
  }
  return { ctrl, video, document, seek, requests, timers, update, hide };
}

for (const tv of [false, true]) {
  const platform = tv ? "TV" : "desktop";
  test(platform + " prepares once near the next segment after stable solo playback", async () => {
    const { ctrl, requests, update, timers } = recording(tv);
    update(250);
    update(270);
    assert.equal(requests.length, 0);
    update();
    assert.equal(requests.length, 1);
    assert.equal(requests[0].method, "GET");
    assert.equal(requests[0].url, "/api/v1/recordings/prepare?camera=a%20%2B%20b&date=2026-01-01&sec=586&tier=main");
    requests[0].finish(204);
    await new Promise(setImmediate);
    update(291);
    assert.equal(requests.length, 1);
    ctrl.destroy();
    assert.equal(timers.size, 0);
  });

  test(platform + " abandons preparation on pause, hide, seek and destroy", () => {
    const { ctrl, document, requests, update, hide, seek, timers } = recording(tv);
    update(); update(288, 500);
    assert.equal(requests.length, 0);
    update(); ctrl.setPlaying(false);
    assert.ok(requests[0].aborted);
    update(); update();
    assert.equal(requests.length, 1);
    ctrl.setPlaying(true); update(); update();
    hide(true);
    assert.ok(requests[1].aborted);
    update(); update();
    assert.equal(requests.length, 2);
    hide(false); update(); update();
    seek(572);
    assert.ok(requests[2].aborted);
    update(272); update();
    ctrl.destroy();
    assert.ok(requests[3].aborted);
    assert.equal(timers.size, 0);
    assert.equal(getEventListeners(document, "visibilitychange").length, 0);
  });

  test(platform + " skips substreams, previews, stalls and last-second seeks", () => {
    for (const config of [{ tier: "sub" }, { actual: "sub" }, ...(tv ? [] : [{ group: "modal" }])]) {
      const { ctrl, requests, update } = recording(tv, config);
      update(); update(); ctrl.destroy();
      assert.equal(requests.length, 0);
    }
    const { ctrl, requests, update, video } = recording(tv);
    video.readyState = 2; update(); update();
    video.readyState = 3; update(298); update(299);
    ctrl.destroy();
    assert.equal(requests.length, 0);
  });
}

test("TV retries an early rejected seek and releases on the decoded target without waiting for seeked", () => {
  const { api, video, requests } = player(true, { navigator: { userAgent: "Chrome/38.0" } });
  const settled = [];
  let pos = 0, attempts = 0;
  Object.defineProperty(video, "currentTime", {
    get() { return pos; }, set(t) { if (++attempts === 1) throw new Error("too soon"); pos = t; video.seeking = true; },
  });
  const ctrl = api.createPlaybackPlayer({ videoEl: video, camId: "a", onSeekReady: (_, ok) => settled.push(ok) });
  ctrl.loadAt("2026-01-01", 120.5, 1, true, true);
  requests[0].finish(200, { "X-Sauron-Segment-Start-Sec": "0", "X-Sauron-Segment-End-Sec": "300" });
  video.onloadedmetadata(); video.onloadeddata();
  assert.equal(pos, 120.5);
  assert.deepEqual(settled, []);
  assert.doesNotMatch(video.className || "", /is-playing/);
  video.seeking = false; video.oncanplay(); video.onseeked();
  assert.deepEqual(settled, [true]);
  assert.match(video.className, /is-playing/);
  ctrl.destroy();
});

test("legacy TV reports a failed native seek once and never presents the segment start", () => {
  const { api, video, requests } = player(true, { navigator: { userAgent: "Chrome/38.0" } });
  const settled = [];
  Object.defineProperty(video, "currentTime", { get: () => 0, set() { throw new Error("unseekable"); } });
  const ctrl = api.createPlaybackPlayer({ videoEl: video, camId: "a", onSeekReady: (_, ok) => settled.push(ok) });
  ctrl.loadAt("2026-01-01", 120, 1, true, true);
  requests[0].finish(200, { "X-Sauron-Segment-Start-Sec": "0", "X-Sauron-Segment-End-Sec": "300" });
  video.onloadedmetadata(); video.onloadeddata(); video.oncanplay(); video.onseeked();
  ctrl.setPlaying(true);
  assert.deepEqual(settled, [false]);
  assert.ok(video.paused);
  assert.doesNotMatch(video.className || "", /is-playing/);
  assert.doesNotMatch(video.src, /format=h264/);
  ctrl.destroy();
});

test("TV skips the extra recording poster only for the initial Titanium Eye transition", () => {
  const { api, video, tick, timers } = player(true);
  const posterEl = {};
  video.readyState = 0;
  const ctrl = api.createPlaybackPlayer({ videoEl: video, posterEl, camId: "a", skipInitialPoster: true });
  ctrl.loadAt("2026-01-01", 120, 1, true);
  tick(500);
  assert.equal(posterEl.src, undefined);
  ctrl.loadAt("2026-01-01", 450, 1, true);
  tick(500);
  assert.match(posterEl.src, /recordings\/frame\?.*sec=450&/);
  ctrl.destroy();
  assert.equal(timers.size, 0);
});

test("TV playback respects Pause and speed changes during an outstanding seek", () => {
  const { api, video, requests } = player(true);
  const ctrl = api.createPlaybackPlayer({ videoEl: video, camId: "a" });
  ctrl.loadAt("2026-01-01", 100, 1, true);
  ctrl.setPlaying(false);
  ctrl.setSpeed(2);
  requests[0].finish(200, { "X-Sauron-Segment-Start-Sec": "0", "X-Sauron-Segment-End-Sec": "300" });
  video.onloadeddata();
  assert.equal(video.currentTime, 100);
  assert.equal(video.playbackRate, 2);
  assert.ok(video.paused && !video.autoplay);
  ctrl.destroy();
});

test("TV suspension survives seek completion and does not override a manual pause", () => {
  const { api, video, requests } = player(true);
  const ctrl = api.createPlaybackPlayer({ videoEl: video, camId: "a", onSeekReady: () => ctrl.setPlaying(true) });
  ctrl.loadAt("2026-01-01", 0, 1, true, true);
  ctrl.setPaused(true);
  requests[0].finish(200, { "X-Sauron-Segment-Start-Sec": "0" });
  video.onloadeddata();
  assert.ok(video.paused);
  ctrl.setPaused(false);
  assert.ok(!video.paused);
  ctrl.setPlaying(false);
  ctrl.setPaused(true);
  ctrl.setPaused(false);
  assert.ok(video.paused);
  ctrl.destroy();
});

test("TV reports unsupported HEVC codec cleanly without H.264 transcoding fallback", () => {
  const { api, video, requests, tick } = player(true);
  const errors = [];
  const ctrl = api.createPlaybackPlayer({ videoEl: video, camId: "a", onError: (msg) => errors.push(msg) });
  ctrl.loadAt("2026-01-01", 100, 1, true);
  requests[0].finish(200, { "X-Sauron-Segment-Start-Sec": "0", "X-Sauron-Segment-End-Sec": "300", "X-Sauron-Codec": "hevc" });
  video.videoWidth = 0;
  video.onloadeddata();
  tick(350);
  assert.equal(requests.length, 1);
  assert.doesNotMatch(video.src || "", /format=h264/);
  assert.equal(errors.length, 1);
  assert.match(errors[0], /H\.265.*not supported/i);
  ctrl.destroy();
});

test("TV playback never presents a segment start under the requested time on metadata failure", () => {
  const { api, video, requests, timers } = player(true);
  const settled = [];
  const ctrl = api.createPlaybackPlayer({ videoEl: video, camId: "a", onSeekReady: (_, ok) => settled.push(ok) });
  ctrl.loadAt("2026-01-01", 120, 1, true);
  requests[0].finish(503);
  assert.deepEqual(settled, [false]);
  assert.ok(!video.src);
  ctrl.destroy();
  assert.equal(timers.size, 0);
});

test("desktop MSE preserves all three HEVC slices, parameter sets, timing and audio", () => {
  // go2rtc one-sample fragment, with synthetic length-prefixed video payloads.
  const fragment = (...nals) => {
    const buffer = new ArrayBuffer(108 + nals.reduce((n, nal) => n + 4 + nal.length, 0));
    const v = new DataView(buffer);
    [100, 0x6d6f6f66, 16, 0x6d666864, 0, 13, 76, 0x74726166, 28, 0x74666864, 0x20038,
      1, 6000, buffer.byteLength - 108, 0x02000000, 20, 0x74666474, 0x1000000, 0, 72000,
      20, 0x7472756e, 1, 1, 108, buffer.byteLength - 100, 0x6d646174].forEach((n,i) => v.setUint32(i*4,n));
    let offset = 108;
    for (const nal of nals) {
      v.setUint32(offset, nal.length);
      new Uint8Array(buffer).set(nal, offset + 4);
      offset += nal.length + 4;
    }
    return buffer;
  };
  for (const [codec, src] of [["hvc1.1.6.L153.B0", "a"], ["hev1.1.6.L120.90", "a"], ["avc1.640029", "a"], ["hvc1.1.6.L153.B0", "a_sub"]]) {
    const { api, video, sockets, openBuffer } = player(false);
    const ctrl = api.attachLive(video, "a", { streamSrc: src });
    const sb = openBuffer(codec);
    let appended;
    sb.appendBuffer = data => { appended = data; };
    const append = data => { sockets[0].receive(data); return appended; };
    for (const type of [38, 2]) {
      const params = type === 38 ? [[64,1,7], [66,1,8], [68,1,9]] : [];
      const left = [type,1,128,0,0,3,1,31], center = [type,1,32,11], right = [type,1,64,23];
      const packed = [...left,0,0,1,...center,0,0,1,...right];
      const input = fragment(...params, packed);
      if (src !== "a" || codec.startsWith("avc")) {
        assert.equal(append(input), input);
        continue;
      }
      const original = Buffer.from(new Uint8Array(input));
      const expected = fragment(...params,left,center,right);
      const output = append(input);
      assert.deepEqual(Buffer.from(output), Buffer.from(expected));
      assert.deepEqual(Buffer.from(input), original);
      assert.equal(append(output), output);
      const audio = input.slice(0), multi = input.slice(0);
      new DataView(audio).setUint32(44,2);
      new DataView(multi).setUint32(92,2);
      for (const other of [audio, multi, expected, input.slice(0,-1), fragment(left),
        fragment([...left,0,0,1,...right]), fragment([...left,0,0,1,...left,0,0,1,...right]),
        fragment([...left,0,0,1,...center,0,0,1,6,1,0]), fragment([...left,0,0,1,...center,0,0,1])]) {
        assert.equal(append(other), other);
      }
    }
    ctrl.destroy();
  }
});

test("desktop MSE limits pre-open data, waits for pixels and restores video after reconnect", () => {
  const { api, video, sockets, openBuffer, timers, tick } = player(false);
  const poster = { style: {}, src: "warm", naturalWidth: 8, getAttribute() { return this.src; } };
  const ctrl = api.attachLive(video, "a", { includeAudio: false, snapshotImgEl: poster });
  for (let i = 0; i < 70; i++) sockets[0].receive(new ArrayBuffer(4));
  assert.ok(sockets[0].closed);
  tick(1000);
  video.videoWidth = 0;
  openBuffer().dispatchEvent(new Event("updateend"));
  assert.equal(ctrl.getStats().status, "connecting");
  video.videoWidth = 1920;
  video.dispatchEvent(new Event("loadeddata"));
  assert.equal(ctrl.getStats().status, "live");
  sockets[1].onclose();
  assert.equal(poster.style.opacity, "1");
  assert.equal(video.style.opacity, "0");
  tick(2000);
  openBuffer().dispatchEvent(new Event("updateend"));
  assert.equal(poster.style.opacity, "0");
  assert.equal(video.style.opacity, "1");
  ctrl.destroy();
  assert.equal(timers.size, 0);
  assert.equal(api.getAllStats().length, 0);
});

for (const kind of ["live", "playback"]) test(`desktop ${kind} keeps browser-blocked audio muted on resume`, async () => {
  const { api, video, openBuffer, tick } = player(false);
  let blocked = 0, allow = false;
  const attempts = [];
  video.play = async () => {
    attempts.push(video.muted);
    if (!allow && !video.muted) throw new DOMException("Autoplay blocked", "NotAllowedError");
    video.paused = false;
  };
  const opts = { muted: false, onAutoplayMuted: () => blocked++ };
  const ctrl = kind === "live" ? api.attachLive(video, "a", opts) : api.attachPlayback(video, {
    ...opts, camId: "a", dateIso: "2026-01-01", startSec: 10, playing: true,
    findSegment: () => ({ startSec: 0, endSec: 300, codec: "h264" }),
  });
  if (kind === "live") openBuffer().dispatchEvent(new Event("updateend"));
  else video.dispatchEvent(new Event("canplay"));
  await new Promise(setImmediate);
  assert.deepEqual(attempts, [false, true]);
  ctrl.setSuspended(true);
  ctrl.setSuspended(false);
  if (kind === "live") { tick(280); openBuffer().dispatchEvent(new Event("updateend")); }
  assert.deepEqual(attempts, [false, true, true]);
  video.pause();
  ctrl.setMuted(false);
  await new Promise(setImmediate);
  assert.ok(video.muted && !video.paused);
  assert.equal(blocked, 2);
  allow = true;
  ctrl.setMuted(false);
  assert.ok(!video.muted && !video.paused);
  ctrl.destroy();
});

test("desktop flapping streams back off after repeated single-frame disconnects", () => {
  const { api, video, sockets, openBuffer, timers, tick } = player(false);
  const ctrl = api.attachLive(video, "a", { includeAudio: false });
  for (let i = 0; i < 4; i++) {
    openBuffer().dispatchEvent(new Event("updateend"));
    sockets[i].onclose();
    tick(1000 << i);
  }
  assert.equal(sockets.length, 4);
  assert.equal(ctrl.getStats().status, "offline");
  tick(45000);
  assert.equal(sockets.length, 5);
  ctrl.destroy();
  assert.equal(timers.size, 0);
});

test("switching cameras before decoding releases all media listeners, timers and sockets", () => {
  const { api, video, sockets, timers, openBuffer } = player(false);
  video.videoWidth = 0;
  for (let i = 0; i < 100; i++) {
    const ctrl = api.attachLive(video, i);
    const sb = openBuffer();
    sb.dispatchEvent(new Event("updateend"));
    ctrl.destroy();
    assert.equal(getEventListeners(sb, "updateend").length, 0);
    assert.equal(getEventListeners(sb, "error").length, 0);
  }
  for (const type of ["loadeddata", "playing", "canplay", "resize"]) assert.equal(getEventListeners(video, type).length, 0);
  assert.ok(sockets.every(s => s.closed && !s.onmessage));
  assert.equal(api.getAllStats().length, 0);
  assert.equal(timers.size, 0);
});

test("desktop playback reports unsupported HEVC cleanly without H.264 transcoding fallback", () => {
  const states = [];
  const { api, video, timers } = player(false, { MediaSource: null });
  const ctrl = api.attachPlayback(video, {
    camId: "a", dateIso: "2026-01-01", startSec: 120,
    findSegment: () => ({ startSec: 0, endSec: 300, tier: "main", codec: "hevc" }),
    onState: (status, label) => states.push({ status, label }),
  });
  assert.equal(video.src, undefined);
  assert.equal(ctrl.getStats().status, "unsupported");
  assert.ok(states.some((s) => s.status === "unsupported" && /H\.265.*not supported/i.test(s.label)));
  ctrl.destroy();
  assert.equal(timers.size, 0);
});

test("desktop seeks ignore stale responses and reuse native H.264 when HEVC is unsupported", async () => {
  const heads = [];
  const { api, video, timers } = player(false, {
    MediaSource: null, fetch: (url, opts) => new Promise(resolve => heads.push({ resolve, signal: opts.signal })),
  });
  const ctrl = api.attachPlayback(video, { camId: "a", dateIso: "2026-01-01", startSec: 20, holdPlay: true });
  const reply = { ok: true, headers: new Headers({ "X-Sauron-Segment-Start-Sec": "300", "X-Sauron-Segment-End-Sec": "600", "X-Sauron-Codec": "h264" }) };
  ctrl.loadAt("2026-01-01", 350, true);
  assert.ok(heads[0].signal.aborted);
  heads[1].resolve(reply);
  heads[0].resolve({ status: 404 });
  await new Promise(setImmediate);
  video.dispatchEvent(new Event("canplay"));
  assert.equal(video.currentTime, 50);
  assert.ok(!video.autoplay && video.paused);
  ctrl.loadAt("2026-01-01", 360, true);
  assert.equal(heads.length, 2);
  assert.equal(video.currentTime, 60);
  ctrl.destroy();
  assert.equal(timers.size, 0);
});

test("hung desktop snapshots free their queue slots and destruction cancels work", async () => {
  const signals = [];
  const { api, video, tick, timers } = player(false, {
    MediaSource: null, fetch: (url, { signal }) => new Promise((_, reject) => {
      signals.push(signal);
      signal.addEventListener("abort", () => reject(signal.reason));
    }),
  });
  for (let i = 0; i < 5; i++) api.attachLive(video, i, { snapshotImgEl: { getAttribute() {} } });
  assert.equal(signals.length, 3);
  tick(5000);
  await new Promise(setImmediate);
  assert.equal(signals.length, 5);
  api.destroyAll();
  await new Promise(setImmediate);
  assert.ok(signals.every(s => s.aborted));
  assert.equal(timers.size, 0);
});

test("stale WebRTC errors cannot tear down a replacement peer", async () => {
  const peers = [];
  const { api, video, tick, timers } = player(false, {
    MediaSource: null,
    RTCPeerConnection: class {
      constructor() { peers.push(this); }
      addTransceiver() {}
      createOffer() { return new Promise((_, reject) => { this.reject = reject; }); }
      close() { this.closed = true; }
    },
  });
  const ctrl = api.attachLive(video, "a");
  ctrl.setSuspended(true);
  ctrl.setSuspended(false);
  tick(280);
  peers[0].reject(new Error("old peer closed"));
  await new Promise(setImmediate);
  assert.ok(peers[0].closed && !peers[1].closed);
  ctrl.destroy();
  assert.equal(timers.size, 0);
});

test("desktop stream player tracks 60s H.265 vs H.264 bandwidth and FPS only when telemetry is enabled", () => {
  let nowMs = 1000, qualityReads = 0;
  const { api, video, sockets, openBuffer, timers, tick } = player(false, { performance: { now: () => nowMs } });
  let frames = 0, dropped = 1;
  video.videoWidth = 3840;
  video.videoHeight = 2160;
  video.getVideoPlaybackQuality = () => { qualityReads++; return { totalVideoFrames: frames, droppedVideoFrames: dropped }; };

  const cMain = api.attachLive(video, "front", { streamSrc: "front", includeAudio: false });
  openBuffer('video/mp4; codecs="hvc1.1.6.L153.B0"');
  const videoSub = Object.assign(new EventTarget(), {
    style: {}, readyState: 4, videoWidth: 704, videoHeight: 480, currentTime: 0, paused: false,
    play() { return Promise.resolve(); }, pause() { this.paused = true; }, load() {}, removeAttribute() {},
    getVideoPlaybackQuality: () => ({ totalVideoFrames: frames, droppedVideoFrames: 0 }),
  });
  const cSub = api.attachLive(videoSub, "back", { streamSrc: "back_sub", includeAudio: false });
  sockets[1].onmessage({ data: JSON.stringify({ type: "mse", value: 'video/mp4; codecs="avc1.640029"' }) });

  // Drawer closed (default): zero telemetry timers, zero quality reads, zero series samples.
  sockets[0].receive(new ArrayBuffer(500_000));
  nowMs += 1000;
  tick(1000);
  assert.equal(qualityReads, 0);
  assert.equal(api.getBandwidthSummary().series.length, 0);

  // Drawer opened: telemetry starts cleanly and measures H.265 vs H.264 + FPS.
  api.setTelemetryEnabled(true);
  sockets[0].receive(new ArrayBuffer(500_000));
  sockets[1].receive(new ArrayBuffer(125_000));
  frames = 15;
  nowMs += 1000;
  tick(1000);
  sockets[0].receive(new ArrayBuffer(250_000));
  sockets[1].receive(new ArrayBuffer(125_000));
  frames = 30;
  nowMs += 1000;
  tick(1000);

  const stMain = cMain.getStats(), stSub = cSub.getStats();
  assert.equal(stMain.codec, "HEVC");
  assert.equal(stMain.width, 3840);
  assert.equal(stMain.fps, 15);
  assert.equal(stMain.droppedFrames, 1);
  assert.equal(stMain.bps, 2_000_000);
  assert.equal(stMain.windowBytes, 750_000);
  assert.equal(stMain.seriesBps.length, 2);
  assert.equal(stSub.codec, "H.264");
  assert.equal(stSub.bps, 1_000_000);
  assert.equal(stSub.windowBytes, 250_000);

  const summary = api.getBandwidthSummary();
  assert.equal(summary.windowSec, 60);
  assert.equal(summary.series.length, 2);
  assert.equal(summary.totals.h265Bps, 2_000_000);
  assert.equal(summary.totals.h264Bps, 1_000_000);
  assert.equal(summary.totals.windowH265Bytes, 750_000);
  assert.equal(summary.totals.windowH264Bytes, 250_000);
  assert.equal(summary.sessionBytes.total, 1_000_000);

  // Drawer closed again: telemetry stops immediately with zero further reads.
  api.setTelemetryEnabled(false);
  const readsBefore = qualityReads;
  nowMs += 1000;
  tick(1000);
  assert.equal(qualityReads, readsBefore);
  assert.equal(api.getBandwidthSummary().series.length, 0);

  cMain.destroy();
  cSub.destroy();
  assert.equal(timers.size, 0);
});
