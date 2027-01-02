/* Sauron NVR - LG webOS Production Video Engine (100% ES5 / Chromium 38 Safe) */
(function (global) {
  "use strict";

  var MSE_VIDEO = ["avc1.640029", "avc1.64002A", "avc1.4D401F", "avc1.42E01E", "hvc1.1.6.L153.B0", "hev1.1.6.L153.B0", "hvc1.1.6.L120.90", "hev1.1.6.L120.90"];
  var MSE_AUDIO = ["mp4a.40.2"];
  var URL_OBJ = global.URL || global.webkitURL;
  var _legacyMemo = null, _codecsMemo = {}, _segMetaCache = {}, _segMetaKeys = [];

  function perfRecord(k, d) { if (global.SauronTvPerf && global.SauronTvPerf.record) global.SauronTvPerf.record(k, d); }
  function perfInc(k, n) { if (global.SauronTvPerf && global.SauronTvPerf.inc) global.SauronTvPerf.inc(k, n); }
  function clearT(id) { if (id) clearTimeout(id); return null; }
  function revokeSafe(u) { if (u && URL_OBJ && URL_OBJ.revokeObjectURL) { try { URL_OBJ.revokeObjectURL(u); } catch (_) {} } }
  function jitter(ms) { return Math.round(ms * (0.82 + Math.random() * 0.36)); }
  function clearXhr(xhr, doAbort) {
    if (!xhr) return;
    try { xhr.onreadystatechange = xhr.onerror = xhr.ontimeout = null; if (doAbort) xhr.abort(); } catch (_) {}
  }
  function resetVideo(v, deferLoad) {
    if (!v) return;
    setElClass(v, "is-playing", false);
    v.onplaying = v.onloadedmetadata = v.onloadeddata = v.oncanplay = v.onseeked = v.ontimeupdate = v.onended = v.onerror = null;
    v.onwaiting = v.onseeking = v.onpause = null;
    try {
      v.pause();
      if ("srcObject" in v) v.srcObject = null;
      v.removeAttribute("src");
      if (deferLoad) setTimeout(function () { try { if (!v.src && !v.srcObject) v.load(); } catch (_) {} }, 0);
      else v.load();
    } catch (_) {}
  }
  function setElClass(el, cls, on) {
    if (!el) return;
    var cur = el.className || "", has = (" " + cur + " ").indexOf(" " + cls + " ") !== -1;
    if (on && !has) el.className = (cur ? cur + " " : "") + cls;
    else if (!on && has) el.className = (" " + cur + " ").replace(" " + cls + " ", " ").replace(/^\s+|\s+$/g, "");
  }
  function isLegacyChromiumWebOS() {
    if (_legacyMemo === null) _legacyMemo = /Chrome\/(3\d|4[0-5])\./.test((global.navigator && global.navigator.userAgent) || "");
    return _legacyMemo;
  }
  function detectSupportedMseCodecs(includeAudio) {
    var key = includeAudio === false ? "v" : "va";
    if (_codecsMemo[key] !== undefined) return _codecsMemo[key];
    var MS = global.MediaSource || global.WebKitMediaSource;
    if (typeof MS !== "function" || typeof MS.isTypeSupported !== "function") return (_codecsMemo[key] = "");
    var out = [], i;
    for (i = 0; i < MSE_VIDEO.length; i++) { try { if (MS.isTypeSupported('video/mp4; codecs="' + MSE_VIDEO[i] + '"')) out.push(MSE_VIDEO[i]); } catch (_) {} }
    if (includeAudio !== false) {
      for (i = 0; i < MSE_AUDIO.length; i++) {
        var ac = MSE_AUDIO[i];
        try { if (MS.isTypeSupported('audio/mp4; codecs="' + ac + '"') || MS.isTypeSupported('video/mp4; codecs="avc1.42E01E,' + ac + '"')) out.push(ac); } catch (_) {}
      }
    }
    return (_codecsMemo[key] = out.join(","));
  }
  function toWsUrl(httpBase, pathAndQuery) {
    var base = String(httpBase || "").replace(/\/+$/, "");
    if (base.indexOf("https://") === 0) return "wss://" + base.slice(8) + pathAndQuery;
    if (base.indexOf("http://") === 0) return "ws://" + base.slice(7) + pathAndQuery;
    return (global.location && global.location.protocol === "https:" ? "wss://" : "ws://") + base + pathAndQuery;
  }
  function applyVideoMutedState(v, wantMuted) {
    if (!v) return;
    var m = Boolean(wantMuted);
    v.muted = v.defaultMuted = m;
    try { if (m) v.setAttribute("muted", ""); else { v.removeAttribute("muted"); v.volume = 1; } } catch (_) {}
  }
  function playVideoSafe(v, wantMuted, onAutoplayMuted) {
    if (!v) return;
    applyVideoMutedState(v, wantMuted);
    try {
      var src = v.src, p = v.play();
      if (p && typeof p.catch === "function") {
        p.catch(function (err) {
          if (err && (err.name === "NotAllowedError" || String(err).indexOf("NotAllowed") !== -1) && !v.muted) {
            if (src !== v.src || (onAutoplayMuted && onAutoplayMuted() === false)) return;
            applyVideoMutedState(v, true);
            try { var p2 = v.play(); if (p2 && typeof p2.catch === "function") p2.catch(function () {}); } catch (_) {}
          }
        });
      }
    } catch (_) {}
  }
  /* Warm FrameBank (Bounded 16-Cam Blob Store for 0ms Grid <-> 1x1 Handoff) */
  function createFrameBank(maxEntries) {
    var cap = maxEntries > 0 && isFinite(maxEntries) ? Math.ceil(maxEntries) : 16, map = Object.create(null), order = [];
    return {
      get: function (id) { return map[id] || null; },
      getUrl: function (id) { return map[id] ? map[id].blobUrl : ""; },
      put: function (id, blobUrl, etag) {
        if (!id || !blobUrl) return;
        var prev = map[id];
        map[id] = { blobUrl: blobUrl, etag: etag || "" };
        var idx = order.indexOf(id); if (idx !== -1) order.splice(idx, 1); order.push(id);
        if (prev && prev.blobUrl && prev.blobUrl !== blobUrl) {
          var oldU = prev.blobUrl;
          setTimeout(function () { revokeSafe(oldU); }, 60);
        }
        while (order.length > cap) {
          var evId = order.shift(), ev = map[evId];
          delete map[evId];
          if (ev && ev.blobUrl) revokeSafe(ev.blobUrl);
        }
      },
      clear: function () {
        for (var i = 0; i < order.length; i++) if (map[order[i]] && map[order[i]].blobUrl) revokeSafe(map[order[i]].blobUrl);
        map = Object.create(null); order.length = 0;
      },
      count: function () { return order.length; }
    };
  }

  /* Live 1x1 Player (Strict 4K Main Only: 4K MSE / Native 4K HLS) */
  function createLivePlayer(opts) {
    var video = opts.videoEl, serverUrl = String(opts.serverUrl || "").replace(/\/+$/, "");
    var streamSrc = opts.streamSrc, mode = opts.mode || "mse";
    var onStatus = typeof opts.onStatus === "function" ? opts.onStatus : function () {};
    var onAutoplayMuted = typeof opts.onAutoplayMuted === "function" ? opts.onAutoplayMuted : null;
    var isMuted = Boolean(opts.muted), legacyWebOS = isLegacyChromiumWebOS();
    var destroyed = false, paused = false, ws = null, ms = null, msOpenFn = null, sb = null, objectUrl = null;
    var queue = [], queuedBytes = 0, quotaRetries = 0, firstAligned = false, pendingMime = "", retryDelay = 1500, confirmed = false, stepIdxCur = 0;
    var reconnT = null, watchT = null, driftT = null;
    var connectStartMs = Date.now(), lastTime = -1, stalledTicks = 0;

    if (video) video.autoplay = true;

    var ladder = legacyWebOS
      ? ["hls-main"]
      : mode === "hls" ? ["hls-main", "mse-main", "mse-main-v"]
      : ["mse-main", "mse-main-v", "hls-main"];

    function onMuteFallback() { if (destroyed || paused) return false; isMuted = true; if (onAutoplayMuted) onAutoplayMuted(); }
    function markLive() {
      if (destroyed || confirmed) return;
      watchT = clearT(watchT);
      // Repeated timeupdate events must not reset the stall monitor's baseline.
      video.ontimeupdate = video.onplaying = video.onloadeddata = null;
      perfRecord("streamLive", { cam: streamSrc, step: ladder[stepIdxCur] || "", ms: Date.now() - connectStartMs });
      confirmed = true; stalledTicks = 0; lastTime = video.currentTime || 0;
      setElClass(video, "is-playing", true);
      onStatus("live");
    }

    function cleanupTransport(deferVideo) {
      watchT = clearT(watchT); reconnT = clearT(reconnT);
      if (driftT) { clearInterval(driftT); driftT = null; }
      if (ws) { try { ws.onopen = ws.onmessage = ws.onerror = ws.onclose = null; ws.close(); } catch (_) {} ws = null; }
      queue.length = queuedBytes = quotaRetries = 0; firstAligned = confirmed = false; pendingMime = "";
      if (sb) {
        try {
          sb.removeEventListener("updateend", pumpMse); sb.removeEventListener("error", handleFailure);
          if (ms && ms.readyState === "open" && sb.updating) sb.abort();
        } catch (_) {}
        sb = null;
      }
      if (ms) {
        if (msOpenFn) { try { ms.removeEventListener("sourceopen", msOpenFn); } catch (_) {} msOpenFn = null; }
        try { if (ms.readyState === "open") ms.endOfStream(); } catch (_) {}
        ms = null;
      }
      if (objectUrl) { revokeSafe(objectUrl); objectUrl = null; }
      resetVideo(video, deferVideo);
    }

    function scheduleRetry(nextIdx) {
      if (destroyed || paused) return;
      onStatus("reconnecting"); perfInc("streamReconnects", 1);
      reconnT = clearT(reconnT);
      var wait = jitter(retryDelay);
      retryDelay = Math.min(8000, Math.round(retryDelay * 1.5));
      reconnT = setTimeout(function () { runStep(nextIdx); }, wait);
    }
    function advanceStep() {
      if (destroyed || paused) return;
      if (stepIdxCur + 1 < ladder.length) runStep(stepIdxCur + 1);
      else { cleanupTransport(false); scheduleRetry(0); }
    }
    function handleFailure() {
      if (destroyed || paused) return;
      if (confirmed) { cleanupTransport(false); scheduleRetry(stepIdxCur); } else advanceStep();
    }
    function bindVideo(stepIdx, isMse) {
      function checkReady(ev) {
        if (destroyed || stepIdx !== stepIdxCur || !video) return;
        var playing = ev && ev.type === "playing", ct = video.currentTime || 0;
        if (isMse) {
          if (video.readyState < 2 || !video.videoWidth) return;
          if (ev && ev.type === "loadeddata" && video.paused && !paused) playVideoSafe(video, isMuted, onMuteFallback);
          if (playing || ct > 0.01) markLive();
        } else if (video.readyState >= 3 && ct > (playing ? 0.05 : 0.1)) {
          markLive();
        }
      }
      if (isMse) video.onloadeddata = checkReady;
      video.ontimeupdate = video.onplaying = checkReady;
      video.onerror = function () { if (!destroyed && stepIdx === stepIdxCur) handleFailure(); };
    }
    function armWatchdog(msWait, stepIdx, isMse) {
      watchT = clearT(watchT);
      var startT = video ? (video.currentTime || 0) : 0;
      watchT = setTimeout(function () {
        if (destroyed || paused || stepIdx !== stepIdxCur) return;
        var ct = video ? (video.currentTime || 0) : 0;
        var ok = video && !video.error && ((!legacyWebOS && isMse)
          ? (video.readyState >= 2 && video.videoWidth > 0 && ct > 0.01)
          : (video.readyState >= 3 && (ct > startT + 0.08 || ct > 0.1)));
        if (ok) markLive();
        else advanceStep();
      }, msWait);
    }
    function startStallMonitor(stepIdx, isMse) {
      if (driftT) clearInterval(driftT);
      lastTime = -1; stalledTicks = 0;
      driftT = setInterval(function () {
        if (destroyed || paused || !video || stepIdx !== stepIdxCur) return;
        if (isMse && sb && ms) {
          try {
            var ranges = ms.readyState === "open" && !sb.updating && video.readyState >= 3 && sb.buffered;
            if (ranges && ranges.length) {
              var edge = ranges.end(ranges.length - 1);
              if (edge - video.currentTime > 7.5) video.currentTime = Math.max(ranges.start(ranges.length - 1), edge - 2.2);
            }
          } catch (_) {}
        }
        if (confirmed) {
          if (video.paused && !stalledTicks) playVideoSafe(video, isMuted, onMuteFallback);
          var cur = video.currentTime || 0;
          if (lastTime >= 0 && Math.abs(cur - lastTime) < 0.05) {
            if (++stalledTicks >= 3) { perfInc("streamStalls", 1); stalledTicks = 0; handleFailure(); }
          } else { lastTime = cur; stalledTicks = 0; retryDelay = 1500; }
        }
      }, 4000);
    }
    function pumpMse(updateEvent) {
      if (destroyed || !sb || !ms || ms.readyState !== "open" || sb.updating) return;
      try {
        var ranges = updateEvent && sb.buffered;
        if (ranges && ranges.length && video) {
          var s = ranges.start(0), e = ranges.end(ranges.length - 1);
          if (!firstAligned) {
            firstAligned = true;
            if ((video.currentTime || 0) < s) {
              try { video.currentTime = s; } catch (_) {}
            }
            if (video.paused && !paused) playVideoSafe(video, isMuted, onMuteFallback);
          }
          if (e - s > 18 && video.currentTime - s > 7) { sb.remove(s, Math.max(s + 0.5, video.currentTime - 4.5)); return; }
        }
        if (!queue.length) return;
        sb.appendBuffer(queue[0]);
        queuedBytes -= queue.shift().byteLength; quotaRetries = 0;
      } catch (err) {
        try {
          // Retry the exact fragment after eviction. Dropping it can break the GOP.
          if (err && err.name === "QuotaExceededError" && ++quotaRetries <= 3 && sb && !sb.updating && (ranges = sb.buffered).length) {
            sb.remove(ranges.start(0), Math.max(ranges.start(0) + 1, ranges.end(ranges.length - 1) - 2.5));
            return;
          }
        } catch (_) {}
        handleFailure();
      }
    }
    function attachMseBuffer(MS, stepIdx) {
      if (destroyed || stepIdx !== stepIdxCur || !ms || ms.readyState !== "open" || !pendingMime || sb) return;
      var chosen = pendingMime;
      try {
        if (MS.isTypeSupported && !MS.isTypeSupported(chosen)) {
          var sw = chosen.indexOf("hvc1.") !== -1 ? chosen.replace(/hvc1\./g, "hev1.") : chosen.replace(/hev1\./g, "hvc1.");
          if (MS.isTypeSupported(sw)) chosen = sw;
        }
        sb = ms.addSourceBuffer(chosen);
        if ("mode" in sb) sb.mode = "segments";
        sb.addEventListener("updateend", pumpMse);
        sb.addEventListener("error", handleFailure);
        pumpMse();
      } catch (_) { advanceStep(); }
    }
    function startMse(includeAudio, stepIdx) {
      var MS = global.MediaSource || global.WebKitMediaSource, codecs = detectSupportedMseCodecs(includeAudio);
      if (!MS || !codecs || !video) { advanceStep(); return; }
      try { ms = new MS(); objectUrl = URL_OBJ.createObjectURL(ms); video.src = objectUrl; }
      catch (_) { advanceStep(); return; }
      playVideoSafe(video, isMuted, onMuteFallback);
      armWatchdog(9000, stepIdx, true); bindVideo(stepIdx, true);
      msOpenFn = function () { attachMseBuffer(MS, stepIdx); };
      ms.addEventListener("sourceopen", msOpenFn);
      try { ws = new WebSocket(toWsUrl(serverUrl, "/api/stream/mse?src=" + encodeURIComponent(streamSrc))); }
      catch (_) { advanceStep(); return; }
      ws.binaryType = "arraybuffer";
      ws.onopen = function () { if (!destroyed && ws && stepIdx === stepIdxCur) { try { ws.send(JSON.stringify({ type: "mse", value: codecs })); } catch (_) { handleFailure(); } } };
      ws.onmessage = function (ev) {
        if (destroyed || stepIdx !== stepIdxCur) return;
        if (typeof ev.data === "string") {
          var msg; try { msg = JSON.parse(ev.data); } catch (_) { return; }
          if (msg && msg.type === "mse" && msg.value) { pendingMime = msg.value; attachMseBuffer(MS, stepIdx); }
          else if (msg && msg.type === "error") advanceStep();
        } else if (ev.data instanceof ArrayBuffer) {
          // Reconnect at a clean keyframe if the decoder stops accepting fragments.
          if (queue.length >= 40 || queuedBytes + ev.data.byteLength > 16 * 1024 * 1024) return handleFailure();
          queue.push(ev.data); queuedBytes += ev.data.byteLength;
          pumpMse();
        }
      };
      ws.onerror = ws.onclose = function () { if (stepIdx === stepIdxCur) handleFailure(); };
      startStallMonitor(stepIdx, true);
    }
    function startHls(stepIdx) {
      if (!video || !(legacyWebOS || (video.canPlayType && (video.canPlayType("application/vnd.apple.mpegurl") || video.canPlayType("application/x-mpegurl"))))) { advanceStep(); return; }
      video.src = serverUrl + "/api/stream/hls/stream.m3u8?src=" + encodeURIComponent(streamSrc);
      armWatchdog(12000, stepIdx, false); bindVideo(stepIdx, false); playVideoSafe(video, isMuted, onMuteFallback); startStallMonitor(stepIdx, false);
    }
    function runStep(idx) {
      if (destroyed || paused) return;
      stepIdxCur = idx; connectStartMs = Date.now(); cleanupTransport(false); onStatus("connecting");
      var s = ladder[idx] || ladder[0];
      if (s === "mse-main") startMse(true, idx);
      else if (s === "mse-main-v") startMse(false, idx);
      else startHls(idx);
    }
    runStep(0);

    return {
      setMuted: function (m) { isMuted = Boolean(m); applyVideoMutedState(video, isMuted); },
      setPaused: function (p) {
        var next = Boolean(p); if (paused === next || destroyed) return; paused = next;
        if (paused) cleanupTransport(false); else { retryDelay = 1500; runStep(0); }
      },
      kickIfStalled: function () { if (!destroyed && !paused && (!confirmed || (video && (video.error || video.readyState < 2)))) { retryDelay = 1500; runStep(0); } },
      destroy: function (deferVideo) { if (destroyed) return; destroyed = true; cleanupTransport(Boolean(deferVideo)); }
    };
  }

  /* Recorded Faststart MP4 Playback Controller */
  function cacheSegMeta(source, dateIso, s, e, tier) {
    if (s < 0 || e <= s) return;
    var k = source + "|" + dateIso + "|" + s;
    if (!_segMetaCache[k]) { if (_segMetaKeys.length >= 32) delete _segMetaCache[_segMetaKeys.shift()]; _segMetaKeys.push(k); }
    _segMetaCache[k] = { source: source, dateIso: dateIso, startSec: s, endSec: e, tier: tier, at: Date.now() };
  }
  function lookupSegMeta(source, dateIso, sec) {
    var now = Date.now();
    for (var i = _segMetaKeys.length - 1; i >= 0; i--) {
      var m = _segMetaCache[_segMetaKeys[i]];
      if (m && now - m.at <= 300000 && m.source === source && m.dateIso === dateIso && sec >= m.startSec && sec < m.endSec - 1) return m;
    }
    return null;
  }

  function createPlaybackPlayer(opts) {
    var video = opts.videoEl, img = opts.posterEl, serverUrl = String(opts.serverUrl || "").replace(/\/+$/, "");
    var camId = opts.camId, tier = opts.tier || "main", isMuted = Boolean(opts.muted), legacyWebOS = isLegacyChromiumWebOS();
    var source = serverUrl + "|" + tier + "|" + camId, playing = false, hidden = false, playSpeed = 1, targetSec = 0;
    if (video) { video.autoplay = false; video.preload = "auto"; }
    var onTimeUpdate = typeof opts.onTimeUpdate === "function" ? opts.onTimeUpdate : function () {};
    var onEnded = typeof opts.onEnded === "function" ? opts.onEnded : function () {};
    var onError = typeof opts.onError === "function" ? opts.onError : function () {};
    var onSeekReady = typeof opts.onSeekReady === "function" ? opts.onSeekReady : function () {};
    var onAutoplayMuted = typeof opts.onAutoplayMuted === "function" ? opts.onAutoplayMuted : null;

    var destroyed = false, segBase = 0, seekOff = 0, loadSeq = 0, headXhr = null, headT = null, vwT = null, posterT = null;
    var seekNotified = true, holdPaused = false, seekStartMs = 0;
    var loadedDate = "", segStart = -1, segEnd = -1, segCodec = "", hasSource = false, pendingTarget = null, seekApplied = false, inflightKey = "";
    var segTier = "", prepareXhr = null, prepareSent = false, prepareAfter = 0;

    // Warm only the next recording's index during stable solo playback.
    function cancelPrepare() {
      prepareAfter = 0;
      if (!prepareXhr) return;
      clearXhr(prepareXhr, true); prepareXhr = null; prepareSent = false;
    }
    function maybePrepare(sec) {
      if (tier !== "main" || segTier !== "main" || prepareSent || segStart < 0 ||
          !canPlay() || !seekNotified || document.hidden || video.readyState < 3) return;
      if (!prepareAfter) prepareAfter = Date.now() + 1000;
      var remaining = (segEnd - sec) / playSpeed;
      if (!(remaining >= 1.5 && remaining <= 10) || Date.now() < prepareAfter) return;
      prepareSent = true;
      var xhr = prepareXhr = new XMLHttpRequest();
      function finish() { clearXhr(xhr, false); if (prepareXhr === xhr) prepareXhr = null; }
      try {
        xhr.open("GET", serverUrl + "/api/v1/recordings/prepare?camera=" + encodeURIComponent(camId) + "&date=" + encodeURIComponent(loadedDate) + "&sec=" + Math.floor(sec) + "&tier=main", true);
        xhr.timeout = Math.min(5000, Math.floor((remaining - 0.5) * 1000));
        xhr.onreadystatechange = function () { if (xhr.readyState === 4) finish(); };
        xhr.onerror = xhr.ontimeout = finish; xhr.send(null);
      } catch (_) { finish(); }
    }

    function canPlay() { return playing && !hidden && !holdPaused && !destroyed && hasSource; }
    function onMuteFallback() { if (!canPlay()) return false; isMuted = true; if (onAutoplayMuted) onAutoplayMuted(); }
    function syncPlaying() {
      if (destroyed || !video) return;
      if (canPlay()) { if (video.paused) playVideoSafe(video, isMuted, onMuteFallback); }
      else { cancelPrepare(); if (!video.paused) { try { video.pause(); } catch (_) {} } }
    }
    function settleSeek(ok) {
      if (seekNotified) return;
      seekNotified = true;
      if (seekStartMs > 0) { perfRecord("seek", { cam: camId, ok: Boolean(ok), ms: Date.now() - seekStartMs }); seekStartMs = 0; }
      onSeekReady(camId, Boolean(ok));
    }
    function presentFrame(seeked) {
      if (!hasSource || video.seeking || video.readyState < 2) return;
      // Some LG builds deliver decoded data without a separate seeked event.
      // Only release the barrier early if that frame is at the requested time.
      if (pendingTarget !== null && (!seekApplied || (!seeked && Math.abs((video.currentTime || 0) - pendingTarget) > 0.15))) return;
      pendingTarget = null;
      posterT = clearT(posterT);
      setElClass(video, "is-playing", true); setElClass(img, "is-behind-video", true);
      settleSeek(true);
    }
    function abortHead() { headT = clearT(headT); clearXhr(headXhr, true); headXhr = null; inflightKey = ""; }

    function isHevc(c) {
      var s = String(c || "").toLowerCase();
      return s === "hevc" || s === "h265" || s === "h.265" || s.indexOf("hvc1") === 0 || s.indexOf("hev1") === 0;
    }
    function playbackUrl() {
      return serverUrl + "/api/v1/recordings/play?camera=" + encodeURIComponent(camId) + "&date=" + encodeURIComponent(loadedDate) + "&sec=" + targetSec + "&tier=" + encodeURIComponent(tier);
    }
    function failPlayback(msg) {
      cancelPrepare();
      hasSource = false; segStart = segEnd = -1; pendingTarget = null;
      setElClass(video, "is-playing", false); setElClass(img, "is-behind-video", false);
      settleSeek(false); onError(msg || "");
    }
    function applySrc(url, seq) {
      if (destroyed || !video || seq !== loadSeq) return;
      cancelPrepare(); prepareSent = false;
      video.onwaiting = video.onseeking = video.onpause = cancelPrepare;
      vwT = clearT(vwT);
      hasSource = true; seekApplied = seekOff <= 0;
      pendingTarget = seekOff > 0 ? seekOff : null;
      setElClass(video, "is-playing", false);

      function applyInitialSeek() {
        if (destroyed || seq !== loadSeq || !hasSource || seekApplied) return;
        seekApplied = true;
        var tgt = seekOff;
        try {
          if (video.duration && isFinite(video.duration) && video.duration > 0.2) tgt = Math.min(Math.max(0, video.duration - 0.1), tgt);
          pendingTarget = tgt;
          if (Math.abs((video.currentTime || 0) - tgt) >= 0.08) video.currentTime = tgt;
        } catch (_) { seekApplied = false; }
      }
      video.onloadedmetadata = applyInitialSeek;
      video.onloadeddata = function () {
        if (destroyed || seq !== loadSeq || !hasSource) return;
        applyInitialSeek();
        if (!seekApplied) { video.onerror(); return; }
        if (video.videoWidth === 0 && isHevc(segCodec)) {
          vwT = setTimeout(function () {
            if (!destroyed && seq === loadSeq && video && video.videoWidth === 0) {
              resetVideo(video);
              failPlayback("H.265 (HEVC) playback is not supported on this device");
            }
          }, 350);
        }
        presentFrame(false); syncPlaying();
      };
      video.oncanplay = video.onplaying = function () {
        if (!destroyed && seq === loadSeq) presentFrame(false);
      };
      video.onseeked = function () {
        if (!destroyed && seq === loadSeq) presentFrame(true);
      };
      video.ontimeupdate = function () {
        if (destroyed || seq !== loadSeq || !hasSource || video.seeking) return;
        if (pendingTarget !== null) presentFrame(false);
        if (video.paused || pendingTarget !== null) return;
        var cur = video.currentTime || 0;
        maybePrepare(segBase + cur);
        onTimeUpdate(segBase + cur);
      };
      video.onended = function () {
        if (destroyed || seq !== loadSeq) return;
        cancelPrepare();
        onEnded(segEnd > segBase ? segEnd + 1 : Math.ceil(segBase + (video.duration && isFinite(video.duration) ? video.duration : 300)) + 1);
      };
      video.onerror = function () {
        if (destroyed || seq !== loadSeq) return;
        var code = video.error ? video.error.code : 0;
        var msg = ((code === 3 || code === 4) && isHevc(segCodec)) ? "H.265 (HEVC) playback is not supported on this device" : "";
        failPlayback(msg);
      };
      applyVideoMutedState(video, isMuted); video.src = url;
      try { video.playbackRate = playSpeed; } catch (_) {}
    }

    function loadAt(dateIso, secOfDay, speed, autoPlay, holdForBarrier) {
      if (destroyed || !video) return;
      cancelPrepare();
      seekNotified = false; seekStartMs = Date.now(); holdPaused = Boolean(holdForBarrier);
      playing = Boolean(autoPlay); playSpeed = speed || 1;
      var exactSec = Math.max(0, Math.min(86399, Number(secOfDay) || 0)), reqSec = Math.floor(exactSec), fracSec = Math.max(0, exactSec - reqSec);

      targetSec = reqSec;
      if (hasSource && loadedDate === dateIso && segStart >= 0 && segEnd > segStart &&
          exactSec >= segStart && exactSec < segEnd - 1 && video.readyState >= 1 && !video.error) {
        var inSeg = Math.max(0, exactSec - segStart);
        if (video.duration && isFinite(video.duration) && video.duration > 0.2) inSeg = Math.min(video.duration - 0.1, inSeg);
        segBase = segStart; seekOff = inSeg; seekApplied = true; pendingTarget = inSeg;
        try { video.playbackRate = playSpeed; if (holdPaused) video.pause(); } catch (_) {}
        if (Math.abs((video.currentTime || 0) - inSeg) < 0.08) presentFrame(false);
        else { try { video.currentTime = inSeg; } catch (_) { seekApplied = false; } }
        if (seekApplied) { syncPlaying(); return; }
      }

      var curKey = dateIso + "|" + exactSec;
      if (!video.paused) { try { video.pause(); } catch (_) {} }
      if (headXhr && inflightKey === curKey) return;
      abortHead(); vwT = clearT(vwT); posterT = clearT(posterT);
      var seq = ++loadSeq;
      inflightKey = curKey; loadedDate = dateIso; segStart = segEnd = -1; hasSource = false; segBase = reqSec; seekOff = 0; pendingTarget = null;

      var basePlayUrl = playbackUrl();

      if (img && !(opts.skipInitialPoster && seq === 1)) {
        img.onload = null;
        setElClass(img, "is-behind-video", false);
        posterT = setTimeout(function () {
          posterT = null;
          if (destroyed || hidden || seq !== loadSeq || !img || video.readyState >= 2) return;
          img.onload = function () { if (!destroyed && seq === loadSeq) setElClass(img, "is-loaded", true); };
          img.src = serverUrl + "/api/v1/recordings/frame?camera=" + encodeURIComponent(camId) + "&date=" + encodeURIComponent(dateIso) + "&sec=" + reqSec + "&w=480&tier=" + encodeURIComponent(tier);
        }, 250);
      }

      var cachedSeg = lookupSegMeta(source, dateIso, exactSec);
      if (cachedSeg) {
        inflightKey = ""; segBase = segStart = cachedSeg.startSec; segEnd = cachedSeg.endSec; segTier = cachedSeg.tier; segCodec = "";
        seekOff = Math.max(0, exactSec - cachedSeg.startSec);
        applySrc(basePlayUrl, seq);
        return;
      }

      var xhr = new XMLHttpRequest(), headDone = false;
      headXhr = xhr;
      function finishHead(isErr) {
        if (headDone || destroyed || seq !== loadSeq) return;
        headDone = true; headT = clearT(headT); clearXhr(xhr, false); headXhr = null; inflightKey = "";
        if (!isErr && xhr.status === 415) {
          posterT = clearT(posterT); resetVideo(video);
          if (img) { img.onload = null; setElClass(img, "is-loaded", false); }
          settleSeek(false); onError("H.265 (HEVC) playback is not supported on this device"); return;
        }
        // A raw recording starts at the segment boundary. Without metadata its first
        // frame could be minutes earlier than the time shown on the timeline.
        var hs = isErr ? NaN : parseInt(xhr.getResponseHeader("X-Sauron-Segment-Start-Sec") || "", 10);
        if (isErr || xhr.status < 200 || xhr.status >= 300 || isNaN(hs)) {
          posterT = clearT(posterT); resetVideo(video);
          if (img) { img.onload = null; setElClass(img, "is-loaded", false); }
          settleSeek(false); onError(); return;
        }
        var he = parseInt(xhr.getResponseHeader("X-Sauron-Segment-End-Sec") || "", 10);
        var ho = parseFloat(xhr.getResponseHeader("X-Sauron-Seek-Offset-Sec") || "");
        segBase = segStart = hs;
        segTier = String(xhr.getResponseHeader("X-Sauron-Segment-Tier") || tier).toLowerCase();
        segCodec = String(xhr.getResponseHeader("X-Sauron-Codec") || "").toLowerCase();
        if (he > hs) { segEnd = he; cacheSegMeta(source, dateIso, hs, he, segTier); }
        seekOff = !isNaN(ho) && ho >= 0 ? ho + fracSec : Math.max(0, exactSec - hs);
        applySrc(basePlayUrl, seq);
      }
      try { xhr.open("HEAD", basePlayUrl, true); xhr.timeout = 12000; } catch (_) { finishHead(true); return; }
      xhr.onreadystatechange = function () { if (xhr.readyState === 4) finishHead(false); };
      xhr.onerror = xhr.ontimeout = function () { finishHead(true); };
      headT = setTimeout(function () { clearXhr(xhr, true); finishHead(true); }, 12500);
      try { xhr.send(null); } catch (_) { finishHead(true); }
    }

    return {
      loadAt: loadAt,
      setPlaying: function (p) { playing = Boolean(p); holdPaused = false; syncPlaying(); },
      setPaused: function (p) { hidden = Boolean(p); syncPlaying(); },
      setMuted: function (m) { isMuted = Boolean(m); applyVideoMutedState(video, isMuted); },
      setSpeed: function (s) { playSpeed = s || 1; if (!destroyed && video) { try { video.playbackRate = playSpeed; } catch (_) {} } },
      stepFrame: function (df) {
        if (destroyed || !video) return;
        try {
          playing = false; cancelPrepare(); video.pause(); pendingTarget = null;
          var next = Math.max(0, (video.currentTime || 0) + df / 30);
          if (video.duration && isFinite(video.duration)) next = Math.min(video.duration - 0.01, next);
          video.currentTime = next;
        } catch (_) {}
      },
      destroy: function (deferVideo) { if (destroyed) return; destroyed = true; abortHead(); cancelPrepare(); vwT = clearT(vwT); posterT = clearT(posterT); if (img) img.onload = null; resetVideo(video, Boolean(deferVideo)); }
    };
  }

  /* Layout-Tuned Zero-Leak Grid Frame Scheduler (ETag/304 + Anti-Hang + Abort) */
  function createGridFrameScheduler(opts) {
    var serverUrl = String(opts.serverUrl || "").replace(/\/+$/, ""), tiles = opts.tiles || [];
    var mode = opts.mode || "live", tier = opts.tier || "sub", frameBank = opts.frameBank || null;
    var getPlaybackParams = typeof opts.getPlaybackParams === "function" ? opts.getPlaybackParams : null;
    var onFrameRefresh = typeof opts.onFrameRefresh === "function" ? opts.onFrameRefresh : null;
    var onFrameSettled = typeof opts.onFrameSettled === "function" ? opts.onFrameSettled : null;
    var onNetworkHealth = typeof opts.onNetworkHealth === "function" ? opts.onNetworkHealth : null;
    var tileCount = tiles.length, thumbW = mode === "playback" ? 384 : (tileCount <= 4 ? 480 : 384);
    var cadenceMs = tileCount <= 4 ? 1100 : (tileCount <= 9 ? 1500 : 2000), steadyMax = opts.maxInFlight || 2;
    var destroyed = false, paused = false, yieldT = null, tickT = null, inFlight = 0, cursor = 0, entries = [], reqs = [], loaders = [];

    for (var i = 0; i < tiles.length; i++) {
      var t = tiles[i], warm = (mode === "live" && frameBank) ? frameBank.get(t.camId) : null, hasW = Boolean(warm && warm.blobUrl);
      if (hasW && t.posterEl) {
        if (t.posterEl.src !== warm.blobUrl) t.posterEl.src = warm.blobUrl;
        setElClass(t.posterEl, "is-loaded", true); setElClass(t.cellEl, "is-no-recording", false);
      }
      entries.push({ camId: t.camId, streamSrc: t.streamSrc, posterEl: t.posterEl, cellEl: t.cellEl || null, loading: false, painted: hasW, nextDue: 0, blobUrl: hasW ? warm.blobUrl : "", ownedBlob: false, etag: hasW ? (warm.etag || "") : "", lastPbKey: "", failCount: 0 });
    }

    function detachReq(r) { var i = reqs.indexOf(r); if (i !== -1) reqs.splice(i, 1); r.timer = clearT(r.timer); clearXhr(r.xhr, false); }
    function detachLoader(l, revoke) {
      var i = loaders.indexOf(l); if (i !== -1) loaders.splice(i, 1);
      l.timer = clearT(l.timer);
      try { l.img.onload = l.img.onerror = null; l.img.src = ""; } catch (_) {}
      if (revoke && l.blobUrl) revokeSafe(l.blobUrl);
    }
    function abortAll() {
      while (reqs.length) {
        var r = reqs.pop(); r.timer = clearT(r.timer); clearXhr(r.xhr, true); r.entry.loading = false;
      }
      while (loaders.length) {
        var l = loaders[loaders.length - 1]; detachLoader(l, true); l.entry.loading = false;
      }
      inFlight = 0;
    }

    function fetchEntry(entry, pbKey, pbQuery) {
      if (destroyed || paused || !entry || !entry.posterEl) return;
      entry.loading = true; inFlight++;
      var settled = false;
      var url = mode === "playback"
        ? serverUrl + "/api/v1/recordings/frame?camera=" + encodeURIComponent(entry.camId) + pbQuery
        : serverUrl + "/api/stream/snapshot?src=" + encodeURIComponent(entry.streamSrc) + "&w=" + thumbW + (entry.etag ? "" : "&t=" + Date.now());

      function done(ok, netErr) {
        if (settled) return;
        settled = true; entry.loading = false; inFlight = Math.max(0, inFlight - 1);
        // Settle failed frames too. Re-pumping the same second on a 503 loops forever.
        if (mode === "playback") {
          entry.lastPbKey = pbKey; entry.failCount = ok ? 0 : 1;
          if (onFrameSettled) onFrameSettled(entry, Boolean(ok), pbKey);
        }
        else if (ok) { entry.failCount = 0; entry.nextDue = Date.now() + cadenceMs; }
        else { entry.failCount = Math.min(6, (entry.failCount || 0) + 1); entry.nextDue = Date.now() + jitter(Math.min(15000, cadenceMs * Math.pow(1.6, entry.failCount))); }
        if (onNetworkHealth) onNetworkHealth(ok ? true : (netErr ? false : null));
        if (!destroyed && !paused) pump();
      }
      function swapBlob(blob, etag) {
        if (destroyed || paused || !entry.posterEl || !URL_OBJ || !URL_OBJ.createObjectURL) { done(false, false); return; }
        var nextUrl = ""; try { nextUrl = URL_OBJ.createObjectURL(blob); } catch (_) { done(false, false); return; }
        var pre = new Image(), lRec = { img: pre, blobUrl: nextUrl, entry: entry, timer: null }, preDone = false;
        lRec.timer = setTimeout(function () { if (!preDone) { preDone = true; detachLoader(lRec, true); done(false, false); } }, 3500);
        pre.onload = function () {
          if (preDone) return;
          preDone = true; detachLoader(lRec, false);
          if (destroyed || !entry.posterEl) { revokeSafe(nextUrl); done(false, false); return; }
          var prevUrl = entry.blobUrl, prevOwned = entry.ownedBlob, first = !entry.painted;
          entry.blobUrl = nextUrl; entry.etag = etag || ""; entry.painted = true; entry.failCount = 0;
          entry.posterEl.src = nextUrl; setElClass(entry.posterEl, "is-loaded", true); setElClass(entry.cellEl, "is-no-recording", false);
          if (mode === "live" && frameBank) { entry.ownedBlob = false; frameBank.put(entry.camId, nextUrl, etag || ""); }
          else { entry.ownedBlob = true; if (prevOwned && prevUrl && prevUrl !== nextUrl) setTimeout(function () { revokeSafe(prevUrl); }, 40); }
          perfInc("gridSwaps", 1);
          if (onFrameRefresh) onFrameRefresh(entry, first);
          done(true, false);
        };
        pre.onerror = function () { if (!preDone) { preDone = true; detachLoader(lRec, true); done(false, false); } };
        loaders.push(lRec); pre.src = nextUrl;
      }

      var xhr = new XMLHttpRequest(), timeoutMs = mode === "playback" ? 6000 : 4200, rRec = { xhr: xhr, entry: entry, timer: null };
      reqs.push(rRec);
      try { xhr.open("GET", url, true); xhr.timeout = timeoutMs; } catch (_) { detachReq(rRec); done(false, true); return; }
      try { xhr.responseType = "blob"; } catch (_) {}
      if (mode === "live" && entry.etag) { try { xhr.setRequestHeader("If-None-Match", entry.etag); } catch (_) {} }
      xhr.onreadystatechange = function () {
        if (xhr.readyState !== 4) return;
        detachReq(rRec);
        if (destroyed || paused) { done(false, false); return; }
        if (xhr.status === 304) {
          if (!entry.blobUrl) { entry.etag = ""; done(false, false); return; }
          entry.painted = true; perfInc("snap304", 1); done(true, false); return;
        }
        var ct = String(xhr.getResponseHeader("Content-Type") || (xhr.response && xhr.response.type) || "").toLowerCase();
        if (xhr.status >= 200 && xhr.status < 300 && xhr.response && xhr.response.size > 0 && ct.indexOf("svg") === -1) {
          swapBlob(xhr.response, xhr.getResponseHeader("ETag") || "");
        } else if (mode === "playback" && xhr.status === 404) {
          if (entry.posterEl) { setElClass(entry.posterEl, "is-loaded", false); try { entry.posterEl.removeAttribute("src"); } catch (_) {} }
          if (entry.ownedBlob && entry.blobUrl) { revokeSafe(entry.blobUrl); entry.blobUrl = ""; entry.ownedBlob = false; }
          setElClass(entry.cellEl, "is-no-recording", true); done(false, false);
        } else {
          perfInc("gridFails", 1);
          if (mode === "live" && (entry.failCount || 0) >= 3 && entry.posterEl && !entry.painted) setElClass(entry.posterEl, "is-loaded", false);
          done(false, xhr.status === 0);
        }
      };
      xhr.onerror = xhr.ontimeout = function () { detachReq(rRec); perfInc("gridFails", 1); done(false, true); };
      rRec.timer = setTimeout(function () { clearXhr(xhr, true); detachReq(rRec); perfInc("gridTimeouts", 1); done(false, true); }, timeoutMs + 1000);
      try { xhr.send(null); } catch (_) { detachReq(rRec); done(false, true); }
    }

    function pump() {
      if (destroyed || paused || !entries.length) return;
      tickT = clearT(tickT);
      var now = Date.now(), soonest = Infinity, checked = 0, limit = steadyMax, pbKey = "", pbQuery = "";
      if (mode === "playback") {
        if (!getPlaybackParams) return;
        var pp = getPlaybackParams(), sec = Math.max(0, Math.floor(pp.sec || 0));
        pbKey = pp.dateIso + ":" + sec;
        pbQuery = "&date=" + encodeURIComponent(pp.dateIso) + "&sec=" + sec + "&w=" + thumbW + "&tier=" + encodeURIComponent(tier);
      } else {
        // Fill blank tiles before refreshing cached posters. Leave a connection
        // free for UI requests and never let a failed camera prolong the burst.
        for (var u = 0; u < entries.length && checked < entries.length; u++) {
          var cold = entries[cursor % entries.length];
          if (cold.painted || cold.failCount || cold.loading) {
            cursor = (cursor + 1) % entries.length; checked++; continue;
          }
          if (steadyMax === 2) limit = tileCount > 4 ? 5 : 3;
          if (inFlight >= limit) return;
          cursor = (cursor + 1) % entries.length; checked++;
          fetchEntry(cold);
        }
        limit = steadyMax; checked = 0;
      }
      while (inFlight < limit && checked < entries.length) {
        var e = entries[cursor % entries.length]; cursor = (cursor + 1) % entries.length; checked++;
        if (e.loading) continue;
        if (mode === "playback") { if (e.lastPbKey !== pbKey) fetchEntry(e, pbKey, pbQuery); }
        else if (e.nextDue <= now) fetchEntry(e);
        else if (e.nextDue < soonest) soonest = e.nextDue;
      }
      if (inFlight < limit && soonest < Infinity) tickT = setTimeout(pump, Math.max(60, soonest - Date.now()));
    }
    var allWarm = mode === "live" && entries.length > 0;
    for (var w = 0; w < entries.length; w++) if (!entries[w].painted) { allWarm = false; break; }
    if (allWarm) tickT = setTimeout(pump, 16); else pump();

    return {
      setPaused: function (p) {
        var next = Boolean(p); if (paused === next) return; paused = next; yieldT = clearT(yieldT);
        if (paused) { tickT = clearT(tickT); abortAll(); } else if (!destroyed) pump();
      },
      yieldFor: function (ms) {
        if (destroyed || paused) return;
        tickT = clearT(tickT); abortAll(); yieldT = clearT(yieldT);
        yieldT = setTimeout(function () { yieldT = null; if (!destroyed && !paused) pump(); }, Math.max(80, ms || 180));
      },
      seekNow: function () {
        if (destroyed) return;
        abortAll();
        for (var k = 0; k < entries.length; k++) { entries[k].nextDue = 0; entries[k].lastPbKey = ""; }
        if (!paused) pump();
      },
      refreshAllNow: function () {
        if (destroyed) return;
        for (var k = 0; k < entries.length; k++) {
          if (entries[k].failCount) entries[k].lastPbKey = "";
          entries[k].nextDue = entries[k].failCount = 0;
        }
        if (!paused) pump();
      },
      reorderTiles: function (ids) {
        if (destroyed || !Array.isArray(ids)) return;
        var map = {}, next = [];
        for (var i = 0; i < entries.length; i++) map[entries[i].camId] = entries[i];
        for (var j = 0; j < ids.length; j++) if (map[ids[j]]) next.push(map[ids[j]]);
        if (next.length === entries.length) entries = next;
      },
      getActiveCount: function () { return reqs.length; },
      destroy: function () {
        destroyed = true; tickT = clearT(tickT); yieldT = clearT(yieldT); abortAll();
        for (var e = 0; e < entries.length; e++) {
          setElClass(entries[e].cellEl, "is-no-recording", false);
          if (entries[e].ownedBlob && entries[e].blobUrl) { revokeSafe(entries[e].blobUrl); entries[e].blobUrl = ""; entries[e].ownedBlob = false; }
        }
        entries = [];
      }
    };
  }

  global.SauronTvStream = {
    createLivePlayer: createLivePlayer,
    createPlaybackPlayer: createPlaybackPlayer,
    createGridFrameScheduler: createGridFrameScheduler,
    createFrameBank: createFrameBank,
    isLegacyChromiumWebOS: isLegacyChromiumWebOS
  };
})(window);
