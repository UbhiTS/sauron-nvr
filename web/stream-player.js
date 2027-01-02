/* Sauron NVR - Hardened Live & Recorded Video Stream Engine
   Live: MSE fMP4 WS (HEVC+H.264) -> Main MSE -> WebRTC -> Bounded ETag Snapshot
   Playback: Native byte-range fMP4 with <1ms same-segment seek */
(function (global) {
  "use strict";

  const activeEntries = new Set();
  const decodeEvents = ["loadeddata", "playing", "canplay", "resize"];
  const mseCodecsCache = { audio: null, videoOnly: null };
  let hevcSupportedCache = null;

  const BW_WINDOW_SEC = 60;
  let telemetryEnabled = false;
  let bwTickTimer = null, bwLastTickAt = 0;
  const bwGlobalSeries = [];
  const bwSessionBytes = { total: 0, h265: 0, h264: 0, other: 0 };

  const codecBucket = (c) => {
    const s = String(c || "").toUpperCase();
    if (s === "HEVC" || s === "H.265" || s === "H265") return "h265";
    if (s === "H.264" || s === "H264" || s === "AVC") return "h264";
    return "other";
  };
  const readPlaybackQuality = (v) => {
    const q = tryDo(() => v && typeof v.getVideoPlaybackQuality === "function" ? v.getVideoPlaybackQuality() : null);
    return {
      total: q ? (Number(q.totalVideoFrames) || 0) : (Number(v?.webkitDecodedFrameCount) || 0),
      dropped: q ? (Number(q.droppedVideoFrames) || 0) : (Number(v?.webkitDroppedFrameCount) || 0),
    };
  };
  function flushBwTick() {
    if (typeof document !== "undefined" && document.hidden) return;
    const nowPerf = performance.now();
    const dtSec = bwLastTickAt > 0 ? Math.max(0.25, Math.min(5, (nowPerf - bwLastTickAt) / 1000)) : 1;
    bwLastTickAt = nowPerf;
    let totalBytes = 0, h265Bytes = 0, h264Bytes = 0, otherBytes = 0;
    let totalBps = 0, h265Bps = 0, h264Bps = 0, otherBps = 0;
    activeEntries.forEach((e) => {
      if (typeof e.ctrl._bwTick !== "function") return;
      const r = tryDo(() => e.ctrl._bwTick(dtSec));
      if (!r || !r.bytes) return;
      const b = r.bytes, bps = r.bps || Math.round((b * 8) / dtSec), k = codecBucket(r.codec);
      totalBytes += b; totalBps += bps;
      if (k === "h265") { h265Bytes += b; h265Bps += bps; }
      else if (k === "h264") { h264Bytes += b; h264Bps += bps; }
      else { otherBytes += b; otherBps += bps; }
    });
    bwSessionBytes.total += totalBytes;
    bwSessionBytes.h265 += h265Bytes;
    bwSessionBytes.h264 += h264Bytes;
    bwSessionBytes.other += otherBytes;
    bwGlobalSeries.push({ t: Date.now(), totalBps, h265Bps, h264Bps, otherBps, bytes: totalBytes, h265Bytes, h264Bytes, otherBytes });
    if (bwGlobalSeries.length > BW_WINDOW_SEC) bwGlobalSeries.shift();
  }
  function ensureBwTicker() {
    if (!telemetryEnabled || bwTickTimer || !activeEntries.size) return;
    bwLastTickAt = performance.now();
    bwTickTimer = setInterval(flushBwTick, 1000);
  }
  function stopBwTicker() {
    if (!bwTickTimer) return;
    clearInterval(bwTickTimer);
    bwTickTimer = null;
    bwLastTickAt = 0;
  }
  function setTelemetryEnabled(flag) {
    const next = Boolean(flag);
    if (next === telemetryEnabled) return;
    telemetryEnabled = next;
    if (!telemetryEnabled) {
      stopBwTicker();
      bwGlobalSeries.length = 0;
      activeEntries.forEach((e) => { if (typeof e.ctrl._bwReset === "function") tryDo(() => e.ctrl._bwReset()); });
    } else {
      activeEntries.forEach((e) => { if (typeof e.ctrl._bwReset === "function") tryDo(() => e.ctrl._bwReset()); });
      ensureBwTicker();
    }
  }

  const perfRecord = (camId, ev, ms, detail) => {
    if (global.SauronPerf && global.SauronPerf.recordStream) global.SauronPerf.recordStream(camId, ev, ms, detail);
  };
  const wsUrlFor = (p) => `${global.location.protocol === "https:" ? "wss:" : "ws:"}//${global.location.host}${p}`;
  const jitteredBackoff = (attempt, baseMs = 1000, maxMs = 30000) => {
    const cap = Math.min(maxMs, baseMs * Math.pow(2, Math.min(attempt, 6)));
    return Math.round(cap * (0.5 + Math.random() * 0.5));
  };
  const tryDo = (fn) => { try { return fn(); } catch (_e) { return undefined; } };
  const resetVideo = (v) => tryDo(() => { v.pause(); v.removeAttribute("src"); v.load(); });
  const applyMuted = (v, muted, resume) => {
    if (!v) return;
    v.muted = muted;
    if (!muted) { v.volume = 1; if (resume && v.paused) resume(); }
  };

  function detectSupportedMseCodecs(includeAudio) {
    const wantAudio = includeAudio !== false;
    const key = wantAudio ? "audio" : "videoOnly";
    if (mseCodecsCache[key] !== null) return mseCodecsCache[key];
    const MS = global.MediaSource;
    if (!MS || typeof MS.isTypeSupported !== "function") return (mseCodecsCache[key] = "");
    const vid = ["hvc1.1.6.L153.B0", "hev1.1.6.L153.B0", "hvc1.1.6.L120.90", "hev1.1.6.L120.90", "avc1.640029", "avc1.64002A", "avc1.4D401F", "avc1.42E01E"];
    const out = vid.filter((c) => tryDo(() => MS.isTypeSupported(`video/mp4; codecs="${c}"`)));
    if (wantAudio) {
      for (const c of ["mp4a.40.2", "opus"]) {
        if (tryDo(() => MS.isTypeSupported(`audio/mp4; codecs="${c}"`) || MS.isTypeSupported(`video/mp4; codecs="${c}"`))) out.push(c);
      }
    }
    return (mseCodecsCache[key] = out.length ? out.join(",") : (wantAudio ? "avc1.640029,mp4a.40.2" : "avc1.640029"));
  }

  function resolveSupportedMime(raw) {
    const MS = global.MediaSource;
    if (!raw || !MS) return "";
    const norm = raw.includes("/") ? raw : `video/mp4; codecs="${raw}"`;
    const alts = [norm];
    if (norm.includes("hev1.")) alts.push(norm.replace(/hev1\./g, "hvc1."));
    else if (norm.includes("hvc1.")) alts.push(norm.replace(/hvc1\./g, "hev1."));
    return alts.find((m) => tryDo(() => MS.isTypeSupported(m))) || "";
  }

  function browserSupportsHevcMp4() {
    if (hevcSupportedCache !== null) return hevcSupportedCache;
    hevcSupportedCache = Boolean(tryDo(() => {
      const v = document.createElement("video");
      if (v && v.canPlayType && ["hvc1.1.6.L120.90", "hvc1.1.6.L93.B0", "hev1.1.6.L120.90", "hev1.1.6.L93.B0"].some((c) => v.canPlayType(`video/mp4; codecs="${c}"`))) return true;
      const MS = global.MediaSource;
      return Boolean(MS && MS.isTypeSupported && (MS.isTypeSupported('video/mp4; codecs="hvc1.1.6.L153.B0"') || MS.isTypeSupported('video/mp4; codecs="hvc1.1.6.L120.90"')));
    }));
    return hevcSupportedCache;
  }

  function safePlayVideo(videoEl, muted, onAutoplayMuted, held) {
    if (held()) return;
    videoEl.muted = muted;
    videoEl.volume = 1;
    const src = videoEl.src, stream = videoEl.srcObject, p = videoEl.play();
    if (p && p.catch) p.catch((err) => {
      if (held() || videoEl.muted || err?.name !== "NotAllowedError" || videoEl.src !== src || videoEl.srcObject !== stream) return;
      videoEl.muted = true;
      onAutoplayMuted();
      videoEl.play().catch(() => {});
    });
  }

  function waitForIceGathering(pc, signal) {
    return new Promise((resolve) => {
      if (pc.iceGatheringState === "complete") return resolve();
      let settled = false, hostGrace = null;
      const done = () => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        if (hostGrace) clearTimeout(hostGrace);
        signal?.removeEventListener("abort", done);
        pc.removeEventListener("icegatheringstatechange", onState);
        pc.removeEventListener("icecandidate", onCand);
        resolve();
      };
      const onState = () => { if (pc.iceGatheringState === "complete") done(); };
      const onCand = (ev) => {
        if (!ev.candidate) return done();
        if (!hostGrace && ev.candidate.candidate && ev.candidate.candidate.includes("typ host")) hostGrace = setTimeout(done, 100);
      };
      const timer = setTimeout(done, 650);
      signal?.addEventListener("abort", done);
      pc.addEventListener("icegatheringstatechange", onState);
      pc.addEventListener("icecandidate", onCand);
    });
  }

  // Bounded Global Snapshot Queue (max 3 concurrent HTTP/1.1 requests + ETag/304)
  const MAX_SNAP_INFLIGHT = 3;
  let snapInFlight = 0;
  const snapPending = [];

  function pumpSnapshotQueue() {
    while (snapInFlight < MAX_SNAP_INFLIGHT && snapPending.length) {
      const task = snapPending.shift();
      snapInFlight++;
      task.run().finally(() => { snapInFlight = Math.max(0, snapInFlight - 1); pumpSnapshotQueue(); });
    }
  }

  function enqueueSnapshot(url, etag, onResult, onError) {
    const ac = typeof AbortController !== "undefined" ? new AbortController() : null;
    const task = {
      cancelled: false,
      abort() {
        task.cancelled = true;
        const index = snapPending.indexOf(task);
        if (index !== -1) snapPending.splice(index, 1);
        else ac?.abort();
      },
      async run() {
        const deadline = ac && setTimeout(() => ac.abort(), 5000);
        try {
          const headers = { Accept: "image/jpeg,image/*" };
          if (etag) headers["If-None-Match"] = etag;
          const resp = await fetch(url, { credentials: "same-origin", headers, signal: ac ? ac.signal : undefined });
          if (task.cancelled) return;
          if (resp.status === 304) return onResult({ notModified: true, etag: resp.headers.get("ETag") || etag });
          if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
          const blob = await resp.blob();
          if (!task.cancelled) onResult({ blob, etag: resp.headers.get("ETag") || "" });
        } catch (err) {
          if (!task.cancelled) onError(err);
        } finally {
          clearTimeout(deadline);
        }
      },
    };
    snapPending.push(task);
    pumpSnapshotQueue();
    return task;
  }

  function captureVideoFrame(videoEl) {
    if (!videoEl || videoEl.readyState < 2 || !videoEl.videoWidth || !videoEl.videoHeight) return "";
    return tryDo(() => {
      const scale = Math.min(videoEl.videoWidth, 960) / videoEl.videoWidth;
      const c = document.createElement("canvas");
      c.width = Math.max(2, Math.round(videoEl.videoWidth * scale));
      c.height = Math.max(2, Math.round(videoEl.videoHeight * scale));
      const ctx = c.getContext("2d");
      if (!ctx) return "";
      ctx.drawImage(videoEl, 0, 0, c.width, c.height);
      return c.toDataURL("image/jpeg", 0.78);
    }) || "";
  }

  function registerController(ctrl, group) {
    const entry = { ctrl, group: group || "grid" };
    activeEntries.add(entry);
    ensureBwTicker();
    return () => {
      activeEntries.delete(entry);
      if (!activeEntries.size) stopBwTicker();
    };
  }

  // Some cameras put three HEVC slices in one RTP unit. go2rtc can leave
  // Annex B separators inside the final MP4 NAL. Strict decoders then show
  // just the left third. Repair only this single-sample video fragment layout.
  function splitHevcSlices(buffer) {
    const size = buffer.byteLength, payload = 108;
    if (size < payload + 16) return buffer;
    const view = new DataView(buffer);
    if (view.getUint32(0) !== 100 || view.getUint32(4) !== 0x6d6f6f66 || // moof
        view.getUint32(32) !== 28 || view.getUint32(36) !== 0x74666864 || view.getUint32(40) !== 0x20038 || // tfhd
        view.getUint32(44) !== 1 || view.getUint32(52) !== size - payload ||
        view.getUint32(80) !== 20 || view.getUint32(84) !== 0x7472756e || view.getUint32(88) !== 1 || // trun
        view.getUint32(92) !== 1 || view.getUint32(96) !== payload ||
        view.getUint32(100) !== size - 100 || view.getUint32(104) !== 0x6d646174) return buffer; // mdat

    // Skip length-prefixed parameter sets before the picture.
    const bytes = new Uint8Array(buffer);
    let start = payload;
    while (start + 6 < size) {
      const length = view.getUint32(start);
      start += 4;
      if (length < 3 || start + length > size) return buffer;
      if (start + length === size) break;
      if (bytes[start] < 64 || bytes[start] > 68 || bytes[start + 1] !== 1) return buffer;
      start += length;
    }
    if (start + 15 > size || bytes[start] >= 64 || (bytes[start] & 1) || bytes[start + 1] !== 1 ||
        !(bytes[start + 2] & 128)) return buffer;
    const header = view.getUint16(start);
    let first = 0, second = 0;
    for (let i = bytes.indexOf(1, start + 5); i !== -1; i = bytes.indexOf(1, i + 1)) {
      if (bytes[i - 1] || bytes[i - 2]) continue;
      if (second || !bytes[i - 3] || i + 3 >= size || view.getUint16(i + 1) !== header ||
          (bytes[i + 3] & 128)) return buffer;
      if (!first) first = i - 2;
      else second = i - 2;
    }
    if (!second) return buffer;

    // Replacing two three-byte markers with four-byte lengths adds two bytes.
    const out = new Uint8Array(size + 2), fixed = new DataView(out.buffer);
    out.set(bytes.subarray(0, first));
    out.set(bytes.subarray(first + 3, second), first + 4);
    out.set(bytes.subarray(second + 3), second + 5);
    fixed.setUint32(start - 4, first - start);
    fixed.setUint32(first, second - first - 3);
    fixed.setUint32(second + 1, size - second - 3);
    fixed.setUint32(52, out.length - payload);
    fixed.setUint32(100, out.length - 100);
    return out.buffer;
  }

  // LIVE STREAM CONTROLLER (MSE -> Video-Only MSE -> WebRTC -> Bounded ETag Snapshot)
  function attachLive(videoEl, camId, opts = {}) {
    let snapImg = opts.snapshotImgEl || null;
    const onState = typeof opts.onState === "function" ? opts.onState : () => {};
    const onFirstFrame = typeof opts.onFirstFrame === "function" ? opts.onFirstFrame : () => {};
    const onUpgradeFailed = typeof opts.onUpgradeFailed === "function" ? opts.onUpgradeFailed : null;
    const onAutoplayMuted = typeof opts.onAutoplayMuted === "function" ? opts.onAutoplayMuted : () => {};
    const primarySrc = String(opts.streamSrc || camId);
    const snapBase = `/api/stream/snapshot?src=${encodeURIComponent(primarySrc)}&w=${opts.snapWidth || (opts.includeAudio ? 960 : 480)}`;
    const includeAudio = opts.includeAudio !== false;

    let desiredMuted = opts.muted !== false, destroyed = false, suspended = false;
    let mseWantAudio = includeAudio;
    let streamStatus = "connecting", transport = "connecting", codecLabel = "", lastError = "";
    let pc = null, rtcAbort = null, ws = null, ms = null, sb = null, msUrl = null;
    let onSourceOpen = null, onSbUpdateEnd = null, onSbError = null;
    let mseFailures = 0;
    let webrtcCooldownUntil = 0;
    let firstFrameNotified = false, upgradeFailNotified = false, tConnectStart = performance.now(), ttfbMs = 0, firstFrameMs = 0, totalReconnects = 0;
    let snapTask = null, snapEtag = "", snapBlobUrl = null;
    let bwCurBytes = 0, bwTotalBytes = 0, bwLastBps = 0, bwWindowBytes = 0, prevRtcBytes = 0, rtcStatsBusy = false;
    let prevDecodedFrames = 0, fpsVal = 0, droppedVal = 0;
    const bwSeries = [], bwBytesRing = [];
    const timers = { watchdog: null, reconnect: null, poster: null, snapLoop: null, mseUpgrade: null, stall: null, decodeCheck: null };

    videoEl.autoplay = true;
    const held = () => destroyed || suspended;
    const muteFallback = () => { desiredMuted = true; onAutoplayMuted(); };
    const doPlay = () => safePlayVideo(videoEl, desiredMuted, muteFallback, held);
    const hasLoadedSnap = () => Boolean(snapImg && snapImg.getAttribute("src") && snapImg.naturalWidth > 0);

    function clearDecodeListener() {
      if (!timers.decodeCheck) return;
      clearTimeout(timers.decodeCheck); timers.decodeCheck = null;
      for (const ev of decodeEvents) videoEl.removeEventListener(ev, fireFirstFrame);
    }

    function cleanupTransport() {
      clearDecodeListener();
      if (timers.stall) { clearInterval(timers.stall); timers.stall = null; }
      for (const k in timers) {
        if (timers[k]) { clearTimeout(timers[k]); timers[k] = null; }
      }
      if (snapTask) { snapTask.abort(); snapTask = null; }
      if (rtcAbort) { tryDo(() => rtcAbort.abort()); rtcAbort = null; }
      if (pc) {
        tryDo(() => { pc.ontrack = pc.onconnectionstatechange = pc.oniceconnectionstatechange = null; pc.close(); });
        pc = null;
      }
      prevRtcBytes = 0; rtcStatsBusy = false;
      if (videoEl.srcObject) tryDo(() => { videoEl.srcObject = null; });
      if (ws) { tryDo(() => { ws.onopen = ws.onmessage = ws.onerror = ws.onclose = null; ws.close(); }); ws = null; }
      if (sb) {
        if (onSbUpdateEnd) sb.removeEventListener("updateend", onSbUpdateEnd);
        if (onSbError) sb.removeEventListener("error", onSbError);
        tryDo(() => { if (ms && ms.readyState === "open") sb.abort(); });
        sb = null;
      }
      if (ms) {
        if (onSourceOpen) ms.removeEventListener("sourceopen", onSourceOpen);
        tryDo(() => { if (ms.readyState === "open") ms.endOfStream(); });
        ms = null;
      }
      onSourceOpen = onSbUpdateEnd = onSbError = null;
      if (msUrl) { tryDo(() => URL.revokeObjectURL(msUrl)); msUrl = null; }
      // The video layer sits above the snapshot, even after its source is reset.
      videoEl.style.opacity = "0";
      if (videoEl.src) resetVideo(videoEl);
    }

    function fireFirstFrame() {
      if (held() || firstFrameNotified || videoEl.readyState < 2 || !videoEl.videoWidth) return;
      clearDecodeListener();
      clearTimeout(timers.poster); timers.poster = null;
      if (snapTask) { snapTask.abort(); snapTask = null; }
      firstFrameNotified = true;
      firstFrameMs = Math.round(performance.now() - tConnectStart);
      videoEl.style.opacity = "1";
      if (snapImg) snapImg.style.opacity = "0";
      startStallWatchdog();
      notify("live", transport);
      perfRecord(camId, "firstFrame", firstFrameMs, `${transport} ${codecLabel}`.trim());
      onFirstFrame();
    }

    function showVideoLayer(fail) {
      if (held() || firstFrameNotified) return;
      if (videoEl.readyState >= 2 && videoEl.videoWidth > 0) return fireFirstFrame();
      // Audio-only readyState must never promote a blank standby video.
      clearDecodeListener();
      for (const ev of decodeEvents) videoEl.addEventListener(ev, fireFirstFrame);
      timers.decodeCheck = setTimeout(() => {
        fireFirstFrame();
        if (!held() && !firstFrameNotified) fail("No decoded video frame");
      }, 3000);
    }

    function notify(status, modeLabel) {
      if (destroyed) return;
      streamStatus = status;
      transport = modeLabel || status;
      onState(status, transport);
    }

    function applySnapshotBlob(blob) {
      if (destroyed || !snapImg) return;
      const prevUrl = snapBlobUrl;
      snapImg.src = snapBlobUrl = URL.createObjectURL(blob);
      if (prevUrl) URL.revokeObjectURL(prevUrl);
      snapImg.style.opacity = "1";
    }

    function scheduleDelayedPoster() {
      if (!snapImg || opts.skipPoster || hasLoadedSnap()) return;
      timers.poster = setTimeout(() => {
        timers.poster = null;
        if (destroyed || suspended || streamStatus === "live") return;
        snapTask = enqueueSnapshot(snapBase, snapEtag, (res) => {
          snapTask = null;
          if (destroyed || streamStatus === "live") return;
          if (res.etag) snapEtag = res.etag;
          if (res.blob) {
            if (telemetryEnabled) {
              const sz = Number(res.blob.size) || 0;
              bwCurBytes += sz; bwTotalBytes += sz;
            }
            applySnapshotBlob(res.blob);
          }
        }, () => { snapTask = null; });
      }, 650);
    }

    function startStallWatchdog() {
      let lastTime = videoEl.currentTime, stalled = 0;
      timers.stall = setInterval(() => {
        if (document.hidden) return;
        const time = videoEl.currentTime;
        if (!videoEl.error) {
          if (videoEl.paused && !stalled) doPlay();
          if (Math.abs(time - lastTime) >= 0.05) {
            lastTime = time; stalled = mseFailures = 0;
            return;
          }
          if (++stalled < 2) return;
          const ranges = stalled === 2 && tryDo(() => sb?.buffered);
          if (ranges?.length) {
            const last = ranges.length - 1, end = ranges.end(last);
            if (end > time + 0.15) {
              tryDo(() => { videoEl.currentTime = Math.max(ranges.start(last), end - 0.3); doPlay(); });
              return;
            }
          }
        }
        lastError = videoEl.error ? `MediaError ${videoEl.error.code}` : "Video decode stalled";
        totalReconnects++;
        perfRecord(camId, "stall", 0, lastError);
        startMse();
      }, 5000);
    }

    function startSnapshotFallback() {
      if (destroyed || suspended) return;
      cleanupTransport();
      if (onUpgradeFailed && !firstFrameNotified && !upgradeFailNotified) {
        upgradeFailNotified = true;
        tryDo(() => onUpgradeFailed(lastError || "Live video unavailable", ctrl));
        if (destroyed || suspended) return;
      }
      if (!snapImg) notify("offline", "Offline");
      else if (!hasLoadedSnap()) notify("connecting", "Reconnecting...");
      let failStreak = 0;
      const scheduleNext = (ms) => { if (!destroyed && !suspended) timers.snapLoop = setTimeout(fetchFrame, ms); };
      const fetchFrame = () => {
        timers.snapLoop = null;
        if (destroyed || suspended) return;
        if (document.hidden) return scheduleNext(3000);
        snapTask = enqueueSnapshot(snapBase, snapEtag, (res) => {
          snapTask = null;
          if (destroyed || suspended) return;
          failStreak = 0;
          if (res.etag) snapEtag = res.etag;
          if (res.blob) {
            if (telemetryEnabled) {
              const sz = Number(res.blob.size) || 0;
              bwCurBytes += sz; bwTotalBytes += sz;
            }
            applySnapshotBlob(res.blob);
          }
          else if (snapImg) snapImg.style.opacity = "1";
          if (streamStatus !== "snapshot") notify("snapshot", "Snapshot");
          scheduleNext(2200);
        }, (err) => {
          snapTask = null;
          if (destroyed || suspended) return;
          lastError = err ? err.message : "Snapshot error";
          if (++failStreak >= 2) { if (snapImg) snapImg.style.opacity = "0"; notify("offline", "Offline"); }
          scheduleNext(jitteredBackoff(Math.min(failStreak, 4), 2200, 15000));
        });
      };
      if (snapImg) fetchFrame();
      timers.mseUpgrade = setTimeout(function retryLive() {
        if (destroyed || suspended) return;
        if (document.hidden) { timers.mseUpgrade = setTimeout(retryLive, 3000); return; }
        mseFailures = 0; mseWantAudio = includeAudio; totalReconnects++;
        startMse();
      }, jitteredBackoff(1, includeAudio ? 12000 : 25000, includeAudio ? 22000 : 45000));
    }

    async function startWebRtc() {
      if (destroyed || suspended) return;
      if (!global.RTCPeerConnection || Date.now() < webrtcCooldownUntil) return startSnapshotFallback();
      cleanupTransport();
      firstFrameNotified = false;
      let peer = null;
      const current = () => !destroyed && !suspended && peer === pc;
      const failRtc = (reason) => {
        if (!current()) return;
        lastError = reason; webrtcCooldownUntil = Date.now() + 60000;
        startSnapshotFallback();
      };
      notify("connecting", "WebRTC");
      scheduleDelayedPoster();
      tConnectStart = performance.now();
      timers.watchdog = setTimeout(() => failRtc("WebRTC timeout"), 5000);
      try {
        peer = pc = new RTCPeerConnection({ iceServers: [] });
        peer.addTransceiver("video", { direction: "recvonly" });
        if (includeAudio) peer.addTransceiver("audio", { direction: "recvonly" });
        peer.ontrack = (ev) => {
          if (!current()) return;
          const stream = videoEl.srcObject || ev.streams?.[0] || new MediaStream();
          if (stream !== ev.streams?.[0]) stream.addTrack(ev.track);
          if (videoEl.srcObject !== stream) {
            videoEl.srcObject = stream; videoEl.playsInline = true;
            doPlay();
          }
          if (ev.track.kind === "video") {
            ttfbMs = Math.round(performance.now() - tConnectStart); codecLabel = "WebRTC";
            clearTimeout(timers.watchdog); timers.watchdog = null;
            showVideoLayer(failRtc);
          }
        };
        peer.onconnectionstatechange = peer.oniceconnectionstatechange = () => {
          const s = peer.connectionState, i = peer.iceConnectionState;
          if (["failed", "disconnected", "closed"].includes(s) || ["failed", "disconnected"].includes(i)) failRtc(`WebRTC ${s || i}`);
        };
        const offer = await peer.createOffer();
        if (!current()) return;
        await peer.setLocalDescription(offer);
        if (!current()) return;
        rtcAbort = global.AbortController ? new AbortController() : null;
        await waitForIceGathering(peer, rtcAbort?.signal);
        if (!current() || !peer.localDescription) return;
        const resp = await fetch(`/api/stream/webrtc?src=${encodeURIComponent(primarySrc)}`, {
          method: "POST", headers: { "Content-Type": "application/sdp" },
          body: peer.localDescription.sdp, credentials: "same-origin", signal: rtcAbort?.signal,
        });
        if (!resp.ok) throw new Error(`WebRTC HTTP ${resp.status}`);
        const raw = await resp.text();
        if (!current()) return;
        rtcAbort = null;
        let sdp = raw;
        if (raw.trim().startsWith("{")) sdp = tryDo(() => { const p = JSON.parse(raw); return p.sdp || p.value; }) || raw;
        if (!sdp || !sdp.includes("v=0")) throw new Error("Invalid WebRTC SDP");
        await peer.setRemoteDescription(new RTCSessionDescription({ type: "answer", sdp }));
      } catch (err) {
        failRtc(err?.message || "WebRTC failed");
      }
    }

    function freezePoster() {
      if (!snapImg) return;
      const frozen = captureVideoFrame(videoEl);
      if (frozen) {
        if (snapBlobUrl) { URL.revokeObjectURL(snapBlobUrl); snapBlobUrl = null; }
        snapImg.src = frozen; snapEtag = "";
      }
      if (frozen || hasLoadedSnap()) snapImg.style.opacity = "1";
    }

    function startMse() {
      if (destroyed || suspended) return;
      const codecsValue = global.MediaSource && global.WebSocket && detectSupportedMseCodecs(mseWantAudio);
      if (!codecsValue) return startWebRtc();

      cleanupTransport();
      firstFrameNotified = false;
      tConnectStart = performance.now();
      const queue = [];
      let queuedBytes = 0, started = false, quotaRetries = 0;
      const failMse = (reason) => {
        if (destroyed || suspended) return;
        lastError = reason;
        // Keep the current tier and try video-only before switching protocols.
        if (!firstFrameNotified && mseWantAudio) {
          mseWantAudio = false;
          perfRecord(camId, "mseVideoOnlyRetry", 0, reason);
          return startMse();
        }
        if (firstFrameNotified) {
          freezePoster();
          // A single good frame followed by another disconnect isn't a healthy session.
          if (mseFailures >= 3) return startWebRtc();
        } else if (mseFailures || /unsupported mime|codec|addSourceBuffer/i.test(reason)) return startWebRtc();
        // Cancel stale decode checks, watchdogs and poster work before backoff.
        cleanupTransport();
        totalReconnects++;
        timers.reconnect = setTimeout(startMse, jitteredBackoff(mseFailures++));
      };

      notify("connecting", "MSE");
      scheduleDelayedPoster();
      try {
        ws = new WebSocket(wsUrlFor(`/api/stream/mse?src=${encodeURIComponent(primarySrc)}`));
        ws.binaryType = "arraybuffer";
      } catch (_e) { return failMse("WS open failed"); }

      timers.watchdog = setTimeout(() => failMse("MSE connect timeout"), 9500);

      const flushQueue = () => {
        if (!sb || sb.updating || !queue.length) return;
        try {
          sb.appendBuffer(queue[0]);
          queuedBytes -= queue.shift().byteLength; quotaRetries = 0;
        } catch (err) {
          if (err.name === "QuotaExceededError" && ++quotaRetries <= 3) {
            try {
              const ranges = sb.buffered, s = ranges.start(0), e = ranges.end(ranges.length - 1);
              const pruneTo = Math.max(s + 0.5, Math.min(e - 1.5, Math.max(videoEl.currentTime - 1.5, e - 3)));
              return sb.remove(s, pruneTo);
            } catch (_e) { /* no removable range */ }
          }
          failMse(err.name || "MSE append error");
        }
      };

      onSbError = () => failMse("SourceBuffer error");
      onSbUpdateEnd = () => {
        if (!sb || sb.updating) return;
        try {
          const ranges = sb.buffered;
          if (ranges.length) {
            const s = ranges.start(0), e = ranges.end(ranges.length - 1);
            if (!started) {
              started = true; ttfbMs = Math.round(performance.now() - tConnectStart);
              clearTimeout(timers.watchdog); timers.watchdog = null;
              if (videoEl.currentTime < s) videoEl.currentTime = s;
              doPlay(); showVideoLayer(failMse);
            } else {
              if (e - videoEl.currentTime > 5.0 && videoEl.readyState >= 3) videoEl.currentTime = Math.max(ranges.start(ranges.length - 1), e - 1.5);
              if (videoEl.currentTime - s > 14) return sb.remove(s, videoEl.currentTime - 4.5);
            }
          }
        } catch (_e) { return failMse("MSE buffer update failed"); }
        flushQueue();
      };

      const initSourceBuffer = (rawMime) => {
        if (ms) return;
        const mimeType = resolveSupportedMime(rawMime);
        if (!mimeType) return failMse(`Unsupported mime: ${rawMime}`);
        codecLabel = mimeType.includes("hvc1") || mimeType.includes("hev1") ? "HEVC" : "H.264";
        onSourceOpen = () => {
          if (msUrl) { URL.revokeObjectURL(msUrl); msUrl = null; }
          if (sb || !ms || ms.readyState !== "open") return;
          try { sb = ms.addSourceBuffer(mimeType); sb.mode = "segments"; } catch (_e) { return failMse("addSourceBuffer failed"); }
          sb.addEventListener("error", onSbError);
          sb.addEventListener("updateend", onSbUpdateEnd);
          flushQueue();
        };
        try {
          ms = new MediaSource(); msUrl = URL.createObjectURL(ms);
          ms.addEventListener("sourceopen", onSourceOpen);
          videoEl.muted = desiredMuted; videoEl.volume = 1; videoEl.playsInline = true;
          videoEl.src = msUrl;
        } catch (_e) { failMse("MSE setup failed"); }
      };

      ws.onopen = () => {
        try { ws.send(JSON.stringify({ type: "mse", value: codecsValue })); } catch (_e) { failMse("WS send failed"); }
      };
      ws.onmessage = (ev) => {
        if (typeof ev.data === "string") {
          const msg = tryDo(() => JSON.parse(ev.data));
          if (msg?.type === "mse" && typeof msg.value === "string") initSourceBuffer(msg.value);
          else if (msg?.type === "error") failMse(msg.value || "go2rtc error");
        } else if (ev.data instanceof ArrayBuffer) {
          // Bound queue memory even while waiting for sourceopen / the init fragment.
          const rawLen = ev.data.byteLength;
          if (telemetryEnabled) { bwCurBytes += rawLen; bwTotalBytes += rawLen; }
          const checkSlices = codecLabel === "HEVC" && primarySrc === camId;
          if (queue.length >= 60 || queuedBytes + rawLen + (checkSlices ? 2 : 0) > 16 * 1024 * 1024) return failMse("MSE buffer backlog");
          const data = checkSlices ? splitHevcSlices(ev.data) : ev.data;
          queue.push(data); queuedBytes += data.byteLength;
          flushQueue();
        }
      };
      ws.onerror = () => failMse("WS error");
      ws.onclose = () => failMse(started ? "WS closed" : "WS closed before media");
    }

    const ctrl = {
      kind: "live", camId, streamSrc: primarySrc,
      getTransport: () => transport,
      setSnapshotImg: (el) => { snapImg = el || null; },
      _bwReset: () => {
        bwCurBytes = 0; bwLastBps = 0; bwWindowBytes = 0;
        bwSeries.length = 0; bwBytesRing.length = 0;
        prevDecodedFrames = 0; fpsVal = 0; droppedVal = 0; prevRtcBytes = 0; rtcStatsBusy = false;
      },
      _bwTick: (dtSec) => {
        if (pc && !rtcStatsBusy && typeof pc.getStats === "function") {
          const curPc = pc;
          rtcStatsBusy = true;
          tryDo(() => curPc.getStats().then((rep) => {
            rtcStatsBusy = false;
            if (destroyed || pc !== curPc || !rep) return;
            let sum = 0;
            rep.forEach((st) => { if (st.type === "inbound-rtp" && st.bytesReceived) sum += Number(st.bytesReceived) || 0; });
            if (sum >= prevRtcBytes && prevRtcBytes > 0) {
              const d = sum - prevRtcBytes;
              bwCurBytes += d; bwTotalBytes += d;
            }
            prevRtcBytes = sum;
          }).catch(() => { rtcStatsBusy = false; }));
        }
        const bytes = bwCurBytes; bwCurBytes = 0;
        const bps = dtSec > 0 ? Math.round((bytes * 8) / dtSec) : 0;
        bwLastBps = bps;
        bwSeries.push(bps);
        if (bwSeries.length > BW_WINDOW_SEC) bwSeries.shift();
        bwBytesRing.push(bytes);
        bwWindowBytes += bytes;
        if (bwBytesRing.length > BW_WINDOW_SEC) bwWindowBytes -= bwBytesRing.shift();
        const q = readPlaybackQuality(videoEl);
        if (q.total > 0) {
          fpsVal = prevDecodedFrames > 0 && q.total >= prevDecodedFrames ? Math.round(((q.total - prevDecodedFrames) / dtSec) * 10) / 10 : fpsVal;
          prevDecodedFrames = q.total;
        } else {
          fpsVal = 0; prevDecodedFrames = 0;
        }
        droppedVal = q.dropped;
        return { bytes, bps, codec: codecLabel || transport };
      },
      getStats: () => {
        const ranges = tryDo(() => sb?.buffered);
        const bufferSec = ranges?.length ? Number(Math.max(0, ranges.end(ranges.length - 1) - videoEl.currentTime).toFixed(2)) : 0;
        return {
          kind: "live", camId, streamSrc: primarySrc, tier: primarySrc === camId ? "main" : "sub",
          status: streamStatus, transport, codec: codecLabel,
          width: Number(videoEl?.videoWidth) || 0, height: Number(videoEl?.videoHeight) || 0,
          fps: fpsVal, droppedFrames: droppedVal,
          bps: bwLastBps, avg1mBps: bwBytesRing.length ? Math.round((bwWindowBytes * 8) / bwBytesRing.length) : bwLastBps,
          windowBytes: bwWindowBytes, totalBytes: bwTotalBytes, seriesBps: bwSeries.slice(),
          ttfbMs, firstFrameMs, reconnects: totalReconnects, bufferSec, lastError,
        };
      },
      captureFrame: () => captureVideoFrame(videoEl),
      catchUpLive: () => {
        if (destroyed || suspended || streamStatus !== "live") return;
        tryDo(() => {
          const ranges = sb?.buffered;
          if (ranges?.length && videoEl.readyState >= 2) {
            const last = ranges.length - 1, e = ranges.end(last);
            if (e - videoEl.currentTime > 3.5) videoEl.currentTime = Math.max(ranges.start(last), e - 1.2);
          }
          if (videoEl.paused) doPlay();
        });
      },
      setSuspended: (flag) => {
        const next = Boolean(flag);
        if (destroyed || next === suspended) return;
        suspended = next;
        if (suspended) {
          freezePoster(); cleanupTransport();
        } else {
          mseFailures = 0; mseWantAudio = includeAudio;
          timers.reconnect = setTimeout(startMse, Math.round(Math.random() * 280));
        }
      },
      setMuted: (muted) => { desiredMuted = Boolean(muted); applyMuted(videoEl, desiredMuted, streamStatus === "live" && doPlay); },
      destroy: () => {
        if (destroyed) return;
        destroyed = true;
        cleanupTransport();
        if (snapBlobUrl) URL.revokeObjectURL(snapBlobUrl);
        unregister();
      },
    };
    const unregister = registerController(ctrl, opts.group);
    startMse();
    return ctrl;
  }

  // RECORDED SEGMENT PLAYBACK CONTROLLER (Zero-HEAD Same-Segment & Single-Seg Hint Fast Path)
  function attachPlayback(videoEl, opts = {}) {
    let destroyed = false, suspended = false, curDateIso = opts.dateIso;
    const curCamId = opts.camId, curTier = opts.tier === "sub" ? "sub" : "main";
    let baseSec = Math.max(0, Math.round(Number(opts.startSec) || 0)), targetReqSec = baseSec;
    let loadedSegStartSec = null, loadedSegEndSec = null, loadedSegTier = "", loadedDateIso = "", loadedSegCodec = "";
    let resolvedTierLabel = curTier === "sub" ? "Sub MP4" : "4K MP4";
    let hasPendingSeek = false, pendingSeekOffset = 0, seekingToTarget = false;
    let curSpeed = Number(opts.speed) || 1, shouldPlay = opts.playing !== false, holdPlay = Boolean(opts.holdPlay);
    let activeSeekEpoch = Number(opts.seekEpoch) || 0, seekReadyReported = false, head = null;
    let tSeekStart = performance.now(), lastSeekMs = 0, lastStatus = "connecting", lastError = "", desiredMuted = opts.muted !== false;
    let prevDecodedFrames = 0, fpsVal = 0, droppedVal = 0;

    const findSegment = typeof opts.findSegment === "function" ? opts.findSegment : null;
    const onTimeUpdate = typeof opts.onTimeUpdate === "function" ? opts.onTimeUpdate : () => {};
    const onState = typeof opts.onState === "function" ? opts.onState : () => {};
    const onEnded = typeof opts.onEnded === "function" ? opts.onEnded : () => {};
    const onSeekReady = typeof opts.onSeekReady === "function" ? opts.onSeekReady : () => {};
    const onAutoplayMuted = typeof opts.onAutoplayMuted === "function" ? opts.onAutoplayMuted : () => {};
    const held = () => destroyed || suspended || !shouldPlay || holdPlay || head !== null || !videoEl.src;
    const muteFallback = () => { desiredMuted = true; onAutoplayMuted(); };
    const doPlay = () => safePlayVideo(videoEl, desiredMuted, muteFallback, held);
    function cancelHead() {
      if (!head) return;
      clearTimeout(head.deadline); head.ac?.abort(); head = null;
    }

    // Only the solo player uses the main tier in the grid. Ask the server to
    // prepare an index, without opening another video or fetching its bytes.
    const prepareEnabled = opts.group === "grid" && curTier === "main" && !!global.AbortController;
    let preparing = null, prepareSent = false, prepareAfter = 0;
    function cancelPrepare() {
      prepareAfter = 0;
      if (!preparing) return;
      clearTimeout(preparing.deadline);
      preparing.ac.abort(); preparing = null; prepareSent = false;
    }
    function maybePrepare(sec) {
      if (!prepareEnabled || prepareSent || loadedSegTier !== "main" || loadedSegStartSec == null ||
          held() || document.hidden || videoEl.paused || videoEl.readyState < 3) return;
      if (!prepareAfter) prepareAfter = Date.now() + 1000;
      const remaining = (loadedSegEndSec - sec) / curSpeed;
      if (!(remaining >= 1.5 && remaining <= 10) || Date.now() < prepareAfter) return;
      prepareSent = true;
      const req = preparing = { ac: new AbortController() };
      req.deadline = setTimeout(() => req.ac.abort(), Math.min(5000, (remaining - 0.5) * 1000));
      const url = `/api/v1/recordings/prepare?camera=${encodeURIComponent(curCamId)}&date=${encodeURIComponent(loadedDateIso)}&sec=${Math.floor(sec)}&tier=main`;
      fetch(url, { signal: req.ac.signal, cache: "no-store", priority: "low" })
        .catch(() => {}).finally(() => {
          clearTimeout(req.deadline);
          if (preparing === req) preparing = null;
        });
    }

    function notifySeekReady(status) {
      if (destroyed || seekReadyReported || activeSeekEpoch <= 0) return;
      seekReadyReported = true; lastSeekMs = Math.round(performance.now() - tSeekStart);
      perfRecord(curCamId, "seekReady", lastSeekMs, status || "ready");
      onSeekReady(activeSeekEpoch, status || "ready");
    }
    const maybeResolveSeekReady = () => {
      if (!destroyed && videoEl && !seekReadyReported && activeSeekEpoch > 0 && !hasPendingSeek && !videoEl.seeking && videoEl.readyState >= 2) notifySeekReady("ready");
    };
    function applyPendingSeek() {
      if (destroyed || !videoEl || !hasPendingSeek) return;
      const target = Number.isFinite(videoEl.duration) && videoEl.duration > 1 ? Math.min(Math.max(0, videoEl.duration - 0.4), Math.max(0, pendingSeekOffset)) : Math.max(0, pendingSeekOffset);
      tryDo(() => {
        if (Math.abs((Number(videoEl.currentTime) || 0) - target) > 0.15) videoEl.currentTime = target;
        hasPendingSeek = false; pendingSeekOffset = 0;
      });
    }
    function seekWithinLoaded(startSec, endSec, offset) {
      baseSec = startSec;
      if (endSec) loadedSegEndSec = endSec;
      hasPendingSeek = true; pendingSeekOffset = offset; seekingToTarget = offset > 0.2;
      applyPendingSeek();
      doPlay();
      lastStatus = "playback"; onState("playback", resolvedTierLabel);
      maybeResolveSeekReady();
    }
    const isHevcCodec = (c) => {
      const s = String(c || "").toLowerCase();
      return s === "hevc" || s === "h265" || s === "h.265" || s.startsWith("hvc1") || s.startsWith("hev1");
    };
    function markUnsupportedCodec() {
      cancelPrepare();
      lastError = "H.265 (HEVC) not supported";
      lastStatus = "unsupported";
      loadedSegStartSec = loadedSegEndSec = null; seekingToTarget = hasPendingSeek = false;
      resetVideo(videoEl);
      onState("unsupported", "H.265 (HEVC) not supported in this browser");
      notifySeekReady("unsupported");
    }

    const listeners = {
      loadedmetadata: () => { if (!head) applyPendingSeek(); },
      seeked: () => { if (!head && !videoEl.seeking) { seekingToTarget = hasPendingSeek = false; pendingSeekOffset = 0; maybeResolveSeekReady(); } },
      timeupdate: () => {
        if (head || !videoEl.src || hasPendingSeek || videoEl.seeking) return;
        if (seekingToTarget) { if (targetReqSec > baseSec + 1 && (Number(videoEl.currentTime) || 0) < 0.25) return; seekingToTarget = false; }
        const sec = Math.min(86399, baseSec + (Number(videoEl.currentTime) || 0));
        maybePrepare(sec);
        onTimeUpdate(sec, videoEl.currentTime);
      },
      canplay: () => {
        if (head || !videoEl.src) return;
        if (videoEl.readyState >= 2 && videoEl.videoWidth === 0 && videoEl.videoHeight === 0 && isHevcCodec(loadedSegCodec)) {
          markUnsupportedCodec();
          return;
        }
        applyPendingSeek(); videoEl.style.opacity = "1";
        tryDo(() => { videoEl.playbackRate = Math.max(0.25, Math.min(16, curSpeed)); });
        doPlay();
        lastStatus = "playback"; onState("playback", resolvedTierLabel);
        maybeResolveSeekReady();
      },
      error: () => {
        if (head || !videoEl.src) return;
        cancelPrepare();
        const code = videoEl.error?.code || 0;
        lastError = `MediaError ${code}`;
        if ((code === 3 || code === 4) && isHevcCodec(loadedSegCodec)) {
          markUnsupportedCodec();
          return;
        }
        lastStatus = "no-recording"; onState("no-recording", "No Recording"); notifySeekReady("no-recording");
      },
      ended: () => {
        cancelPrepare();
        if (!head && videoEl.src) onEnded(baseSec + (Number.isFinite(videoEl.duration) && videoEl.duration > 0 ? videoEl.duration : 300));
      },
    };
    if (prepareEnabled) {
      listeners.waiting = listeners.seeking = listeners.pause = cancelPrepare;
      document.addEventListener?.("visibilitychange", cancelPrepare);
    }
    videoEl.autoplay = false; videoEl.preload = "auto";
    videoEl.muted = desiredMuted; videoEl.volume = 1; videoEl.playsInline = true;
    Object.entries(listeners).forEach(([ev, fn]) => videoEl.addEventListener(ev, fn));

    function commitSegmentLoad(resolvedStart, resolvedEnd, activeTier, segCodec, reqSec, baseUrl, forceReload) {
      resolvedTierLabel = activeTier === "sub" ? "Sub MP4" : "4K MP4";
      loadedSegCodec = String(segCodec || "").toLowerCase();
      if (!browserSupportsHevcMp4() && isHevcCodec(loadedSegCodec)) {
        markUnsupportedCodec();
        return;
      }
      const offset = Math.max(0, reqSec - resolvedStart);
      if (!forceReload && !videoEl.error && loadedDateIso === curDateIso && loadedSegStartSec === resolvedStart && loadedSegTier === activeTier && videoEl.readyState >= 1 && videoEl.src) {
        return seekWithinLoaded(resolvedStart, resolvedEnd, offset);
      }
      baseSec = resolvedStart; loadedSegStartSec = resolvedStart; loadedSegEndSec = resolvedEnd || null;
      loadedSegTier = activeTier; loadedDateIso = curDateIso;
      prepareSent = false;
      hasPendingSeek = seekingToTarget = offset > 0.2; pendingSeekOffset = offset;
      videoEl.src = baseUrl; videoEl.load();
    }

    function loadAt(dateIso, sec, playingFlag, forceReload, seekOpts) {
      if (destroyed || !videoEl) return;
      cancelPrepare();
      curDateIso = dateIso || curDateIso;
      const reqSec = Math.max(0, Math.min(86399, Math.round(Number(sec) || 0)));
      targetReqSec = reqSec; tSeekStart = performance.now();
      if (typeof playingFlag === "boolean") shouldPlay = playingFlag;
      if (seekOpts && typeof seekOpts === "object") {
        if (seekOpts.epoch !== undefined) { activeSeekEpoch = Number(seekOpts.epoch) || 0; seekReadyReported = false; }
        if (typeof seekOpts.holdPlay === "boolean") holdPlay = seekOpts.holdPlay;
      }
      cancelHead();
      if (held() && !videoEl.paused) videoEl.pause();

      // Fast Path 1 (<1ms, 0 RTT): already loaded inside this exact MP4 segment
      if (!forceReload && !videoEl.error && loadedDateIso === curDateIso && loadedSegStartSec !== null && loadedSegEndSec !== null &&
          reqSec >= loadedSegStartSec && reqSec < loadedSegEndSec - 0.4 && videoEl.readyState >= 1 && videoEl.src) {
        return seekWithinLoaded(loadedSegStartSec, loadedSegEndSec, Math.max(0, reqSec - loadedSegStartSec));
      }

      const baseUrl = `/api/v1/recordings/play?camera=${encodeURIComponent(curCamId)}&date=${encodeURIComponent(curDateIso)}&sec=${reqSec}&tier=${encodeURIComponent(curTier)}`;
      lastStatus = "connecting"; onState("connecting", "Seeking");

      // Fast Path 2 (0 HEAD): single-segment timeline bar already carries exact segment bounds + codec
      if (!forceReload && findSegment) {
        const h = findSegment(curCamId, curDateIso, reqSec);
        if (h && (!h.segmentCount || h.segmentCount === 1) && Number.isFinite(h.startSec) && Number.isFinite(h.endSec) && h.codec) {
          return commitSegmentLoad(h.startSec, h.endSec, h.tier === "sub" ? "sub" : h.tier === "main" ? "main" : curTier, h.codec, reqSec, baseUrl, false);
        }
      }

      // Ignore media events from the previous segment until metadata for this seek arrives.
      if (!videoEl.paused) videoEl.pause();
      const request = head = { ac: global.AbortController ? new AbortController() : null };
      function unavailable(status, reason) {
        if (request !== head) return;
        cancelHead();
        lastError = reason; lastStatus = status;
        loadedSegStartSec = loadedSegEndSec = null; seekingToTarget = hasPendingSeek = false;
        resetVideo(videoEl); onState(status, reason); notifySeekReady(status);
      }
      request.deadline = setTimeout(() => unavailable("offline", "Recording lookup timed out"), 12000);
      fetch(baseUrl, { method: "HEAD", credentials: "same-origin", signal: request.ac?.signal })
        .then((resp) => {
          if (request !== head) return;
          if (resp.status === 404) return unavailable("no-recording", "No Recording");
          if (resp.status === 415) return unavailable("unsupported", "H.265 (HEVC) not supported in this browser");
          if (!resp.ok) return unavailable("offline", `Recording HTTP ${resp.status}`);
          const activeTier = String(resp.headers.get("X-Sauron-Segment-Tier") || curTier).toLowerCase() === "sub" ? "sub" : "main";
          const segStart = Number(resp.headers.get("X-Sauron-Segment-Start-Sec") || NaN);
          const segEnd = Number(resp.headers.get("X-Sauron-Segment-End-Sec"));
          if (!Number.isFinite(segStart)) return unavailable("offline", "Missing segment metadata");
          clearTimeout(request.deadline); head = null;
          commitSegmentLoad(segStart, segEnd > segStart ? segEnd : null, activeTier, resp.headers.get("X-Sauron-Codec"), reqSec, baseUrl, forceReload);
        })
        .catch((err) => unavailable("offline", err?.message || "Recording lookup failed"));
    }

    const ctrl = {
      kind: "playback", camId: curCamId,
      _bwReset: () => { prevDecodedFrames = 0; fpsVal = 0; droppedVal = 0; },
      _bwTick: (dtSec) => {
        const q = readPlaybackQuality(videoEl);
        if (q.total > 0) {
          fpsVal = prevDecodedFrames > 0 && q.total >= prevDecodedFrames ? Math.round(((q.total - prevDecodedFrames) / dtSec) * 10) / 10 : fpsVal;
          prevDecodedFrames = q.total;
        } else {
          fpsVal = 0; prevDecodedFrames = 0;
        }
        droppedVal = q.dropped;
        return { bytes: 0, bps: 0, codec: "" };
      },
      getStats: () => {
        const ranges = tryDo(() => videoEl?.buffered);
        const bufferSec = ranges?.length ? Number(Math.max(0, ranges.end(ranges.length - 1) - (Number(videoEl.currentTime) || 0)).toFixed(2)) : 0;
        return {
          kind: "playback", camId: curCamId, streamSrc: `${curCamId}:${curTier}`, tier: curTier, status: lastStatus,
          transport: resolvedTierLabel, codec: isHevcCodec(loadedSegCodec) ? "HEVC" : (loadedSegCodec ? loadedSegCodec.toUpperCase() : (curTier === "sub" ? "H.264" : "HEVC")),
          width: Number(videoEl?.videoWidth) || 0, height: Number(videoEl?.videoHeight) || 0,
          fps: fpsVal, droppedFrames: droppedVal,
          bps: 0, avg1mBps: 0, windowBytes: 0, totalBytes: 0, seriesBps: [],
          ttfbMs: lastSeekMs, firstFrameMs: lastSeekMs, reconnects: 0, bufferSec, lastError,
        };
      },
      loadAt,
      setPlaying: (play) => { shouldPlay = Boolean(play); holdPlay = false; if (shouldPlay) doPlay(); else { cancelPrepare(); videoEl.pause(); } },
      setSuspended: (flag) => { suspended = Boolean(flag); if (suspended) { cancelPrepare(); videoEl.pause(); } else doPlay(); },
      setMuted: (muted) => { desiredMuted = Boolean(muted); applyMuted(videoEl, desiredMuted, doPlay); },
      setSpeed: (sp) => { curSpeed = Math.max(0.25, Math.min(16, Number(sp) || 1)); if (videoEl) tryDo(() => { videoEl.playbackRate = curSpeed; }); },
      stepFrame: (df) => {
        if (!videoEl) return;
        shouldPlay = false; cancelPrepare(); videoEl.pause();
        tryDo(() => { videoEl.currentTime = Math.max(0, (Number(videoEl.currentTime) || 0) + (Number(df) || 1) / 30); });
      },
      destroy: () => {
        if (destroyed) return;
        destroyed = true;
        cancelHead(); cancelPrepare();
        if (prepareEnabled) document.removeEventListener?.("visibilitychange", cancelPrepare);
        Object.entries(listeners).forEach(([ev, fn]) => videoEl.removeEventListener(ev, fn));
        resetVideo(videoEl);
        unregister();
      },
    };
    const unregister = registerController(ctrl, opts.group);
    loadAt(curDateIso, baseSec, shouldPlay, false);
    return ctrl;
  }

  const eachInGroup = (group, fn) => activeEntries.forEach((e) => { if (!group || e.group === group) tryDo(() => fn(e.ctrl)); });

  global.SauronStreamPlayer = {
    attachLive,
    attachPlayback,
    setTelemetryEnabled,
    destroyAll: (group) => { eachInGroup(group, (c) => c.destroy()); if (!group) { activeEntries.clear(); stopBwTicker(); } },
    setGroupSuspended: (group, s) => eachInGroup(group, (c) => c.setSuspended && c.setSuspended(s)),
    catchUpGroup: (group) => eachInGroup(group, (c) => c.catchUpLive && c.catchUpLive()),
    getAllStats: () => Array.from(activeEntries, (e) => e.ctrl.getStats()),
    getBandwidthSummary: () => {
      let windowBytes = 0, windowH265Bytes = 0, windowH264Bytes = 0, windowOtherBytes = 0;
      for (const p of bwGlobalSeries) {
        windowBytes += p.bytes;
        windowH265Bytes += p.h265Bytes;
        windowH264Bytes += p.h264Bytes;
        windowOtherBytes += p.otherBytes;
      }
      const last = bwGlobalSeries[bwGlobalSeries.length - 1];
      const spanSec = bwGlobalSeries.length;
      return {
        windowSec: BW_WINDOW_SEC,
        windowSpanSec: spanSec,
        series: bwGlobalSeries.slice(),
        sessionBytes: { ...bwSessionBytes },
        totals: {
          totalBps: last ? last.totalBps : 0,
          avg1mBps: spanSec > 0 ? Math.round((windowBytes * 8) / spanSec) : 0,
          h265Bps: last ? last.h265Bps : 0,
          h264Bps: last ? last.h264Bps : 0,
          otherBps: last ? last.otherBps : 0,
          windowBytes,
          windowH265Bytes,
          windowH264Bytes,
          windowOtherBytes,
        },
      };
    },
  };
})(window);
