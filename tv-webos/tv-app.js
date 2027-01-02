/* Sauron for LG webOS TV - Production Client (com.sauron.nvr.tv)
   100% STRICT ES5 / Chromium 38 (webOS 3.9) + Modern webOS OLED Compatible
   Sub-16ms optimistic clicks, persistent keyed tiles, 0ms warm frame handoff */
(function () {
  "use strict";

  var TV_APP_VERSION = "v1.19.0";
  var MONTH_NAMES = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];
  var MONTH_SHORT = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
  var PALETTE = ["#f59e0b", "#fb7185", "#34d399", "#c084fc", "#fb923c", "#facc15", "#f472b6", "#a3e635", "#2dd4bf", "#818cf8", "#f87171", "#fde047", "#67e8f9", "#e879f9", "#4ade80", "#fdba74"];
  var VALID_DOTS = { green: 1, amber: 1, red: 1, cyan: 1 };
  var VALID_CATS = { face: 1, person: 1, vehicle: 1, package: 1, pet: 1, motion: 1 };
  var LAYOUT_NAMES = { "1": "Single", "4": "2×2", "9": "3×3", "16": "4×4" };
  var ZOOM_OPTS = [[86400, "24h"], [21600, "6h"], [3600, "1h"], [900, "15m"], [300, "5m"], [60, "1m"]];
  var KEY_CMDS = { 38: "UP", 40: "DOWN", 37: "LEFT", 39: "RIGHT", 13: "OK", 27: "BACK", 8: "BACK", 461: "BACK", 68: "DATE", 84: "TIMELINE", 404: "SEARCH", 405: "EXPORT", 403: "HOME", 33: "CH_UP", 34: "CH_DOWN" };
  var CHAR_CMDS = { d: "DATE", t: "TIMELINE", s: "SEARCH", y: "EXPORT", h: "HOME", "+": "CH_UP", "=": "CH_UP", "-": "CH_DOWN", "_": "CH_DOWN" };

  /* ES5 / Chromium 38 DOM, Collection & Security Helpers */
  function byId(id) { return document.getElementById(id); }
  function pad2(n) { var s = String(Math.floor(n)); return s.length < 2 ? "0" + s : s; }
  function trimStr(s) { return String(s == null ? "" : s).replace(/^\s+|\s+$/g, ""); }
  function clampNum(v, lo, hi) { var n = Number(v); return (isNaN(n) || !isFinite(n)) ? lo : Math.max(lo, Math.min(hi, n)); }
  function setText(id, txt) { var el = byId(id); if (el && el.textContent !== txt) el.textContent = txt; }
  function hasClass(el, cls) { return el && el.classList.contains(cls); }
  function addClass(el, cls) { if (el && !hasClass(el, cls)) el.classList.add(cls); }
  function removeClass(el, cls) { if (hasClass(el, cls)) el.classList.remove(cls); }
  function setClass(el, cls, on) { if (on) addClass(el, cls); else removeClass(el, cls); }
  function matchesSel(el, sel) {
    if (!el || el.nodeType !== 1) return false;
    var fn = el.matches || el.webkitMatchesSelector || el.msMatchesSelector;
    return fn ? fn.call(el, sel) : false;
  }
  function closestEl(el, sel) { while (el && el.nodeType === 1) { if (matchesSel(el, sel)) return el; el = el.parentNode; } return null; }
  function removeEl(el) { if (el && el.parentNode) el.parentNode.removeChild(el); }
  function forEachNode(nl, fn) { if (nl) for (var i = 0; i < nl.length; i++) fn(nl[i], i); }
  function findIn(arr, fn) { if (arr) for (var i = 0; i < arr.length; i++) if (fn(arr[i], i)) return arr[i]; return null; }
  function getAttr(el, k) { return el && el.getAttribute ? (el.getAttribute(k) || "") : ""; }
  function setTransform(el, v) { if (el) { el.style.webkitTransform = v; el.style.transform = v; } }
  function nowMs() { return (window.performance && window.performance.now) ? window.performance.now() : Date.now(); }
  function svgTag(vb, body, cls) { return '<svg' + (cls ? ' class="' + cls + '"' : "") + ' viewBox="0 0 ' + vb + '" fill="none" aria-hidden="true">' + body + "</svg>"; }
  function esc(str) {
    return String(str == null ? "" : str)
      .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
  }
  function safeDot(c) { return VALID_DOTS[c] ? c : "cyan"; }
  function safeCat(c) { var k = String(c || "person").toLowerCase(); return VALID_CATS[k] ? k : "person"; }
  function displayHostFromUrl(u) { return String(u || "").replace(/^https?:\/\//i, "").replace(/\/+$/, ""); }

  function normalizeServerUrl(input) {
    var s = trimStr(input);
    if (!s || /[\s"'<>\\\x60\x00-\x1f\x7f@]/.test(s)) return "";
    if (/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(s)) { if (!/^https?:\/\//i.test(s)) return ""; }
    else { if (s.indexOf("://") !== -1) return ""; s = "http://" + s; }
    var m = s.replace(/\/+$/, "").match(/^(https?):\/\/(\[[0-9a-fA-F:]+\]|[A-Za-z0-9.-]+)(?::(\d{1,5}))?$/i);
    if (!m) return "";
    var proto = m[1].toLowerCase(), host = m[2];
    if (host.charAt(0) === "." || host.charAt(host.length - 1) === "." || host.indexOf("..") !== -1) return "";
    if (m[3]) {
      var port = parseInt(m[3], 10);
      return (isNaN(port) || port < 1 || port > 65535) ? "" : (proto + "://" + host + ":" + port);
    }
    return proto === "http" ? (proto + "://" + host + ":8090") : (proto + "://" + host);
  }
  function absAssetUrl(p) {
    var s = trimStr(p);
    if (!s || /[\x00-\x1f\x7f]/.test(s)) return "";
    if (/^https?:\/\//i.test(s)) return s;
    return (s.charAt(0) === "/" && s.charAt(1) !== "/") ? (state.serverUrl + s) : "";
  }

  /* Zero-Overhead Client Perf Ring Buffer (120 Samples, Hidden 'I'/457 HUD) */
  var perf = (function () {
    var ring = [], clicks = [], apis = [], firstTileMs = 0, fullGridMs = 0;
    var cnt = { gridSwaps: 0, snap304: 0, gridFails: 0, gridTimeouts: 0, streamStalls: 0, streamReconnects: 0, activeXhrs: 0 };
    function pushB(a, v, m) { if (a.length >= m) a.shift(); a.push(v); }
    function pct(a, p) { if (!a.length) return 0; var s = a.slice().sort(function (x, y) { return x - y; }); return Math.round(s[Math.min(s.length - 1, Math.floor((s.length - 1) * p))] * 10) / 10; }
    var api = {
      gridReady: function (first, full) {
        var elapsed = Math.round(nowMs());
        if (first && !firstTileMs) firstTileMs = elapsed;
        if (full && !fullGridMs) fullGridMs = elapsed;
      },
      inc: function (k, d) { cnt[k] = Math.max(0, (cnt[k] || 0) + (d === undefined ? 1 : d)); },
      record: function (kind, data) {
        pushB(ring, { t: Date.now(), kind: kind, data: data || {} }, 120);
        if (kind === "click" && data && typeof data.ms === "number") pushB(clicks, data.ms, 40);
        if (kind === "api" && data && typeof data.ms === "number") pushB(apis, data.ms, 40);
      },
      markClick: function (act) {
        var t0 = nowMs();
        requestAnimationFrame(function () { api.record("click", { action: act, ms: Math.round((nowMs() - t0) * 10) / 10 }); });
      },
      snapshot: function () {
        return {
          version: TV_APP_VERSION, layout: getActiveLayoutKey(), mode: state.mode,
          cams: state.selectedCamIds.length + "/" + state.cameras.length,
          clickP50Ms: pct(clicks, 0.5), clickP95Ms: pct(clicks, 0.95), clickMaxMs: pct(clicks, 1),
          apiP50Ms: pct(apis, 0.5), apiP95Ms: pct(apis, 0.95),
          activeXhrs: cnt.activeXhrs, gridXhrs: state.gridScheduler ? state.gridScheduler.getActiveCount() : 0,
          warmBlobs: state.frameBank ? state.frameBank.count() : 0,
          firstTileMs: firstTileMs, fullGridMs: fullGridMs,
          gridSwaps: cnt.gridSwaps, snap304: cnt.snap304, gridFails: cnt.gridFails, gridTimeouts: cnt.gridTimeouts,
          streamStalls: cnt.streamStalls, streamReconnects: cnt.streamReconnects, connOffline: state.connOffline,
          recent: ring.slice(-12)
        };
      }
    };
    window.SauronTvPerf = api;
    return api;
  })();

  /* Application State & DOM Refs */
  function initialState() { return {
    serverUrl: "", serverDisplay: "", serverName: "Sauron NVR", serverVersion: "",
    serverConnected: false, serverSplashOpen: true, serverScanning: false,
    serverStatusMsg: "", serverStatusOk: false, discoveredServers: [],
    cameras: [], camById: {}, sortedCameras: [], camColorMap: {},
    exportDir: "/data/saved",
    recordedDays: [], timelineDayCache: {}, timelineDayOrder: [], timelineSegments: [], timelineEvents: [], lastSegmentStart: null,
    searchEvents: [], people: [], peopleLoaded: false, storageLoaded: false, daysLoaded: false, daysDirty: false,
    selectedCamIds: [], soloOrder: [], layoutPreset: "16", preferredGrid: "16",
    layoutCameraSets: { "4": [], "9": [], "16": [] }, layoutPrefsUpdatedAtMs: 0,
    mode: "live", playheadSec: 86400, frameIndex: 0, frameStepping: false, framePulseTimer: null,
    timelineWindowSec: 86400, timelineWinStartSec: 0, timelineManualPan: false, retryTimeline: false,
    seekEpoch: 0, seekPending: false, seekPendingCams: {}, seekBarrierTimer: null,
    eventFocus: null, serverTodayIso: "", serverBaseSec: 0, serverSyncMonoMs: 0,
    playing: true, speed: 1, selectedDateIso: "", playbackDateIso: "",
    barHidden: true, barBuilt: false, barDirty: true,
    calendarPopoverOpen: false, camerasPopoverOpen: false, prefsPopoverOpen: false,
    searchOpen: false, exportOpen: false, exitModalOpen: false, perfHudOpen: false,
    tvStreamMode: "mse", showAiOutlines: false, startSoloWithSound: true, audioMuted: false,
    searchPersonId: null, searchCategory: "all",
    exportCamId: "", exportFromSec: 0, exportToSec: 36, exportWinMinSec: 0, exportWinMaxSec: 96,
    exportTransferring: false, exportResult: null, exportError: "",
    cameraZooms: {}, videoPanning: null, minimapPanning: null, suppressTileClick: false,
    playerKey: "", player: null, gridScheduler: null, frameBank: null,
    lastRenderedAiOutlines: null, renderedDayEvents: [], renderedBlocks: [], blockSpan: 0,
    hoveredEventKey: "", focusedEl: null, scrubBubbleTimer: null, scrubBubbleVisible: false, toastTimer: null,
    revSupported: true, revState: {},
    etagMap: {}, connFailures: 0, connOffline: false, nextSyncDueMs: 0, pageHidden: Boolean(document.hidden)
  }; }
  var state = initialState();
  function hasOverlayOpen() {
    return Boolean(state.exitModalOpen || state.calendarPopoverOpen || state.camerasPopoverOpen || state.prefsPopoverOpen || state.searchOpen || state.exportOpen || state.serverSplashOpen);
  }
  var reqs = { scan: [] }, serverEpoch = 0;
  var tileMap = {};
  var rafState = {
    scrubId: 0, hoverId: 0, hoverX: 0, hoverMoveId: 0, hoverClientX: 0, hoverClientY: 0,
    hoverHideTimer: null, panId: 0, drag: null, dragId: 0,
    wheelId: 0, wheelSteps: 0, wheelX: 0,
    vidWheelId: 0, vidWheelSteps: 0, vidWheelX: -1, vidWheelY: -1,
    lastMouseX: -1, lastMouseY: -1, lastMouseMs: 0,
    trackRect: null, lastHoverTarget: null, lastHoverCheckMs: 0
  };
  var els = {
    tvScreen: byId("tvScreen"), videoStage: byId("videoStage"), cinemaBar: byId("cinemaBar"),
    eventHoverCard: byId("eventHoverCard"), summonBarPill: byId("summonBarPill"),
    calendarPopover: byId("calendarPopover"), camerasPopover: byId("camerasPopover"),
    displayPrefsPopover: byId("displayPrefsPopover"), searchDrawer: byId("searchDrawer"),
    exportModal: byId("exportModal"), serverSplashScreen: byId("serverSplashScreen"),
    exitModal: byId("exitModal"), perfHud: byId("perfHud"), hudToast: byId("hudToast")
  };

  /* Date, Time & Server Clock */
  function syncServerClock(data) {
    if (!data) return;
    var tIso = data.todayIso || data.today_iso || "";
    var sSec = typeof data.serverNowSec === "number" ? data.serverNowSec : (typeof data.server_now_sec === "number" ? data.server_now_sec : -1);
    if ((!tIso || sSec < 0) && typeof data.serverTimeMs === "number" && data.serverTimeMs > 0) {
      var d = new Date(data.serverTimeMs);
      if (!isNaN(d.getTime())) {
        tIso = d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate());
        sSec = d.getHours() * 3600 + d.getMinutes() * 60 + d.getSeconds();
      }
    }
    if (tIso && /^\d{4}-\d{2}-\d{2}$/.test(tIso) && sSec >= 0 && sSec < 86400) {
      state.serverTodayIso = tIso; state.serverBaseSec = Math.floor(sSec); state.serverSyncMonoMs = Date.now();
    }
  }
  function shiftIsoDate(iso, delta) {
    var p = parseIsoParts(iso), d = new Date(p.year, p.month, p.day + delta);
    return d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate());
  }
  function getServerNow() {
    if (state.serverSyncMonoMs > 0 && state.serverTodayIso) {
      var total = state.serverBaseSec + Math.max(0, Math.floor((Date.now() - state.serverSyncMonoMs) / 1000));
      var shift = Math.floor(total / 86400);
      return { iso: shift > 0 ? shiftIsoDate(state.serverTodayIso, shift) : state.serverTodayIso, sec: total % 86400 };
    }
    var d = new Date();
    return { iso: d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate()), sec: d.getHours() * 3600 + d.getMinutes() * 60 + d.getSeconds() };
  }
  function todayIso() { return getServerNow().iso; }
  function nowSecOfDay() { return getServerNow().sec; }
  state.selectedDateIso = todayIso();

  function parseIsoParts(iso) {
    var p = String(iso || todayIso()).split("-"), now = new Date();
    return { year: parseInt(p[0], 10) || now.getFullYear(), month: (parseInt(p[1], 10) || (now.getMonth() + 1)) - 1, day: parseInt(p[2], 10) || now.getDate() };
  }
  function formatIsoShort(iso) {
    var t = todayIso();
    if (iso === t) return "Today";
    if (iso === shiftIsoDate(t, -1)) return "Yesterday";
    var p = parseIsoParts(iso);
    return (MONTH_SHORT[p.month] || "Jan") + " " + p.day;
  }
  function formatIsoFull(iso) { var p = parseIsoParts(iso); return (MONTH_SHORT[p.month] || "Jan") + " " + p.day + ", " + p.year; }
  function formatDur(s) { s = Math.max(0, Math.round(s || 0)); return Math.floor(s / 60) + ":" + pad2(s % 60); }
  function formatSecToTime12Sec(sec) {
    var c = clampNum(Math.floor(sec), 0, 86399), h24 = Math.floor(c / 3600);
    return (h24 % 12 || 12) + ":" + pad2(Math.floor((c % 3600) / 60)) + ":" + pad2(c % 60) + (h24 >= 12 ? " PM" : " AM");
  }
  function formatSecToTime24File(sec) {
    var c = clampNum(Math.floor(sec), 0, 86399);
    return pad2(Math.floor(c / 3600)) + "-" + pad2(Math.floor((c % 3600) / 60)) + "-" + pad2(c % 60);
  }
  function formatRulerTick(sec, winDur) {
    if (sec >= 86400 && (!winDur || winDur >= 86400)) return "11:59 PM";
    var c = clampNum(Math.floor(sec), 0, 86399);
    if (c <= 0 && (!winDur || winDur >= 86400)) return "12 AM";
    var h24 = Math.floor(c / 3600), mm = Math.floor((c % 3600) / 60), h12 = h24 % 12 || 12, ap = h24 >= 12 ? " PM" : " AM";
    if (winDur && winDur <= 600) return formatSecToTime12Sec(c);
    return (mm === 0 && (!winDur || winDur >= 3600)) ? (h12 + ap) : (h12 + ":" + pad2(mm) + ap);
  }
  function msToSecOfDay(ms) { var d = new Date(ms); return isNaN(d.getTime()) ? 0 : (d.getHours() * 3600 + d.getMinutes() * 60 + d.getSeconds()); }

  /* Abortable, ETag-Aware, Anti-Hang XHR Client */
  function abortReq(h) { if (h && h.abort) { try { h.abort(); } catch (_) {} } }
  function apiRequest(baseUrl, path, opts, cb) {
    opts = opts || {};
    var xhr = new XMLHttpRequest(), method = opts.method || (opts.json !== undefined ? "POST" : "GET");
    var timeoutMs = opts.timeoutMs || 6000, t0 = nowMs(), epoch = serverEpoch, done = false, hardTimer = null;
    perf.inc("activeXhrs", 1);
    function cleanup() {
      if (hardTimer) { clearTimeout(hardTimer); hardTimer = null; }
      try { xhr.onreadystatechange = xhr.onerror = xhr.ontimeout = null; } catch (_) {}
    }
    function finish(err, data, meta) {
      if (done) return;
      done = true; cleanup(); perf.inc("activeXhrs", -1);
      perf.record("api", { path: path.split("?")[0], status: meta ? meta.status : (err ? err.status : 0), ms: Math.round((nowMs() - t0) * 10) / 10, st: meta ? meta.serverTiming : "" });
      if (epoch === serverEpoch && cb) cb(err, data, meta || {});
    }
    xhr.open(method, String(baseUrl || state.serverUrl).replace(/\/+$/, "") + path, true);
    xhr.timeout = timeoutMs;
    xhr.setRequestHeader("Accept", "application/json");
    if (opts.etag) { try { xhr.setRequestHeader("If-None-Match", opts.etag); } catch (_) {} }
    if (opts.json !== undefined) xhr.setRequestHeader("Content-Type", "application/json");
    xhr.onreadystatechange = function () {
      if (xhr.readyState !== 4) return;
      var meta = { status: xhr.status, etag: xhr.getResponseHeader("ETag") || "", serverTiming: xhr.getResponseHeader("Server-Timing") || "" };
      if (xhr.status === 304) { finish(null, { __notModified: true }, meta); return; }
      var txt = xhr.responseText || "", data = null;
      if (txt) { try { data = JSON.parse(txt); } catch (_) { data = { raw: txt }; } }
      if (xhr.status >= 200 && xhr.status < 300) finish(null, data, meta);
      else finish({ status: xhr.status, message: (data && (data.error || data.message)) || ("HTTP " + xhr.status), data: data }, null, meta);
    };
    xhr.onerror = function () { finish({ status: 0, message: "Network unreachable" }, null, { status: 0 }); };
    xhr.ontimeout = function () { finish({ status: 0, message: "Connection timed out" }, null, { status: 0 }); };
    hardTimer = setTimeout(function () { try { xhr.abort(); } catch (_) {} finish({ status: 0, message: "Request deadline exceeded" }, null, { status: 0 }); }, timeoutMs + 1000);
    try { xhr.send(opts.json !== undefined ? JSON.stringify(opts.json) : null); }
    catch (e) { finish({ status: 0, message: String(e) }, null, { status: 0 }); }
    return { abort: function () { if (done) return; done = true; cleanup(); perf.inc("activeXhrs", -1); try { xhr.abort(); } catch (_) {} } };
  }

  /* Persistence (localStorage - single lean schema) */
  function getSavedServerUrl() { try { return trimStr(window.localStorage.getItem("sauron-tv-server") || ""); } catch (_) { return ""; } }
  function saveTvState() {
    try {
      window.localStorage.setItem("sauron-tv-state", JSON.stringify({
        serverUrl: state.serverUrl,
        preferredGrid: state.preferredGrid,
        layoutCameraSets: state.layoutCameraSets,
        layoutPrefsUpdatedAtMs: Number(state.layoutPrefsUpdatedAtMs || 0),
        streamMode: state.tvStreamMode, aiOutlines: state.showAiOutlines, startSoloWithSound: state.startSoloWithSound
      }));
    } catch (_) {}
  }
  function loadPersistedPrefs(url) {
    try {
      var s = JSON.parse(window.localStorage.getItem("sauron-tv-state") || "null");
      if (!s || typeof s !== "object") return;
      if (s.streamMode === "mse" || s.streamMode === "hls") state.tvStreamMode = s.streamMode;
      if (typeof s.aiOutlines === "boolean") state.showAiOutlines = s.aiOutlines;
      if (typeof s.startSoloWithSound === "boolean") state.startSoloWithSound = s.startSoloWithSound;
      if ((s.serverUrl || getSavedServerUrl()) !== url) return;
      if (["4", "9", "16"].indexOf(s.preferredGrid) !== -1) state.preferredGrid = s.preferredGrid;
      state.layoutPreset = state.preferredGrid;
      if (s.layoutCameraSets && typeof s.layoutCameraSets === "object") {
        ["4", "9", "16"].forEach(function (k) { if (Array.isArray(s.layoutCameraSets[k])) state.layoutCameraSets[k] = s.layoutCameraSets[k].slice(); });
      }
      if (typeof s.layoutPrefsUpdatedAtMs === "number") state.layoutPrefsUpdatedAtMs = s.layoutPrefsUpdatedAtMs;
    } catch (_) {}
  }

  /* O(1) Camera Indexes & Normalizers */
  function cleanName(n) { return trimStr(String(n || "").replace(/\s*\(\d{1,3}(?:\.\d{1,3}){3}\)\s*$/, "")) || String(n || "Camera"); }
  function getCamDot(c) {
    if (!c) return "red";
    var st = String(c.status || "").toLowerCase();
    if (!c.online || st === "offline" || st === "disconnected" || st === "error") return "red";
    return (st === "degraded" || st === "reconnecting" || c.recordingActive === false) ? "amber" : "green";
  }
  function compareIpv4(a, b) {
    a = String(a || ""); b = String(b || "");
    if (a === b) return 0;
    var pa = a.match(/^(\d+)\.(\d+)\.(\d+)\.(\d+)$/), pb = b.match(/^(\d+)\.(\d+)\.(\d+)\.(\d+)$/);
    if (pa && pb) { for (var i = 1; i <= 4; i++) { var d = parseInt(pa[i], 10) - parseInt(pb[i], 10); if (d) return d < 0 ? -1 : 1; } return 0; }
    return a < b ? -1 : 1;
  }
  function normalizeCamera(raw) {
    var id = String(raw.id || ""), st = String(raw.status || (raw.online === false ? "offline" : "online")).toLowerCase();
    var online = raw.online !== false && st !== "offline" && st !== "disconnected";
    var u = String(raw.mainUrl || raw.subUrl || "");
    var mIp = raw.ip ? [0, trimStr(raw.ip)] : (u.match(/@([^/:?#]+)/) || u.match(/^[a-zA-Z]+:\/\/([^/:?#]+)/));
    var gf = String(raw.gridFit || "stretch").toLowerCase();
    var hasSub = Boolean(raw.subUrl);
    return {
      id: id, name: cleanName(raw.name || id || "Camera"), ip: mIp ? mIp[1] : "",
      mainStream: id, subStream: hasSub ? id + "_sub" : id,
      status: st, online: online,
      audioEnabled: raw.recording && typeof raw.recording.audio === "boolean" ? raw.recording.audio : raw.audioEnabled === true,
      controls: raw.controls,
      recordingActive: raw.recordingActive !== undefined ? Boolean(raw.recordingActive) : (online && !(raw.recording && String(raw.recording.mode || "").toLowerCase() === "off")),
      gridFit: (gf === "fit" || gf === "crop") ? gf : "stretch",
      detections: Array.isArray(raw.detections) ? raw.detections : []
    };
  }
  function rebuildCameraIndexes() {
    var by = {}, colors = {}, i;
    for (i = 0; i < state.cameras.length; i++) by[state.cameras[i].id] = state.cameras[i];
    var sorted = state.cameras.slice().sort(function (a, b) {
      var na = String(a.name || a.id).toLowerCase(), nb = String(b.name || b.id).toLowerCase();
      if (na !== nb) return na < nb ? -1 : 1;
      var ipC = compareIpv4(a.ip, b.ip);
      return ipC || (a.id < b.id ? -1 : (a.id > b.id ? 1 : 0));
    });
    for (i = 0; i < sorted.length; i++) colors[sorted[i].id] = PALETTE[i % PALETTE.length];
    state.camById = by; state.sortedCameras = sorted; state.camColorMap = colors;
  }
  function getCam(id) { return state.camById[id] || null; }
  function getCamColor(id) { return state.camColorMap[id] || PALETTE[0]; }
  function normalizeEvent(raw) {
    var camId = String(raw.cameraId || ""), cam = getCam(camId);
    var sS = typeof raw.startSec === "number" ? raw.startSec : (typeof raw.startMs === "number" ? msToSecOfDay(raw.startMs) : 0);
    var dur = Number(raw.durationSec || 0) || (raw.endMs && raw.startMs ? Math.max(1, Math.round((raw.endMs - raw.startMs) / 1000)) : 1);
    var id = String(raw.id || (camId + ":" + sS)), cat = safeCat(raw.category);
    return {
      id: id, cameraId: camId, cameraName: cleanName(raw.cameraName || (cam ? cam.name : camId)),
      dateIso: raw.dateIso || state.selectedDateIso, startSec: clampNum(Math.round(sS), 0, 86399), durationSec: dur,
      category: cat, title: raw.title || "Motion Detected",
      timeStr: raw.timeStr || formatSecToTime12Sec(sS), endTimeStr: raw.endTimeStr || formatSecToTime12Sec(sS + dur),
      thumbnail: absAssetUrl(raw.thumbnail || ("/api/v1/events/" + encodeURIComponent(id) + "/thumb")),
      personId: raw.personId || null, personName: raw.personName || null,
      personAvatar: raw.personAvatar ? absAssetUrl(raw.personAvatar) : "",
      tags: (Array.isArray(raw.tags) && raw.tags.length) ? raw.tags : [cat]
    };
  }

  /* Layout & Camera Selection */
  function isSingleCam() { return state.selectedCamIds.length === 1; }
  function layoutForCount(n) { return n <= 1 ? "1" : n <= 4 ? "4" : n <= 9 ? "9" : "16"; }
  function getActiveLayoutKey() { return state.layoutPreset; }
  function getActiveMultiLayoutKey() { var k = getActiveLayoutKey(); return k === "1" ? "" : k; }
  function getGridClass(n) { return n === 1 ? "grid-1" : "grid-" + getActiveLayoutKey(); }
  function filterValidIds(ids, max) {
    var out = [], seen = {};
    if (!Array.isArray(ids)) return out;
    for (var i = 0; i < ids.length; i++) {
      if (!seen[ids[i]] && getCam(ids[i])) { seen[ids[i]] = 1; out.push(ids[i]); if (max && out.length >= max) break; }
    }
    return out;
  }
  function getSavedCams(k) {
    var cap = Number(k), valid = filterValidIds(state.layoutCameraSets[k], cap);
    if (valid.length < 2) {
      for (var i = 0; i < state.sortedCameras.length && valid.length < cap; i++) {
        var id = state.sortedCameras[i].id;
        if (valid.indexOf(id) < 0) valid.push(id);
      }
    }
    return valid;
  }
  // Keep the tapped grid's order for this visit. The preferred wall is
  // independent, and is resolved again on exit to pick up edits from the web.
  function rememberGrid() {
    if (!isSingleCam() && state.selectedCamIds.length) state.soloOrder = state.selectedCamIds.slice();
  }
  function openSolo(id) {
    if (!getCam(id)) return;
    rememberGrid();
    state.eventFocus = null;
    state.layoutPreset = "1";
    setSelectedCameras([id]);
  }
  function selectPreferredGrid() {
    state.eventFocus = null;
    state.layoutPreset = state.preferredGrid;
    state.soloOrder = [];
    setSelectedCameras(getSavedCams(state.preferredGrid));
  }
  function returnToGrid() {
    var id = state.selectedCamIds[0];
    selectPreferredGrid();
    commitCameraViewChange(null);
    if (tileMap[id] && tileMap[id].mounted) setFocus(tileMap[id].cell);
  }
  function cycleCamera(dir) {
    if (hasOverlayOpen() || state.cameras.length < 2) return;
    var ids = filterValidIds(isSingleCam() ? state.soloOrder : state.selectedCamIds, 16);
    if (ids.length < 2) ids = getSavedCams(state.preferredGrid);
    var index = ids.indexOf(state.selectedCamIds[0]);
    if (index < 0) index = dir > 0 ? -1 : 0;
    openSolo(ids[(index + dir + ids.length) % ids.length]);
    commitCameraViewChange(null);
  }
  // Scope both the reveal and any physical command to one live player visit.
  var soloVisit = null;
  function syncSoloNav() {
    var v = soloVisit, hidden = !isSingleCam() || hasOverlayOpen() || state.pageHidden;
    setClass(byId("soloNav"), "hidden", hidden || state.cameras.length < 2);
    var cam = v && getCam(v.id), caps = cam && (cam.controls || v.caps);
    var ready = !hidden && state.mode === "live" && v && v.live && cam && cam.online && v.id === state.selectedCamIds[0];
    var speaker = ready && canListen(cam), light = ready && caps && caps.light === true, siren = ready && caps && caps.siren === true;
    setClass(byId("soloSpeaker"), "hidden", !speaker);
    setClass(byId("soloLight"), "hidden", !light);
    setClass(byId("soloSiren"), "hidden", !siren);
    setClass(byId("soloWarnings"), "hidden", !speaker && !light && !siren);
    if (v && !light) dismissWarning(v, v.pulses.light);
    if (v && !siren) dismissWarning(v, v.pulses.siren);
  }
  function startSoloVisit(cam) {
    var v = soloVisit = { id: cam.id, name: cam.name, server: state.serverUrl, pulses: {},
      path: "/api/v1/cameras/" + encodeURIComponent(cam.id) };
    paintWarning(v);
    updateAudioButtonUi();
    if (cam.online && !cam.controls) v.lookup = apiRequest(v.server, v.path + "/controls", { timeoutMs: 3500 }, function (err, caps) {
      if (v !== soloVisit) return;
      v.caps = err ? null : caps;
      syncSoloNav();
    });
    return v;
  }
  function endSoloVisit() {
    var v = soloVisit;
    if (!v) return;
    abortReq(v.lookup); clearTimeout(v.intro);
    removeClass(els.tvScreen, "solo-intro");
    removeClass(els.tvScreen, "solo-fade");
    dismissWarnings(v);
    soloVisit = null;
    removeClass(byId("soloWarnings"), "is-busy");
    addClass(byId("soloWarnings"), "hidden");
  }
  function paintWarning(v) {
    if (v !== soloVisit) return;
    setClass(byId("soloWarnings"), "is-busy", !!(v.pulses.light || v.pulses.siren));
    ["Light", "Siren"].forEach(function (label) {
      var btn = byId("solo" + label), p = v.pulses[label.toLowerCase()];
      btn.disabled = !!p && !!p.stopping;
      btn.setAttribute("aria-pressed", String(!!p));
      btn.title = p ? (p.stopping ? "Stopping " : "Stop ") + p.kind : label;
      btn.setAttribute("aria-label", btn.title);
    });
  }
  function clearWarning(v, p) {
    if (v.pulses[p.kind] !== p) return;
    clearTimeout(p.timer); delete v.pulses[p.kind];
    paintWarning(v);
  }
  function dismissWarnings(v) {
    if (!v || !(v.pulses.light || v.pulses.siren)) return false;
    dismissWarning(v, v.pulses.light);
    dismissWarning(v, v.pulses.siren);
    return true;
  }
  function dismissWarning(v, p) {
    // A quick Stop or camera switch must never overtake the initial On.
    if (!p || p.sent) return;
    if (!p.stopping) { p.stopping = true; paintWarning(v); }
    if (!p.started) return;
    p.sent = true;
    apiRequest(v.server, v.path + "/deterrence", { json: { kind: p.kind, active: false }, timeoutMs: 7000 }, function (err) {
      if (v.pulses[p.kind] !== p) return;
      if (err && v === soloVisit) showToast("Could not confirm " + p.kind + " stop on " + v.name, "amber");
      clearWarning(v, p);
    });
  }
  function soloButtonVisible(btn) {
    var dock = byId("soloWarnings");
    return !state.pageHidden && !hasClass(dock, "hidden") && !hasClass(btn, "hidden") && Number(getComputedStyle(dock).opacity) > 0;
  }
  function warningAction(kind, btn) {
    var v = soloVisit;
    if (!v || !v.live || v.id !== state.selectedCamIds[0] || state.mode !== "live" || !soloButtonVisible(btn)) return;
    if (v.pulses[kind]) return dismissWarning(v, v.pulses[kind]);
    var p = v.pulses[kind] = { kind: kind };
    paintWarning(v);
    // The recorder owns the ten-second cutoff. Never send a late automatic Off.
    p.timer = setTimeout(function () { clearWarning(v, p); }, 10000);
    apiRequest(v.server, v.path + "/deterrence", { json: { kind: kind, active: true }, timeoutMs: 4200 }, function (err) {
      if (v.pulses[kind] !== p) return;
      if (err) {
        var message = err.status === 403 ? "Recorder blocked " + kind + " on " + v.name :
          err.status === 409 ? "Already in use on " + v.name :
          err.status === 502 ? v.name + " did not confirm " + kind :
          "Could not confirm " + kind + " on " + v.name;
        if (v === soloVisit) showToast(message, "amber");
        return clearWarning(v, p);
      }
      p.started = true;
      if (p.stopping) dismissWarning(v, p);
    });
  }
  function reconcileSelectedCameras() {
    ["4", "9", "16"].forEach(function (k) { state.layoutCameraSets[k] = filterValidIds(state.layoutCameraSets[k], Number(k)); });
    var valid = filterValidIds(state.selectedCamIds, 0);
    if (state.cameras.length && (!valid.length || (valid.length === 1 && state.cameras.length > 1 && getActiveLayoutKey() !== "1"))) {
      selectPreferredGrid();
      return;
    }
    state.selectedCamIds = valid;
    var mk = getActiveMultiLayoutKey();
    if (mk && !state.layoutCameraSets[mk].length && valid.length > 1) state.layoutCameraSets[mk] = valid.slice();
    state.soloOrder = filterValidIds(state.soloOrder, 16);
    saveTvState();
  }
  function setSelectedCameras(nextIds) {
    var clean = filterValidIds(nextIds, 0);
    var fin = clean.length ? clean : (state.cameras[0] ? [state.cameras[0].id] : []);
    if (fin.length !== 1 || state.selectedCamIds[0] !== fin[0]) { state.cameraZooms = {}; state.videoPanning = state.minimapPanning = null; }
    state.selectedCamIds = fin;
    if (state.layoutPreset !== "1") saveTvState();
  }
  function saveCameraOrder(ids) {
    var k = state.layoutPreset = getActiveLayoutKey();
    if (k !== "1") { state.layoutCameraSets[k] = ids.slice(); pushLayoutPrefsToServer(k); }
    setSelectedCameras(ids);
  }
  function getVisibleCameras() {
    var out = [];
    for (var i = 0; i < state.selectedCamIds.length; i++) { var c = getCam(state.selectedCamIds[i]); if (c) out.push(c); }
    return out.length ? out : (state.cameras[0] ? [state.cameras[0]] : []);
  }

  /* Server Hydration (1-RTT /bootstrap + /rev Sync) */
  function applyDaysList(raw) {
    var list = Array.isArray(raw) ? raw : ((raw && raw.days) || []), map = Object.create(null);
    map[todayIso()] = true;
    for (var i = 0; i < list.length; i++) {
      var r = list[i], iso = typeof r === "string" ? r : r && (r.isoDate || r.date);
      if (iso) map[iso] = true;
    }
    state.recordedDays = Object.keys(map).sort();
    state.daysLoaded = true;
  }
  function fetchRecordedDays() {
    state.daysDirty = false;
    apiRequest(state.serverUrl, "/api/v1/recordings/days", { timeoutMs: 4500 }, function (e, d) {
      if (!e && d) { applyDaysList(d); if (state.calendarPopoverOpen) renderCalendarPopover(); }
      else state.daysDirty = true;
    });
  }
  function applyStorageInfo(st) {
    if (!st) return;
    state.exportDir = st.exportDirectory || "/data/saved";
    state.storageLoaded = true;
  }
  function applyCamerasList(raw) {
    var arr = Array.isArray(raw) ? raw : ((raw && raw.cameras) || []), out = [];
    for (var i = 0; i < arr.length; i++) { var nc = normalizeCamera(arr[i]); if (nc.id) out.push(nc); }
    state.cameras = out; rebuildCameraIndexes();
  }
  function pushLayoutPrefsToServer(onlyKey) {
    if (!state.serverUrl) return;
    var sets = {}, keys = (onlyKey === "4" || onlyKey === "9" || onlyKey === "16") ? [onlyKey] : ["4", "9", "16"], any = false;
    for (var i = 0; i < keys.length; i++) if (state.layoutCameraSets[keys[i]].length) { sets[keys[i]] = state.layoutCameraSets[keys[i]].slice(); any = true; }
    if (!any) return;
    apiRequest(state.serverUrl, "/api/v1/layout-prefs", { method: "PUT", timeoutMs: 4000, json: { layoutCameraSets: sets } }, function (err, res) {
      if (!err && res && typeof res.updatedAtMs === "number" && res.updatedAtMs > state.layoutPrefsUpdatedAtMs) { state.layoutPrefsUpdatedAtMs = res.updatedAtMs; saveTvState(); }
    });
  }
  function applyServerLayoutPrefs(prefs, isLive) {
    if (!prefs || typeof prefs !== "object" || !prefs.layoutCameraSets) return false;
    var srvSets = prefs.layoutCameraSets, srvTs = Number(prefs.updatedAtMs || 0), ks = ["4", "9", "16"], hasSrv = false;
    for (var i = 0; i < ks.length; i++) if (Array.isArray(srvSets[ks[i]]) && srvSets[ks[i]].length) { hasSrv = true; break; }
    if (!hasSrv) {
      if (!isLive) { for (var j = 0; j < ks.length; j++) if (state.layoutCameraSets[ks[j]].length) { pushLayoutPrefsToServer(null); break; } }
      return false;
    }
    if (isLive && srvTs > 0 && srvTs <= state.layoutPrefsUpdatedAtMs) return false;
    var changed = false;
    for (var m = 0; m < ks.length; m++) {
      var lk = ks[m], cl = filterValidIds(srvSets[lk], Number(lk));
      if (cl.length) { if (state.layoutCameraSets[lk].join(",") !== cl.join(",")) changed = true; state.layoutCameraSets[lk] = cl; }
    }
    if (srvTs > state.layoutPrefsUpdatedAtMs) state.layoutPrefsUpdatedAtMs = srvTs;
    var curKey = getActiveMultiLayoutKey();
    if (!state.eventFocus && curKey && state.layoutCameraSets[curKey].length) {
      var tgt = getSavedCams(curKey);
      if (tgt.join(",") !== state.selectedCamIds.join(",")) {
        state.selectedCamIds = tgt; changed = true;
        if (isLive) commitCameraViewChange(null);
      } else if (isLive && changed && state.camerasPopoverOpen) renderCamerasPopover();
    }
    saveTvState();
    return changed;
  }
  function applyBootstrapPayload(boot, resetDate) {
    syncServerClock(boot);
    if (resetDate) state.selectedDateIso = todayIso();
    if (boot.serverVersion) state.serverVersion = String(boot.serverVersion);
    if (boot.serverName || boot.name) state.serverName = String(boot.serverName || boot.name);
    applyCamerasList(boot.cameras || []);
    if (boot.layoutPrefs) applyServerLayoutPrefs(boot.layoutPrefs, false);
    if (boot.days) applyDaysList(boot.days);
    if (boot.storage) applyStorageInfo(boot.storage);
  }
  function finishBootPaint(cb) {
    reconcileSelectedCameras();
    state.barDirty = true;
    syncChromeClasses();
    reconcileVideoStage(false);
    renderServerSplashScreen(false);
    ensureFocus();
    if (cb) cb();
    var epoch = serverEpoch;
    setTimeout(function () {
      if (epoch !== serverEpoch || !state.serverConnected || state.serverSplashOpen || state.pageHidden) return;
      if (!state.daysLoaded) fetchRecordedDays();
      if (!state.storageLoaded) apiRequest(state.serverUrl, "/api/v1/storage", { timeoutMs: 4500 }, function (e, s) { if (!e && s) applyStorageInfo(s); });
      loadTimelineForSelectedDay(null, false);
    }, 1200);
  }
  function hydrateFromServer(cb) {
    if (!state.serverUrl) { if (cb) cb(); return; }
    apiRequest(state.serverUrl, "/api/v1/bootstrap", { timeoutMs: 5000 }, function (err, boot) {
      if (!err && boot && (Array.isArray(boot.cameras) || boot.serverVersion)) { applyBootstrapPayload(boot); finishBootPaint(cb); return; }
      var camRes = null, lpRes = null, left = 2;
      function done2() { if (--left > 0) return; applyCamerasList(camRes || []); applyServerLayoutPrefs(lpRes, false); finishBootPaint(cb); }
      apiRequest(state.serverUrl, "/api/v1/cameras", { timeoutMs: 5000 }, function (e, d) { if (!e) camRes = d; done2(); });
      apiRequest(state.serverUrl, "/api/v1/layout-prefs", { timeoutMs: 4000 }, function (e, d) { if (!e) lpRes = d; done2(); });
    });
  }
  function lazyLoadSearchData() {
    if (!state.serverUrl) return;
    if (!state.peopleLoaded) {
      apiRequest(state.serverUrl, "/api/v1/people", { timeoutMs: 4500 }, function (err, res) {
        if (err || !res) return;
        state.people = (Array.isArray(res) ? res : (res.people || [])).map(function (p) {
          return { id: String(p.id || ""), name: p.name || "Person", shortName: String(p.shortName || p.name || "Person").split(" ")[0], avatar: absAssetUrl(p.avatar || p.avatarUrl || "") };
        });
        state.peopleLoaded = true;
        if (state.searchOpen) { renderSearchDrawer(); ensureFocus(); }
      });
    }
    abortReq(reqs.search);
    reqs.search = apiRequest(state.serverUrl, "/api/v1/events?limit=60", { timeoutMs: 5000 }, function (err, res) {
      reqs.search = null;
      if (err || !res) return;
      state.searchEvents = (Array.isArray(res) ? res : (res.events || [])).map(normalizeEvent);
      if (state.searchOpen) { renderSearchDrawer(); ensureFocus(); }
    });
  }

  /* Keep validators with their payloads. A 304 is useless after eviction. */
  function applyTimelineFromCache(dateIso) {
    var entry = state.timelineDayCache[dateIso], order = state.timelineDayOrder;
    if (!entry) { state.timelineSegments = []; state.timelineEvents = []; return false; }
    var oi = order.indexOf(dateIso);
    if (oi !== -1) order.splice(oi, 1);
    order.push(dateIso);
    // Retain at most two full 10k-event days on low-memory TVs, or seven lighter days.
    var count = 0;
    for (var n = order.length - 1; n >= 0; n--) {
      var day = state.timelineDayCache[order[n]];
      count += day.events.length + day.segments.length;
      if (order.length - n > 7 || (n < order.length - 1 && count > 20000)) {
        while (n-- >= 0) delete state.timelineDayCache[order.shift()];
        break;
      }
    }

    var ids = state.eventFocus ? state.eventFocus.prevSelectedCams : state.selectedCamIds, sel = Object.create(null), i;
    for (i = 0; i < ids.length; i++) sel[ids[i]] = 1;
    function selected(it) { return !it.cameraId || sel[it.cameraId]; }
    state.timelineEvents = entry.events.filter(selected);
    var merged = [];
    for (i = 0; i < entry.segments.length; i++) {
      var s = entry.segments[i], prev = merged[merged.length - 1];
      if (!selected(s)) continue;
      state.lastSegmentStart = s.startSec;
      if (prev && s.startSec <= prev.endSec + 30) prev.endSec = Math.max(prev.endSec, s.endSec);
      else merged.push({ startSec: s.startSec, endSec: s.endSec });
    }
    state.timelineSegments = merged;
    return true;
  }
  function loadTimelineForSelectedDay(cb, force) {
    var dateIso = state.selectedDateIso, cached = state.timelineDayCache[dateIso];
    if (reqs.timeline && reqs.timeline.date !== dateIso) { abortReq(reqs.timeline); reqs.timeline = null; }
    if (!state.serverUrl || !state.selectedCamIds.length) { state.timelineSegments = []; state.timelineEvents = []; return; }
    if (!force && cached && Date.now() - cached.fetchedAt < (dateIso < todayIso() ? 300000 : 30000)) return;
    if (reqs.timeline && !cb) {
      if (force) reqs.timeline.refresh = true;
      return;
    }
    abortReq(reqs.timeline);
    reqs.timeline = apiRequest(state.serverUrl, "/api/v1/timeline?date=" + encodeURIComponent(dateIso) + "&compact=1",
      { timeoutMs: 6500, etag: cached && cached.etag },
      function (err, data, meta) {
        var refresh = reqs.timeline && reqs.timeline.refresh;
        reqs.timeline = null;
        if (state.selectedDateIso !== dateIso) return;
        if (err || !data || (data.__notModified ? !cached : (data.date && data.date !== dateIso) || (!data.segments && !Array.isArray(data.events)))) {
          state.retryTimeline = true; return;
        }
        state.retryTimeline = false;
        if (data.__notModified) { cached.fetchedAt = Date.now(); if (refresh) revalidateTimelineInBg(true); return; }
        var segs = [];
        function appendSegments(arr, cid) {
          if (!Array.isArray(arr)) return;
          for (var i = 0; i < arr.length; i++) {
            var s = arr[i]; if (!s) continue;
            var a = typeof s.startSec === "number" ? s.startSec : (s.startMs ? msToSecOfDay(s.startMs) : 0);
            var b = typeof s.endSec === "number" ? s.endSec : (s.endMs ? msToSecOfDay(s.endMs) : a + 300);
            segs.push({ cameraId: String(s.cameraId || cid), startSec: clampNum(a, 0, 86400), endSec: clampNum(Math.max(a + 10, b), 0, 86400) });
          }
        }
        if (Array.isArray(data.segments)) appendSegments(data.segments, "");
        else Object.keys(data.segments || {}).forEach(function (cid) { appendSegments(data.segments[cid], cid); });
        function byStart(a, b) { return a.startSec - b.startSec; }
        state.timelineDayCache[dateIso] = {
          fetchedAt: Date.now(), etag: meta.etag, segments: segs.sort(byStart),
          events: (Array.isArray(data.events) ? data.events : []).map(normalizeEvent).sort(byStart)
        };
        applyTimelineFromCache(dateIso);
        if (cb) cb();
        patchTimelineTrackOnly();
        if (refresh) revalidateTimelineInBg(true);
      });
    reqs.timeline.date = dateIso;
  }
  function revalidateTimelineInBg(force) {
    if (state.barHidden || state.pageHidden) {
      if (force && state.timelineDayCache[state.selectedDateIso]) state.timelineDayCache[state.selectedDateIso].fetchedAt = 0;
      state.barDirty = true; return;
    }
    loadTimelineForSelectedDay(null, force);
  }

  /* Discovery, Connect & Connection Recovery (Trusted LAN) */
  function probeServerCandidate(url, cb) {
    var norm = normalizeServerUrl(url);
    if (!norm) { cb(null); return null; }
    return apiRequest(norm, "/api/v1/ping", { timeoutMs: 2200 }, function (err, ping) {
      if (err || !ping) { cb(null); return; }
      cb({
        url: norm, display: displayHostFromUrl(norm), name: ping.name || ping.serverName || "Sauron NVR",
        cameraCount: typeof ping.cameraCount === "number" ? ping.cameraCount : (typeof ping.cameras === "number" ? ping.cameras : null),
        version: ping.version || "",
        todayIso: ping.todayIso || "", serverNowSec: typeof ping.serverNowSec === "number" ? ping.serverNowSec : undefined, serverTimeMs: ping.serverTimeMs
      });
    });
  }
  function abortLanScans() { for (var i = 0; i < reqs.scan.length; i++) abortReq(reqs.scan[i]); reqs.scan = []; }
  function scanLanServers() {
    abortLanScans(); state.serverScanning = true; renderServerSplashScreen(true);
    var cands = [];
    if (window.location && /^https?:$/i.test(window.location.protocol) && window.location.host) cands.push(window.location.protocol + "//" + window.location.host);
    var saved = getSavedServerUrl(); if (saved) cands.push(saved);
    var seen = {}, uniq = [];
    for (var i = 0; i < cands.length; i++) { var u = normalizeServerUrl(cands[i]); if (u && !seen[u]) { seen[u] = 1; uniq.push(u); } }
    var left = uniq.length, res = new Array(left);
    if (!left) { state.serverScanning = false; renderServerSplashScreen(true); return; }
    for (var k = 0; k < uniq.length; k++) {
      (function (idx, cu) {
        var h = probeServerCandidate(cu, function (info) {
          res[idx] = info;
          if (--left === 0) {
            state.serverScanning = false;
            state.discoveredServers = res.filter(Boolean);
            if (state.discoveredServers.length && !state.serverUrl) state.serverDisplay = state.discoveredServers[0].display;
            renderServerSplashScreen(true); ensureFocus();
          }
        });
        if (h) reqs.scan.push(h);
      })(k, uniq[k]);
    }
  }
  function connectAndEnter(url) {
    abortLanScans();
    var norm = normalizeServerUrl(url);
    if (!norm) { state.serverStatusMsg = "Enter a valid Sauron server IP and port (e.g. 192.168.1.100:8090)"; state.serverStatusOk = false; renderServerSplashScreen(true); return; }
    state.serverStatusMsg = "Connecting to " + displayHostFromUrl(norm) + "..."; state.serverStatusOk = true; renderServerSplashScreen(true);
    reqs.scan.push(probeServerCandidate(norm, function (info) {
      if (!info) { state.serverStatusMsg = "Could not reach Sauron at " + displayHostFromUrl(norm) + ". Verify the server is running on your LAN."; state.serverStatusOk = false; renderServerSplashScreen(true); return; }
      resetConnection(info.url);
      state.serverUrl = info.url; state.serverDisplay = info.display; state.serverName = info.name;
      state.serverVersion = info.version || "";
      syncServerClock(info);
      state.selectedDateIso = todayIso(); state.serverConnected = true; state.serverSplashOpen = false;
      state.serverStatusMsg = ""; state.barHidden = true; state.connFailures = 0; state.connOffline = false;
      try { window.localStorage.setItem("sauron-tv-server", info.url); } catch (_) {}
      hydrateFromServer(function () { showToast("Connected to " + state.serverName + " • " + state.serverDisplay, ""); });
    }));
  }
  function resetConnection(url) {
    serverEpoch++;
    abortLanScans(); abortReq(reqs.timeline); abortReq(reqs.search); abortReq(reqs.rev);
    reqs = { scan: [] };
    finishTimelineDrag(); hideEventHoverCard(true); cancelSeekBarrier();
    clearTimeout(state.framePulseTimer); clearTimeout(state.toastTimer); clearTimeout(state.scrubBubbleTimer);
    destroyAllPlayers(); clearTileMap();
    if (state.frameBank) state.frameBank.clear();
    if (rafState.scrubId) { cancelAnimationFrame(rafState.scrubId); rafState.scrubId = 0; }
    if (rafState.hoverId) { cancelAnimationFrame(rafState.hoverId); rafState.hoverId = 0; }
    if (rafState.hoverMoveId) { cancelAnimationFrame(rafState.hoverMoveId); rafState.hoverMoveId = 0; }
    if (rafState.panId) { cancelAnimationFrame(rafState.panId); rafState.panId = 0; }
    if (rafState.dragId) { cancelAnimationFrame(rafState.dragId); rafState.dragId = 0; }
    if (rafState.wheelId) { cancelAnimationFrame(rafState.wheelId); rafState.wheelId = 0; }
    if (rafState.vidWheelId) { cancelAnimationFrame(rafState.vidWheelId); rafState.vidWheelId = 0; }
    state = initialState();
    if (url) initPreferences(url);
    rafState.lastHoverTarget = null;
    els.cinemaBar.innerHTML = els.eventHoverCard.innerHTML = els.exportModal.innerHTML = els.searchDrawer.innerHTML = "";
    addClass(els.hudToast, "hidden"); addClass(els.perfHud, "hidden");
  }
  function disconnectServer() {
    resetConnection();
    try { window.localStorage.removeItem("sauron-tv-server"); } catch (_) {}
    syncChromeClasses(); renderServerSplashScreen(false); scanLanServers();
  }
  function recordNetworkHealth(ok) {
    if (ok === null || !state.serverConnected) return;
    if (ok) {
      var wasOff = state.connOffline; state.connFailures = 0; state.connOffline = false;
      if (wasOff) {
        showToast("Reconnected to " + state.serverName, "green");
        syncFromServerRevisions(true);
        if (state.gridScheduler) state.gridScheduler.refreshAllNow();
        if (state.player && state.player.kickIfStalled) state.player.kickIfStalled();
      }
    } else if (++state.connFailures >= 2 && !state.connOffline) {
      state.connOffline = true; showToast("Reconnecting to " + state.serverDisplay + "...", "amber");
    }
  }

  /* Zero-Socket Revision Sync (/api/v1/rev with ETag fallback) */
  function syncTileChrome(t, c) {
    var nd = "pulse-dot " + getCamDot(c);
    if (t.dot.className !== nd) t.dot.className = nd;
    if (t.nameEl.textContent !== c.name) t.nameEl.textContent = c.name;
    if (t.offCap) t.offCap.style.display = c.online ? "none" : "";
    setClass(t.cell, "fit-stretch", c.gridFit === "stretch");
    setClass(t.cell, "fit-crop", c.gridFit === "crop");
    setClass(t.cell, "is-offline", !c.online);
  }
  function syncCameraHealthInPlace() {
    var cams = getVisibleCameras();
    for (var i = 0; i < cams.length; i++) { var t = tileMap[cams[i].id]; if (t) syncTileChrome(t, cams[i]); }
    if (soloVisit) syncSoloNav();
  }
  function fetchCamerasIncremental() {
    apiRequest(state.serverUrl, "/api/v1/cameras", { timeoutMs: 4000, etag: state.etagMap.cameras || "" }, function (err, res, meta) {
      if (err) { recordNetworkHealth(false); return; }
      recordNetworkHealth(true);
      if (!res || res.__notModified) return;
      if (meta && meta.etag) state.etagMap.cameras = meta.etag;
      var prevIds = state.sortedCameras.map(function (c) { return c.id; }).join(",");
      applyCamerasList(res);
      var nextIds = state.sortedCameras.map(function (c) { return c.id; }).join(",");
      if (prevIds !== nextIds) { reconcileSelectedCameras(); commitCameraViewChange(null); }
      else syncCameraHealthInPlace();
      if (state.camerasPopoverOpen) renderCamerasPopover();
    });
  }
  function fetchServerLayoutPrefs(isLive) {
    if (!state.serverUrl) return;
    apiRequest(state.serverUrl, "/api/v1/layout-prefs", { timeoutMs: 4000, etag: state.etagMap.layout || "" }, function (err, res, meta) {
      if (err || !res || res.__notModified) return;
      if (meta && meta.etag) state.etagMap.layout = meta.etag;
      applyServerLayoutPrefs(res, isLive);
    });
  }
  function syncFromServerRevisions(force) {
    if (!state.serverConnected || state.serverSplashOpen || state.pageHidden) return;
    if (!state.revSupported) { fetchCamerasIncremental(); fetchServerLayoutPrefs(true); if (!state.barHidden) revalidateTimelineInBg(false); return; }
    abortReq(reqs.rev);
    reqs.rev = apiRequest(state.serverUrl, "/api/v1/rev", { timeoutMs: 3500, etag: force ? "" : (state.etagMap.rev || "") }, function (err, res, meta) {
      reqs.rev = null;
      if (err) {
        if (err.status === 404) { state.revSupported = false; fetchCamerasIncremental(); fetchServerLayoutPrefs(true); return; }
        recordNetworkHealth(false); return;
      }
      recordNetworkHealth(true);
      if (!res || res.__notModified) {
        if (state.retryTimeline || state.revState.segmentsRev === undefined) revalidateTimelineInBg(state.retryTimeline);
        return;
      }
      state.etagMap.rev = meta.etag;
      syncServerClock(res);
      function changed(key) {
        var prev = state.revState[key];
        if (typeof res[key] !== "number") return false;
        state.revState[key] = res[key];
        return prev !== undefined && prev !== res[key];
      }
      var restarted = changed("startedAtMs");
      if (restarted) {
        abortReq(reqs.timeline); reqs.timeline = null;
        state.timelineDayCache = {}; state.timelineDayOrder = [];
      }
      if (changed("camerasRev") || restarted) fetchCamerasIncremental();
      if (changed("layoutRev") || restarted) fetchServerLayoutPrefs(true);
      if (changed("daysRev") || restarted) {
        if (state.calendarPopoverOpen || !state.barHidden) fetchRecordedDays();
        else state.daysDirty = true;
      }
      var segmentsChanged = changed("segmentsRev");
      if (changed("eventsRev") || restarted || state.retryTimeline || (segmentsChanged && state.selectedDateIso === todayIso())) revalidateTimelineInBg(true);
      else if (res.segmentsRev === undefined) revalidateTimelineInBg(false);
    });
  }

  /* Day Selection, Timeline Bounds & Toast */
  function adjacentDay(dir) {
    var days = state.recordedDays, i = dir < 0 ? days.length - 1 : 0;
    for (; i >= 0 && i < days.length; i += dir < 0 ? -1 : 1) {
      if (dir < 0 ? days[i] < state.selectedDateIso : days[i] > state.selectedDateIso) return days[i];
    }
    return "";
  }
  function getDisplayPlaybackTime() { return state.frameStepping ? (formatSecToTime12Sec(state.playheadSec) + " • f" + pad2(state.frameIndex)) : formatSecToTime12Sec(state.playheadSec); }
  function getDisplayDateAndTime() { var t = getDisplayPlaybackTime(); return state.selectedDateIso === todayIso() ? t : formatIsoShort(state.selectedDateIso) + " • " + t; }
  function centerWindowStart(anchorSec, span) {
    if (span >= 86400) return 0;
    var snap = span <= 60 ? 10 : span <= 300 ? 30 : span <= 900 ? 60 : span <= 3600 ? 300 : 1800;
    return clampNum(Math.round((clampNum(Math.floor(anchorSec || 0), 0, 86399) - Math.floor(span / 2)) / snap) * snap, 0, 86400 - span);
  }
  function getVisibleWindowBounds() {
    var w = state.timelineWindowSec;
    var s = clampNum(state.timelineWinStartSec || 0, 0, 86400 - w);
    return { startSec: s, endSec: s + w, durSec: w };
  }
  function canPanTimelineNext() {
    var t = todayIso();
    if (state.selectedDateIso < t) return true;
    return state.timelineWindowSec < 86400 && getVisibleWindowBounds().endSec < Math.min(86400, nowSecOfDay());
  }
  function formatSpanLabel(sec) {
    var s = Math.max(1, Math.round(sec || 0)); if (s < 60) return s + "s";
    var m = Math.floor(s / 60), r = s % 60; if (m < 60) return r ? (m + "m " + r + "s") : (m + "m");
    var h = Math.floor(m / 60), rm = m % 60; return rm ? (h + "h " + rm + "m") : (h + "h");
  }
  function syncManualPanAfterUserPan() {
    var t = todayIso(), w = getVisibleWindowBounds();
    if (state.mode === "live") {
      var now = nowSecOfDay();
      state.timelineManualPan = state.selectedDateIso !== t || now < w.startSec || now >= w.endSec;
    } else {
      var curS = state.playheadSec + state.frameIndex / 30;
      state.timelineManualPan = !((!state.playbackDateIso || state.selectedDateIso === state.playbackDateIso) && curS >= w.startSec && curS < w.endSec);
    }
  }
  function rolloverPlaybackDay(nextIso, nextPlayhead, nextWinStart) {
    if (rafState.drag) finishTimelineDrag();
    if (state.timelineManualPan) {
      state.playbackDateIso = nextIso;
      state.playheadSec = clampNum(nextPlayhead, 0, 86399); state.frameIndex = 0;
      syncManualPanAfterUserPan();
      return "day-changed";
    }
    state.selectedDateIso = state.playbackDateIso = nextIso;
    state.playheadSec = clampNum(nextPlayhead, 0, 86399); state.frameIndex = 0; state.timelineWinStartSec = nextWinStart;
    applyTimelineFromCache(nextIso);
    if (!state.barHidden) renderCinemaBar();
    revalidateTimelineInBg(false);
    return "day-changed";
  }
  function maybeAutoAdvancePlaybackWindow(rawSec) {
    if (state.mode !== "playback") return "";
    var tIso = todayIso(), pbIso = state.playbackDateIso || state.selectedDateIso, sec = typeof rawSec === "number" ? rawSec : (state.playheadSec + state.frameIndex / 30);
    if (sec >= 86400) return pbIso < tIso ? rolloverPlaybackDay(shiftIsoDate(pbIso, 1), sec - 86400, 0) : ((state.playheadSec = 86399), "");
    if (sec < 0) return rolloverPlaybackDay(shiftIsoDate(pbIso, -1), 86400 + sec, state.timelineWindowSec >= 86400 ? 0 : Math.max(0, 86400 - state.timelineWindowSec));
    if (state.timelineManualPan || rafState.drag || state.timelineWindowSec >= 86400) return "";
    var w = getVisibleWindowBounds();
    if ((sec >= w.endSec && w.endSec < 86400) || (sec < w.startSec && w.startSec > 0)) {
      var cs = centerWindowStart(sec, state.timelineWindowSec);
      if (cs !== w.startSec) { state.timelineWinStartSec = cs; if (!state.barHidden) patchTimelineTrackOnly(); return "window-changed"; }
    }
    return "";
  }
  function panTimelineWindow(dir) {
    hideEventHoverCard(true);
    if (dir > 0 && !canPanTimelineNext()) return;
    var span = state.timelineWindowSec, tIso = todayIso(), dayChg = false, w = getVisibleWindowBounds();
    if (span >= 86400) {
      var nd = shiftIsoDate(state.selectedDateIso, dir < 0 ? -1 : 1); if (nd > tIso) return;
      state.selectedDateIso = nd; state.timelineWinStartSec = 0; dayChg = true;
    } else if (dir < 0) {
      if (w.startSec > 0) state.timelineWinStartSec = Math.max(0, w.startSec - span);
      else { state.selectedDateIso = shiftIsoDate(state.selectedDateIso, -1); state.timelineWinStartSec = Math.max(0, 86400 - span); dayChg = true; }
    } else if (w.endSec < 86400) {
      state.timelineWinStartSec = Math.min(86400 - span, w.startSec + span);
    } else if (state.selectedDateIso < tIso) {
      state.selectedDateIso = shiftIsoDate(state.selectedDateIso, 1); state.timelineWinStartSec = 0; dayChg = true;
    }
    syncManualPanAfterUserPan();
    if (dayChg) applyTimelineFromCache(state.selectedDateIso);
    if (!state.barHidden) { if (dayChg) renderCinemaBar(); else patchTimelineTrackOnly(); }
    if (dayChg) revalidateTimelineInBg(false);
    ensureFocus();
  }
  function enterLiveToday(toastMsg) {
    cancelSeekBarrier();
    if (state.eventFocus) exitEventFocus(true);
    state.selectedDateIso = todayIso(); state.mode = "live"; state.playbackDateIso = ""; state.playing = true; state.playheadSec = 86400;
    state.timelineWinStartSec = centerWindowStart(nowSecOfDay(), state.timelineWindowSec);
    state.timelineManualPan = false; state.frameIndex = 0; state.frameStepping = false; state.calendarPopoverOpen = false;
    applyTimelineFromCache(state.selectedDateIso);
    syncChromeClasses(); reconcileVideoStage(false); renderCalendarPopover();
    if (!state.barHidden) renderCinemaBar();
    ensureFocus(); revalidateTimelineInBg(false);
    if (toastMsg) showToast(toastMsg, "");
  }
  function selectRecordedDay(isoDate) {
    hideEventHoverCard(true); yieldGridForAction();
    if (isoDate === todayIso()) { enterLiveToday("Today • Live"); return; }
    state.selectedDateIso = state.playbackDateIso = isoDate;
    state.calendarPopoverOpen = false; state.mode = "playback"; state.playing = true;
    state.frameIndex = 0; state.frameStepping = false; state.timelineManualPan = false;
    var had = applyTimelineFromCache(isoDate);
    function pickHead() {
      state.playheadSec = state.timelineEvents.length ? state.timelineEvents[state.timelineEvents.length - 1].startSec
        : (state.timelineSegments.length ? state.lastSegmentStart : 43200);
      state.timelineWinStartSec = centerWindowStart(state.playheadSec, state.timelineWindowSec);
    }
    pickHead(); syncChromeClasses();
    var rebuilt = reconcileVideoStage(false);
    if (!state.barHidden) renderCinemaBar();
    renderCalendarPopover(); ensureFocus();
    if (!rebuilt) syncPlaybackSeek();
    showToast(formatIsoShort(isoDate) + " • " + getDisplayPlaybackTime(), "amber");
    if (had) revalidateTimelineInBg(false);
    else {
      var epoch = state.seekEpoch;
      loadTimelineForSelectedDay(function () {
        if (epoch === state.seekEpoch && state.playbackDateIso === isoDate && !state.timelineManualPan && !rafState.drag) { pickHead(); syncPlaybackSeek(); }
      }, false);
    }
  }
  function showToast(msg, dot) {
    els.hudToast.innerHTML = '<span class="pulse-dot ' + safeDot(dot || "cyan") + '"></span><span>' + esc(msg) + "</span>";
    removeClass(els.hudToast, "hidden");
    clearTimeout(state.toastTimer);
    state.toastTimer = setTimeout(function () { addClass(els.hudToast, "hidden"); }, 2400);
  }

  /* Direct Single-Cam Cursor Wheel Zoom + Drag Pan (Native Fluid Video + Corner Mini-Map) */
  function isNativeWebOSTv() { return Boolean(window.SauronWebOS && window.SauronWebOS.isWebOS && window.SauronWebOS.isWebOS()); }
  function maxZoomScale() { return isNativeWebOSTv() ? 2.0 : 8; }
  function getZoom(id) { return state.cameraZooms[id] || { scale: 1, cx: 50, cy: 50 }; }
  function setZoom(id, sc, cx, cy) {
    var s = clampNum(sc, 1, maxZoomScale());
    if (s <= 1.05) { delete state.cameraZooms[id]; return { scale: 1, cx: 50, cy: 50 }; }
    var h = 50 / s;
    return (state.cameraZooms[id] = { scale: s, cx: clampNum(cx, h, 100 - h), cy: clampNum(cy, h, 100 - h) });
  }
  function getZoomCamId() { return state.selectedCamIds[0] || (state.cameras[0] && state.cameras[0].id) || ""; }
  function resetCamZoom(cid, quiet) {
    state.videoPanning = null;
    if (cid) { delete state.cameraZooms[cid]; applyZoomInPlace(cid, false); }
    if (!quiet) showToast("Reset to 1×", "cyan");
  }
  function applyZoomInPlace(camId, instant) {
    var t = tileMap[camId]; if (!t) return;
    var z = getZoom(camId), zoomed = isSingleCam() && z.scale > 1.05;
    setClass(t.cell, "is-zoomed", zoomed);
    setClass(t.zoomStage, "instant-pan", Boolean(instant));
    setTransform(t.zoomStage, "scale(" + z.scale.toFixed(3) + ") translate3d(" + (50 - z.cx).toFixed(3) + "%, " + (50 - z.cy).toFixed(3) + "%, 0)");
    if (!zoomed) {
      if (t.minimapEl) { removeEl(t.minimapEl); t.minimapEl = t.mmCrop = t.mmLbl = null; }
      return;
    }
    var w = 100 / z.scale, h = w;
    if (!t.minimapEl) {
      var cam = getCam(camId); if (!cam) return;
      var snapUrl = (state.frameBank && state.frameBank.getUrl(cam.id)) || (state.serverUrl + "/api/stream/snapshot?src=" + encodeURIComponent(cam.subStream || cam.mainStream) + "&w=320");
      var holder = document.createElement("div");
      holder.innerHTML = '<div class="minimap-card"><div class="minimap-view" data-mm-drag="' + esc(cam.id) + '" title="Drag to pan"><img src="' + esc(snapUrl) + '" alt="Zoom overview" /><div class="minimap-crop"></div></div><div class="minimap-bar"><span class="mm-lbl"></span><button type="button" class="minimap-reset" data-action="reset-zoom" data-cam-id="' + esc(cam.id) + '">Reset</button></div></div>';
      t.minimapEl = holder.firstChild;
      if (t.minimapEl) { t.cell.appendChild(t.minimapEl); t.mmCrop = t.minimapEl.querySelector(".minimap-crop"); t.mmLbl = t.minimapEl.querySelector(".mm-lbl"); }
    }
    if (t.mmCrop) { t.mmCrop.style.left = (z.cx - w / 2).toFixed(2) + "%"; t.mmCrop.style.top = (z.cy - h / 2).toFixed(2) + "%"; t.mmCrop.style.width = w.toFixed(2) + "%"; t.mmCrop.style.height = h.toFixed(2) + "%"; }
    if (t.mmLbl) t.mmLbl.textContent = z.scale.toFixed(1) + "×";
  }

  /* Render 1: Persistent Keyed Video Stage + Tile Pool (Sub-20ms 1x1 <-> 4x4!) */
  var soloTransition = null;
  function clearSoloTransition() {
    if (!soloTransition) return;
    clearTimeout(soloTransition.timer);
    removeEl(soloTransition);
    soloTransition = null;
  }
  function revealSolo() {
    if (!soloTransition || Date.now() - soloTransition.started < 120) return clearSoloTransition();
    clearTimeout(soloTransition.timer);
    addClass(soloTransition, "is-leaving");
    soloTransition.timer = setTimeout(clearSoloTransition, 160);
  }
  function showSoloTransition(cam) {
    // A passive copy of the wall keeps thumbnails at tile size. Never copy
    // focus targets, video elements or network URLs into the transition.
    var stage = els.videoStage, cells = stage.children, target = tileMap[cam.id];
    var wall = cells.length > 1 && target && target.mounted;
    var layer = document.createElement("div");
    layer.className = (wall ? stage.className : "video-stage grid-1") + " solo-transition";
    layer.setAttribute("aria-hidden", "true");
    for (var i = 0; i < (wall ? cells.length : 1); i++) {
      var t = wall && tileMap[getAttr(cells[i], "data-cam-id")], cell = document.createElement("div");
      cell.className = "cam-cell";
      if (t) {
        if (hasClass(t.cell, "fit-stretch")) addClass(cell, "fit-stretch");
        if (hasClass(t.cell, "fit-crop")) addClass(cell, "fit-crop");
        if (hasClass(t.img, "is-loaded") && t.img.src.indexOf("blob:") === 0) {
          // Playback URLs expire with the grid. Keep the decoded element.
          if (t.lastMode === "playback") {
            var fresh = document.createElement("img"); fresh.className = "cam-img"; fresh.alt = "";
            cell.appendChild(t.img.parentNode.replaceChild(fresh, t.img)); t.img = fresh;
          } else cell.appendChild(t.img.cloneNode(false));
        }
        cell.appendChild(t.nameEl.parentNode.cloneNode(true));
      }
      if (!wall || t === target) {
        addClass(cell, "eye-target");
        var eye = document.createElement("div");
        eye.className = "cam-loading-placeholder";
        eye.innerHTML = '<img class="cam-lens-emblem" alt="" />' +
          (wall ? "" : '<span class="cam-lens-caption">' + esc(cam.name) + '</span>');
        eye.firstChild.onerror = function () {
          this.onerror = null;
          this.src = "./assets/titanium-lens.png";
        };
        eye.firstChild.src = "./assets/titanium-pulse.webp";
        cell.appendChild(eye);
      }
      layer.appendChild(cell);
    }
    stage.parentNode.insertBefore(layer, stage.nextSibling);
    soloTransition = layer;
    layer.started = Date.now();
    layer.timer = setTimeout(clearSoloTransition, 8000);
  }
  function destroyAllPlayers(deferVideo) {
    endSoloVisit();
    clearSoloTransition();
    if (state.gridScheduler) { try { state.gridScheduler.destroy(); } catch (_) {} state.gridScheduler = null; }
    if (state.player) { try { state.player.destroy(Boolean(deferVideo)); } catch (_) {} state.player = null; }
    state.playerKey = "";
  }
  function clearTileMap() {
    Object.keys(tileMap).forEach(function (k) { var t = tileMap[k]; if (t) { if (t.ringRaf1) cancelAnimationFrame(t.ringRaf1); if (t.ringRaf2) cancelAnimationFrame(t.ringRaf2); } });
    tileMap = {}; els.videoStage.innerHTML = "";
  }
  function yieldGridForAction() { if (state.gridScheduler && state.gridScheduler.yieldFor) state.gridScheduler.yieldFor(220); }
  function syncGridSchedulerPause() {
    if (!state.gridScheduler) return;
    state.gridScheduler.setPaused(Boolean(state.pageHidden || hasOverlayOpen()));
  }
  function renderAiOutlinesHtml(dets) {
    if (!state.showAiOutlines || !dets || !dets.length) return "";
    var out = "";
    for (var i = 0; i < dets.length; i++) {
      var d = dets[i], dx = clampNum(d.x, 0, 100), dy = clampNum(d.y, 0, 100), dw = clampNum(d.w, 0, 100), dh = clampNum(d.h, 0, 100), ov = false;
      for (var j = 0; j < i; j++) if (Math.abs(clampNum(dets[j].y, 0, 100) - dy) < 6 && Math.abs(clampNum(dets[j].x, 0, 100) - dx) < 16) { ov = true; break; }
      var cat = safeCat(d.category);
      out += '<div class="ai-box cat-' + cat + '" style="left:' + dx.toFixed(2) + "%;top:" + dy.toFixed(2) + "%;width:" + dw.toFixed(2) + "%;height:" + dh.toFixed(2) + '%"><span class="ai-tag' + (ov ? " stagger" : "") + '">' + esc(d.label ? String(d.label).split(" ")[0] : cat) + "</span></div>";
    }
    return out;
  }
  function flashRefreshRing(camId) {
    var t = tileMap[camId]; if (!t || !t.ring) return;
    if (t.ringRaf1) { cancelAnimationFrame(t.ringRaf1); t.ringRaf1 = 0; }
    if (t.ringRaf2) { cancelAnimationFrame(t.ringRaf2); t.ringRaf2 = 0; }
    t.ring.style.webkitTransition = t.ring.style.transition = "none"; t.ring.style.opacity = "0.78";
    t.ringRaf1 = requestAnimationFrame(function () {
      t.ringRaf1 = 0;
      t.ringRaf2 = requestAnimationFrame(function () { t.ringRaf2 = 0; if (t.ring) { t.ring.style.webkitTransition = t.ring.style.transition = "opacity 480ms ease-out"; t.ring.style.opacity = "0"; } });
    });
  }
  function createTileEntry(cam) {
    var cell = document.createElement("div");
    cell.setAttribute("role", "button"); cell.setAttribute("tabindex", "0");
    cell.setAttribute("data-tv-focusable", ""); cell.setAttribute("data-action", "tap-camera");
    cell.setAttribute("data-cam-id", cam.id); cell.setAttribute("data-zoom-surface", cam.id);
    cell.className = "cam-cell" + (cam.gridFit === "crop" ? " fit-crop" : (cam.gridFit === "fit" ? "" : " fit-stretch")) + (!cam.online ? " is-offline" : "");
    cell.innerHTML =
      '<div class="cam-loading-placeholder" aria-hidden="true"><img class="cam-lens-emblem" src="./assets/titanium-lens.png" alt="" /><span class="cam-lens-caption" style="' + (cam.online ? "display:none" : "") + '">Offline</span></div>' +
      '<div class="cam-zoom-viewport"><div class="cam-zoom-stage"><img class="cam-img" alt="" /><div class="ai-layer"></div></div></div>' +
      '<div class="cam-scrim-bottom"></div><div class="cam-no-rec-badge"><img class="cam-lens-emblem" src="./assets/titanium-lens.png" alt="" /><span class="cam-lens-caption">No recording</span></div>' +
      '<div class="cam-refresh-ring"></div><div class="cam-name-pill"><span class="pulse-dot ' + getCamDot(cam) + '"></span><span class="cam-color-swatch" style="background:' + getCamColor(cam.id) + '"></span><span class="cam-lbl">' + esc(cam.name) + "</span></div>";
    return (tileMap[cam.id] = {
      cell: cell, viewport: cell.querySelector(".cam-zoom-viewport"), zoomStage: cell.querySelector(".cam-zoom-stage"),
      img: cell.querySelector(".cam-img"), video: null, aiLayer: cell.querySelector(".ai-layer"),
      ring: cell.querySelector(".cam-refresh-ring"), dot: cell.querySelector(".pulse-dot"),
      nameEl: cell.querySelector(".cam-lbl"), offCap: cell.querySelector(".cam-loading-placeholder .cam-lens-caption"),
      minimapEl: null, mmCrop: null, mmLbl: null, ringRaf1: 0, ringRaf2: 0, aiSynced: false, lastMode: "", mounted: false
    });
  }

  function reconcileVideoStage(forceRebuild) {
    syncSoloNav();
    if (!state.serverConnected) return false;
    if (!state.cameras.length) {
      destroyAllPlayers(false); clearTileMap(); els.videoStage.className = "video-stage grid-1";
      els.videoStage.innerHTML = '<div class="empty-stage-wrap"><div class="empty-stage-card"><img src="./assets/sauron-eye-logo.png" alt="Sauron" style="width:110px;height:110px;object-fit:contain" /><h2>No Cameras Added Yet</h2><p>Connected to <strong>' + esc(state.serverName) + '</strong>. Open the Sauron web app on your computer or phone to scan your network and add cameras:</p><div class="empty-stage-url">' + esc(state.serverUrl) + '</div><div class="empty-stage-actions"><button type="button" class="tv-btn primary" data-tv-focusable data-action="refresh-cameras">↻ Refresh Cameras</button><button type="button" class="tv-btn" data-tv-focusable data-action="open-server-splash">Switch Server</button></div></div></div>';
      return true;
    }
    if (els.videoStage.querySelector(".empty-stage-wrap")) els.videoStage.innerHTML = "";
    var cams = getVisibleCameras(), isPb = state.mode === "playback", isSingle = cams.length === 1;
    var camIds = [], keep = {}, i;
    for (i = 0; i < cams.length; i++) { camIds.push(cams[i].id); keep[cams[i].id] = 1; }
    var nextPKey = isSingle ? ("1|" + camIds[0] + "|" + state.mode + "|" + (isPb ? "pb" : state.tvStreamMode)) : ("g|" + camIds.slice().sort().join(",") + "|" + state.mode);
    var needPlayerRebuild = Boolean(window.SauronTvStream) && (forceRebuild || state.playerKey !== nextPKey);
    if (needPlayerRebuild) {
      var switching = isSingle && (state.gridScheduler || (state.player && getAttr(els.videoStage.firstChild, "data-cam-id") !== camIds[0]));
      // Mute belongs to the current visit, across seeks and player reconnects.
      if (isSingle && (switching || !state.player)) state.audioMuted = !state.startSoloWithSound;
      destroyAllPlayers(!isSingle);
      if (switching) showSoloTransition(cams[0]);
    }
    var muted = state.audioMuted || (isSingle && !canListen(cams[0]));

    var nextCls = "video-stage " + getGridClass(cams.length);
    if (els.videoStage.className !== nextCls) els.videoStage.className = nextCls;

    Object.keys(tileMap).forEach(function (oid) {
      if (!keep[oid]) {
        var o = tileMap[oid];
        if (o) {
          if (o.ringRaf1) { cancelAnimationFrame(o.ringRaf1); o.ringRaf1 = 0; }
          if (o.ringRaf2) { cancelAnimationFrame(o.ringRaf2); o.ringRaf2 = 0; }
          if (o.video) { removeEl(o.video); o.video = null; }
          if (o.mounted) { removeEl(o.cell); o.mounted = false; }
        }
        if (!state.camById[oid]) delete tileMap[oid];
      }
    });

    var aiChg = state.lastRenderedAiOutlines !== state.showAiOutlines;
    var existingSingle = (!isSingle && els.videoStage.children.length === 1) ? els.videoStage.children[0] : null;
    var useFrag = !isSingle && els.videoStage.children.length <= 1 && typeof document.createDocumentFragment === "function";
    var fragBefore = useFrag ? document.createDocumentFragment() : null, fragAfter = useFrag ? document.createDocumentFragment() : null, passedExisting = !existingSingle;

    for (i = 0; i < cams.length; i++) {
      var cam = cams[i], t = tileMap[cam.id] || createTileEntry(cam);
      syncTileChrome(t, cam);
      if (t.ring) t.ring.style.display = isSingle ? "none" : "";

      if (isSingle) {
        if (needPlayerRebuild) {
          setClass(t.img, "is-loaded", false);
          setClass(t.cell, "is-no-recording", false);
        }
        if (!t.video) {
          t.video = document.createElement("video"); t.video.className = "cam-video"; t.video.setAttribute("autoplay", "");
          if (muted) { t.video.muted = true; t.video.setAttribute("muted", ""); }
          t.zoomStage.insertBefore(t.video, t.aiLayer);
        }
        applyZoomInPlace(cam.id, false);
      } else {
        if (t.video) { removeEl(t.video); t.video = null; }
        setTransform(t.zoomStage, "none");
        setClass(t.cell, "is-zoomed", false);
        if (t.minimapEl) { removeEl(t.minimapEl); t.minimapEl = t.mmCrop = t.mmLbl = null; }
        setClass(t.img, "is-behind-video", false);
        if (!isPb) setClass(t.cell, "is-no-recording", false);
      }
      if (!isPb && !isSingle) {
        var wu = state.frameBank ? state.frameBank.getUrl(cam.id) : "";
        if (wu) { if (t.img.src !== wu) t.img.src = wu; setClass(t.img, "is-loaded", true); }
        else if (t.lastMode === "playback") { setClass(t.img, "is-loaded", false); try { t.img.removeAttribute("src"); } catch (_) {} }
      }
      t.lastMode = state.mode;
      if (aiChg || !t.aiSynced) { t.aiSynced = true; t.aiLayer.innerHTML = renderAiOutlinesHtml(cam.detections); }

      if (useFrag) {
        if (existingSingle && t.cell === existingSingle) passedExisting = true;
        else (passedExisting ? fragAfter : fragBefore).appendChild(t.cell);
        t.mounted = true;
      } else {
        var refNode = els.videoStage.children[i] || null;
        if (refNode !== t.cell) els.videoStage.insertBefore(t.cell, refNode);
        t.mounted = true;
      }
    }
    if (useFrag) {
      if (existingSingle && fragBefore.childNodes.length) els.videoStage.insertBefore(fragBefore, existingSingle);
      if (fragAfter.childNodes.length) els.videoStage.appendChild(fragAfter);
    }
    state.lastRenderedAiOutlines = state.showAiOutlines;
    if (!window.SauronTvStream) return false;

    if (!needPlayerRebuild) {
      if (!isSingle && state.gridScheduler && state.gridScheduler.reorderTiles) state.gridScheduler.reorderTiles(camIds);
      syncGridSchedulerPause();
      return false;
    }

    state.playerKey = nextPKey;
    if (isSingle) {
      var sc = cams[0], st = tileMap[sc.id]; if (!st || !st.video) return true;
      var video = st.video;
      var onAutoplayMuted = function () {
        if (st.video !== video || state.playerKey !== nextPKey || state.audioMuted) return;
        state.audioMuted = true;
        updateAudioButtonUi();
      };
      if (isPb) {
        state.player = window.SauronTvStream.createPlaybackPlayer({
          videoEl: st.video, posterEl: st.img, serverUrl: state.serverUrl, camId: sc.id, tier: "main", muted: muted,
          onAutoplayMuted: onAutoplayMuted,
          skipInitialPoster: Boolean(soloTransition),
          onSeekReady: function (id, ok) {
            if (st.video !== video) return;
            if (ok) revealSolo(); else clearSoloTransition();
            markSeekTileReady(id);
          },
          onError: function (msg) {
            if (st.video !== video) return;
            clearSoloTransition();
            if (msg) showToast(msg, "amber");
          },
          onTimeUpdate: function (sec) {
            if (state.mode !== "playback" || !state.playing || state.frameStepping || state.seekPending) return;
            if (sec >= 86400 && (state.playbackDateIso || state.selectedDateIso) < todayIso() && maybeAutoAdvancePlaybackWindow(sec) === "day-changed") { syncPlaybackSeek(); return; }
            state.playheadSec = clampNum(sec, 0, 86399); maybeAutoAdvancePlaybackWindow(state.playheadSec); schedulePlayheadUpdate();
          },
          onEnded: function (nextSec) {
            if (state.mode !== "playback" || !state.playing || state.seekPending) return;
            if (nextSec >= 86400 && (state.playbackDateIso || state.selectedDateIso) < todayIso()) { if (maybeAutoAdvancePlaybackWindow(nextSec) === "day-changed") syncPlaybackSeek(); return; }
            if (nextSec < 86399) { state.playheadSec = nextSec; maybeAutoAdvancePlaybackWindow(state.playheadSec); syncPlaybackSeek(); }
          }
        });
        syncPlaybackSeek();
      } else {
        var visit = startSoloVisit(sc);
        state.player = window.SauronTvStream.createLivePlayer({
          videoEl: video, serverUrl: state.serverUrl, streamSrc: sc.mainStream,
          mode: state.tvStreamMode, muted: muted, onAutoplayMuted: onAutoplayMuted,
          onStatus: function (s) {
            if (st.video !== video || visit !== soloVisit) return;
            visit.live = s === "live";
            if (visit.live) {
              revealSolo(); recordNetworkHealth(true);
              if (!visit.intro) {
                addClass(els.tvScreen, "solo-intro");
                visit.intro = setTimeout(function () {
                  removeClass(els.tvScreen, "solo-intro");
                  addClass(els.tvScreen, "solo-fade");
                  visit.intro = setTimeout(function () { removeClass(els.tvScreen, "solo-fade"); }, 1500);
                }, 1500);
              }
            }
            else if (s === "reconnecting") clearSoloTransition();
            syncSoloNav();
          }
        });
      }
      if (state.pageHidden) state.player.setPaused(true);
    } else {
      var tiles = cams.map(function (gc) { var gt = tileMap[gc.id]; return { camId: gc.id, streamSrc: gc.subStream || gc.mainStream, posterEl: gt.img, cellEl: gt.cell }; });
      if (isPb) beginSeekBarrier();
      var waitingFor = tiles.length, firstLiveTile = true;
      if (!isPb && state.frameBank) {
        for (var k = 0; k < tiles.length; k++) if (state.frameBank.getUrl(tiles[k].camId)) waitingFor--;
      }
      state.gridScheduler = window.SauronTvStream.createGridFrameScheduler({
        serverUrl: state.serverUrl, tiles: tiles, mode: isPb ? "playback" : "live", tier: "sub", maxInFlight: 2, frameBank: state.frameBank,
        onFrameRefresh: function (e, first) {
          if (!e) return;
          if (!isPb && first) {
            perf.gridReady(firstLiveTile, --waitingFor === 0);
            firstLiveTile = false;
          }
          flashRefreshRing(e.camId);
        },
        onFrameSettled: function (e) { if (e) markSeekTileReady(e.camId); },
        onNetworkHealth: recordNetworkHealth,
        getPlaybackParams: function () { return { dateIso: state.playbackDateIso || state.selectedDateIso, sec: state.playheadSec, playing: state.playing }; }
      });
      syncGridSchedulerPause();
    }
    return true;
  }

  /* Audio, Seek Barrier & Event Focus */
  // webOS can play through the TV even when it exposes no device inventory.
  var hasAudioOutput = true;
  function canListen(cam) {
    return state.mode !== "live" || (hasAudioOutput && cam && cam.audioEnabled);
  }
  function watchAudioOutput() {
    var media = navigator.mediaDevices, revision = 0;
    if (!media || !media.enumerateDevices || typeof HTMLMediaElement.prototype.setSinkId !== "function") return;
    function refresh() {
      var request = ++revision;
      function apply(devices) {
        if (request !== revision) return;
        // Empty and privacy-redacted lists cannot establish that the speaker is absent.
        var available = !!findIn(devices, function (d) { return d.kind === "audiooutput"; }) ||
          !findIn(devices, function (d) { return d.kind === "audioinput" && d.deviceId && d.label; });
        if (available === hasAudioOutput) return;
        hasAudioOutput = available;
        if (state.mode !== "live" || !isSingleCam()) return;
        if (state.player) state.player.setMuted(state.audioMuted || !canListen(getCam(state.selectedCamIds[0])));
        syncSoloNav();
        if (state.barHidden) state.barDirty = true;
        else renderCinemaBar();
      }
      try { media.enumerateDevices().then(apply, function () { apply(null); }); }
      catch (_) { apply(null); }
    }
    if (media.addEventListener) media.addEventListener("devicechange", refresh);
    refresh();
  }
  function audioSvg(m) {
    return svgTag("18 18", m
      ? '<path d="M3.5 6.8H6.5L10.2 3.8V14.2L6.5 11.2H3.5V6.8Z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/><path d="M12.6 6.8L15.8 11.2M15.8 6.8L12.6 11.2" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>'
      : '<path d="M3.2 6.8H6.2L9.8 3.8V14.2L6.2 11.2H3.2V6.8Z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/><path d="M12.2 6.6C13.1 7.4 13.6 8.2 13.6 9C13.6 9.8 13.1 10.6 12.2 11.4M14.2 4.8C15.5 6 16.2 7.4 16.2 9C16.2 10.6 15.5 12 14.2 13.2" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/>');
  }
  function updateAudioButtonUi() {
    var muted = state.audioMuted, svg = audioSvg(muted), label = muted ? "Unmute audio" : "Mute audio";
    [byId("cbAudioBtn"), byId("soloSpeaker")].forEach(function (btn) {
      if (!btn) return;
      btn.innerHTML = svg;
      btn.setAttribute("aria-pressed", String(muted));
      btn.setAttribute("aria-label", label);
      btn.title = label + " (M)";
      setClass(btn, "active", !muted);
    });
  }
  function updateSeekBarrierUi() {
    setClass(byId("cbPlayhead"), "is-seeking", Boolean(state.seekPending));
    var tag = byId("cbSeekingTag"); if (tag) tag.style.display = state.seekPending ? "" : "none";
  }
  function clearSeekBarrier() {
    clearTimeout(state.seekBarrierTimer);
    state.seekPending = false; state.seekPendingCams = {}; updateSeekBarrierUi();
  }
  function cancelSeekBarrier() { state.seekEpoch++; clearSeekBarrier(); }
  function releaseSeekBarrier() {
    if (!state.seekPending) return;
    clearSeekBarrier();
    // The player tracks visibility separately so a hidden seek can finish while paused.
    if (state.player && state.mode === "playback") state.player.setPlaying(state.playing && !state.frameStepping);
  }
  function markSeekTileReady(camId) {
    if (!state.seekPending) return;
    delete state.seekPendingCams[camId];
    if (!Object.keys(state.seekPendingCams).length) releaseSeekBarrier();
  }
  function beginSeekBarrier() {
    clearTimeout(state.seekBarrierTimer);
    state.seekEpoch++; state.seekPendingCams = Object.create(null);
    for (var i = 0; i < state.selectedCamIds.length; i++) state.seekPendingCams[state.selectedCamIds[i]] = 1;
    state.seekPending = true; updateSeekBarrierUi();
    state.seekBarrierTimer = setTimeout(releaseSeekBarrier, 4500);
  }
  function syncPlaybackSeek() {
    if (state.mode !== "playback") return;
    beginSeekBarrier();
    if (state.gridScheduler) state.gridScheduler.seekNow();
    if (state.player) state.player.loadAt(state.playbackDateIso || state.selectedDateIso, state.playheadSec, state.speed, state.playing, true);
  }
  function enterEventFocus(indices) {
    var prim = state.renderedDayEvents[indices[0]], ids = [];
    if (!prim) return;
    for (var i = 0; i < indices.length; i++) {
      var id = state.renderedDayEvents[indices[i]].cameraId;
      if (id && ids.indexOf(id) < 0 && getCam(id)) ids.push(id);
    }
    if (ids.length && (state.eventFocus || !isSingleCam() || ids[0] !== state.selectedCamIds[0])) {
      var prevCams = state.eventFocus && state.eventFocus.prevSelectedCams ? state.eventFocus.prevSelectedCams.slice() : state.selectedCamIds.slice();
      if (!state.eventFocus) rememberGrid();
      state.eventFocus = { focusCamIds: ids, prevSelectedCams: prevCams, label: LAYOUT_NAMES[state.preferredGrid] };
      state.layoutPreset = layoutForCount(ids.length);
      state.selectedCamIds = ids.slice(); state.cameraZooms = {}; state.videoPanning = null;
    }
    hideEventHoverCard(true); state.mode = "playback"; state.playbackDateIso = state.selectedDateIso;
    state.timelineManualPan = false; state.frameIndex = 0; state.frameStepping = false; state.playheadSec = prim.startSec; state.playing = true;
    if (!reconcileVideoStage(false)) syncPlaybackSeek();
    renderCinemaBar(); flashScrubBubble(prim.cameraName + " • " + prim.timeStr);
  }
  function exitEventFocus(skip) {
    if (!state.eventFocus) return false;
    selectPreferredGrid();
    applyTimelineFromCache(state.selectedDateIso);
    if (!skip) { if (!reconcileVideoStage(false) && state.mode === "playback") syncPlaybackSeek(); renderCinemaBar(); }
    return true;
  }

  /* Render 2: Cinema Bar, Coalesced Event Blocks & GPU Playhead */
  function refreshTrackRect() { var trk = byId("cbTrack"); rafState.trackRect = trk ? trk.getBoundingClientRect() : null; return rafState.trackRect; }
  // The day is sorted once. Assign lanes once per zoom level, then slide the
  // window over those same blocks without allocating a DOM node per event.
  function buildEventBlocks(events, span) {
    var gap = Math.max(2, span * 0.0018), minSpan = Math.max(1, span * 0.0022);
    var last = Object.create(null), blocks = [], lanes = [], first = 0, end = -1, i;
    for (i = 0; i < events.length; i++) {
      var ev = events[i], b = last[ev.cameraId], stop = ev.startSec + Math.max(1, ev.durationSec);
      if (b && ev.startSec <= b.end + gap) { b.end = Math.max(b.end, stop); b.indices.push(i); }
      else {
        last[ev.cameraId] = { start: ev.startSec, end: stop, indices: [i], color: getCamColor(ev.cameraId), cam: ev.cameraId };
        blocks.push(last[ev.cameraId]);
      }
    }
    for (i = 0; i <= blocks.length; i++) {
      var block = blocks[i];
      if (!block || block.start >= end) {
        var count = Math.min(4, lanes.length);
        for (var j = first; j < i; j++) {
          var it = blocks[j], band = it.lane % count;
          it.y = count === 1 ? 2 : 1 + band * (count === 2 ? 7 : count === 3 ? 5 : 3.5);
          it.h = 12 / count;
        }
        if (!block) break;
        lanes.length = 0; first = i;
      }
      var lane = 0;
      while (lanes[lane] > block.start) lane++;
      block.lane = lane;
      lanes[lane] = Math.max(block.end, block.start + minSpan);
      end = Math.max(end, lanes[lane]);
    }
    return blocks;
  }
  function patchTimelineTrackOnly() {
    if (!state.barBuilt || state.barHidden || state.pageHidden) { state.barDirty = true; return; }
    var canvas = byId("cbEvLayer"), r = rafState.trackRect || refreshTrackRect();
    if (!canvas || !r || !r.width) return;
    var win = getVisibleWindowBounds(), w = Math.round(r.width) - 2, scale = w / win.durSec, i;
    if (state.renderedDayEvents !== state.timelineEvents || state.blockSpan !== win.durSec) {
      state.renderedDayEvents = state.timelineEvents; state.blockSpan = win.durSec;
      state.renderedBlocks = buildEventBlocks(state.timelineEvents, win.durSec);
      hideEventHoverCard(true);
    }
    if (canvas.width !== w) canvas.width = w;
    var ctx = canvas.getContext("2d"), focus = state.eventFocus && state.eventFocus.focusCamIds;
    ctx.clearRect(0, 0, w, 22); ctx.fillStyle = "rgba(56,189,248,0.34)";
    for (i = 0; i < state.timelineSegments.length; i++) {
      var s = state.timelineSegments[i];
      if (s.startSec > win.endSec) break;
      if (s.endSec < win.startSec) continue;
      var start = Math.max(win.startSec, s.startSec);
      ctx.fillRect((start - win.startSec) * scale, 16, Math.max(w * 0.0035, (s.endSec - start) * scale), 6);
    }
    for (i = 0; i < state.renderedBlocks.length; i++) {
      var b = state.renderedBlocks[i];
      if (b.start > win.endSec) break;
      if (b.end < win.startSec) continue;
      b.x = clampNum((b.start - win.startSec) * scale, 0, w - 2);
      b.width = Math.max(2, Math.min(w, (b.end - win.startSec) * scale) - b.x);
      ctx.globalAlpha = focus && focus.indexOf(b.cam) < 0 ? 0.34 : 0.96;
      ctx.fillStyle = b.color; ctx.fillRect(b.x, b.y, b.width, b.h);
    }
    ctx.globalAlpha = 1;
    var tab = state.renderedDayEvents.length ? 0 : -1;
    if (canvas.tabIndex !== tab) canvas.tabIndex = tab;
    if (document.activeElement === canvas && !rafState.drag) browseMotion(canvas, 0);
    var ruler = byId("cbRuler"), ticks = win.durSec === 300 ? 5 : 6;
    while (ruler.children.length > ticks + 1) ruler.removeChild(ruler.lastChild);
    for (i = 0; i <= ticks; i++) {
      var tick = ruler.children[i] || ruler.appendChild(document.createElement("span"));
      var label = formatRulerTick(win.startSec + win.durSec * i / ticks, win.durSec);
      if (tick.textContent !== label) tick.textContent = label;
    }
    byId("cbPanNext").disabled = !canPanTimelineNext();
    positionPlayheadGpu();
  }
  function setTimelineZoom(span, start) {
    clearTimeout(state.scrubBubbleTimer); state.scrubBubbleVisible = false; removeClass(byId("cbScrubBubble"), "visible");
    state.timelineWindowSec = span; state.timelineWinStartSec = start;
    syncManualPanAfterUserPan(); hideEventHoverCard(true);
    forEachNode(els.cinemaBar.querySelectorAll(".cb-zoom-btn[data-win]"), function (b) { setClass(b, "active", Number(getAttr(b, "data-win")) === span); });
    forEachNode(els.cinemaBar.querySelectorAll(".cb-pan-btn"), function (b) {
      b.title = (hasClass(b, "cb-pan-prev") ? "Previous " : "Next ") + formatSpanLabel(span);
      b.setAttribute("aria-label", b.title);
    });
    patchTimelineTrackOnly();
  }
  function positionPlayheadGpu() {
    var head = byId("cbPlayhead"); if (!head) return;
    var fill = byId("cbTrackFill"), bubble = byId("cbScrubBubble"), mask = byId("cbFutureMask");
    var r = (rafState.trackRect && rafState.trackRect.width > 0) ? rafState.trackRect : refreshTrackRect();
    var trackW = (r && r.width > 0) ? r.width : 1700, win = getVisibleWindowBounds(), now = getServerNow(), today = state.selectedDateIso === now.iso, nowS = now.sec;
    if (mask) {
      if (today && nowS < win.endSec) { mask.style.display = ""; setTransform(mask, "scaleX(" + Math.max(0, 1 - clampNum((nowS - win.startSec) / win.durSec, 0, 1)).toFixed(4) + ")"); }
      else mask.style.display = "none";
    }
    var curS = state.mode === "live" ? nowS : state.playheadSec + state.frameIndex / 30;
    var preview = rafState.drag && rafState.drag.head;
    if (preview) curS = dragTime(rafState.drag);
    var sameDay = state.mode === "live" ? today : (!state.playbackDateIso || state.selectedDateIso === state.playbackDateIso);
    if (preview) sameDay = true;
    if (!sameDay || curS < win.startSec || curS > win.endSec) {
      head.style.display = "none";
      if (fill) setTransform(fill, "scaleX(" + (!sameDay ? (state.playbackDateIso && state.selectedDateIso < state.playbackDateIso ? 1 : 0) : (curS < win.startSec ? 0 : 1)) + ")");
      return;
    }
    head.style.display = "";
    var ratio = clampNum((curS - win.startSec) / win.durSec, 0, 1);
    setTransform(head, "translate3d(" + (ratio * trackW).toFixed(1) + "px, 0, 0)");
    if (fill) setTransform(fill, "scaleX(" + ratio.toFixed(4) + ")");
    if (bubble && state.scrubBubbleVisible) {
      setTransform(bubble, "translate3d(" + clampNum(ratio * trackW, 60, Math.max(60, trackW - 60)).toFixed(1) + "px, 0, 0) translateX(-50%)");
      bubble.textContent = preview ? formatSecToTime12Sec(curS) : getDisplayDateAndTime();
    }
  }
  function schedulePlayheadUpdate() {
    if (rafState.scrubId) return;
    rafState.scrubId = requestAnimationFrame(function () {
      rafState.scrubId = 0; positionPlayheadGpu();
      if (state.mode === "playback") setText("cbTimeReadout", getDisplayPlaybackTime());
    });
  }
  function renderCinemaBar() {
    var isPb = state.mode === "playback";
    var panLbl = formatSpanLabel(state.timelineWindowSec);
    var zoomHtml = ZOOM_OPTS.map(function (z) {
      return '<button type="button" class="cb-zoom-btn ' + (state.timelineWindowSec === z[0] ? "active" : "") + '" data-tv-focusable data-action="set-tl-zoom" data-win="' + z[0] + '">' + z[1] + "</button>";
    }).join("");
    els.cinemaBar.innerHTML =
      '<div class="cb-full-track-row"><div class="cb-track-row-flex">' +
      '<button type="button" class="cb-pan-btn cb-pan-prev" data-tv-focusable data-action="pan-timeline" data-dir="-1" title="Previous ' + panLbl + '" aria-label="Previous ' + panLbl + '">‹</button>' +
      '<div class="cb-track-wrap" id="cbTrackWrap"><div class="cb-scrub-bubble" id="cbScrubBubble">' + esc(getDisplayDateAndTime()) + '</div><div class="cb-track" id="cbTrack">' +
      '<div class="cb-motion-lane"></div><div class="cb-rec-lane"></div><div class="cb-track-fill" id="cbTrackFill"></div><div class="cb-future-mask" id="cbFutureMask" style="display:none"></div>' +
      '<canvas id="cbEvLayer" class="cb-ev-layer" height="22" role="button" aria-label="Browse motion events"></canvas>' +
      '<div class="cb-playhead' + (state.seekPending ? " is-seeking" : "") + '" id="cbPlayhead"></div></div></div>' +
      '<button type="button" class="cb-pan-btn cb-pan-next" id="cbPanNext" data-tv-focusable data-action="pan-timeline" data-dir="1" ' + (!canPanTimelineNext() ? "disabled " : "") + 'title="Next ' + panLbl + '" aria-label="Next ' + panLbl + '">›</button>' +
      '</div><div class="cb-ruler" id="cbRuler"></div></div>' +
      '<div class="cb-controls-row"><div class="cb-left-controls"><div class="cb-date-group" aria-label="Recording Date">' +
      '<button type="button" class="cb-date-step" data-tv-focusable data-action="step-day" data-delta="-1" ' + (adjacentDay(-1) ? "" : "disabled") + ' title="Previous Day">◀</button>' +
      '<button type="button" class="cb-date-pill ' + (state.calendarPopoverOpen ? "active" : "") + '" data-tv-focusable data-action="toggle-calendar" title="Pick Recording Date (D)">' + esc(formatIsoShort(state.selectedDateIso)) + "</button>" +
      '<button type="button" class="cb-date-step" data-tv-focusable data-action="step-day" data-delta="1" ' + (adjacentDay(1) ? "" : "disabled") + ' title="Next Day">▶</button></div>' +
      '<div class="cb-transport" role="group" aria-label="Playback Transport">' +
      '<button type="button" class="cb-icon-btn cb-seek-btn" data-tv-focusable data-action="scrub" data-delta="-15" title="Back 15s">' + svgTag("16 16", '<path d="M8.2 3.2L3.2 8L8.2 12.8V3.2ZM14 3.2L9 8L14 12.8V3.2Z" fill="currentColor"/>', "cb-seek-svg") + "<span>15</span></button>" +
      '<button type="button" class="cb-icon-btn" data-tv-focusable data-action="step-frame" data-delta="-1" title="Previous Frame (,)">' + svgTag("18 18", '<rect x="3.2" y="3.5" width="2.2" height="11" rx="0.9" fill="currentColor"/><path d="M14 4L7.2 9L14 14V4Z" fill="currentColor"/>') + "</button>" +
      '<button type="button" class="cb-icon-btn cb-play-btn" id="cbPlayBtn" data-tv-focusable data-action="toggle-play" title="Play / Pause (Space)">' + (isPb && state.playing ? "❚❚" : "▶") + "</button>" +
      '<button type="button" class="cb-icon-btn" data-tv-focusable data-action="step-frame" data-delta="1" title="Next Frame (.)">' + svgTag("18 18", '<path d="M4 4L10.8 9L4 14V4Z" fill="currentColor"/><rect x="12.6" y="3.5" width="2.2" height="11" rx="0.9" fill="currentColor"/>') + "</button>" +
      '<button type="button" class="cb-icon-btn cb-seek-btn" data-tv-focusable data-action="scrub" data-delta="15" title="Forward 15s"><span>15</span>' + svgTag("16 16", '<path d="M2 3.2L7 8L2 12.8V3.2ZM7.8 3.2L12.8 8L7.8 12.8V3.2Z" fill="currentColor"/>', "cb-seek-svg cb-seek-svg-r") + "</button></div>" +
      '<div class="cb-zoom-seg" role="group" aria-label="Timeline Zoom">' + zoomHtml + "</div>" +
      (isPb
        ? '<div class="cb-zoom-seg cb-live-seg"><button type="button" class="cb-zoom-btn cb-live-btn" id="cbLiveBtn" data-tv-focusable data-action="jump-live" title="Return to Live">Live</button></div>' +
          '<button type="button" class="cb-mode-pill is-playback" data-tv-focusable data-action="jump-live"><span class="pulse-dot amber"></span><span class="cb-pb-tag">PLAYBACK</span><span id="cbTimeReadout">' + esc(getDisplayPlaybackTime()) + '</span><span class="cb-seeking-tag" id="cbSeekingTag" style="' + (state.seekPending ? "" : "display:none") + '">Seeking…</span></button>' +
          '<button type="button" class="cb-icon-btn mono" id="cbSpeedBtn" data-tv-focusable data-action="cycle-speed" title="Playback Speed" style="padding:0 9px">' + state.speed + "×</button>" +
          (state.eventFocus ? '<button type="button" class="cb-event-focus-btn" id="cbExitEventFocusBtn" data-tv-focusable data-action="exit-event-focus">← Back to ' + esc(state.eventFocus.label) + "</button>" : "")
        : '<button type="button" class="cb-mode-pill is-live" data-tv-focusable data-action="jump-live"><span class="pulse-dot"></span><span id="cbTimeReadout">LIVE</span></button>') +
      '</div><div class="cb-pills-main">' +
      (isSingleCam() && canListen(getCam(state.selectedCamIds[0])) ? '<button type="button" class="tv-btn ghost-util gear-only ' + (!state.audioMuted ? "active" : "") + '" id="cbAudioBtn" data-tv-focusable data-action="toggle-audio" aria-pressed="' + (state.audioMuted ? "true" : "false") + '" title="' + (state.audioMuted ? "Unmute Audio (M)" : "Mute Audio (M)") + '">' + audioSvg(state.audioMuted) + "</button>" : "") +
      '<button type="button" class="tv-btn arch-trigger ' + (state.camerasPopoverOpen ? "active" : "") + '" data-tv-focusable data-action="toggle-cameras">' + svgTag("18 18", '<rect x="2.2" y="3" width="5.8" height="5" rx="1.2" stroke="currentColor" stroke-width="1.5"/><rect x="10" y="3" width="5.8" height="5" rx="1.2" stroke="currentColor" stroke-width="1.5"/><rect x="2.2" y="10" width="5.8" height="5" rx="1.2" stroke="currentColor" stroke-width="1.5"/><rect x="10" y="10" width="5.8" height="5" rx="1.2" stroke="currentColor" stroke-width="1.5"/>') + "<span>Cameras (" + getVisibleCameras().length + ")</span></button>" +
      '<button type="button" class="tv-btn ' + (state.searchOpen ? "active" : "") + '" data-tv-focusable data-action="toggle-search">' + svgTag("18 18", '<circle cx="8" cy="8" r="5" stroke="currentColor" stroke-width="1.6"/><path d="M12 12L15.5 15.5" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>') + "<span>Search</span></button>" +
      '<button type="button" class="tv-btn ' + (state.exportOpen ? "active" : "") + '" data-tv-focusable data-action="open-export">' + svgTag("18 18", '<path d="M9 3.2V11.5M9 3.2L5.8 6.4M9 3.2L12.2 6.4M3.5 12V13.6C3.5 14.4 4.1 15 4.9 15H13.1C13.9 15 14.5 14.4 14.5 13.6V12" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>') + "<span>Export</span></button>" +
      '<button type="button" class="tv-btn ghost-util" data-tv-focusable data-action="hide-bar">' + svgTag("18 18", '<path d="M4.5 7.5L9 12L13.5 7.5" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>') + "<span>Hide Bar</span></button>" +
      '<button type="button" class="tv-btn ghost-util gear-only ' + (state.prefsPopoverOpen ? "active" : "") + '" id="cbDisplayBtn" data-tv-focusable data-action="toggle-display-prefs" title="TV Display Preferences • Sauron NVR ' + esc(TV_APP_VERSION) + '">' + svgTag("18 18", '<circle cx="9" cy="9" r="2.5" stroke="currentColor" stroke-width="1.5"/><path d="M9 2.5V4.2M9 13.8V15.5M2.5 9H4.2M13.8 9H15.5M4.4 4.4L5.6 5.6M12.4 12.4L13.6 13.6M13.6 4.4L12.4 5.6M5.6 12.4L4.4 13.6" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/>') + "</button></div></div>";
    var canvas = byId("cbEvLayer");
    canvas.onfocus = function () { browseMotion(this, 0); };
    canvas.onblur = function () { hideEventHoverCard(true); };
    state.barBuilt = true; state.barDirty = false; refreshTrackRect(); patchTimelineTrackOnly();
  }

  /* Timeline Hover Card, Pan, Scrub & Frame Step */
  function showEventHoverCard(evIndices, anchorX) {
    if (rafState.hoverHideTimer) { clearTimeout(rafState.hoverHideTimer); rafState.hoverHideTimer = null; }
    var idxs = Array.isArray(evIndices) ? evIndices : [evIndices];
    if (!idxs.length || state.barHidden || hasOverlayOpen()) { hideEventHoverCard(true); return; }
    var ev = state.renderedDayEvents[idxs[0]]; if (!ev) { hideEventHoverCard(true); return; }
    var hKey = idxs.join(",");
    if (state.hoveredEventKey !== hKey) {
      state.hoveredEventKey = hKey;
      var footer = "";
      if (idxs.length > 1) {
        var rows = "", lim = Math.min(idxs.length, 4);
        for (var i = 0; i < lim; i++) {
          var me = state.renderedDayEvents[idxs[i]]; if (!me) continue;
          rows += '<button type="button" class="ehc-multi-row" data-action="focus-hover-event" data-ev-idx="' + idxs[i] + '"><span class="ehc-multi-left"><span class="cam-color-swatch" style="background:' + getCamColor(me.cameraId) + '"></span><span class="ehc-multi-cam">' + esc(me.cameraName) + '</span></span><span class="ehc-multi-time">' + esc(me.timeStr) + " (" + Math.max(1, Math.round(me.durationSec)) + "s)</span></button>";
        }
        if (idxs.length > lim) rows += '<div class="ehc-multi-more">+' + (idxs.length - lim) + " more overlapping</div>";
        footer = '<div class="ehc-multi-list">' + rows + "</div>";
      } else {
        footer = '<div class="ehc-footer">' + (ev.personName ? ('<span class="ehc-face-chip">' + (ev.personAvatar ? '<img src="' + esc(ev.personAvatar) + '" alt="" />' : "") + "<span>" + esc(ev.personName) + "</span></span>") : (ev.tags || []).slice(0, 2).map(function (t) { return '<span class="ehc-tag">' + esc(t) + "</span>"; }).join("")) + "</div>";
      }
      els.eventHoverCard.innerHTML =
        '<div class="ehc-thumb-wrap">' + (ev.thumbnail ? '<img src="' + esc(ev.thumbnail) + '" alt="' + esc(ev.title) + '" />' : "") + '<span class="ehc-dur">' + Math.max(1, Math.round(ev.durationSec)) + "s</span></div>" +
        '<div class="ehc-body"><div class="ehc-top"><span class="ehc-cat cat-' + ev.category + '">' + esc(ev.category.charAt(0).toUpperCase() + ev.category.slice(1)) + '</span><span class="ehc-cam-wrap"><span class="cam-color-swatch" style="background:' + getCamColor(ev.cameraId) + '"></span><span class="ehc-cam">' + esc(ev.cameraName) + "</span></span></div>" +
        '<div class="ehc-title">' + esc(ev.title) + '</div><div class="ehc-time">' + esc(ev.timeStr) + " → " + esc(ev.endTimeStr) + " (" + Math.max(1, Math.round(ev.durationSec)) + "s)</div>" + footer + "</div>";
    }
    rafState.hoverX = clampNum(anchorX - 196, 16, Math.max(16, window.innerWidth - 408));
    removeClass(els.eventHoverCard, "hidden");
    if (!rafState.hoverId) rafState.hoverId = requestAnimationFrame(function () { rafState.hoverId = 0; setTransform(els.eventHoverCard, "translate3d(" + rafState.hoverX.toFixed(1) + "px, 0, 0)"); });
  }
  function hideEventHoverCard(immediate) {
    if (rafState.hoverMoveId) { cancelAnimationFrame(rafState.hoverMoveId); rafState.hoverMoveId = 0; }
    if (rafState.hoverHideTimer) { clearTimeout(rafState.hoverHideTimer); rafState.hoverHideTimer = null; }
    if (!immediate) { rafState.hoverHideTimer = setTimeout(function () { hideEventHoverCard(true); }, 180); return; }
    state.hoveredEventKey = ""; addClass(els.eventHoverCard, "hidden");
  }
  function findNearbyTimelineEvents(clientX, clientY, tol) {
    var r = rafState.trackRect, win = getVisibleWindowBounds(), hits = [], out = [], i;
    if (!r) return out;
    var x = clientX - r.left - 1, y = clientY - r.top - 1;
    for (i = 0; i < state.renderedBlocks.length; i++) {
      var b = state.renderedBlocks[i];
      if (b.start > win.endSec) break;
      if (b.end < win.startSec || x < b.x - tol || x > b.x + b.width + tol) continue;
      var inside = x >= b.x && x <= b.x + b.width;
      var direct = inside && y >= b.y && y <= b.y + b.h;
      hits.push({ block: b, dist: direct ? -1 : inside ? 0 : Math.abs(x - b.x - b.width / 2), index: i });
    }
    hits.sort(function (a, b) { return a.dist - b.dist || (a.dist < 0 ? b.index - a.index : a.index - b.index); });
    for (i = 0; i < hits.length; i++) {
      var ids = hits[i].block.indices;
      for (var k = 0; k < ids.length; k++) {
        var ev = state.renderedDayEvents[ids[k]];
        if (ev.startSec <= win.endSec && ev.startSec + ev.durationSec >= win.startSec) out.push(ids[k]);
      }
    }
    return out;
  }
  // One tab stop keeps individual events accessible without thousands of buttons.
  function browseMotion(canvas, step) {
    var events = state.renderedDayEvents, win = getVisibleWindowBounds(), r = rafState.trackRect;
    var i = step ? canvas.motionIndex + step : 0;
    for (; i >= 0 && i < events.length; i += step || 1) {
      var ev = events[i];
      if (ev.startSec > win.endSec) break;
      if (ev.startSec + ev.durationSec < win.startSec) continue;
      canvas.motionIndex = i;
      canvas.setAttribute("aria-label", ev.title + " on " + ev.cameraName + " at " + ev.timeStr + ". Left or right to browse. Enter to play.");
      showEventHoverCard([i], r.left + r.width * Math.max(0, (ev.startSec - win.startSec) / win.durSec));
      return;
    }
    if (!step) { canvas.motionIndex = -1; hideEventHoverCard(true); }
  }
  function flashScrubBubble(label) {
    var b = byId("cbScrubBubble"); if (!b) return;
    state.scrubBubbleVisible = true; positionPlayheadGpu();
    if (label) b.textContent = label;
    addClass(b, "visible"); clearTimeout(state.scrubBubbleTimer);
    state.scrubBubbleTimer = setTimeout(function () { state.scrubBubbleVisible = false; removeClass(byId("cbScrubBubble"), "visible"); }, 1300);
  }
  function dragTime(d) { return d.start + clampNum((d.x - d.rect.left) / d.rect.width, 0, 1) * d.span; }
  function seekTimeline(sec) {
    var liveTh = state.timelineWindowSec <= 60 ? 1.5 : state.timelineWindowSec <= 300 ? 3 : 5;
    if (sec >= nowSecOfDay() - liveTh && state.selectedDateIso === todayIso()) {
      cancelSeekBarrier();
      state.mode = "live"; state.playing = true; state.playheadSec = 86400; state.playbackDateIso = "";
      state.frameStepping = state.timelineManualPan = false; state.frameIndex = 0;
      reconcileVideoStage(false); renderCinemaBar(); return;
    }
    var wasLive = state.mode === "live";
    state.mode = "playback"; if (wasLive) state.playing = true;
    state.playbackDateIso = state.selectedDateIso; state.timelineManualPan = false; state.frameIndex = 0; state.frameStepping = false;
    state.playheadSec = clampNum(sec, 0, 86399);
    if (wasLive) { reconcileVideoStage(false); renderCinemaBar(); }
    else { setText("cbTimeReadout", getDisplayPlaybackTime()); syncPlaybackSeek(); }
    flashScrubBubble();
  }
  // Measure from the original grab point. Never accumulate rounded per-frame deltas.
  function moveTimelineDrag(d, x) {
    d.x = x;
    if (!d.head && !d.moved && Math.abs(x - d.startX) >= 10) {
      d.moved = true; addClass(byId("cbTrackWrap"), "is-panning");
    }
    return d.head || d.moved;
  }
  function drawTimelineDrag() {
    rafState.dragId = 0;
    var d = rafState.drag;
    if (!d) return;
    if (d.head) { positionPlayheadGpu(); return; }
    var dx = d.x - d.startX;
    if (d.span === 86400) {
      var bubble = byId("cbScrubBubble");
      d.dayStep = Math.abs(dx) < d.rect.width * 0.04 ? 0 : dx > 0 ? -1 : canPanTimelineNext() ? 1 : 0;
      setClass(bubble, "visible", !!d.dayStep);
      if (d.dayStep) {
        setTransform(bubble, "translateX(" + (d.rect.width / 2) + "px) translateX(-50%)");
        bubble.textContent = formatIsoFull(shiftIsoDate(d.date, d.dayStep));
      }
      return;
    }
    var start = clampNum(d.start - dx * d.span / d.rect.width, 0, d.limit);
    if (start === state.timelineWinStartSec) return;
    state.timelineWinStartSec = start;
    patchTimelineTrackOnly();
  }
  function finishTimelineDrag(e) {
    var d = rafState.drag;
    if (!d) return;
    if (rafState.dragId) { cancelAnimationFrame(rafState.dragId); rafState.dragId = 0; }
    var commit = e && d.date === state.selectedDateIso && d.span === state.timelineWindowSec && !state.barHidden && !hasOverlayOpen();
    if (commit && moveTimelineDrag(d, e.clientX) && !d.head) drawTimelineDrag();
    rafState.drag = null;
    removeClass(byId("cbTrackWrap"), "is-panning");
    removeClass(byId("cbScrubBubble"), "visible"); state.scrubBubbleVisible = false;
    if (d.moved) {
      if (commit && d.dayStep) panTimelineWindow(d.dayStep);
      else syncManualPanAfterUserPan();
      return;
    }
    if (!commit) { positionPlayheadGpu(); return; }
    if (!d.head && d.y <= d.rect.top + 17) {
      var hits = findNearbyTimelineEvents(d.startX, d.y, 3);
      if (hits.length) { enterEventFocus(hits); return; }
    }
    if (!d.head) d.x = d.startX;
    seekTimeline(dragTime(d));
  }
  function syncPbDateIfBrowsing() {
    if (state.playbackDateIso && state.selectedDateIso !== state.playbackDateIso) {
      state.selectedDateIso = state.playbackDateIso; applyTimelineFromCache(state.selectedDateIso); renderCinemaBar(); revalidateTimelineInBg(false);
    }
  }
  function scrubBySec(deltaSec) {
    hideEventHoverCard(true);
    var wasH = state.barHidden, wasL = state.mode === "live";
    state.barHidden = false; state.mode = "playback"; if (wasL) state.playing = true;
    if (wasL || !state.playbackDateIso) state.playbackDateIso = state.selectedDateIso; else syncPbDateIfBrowsing();
    state.timelineManualPan = false; state.frameIndex = 0; state.frameStepping = false;
    var rawNext = Math.floor((wasL ? Math.max(0, nowSecOfDay() - 30) : state.playheadSec) + deltaSec);
    var shift = (rawNext < 0 || rawNext >= 86400) ? maybeAutoAdvancePlaybackWindow(rawNext) : ((state.playheadSec = clampNum(rawNext, 0, 86395)), maybeAutoAdvancePlaybackWindow(state.playheadSec));
    var rebuilt = wasL ? reconcileVideoStage(false) : false;
    if (wasL || wasH || !state.barBuilt) { syncChromeClasses(); renderCinemaBar(); }
    else if (shift) patchTimelineTrackOnly(); else schedulePlayheadUpdate();
    if (!rebuilt) syncPlaybackSeek();
    flashScrubBubble();
  }
  function stepFrame(delta) {
    hideEventHoverCard(true); cancelSeekBarrier();
    var wasH = state.barHidden, wasL = state.mode === "live";
    var rawT = (wasL ? Math.max(0, nowSecOfDay() - 10) : Math.floor(state.playheadSec)) * 30 + (wasL ? 0 : state.frameIndex) + delta;
    state.barHidden = false; state.mode = "playback";
    if (wasL || !state.playbackDateIso) state.playbackDateIso = state.selectedDateIso; else syncPbDateIfBrowsing();
    state.timelineManualPan = false; state.playing = false; state.frameStepping = true;
    var dayCross = false;
    if (rawT < 0) {
      state.selectedDateIso = state.playbackDateIso = shiftIsoDate(state.selectedDateIso, -1);
      state.playheadSec = 86399; state.frameIndex = 29; state.timelineWinStartSec = state.timelineWindowSec >= 86400 ? 0 : Math.max(0, 86400 - state.timelineWindowSec); dayCross = true;
    } else if (rawT >= 86400 * 30 && state.selectedDateIso < todayIso()) {
      state.selectedDateIso = state.playbackDateIso = shiftIsoDate(state.selectedDateIso, 1);
      state.playheadSec = 0; state.frameIndex = 0; state.timelineWinStartSec = 0; dayCross = true;
    } else {
      var cl = clampNum(rawT, 0, 86399 * 30 + 29); state.playheadSec = Math.floor(cl / 30); state.frameIndex = cl % 30;
    }
    if (dayCross) { applyTimelineFromCache(state.selectedDateIso); revalidateTimelineInBg(false); }
    var shift = dayCross ? "day-changed" : maybeAutoAdvancePlaybackWindow(state.playheadSec + state.frameIndex / 30);
    var rebuilt = false;
    if (wasL || wasH || !state.barBuilt || dayCross) { syncChromeClasses(); rebuilt = reconcileVideoStage(false); renderCinemaBar(); }
    else { setText("cbPlayBtn", "▶"); setText("cbTimeReadout", getDisplayPlaybackTime()); if (!shift) schedulePlayheadUpdate(); }
    if (!rebuilt) {
      if (dayCross) syncPlaybackSeek();
      else {
        if (state.gridScheduler) state.gridScheduler.seekNow();
        if (state.player) state.player.stepFrame(delta);
      }
    }
    addClass(els.cinemaBar.querySelector(".cb-mode-pill.is-playback"), "frame-tick");
    addClass(els.cinemaBar.querySelector('[data-action="step-frame"][data-delta="' + (delta < 0 ? "-1" : "1") + '"]'), "is-pulsed");
    clearTimeout(state.framePulseTimer);
    state.framePulseTimer = setTimeout(function () {
      removeClass(els.cinemaBar.querySelector(".cb-mode-pill.is-playback"), "frame-tick");
      forEachNode(els.cinemaBar.querySelectorAll('[data-action="step-frame"].is-pulsed'), function (b) { removeClass(b, "is-pulsed"); });
    }, 110);
  }

  /* Render 3: Popovers, Connect Splash, Search & In-Place Export Modal */
  function positionCalendarPopover() {
    if (!state.calendarPopoverOpen) return;
    var anchor = els.cinemaBar.querySelector(".cb-date-group"), br = els.cinemaBar.getBoundingClientRect(), pw = els.calendarPopover.offsetWidth || 374;
    if (anchor) els.calendarPopover.style.left = Math.round(clampNum(anchor.getBoundingClientRect().left, 16, window.innerWidth - pw - 16)) + "px";
    if (br && br.height > 0 && !state.barHidden) els.calendarPopover.style.bottom = Math.max(132, Math.round(window.innerHeight - br.top + 8)) + "px";
  }
  function renderCalendarPopover() {
    if (!state.calendarPopoverOpen) { addClass(els.calendarPopover, "hidden"); return; }
    removeClass(els.calendarPopover, "hidden");
    var sp = parseIsoParts(state.selectedDateIso), vy = sp.year, vm = sp.month;
    var firstDow = new Date(vy, vm, 1).getDay(), dim = new Date(vy, vm + 1, 0).getDate(), recMap = {}, tIso = todayIso(), cells = "";
    state.recordedDays.forEach(function (iso) { recMap[iso] = true; });
    for (var pad = 0; pad < firstDow; pad++) cells += '<div class="cal-cell-pad" aria-hidden="true"></div>';
    for (var d = 1; d <= dim; d++) {
      var iso = vy + "-" + pad2(vm + 1) + "-" + pad2(d), rec = recMap[iso];
      cells += rec
        ? '<button type="button" class="cal-day-btn' + (iso === state.selectedDateIso ? " selected" : "") + (iso === tIso ? " is-today" : "") + '" data-tv-focusable data-action="select-day" data-iso="' + esc(iso) + '" title="' + esc(formatIsoFull(iso)) + '">' + d + "</button>"
        : '<button type="button" class="cal-day-btn is-empty" disabled aria-disabled="true" tabindex="-1">' + d + "</button>";
    }
    els.calendarPopover.innerHTML =
      '<div class="cal-head"><span class="cal-title">' + esc((MONTH_NAMES[vm] || "") + " " + vy) + '</span><div class="pop-group">' +
      (state.selectedDateIso !== tIso ? '<button type="button" class="tv-btn emerald" style="height:42px;padding:0 14px;font-size:14px" data-tv-focusable data-action="jump-live">Today</button>' : "") +
      '<button type="button" class="tv-btn ghost-util" style="height:42px;min-width:42px;padding:0 12px;font-size:15px" data-tv-focusable data-action="close-popovers" aria-label="Close Calendar">✕</button>' +
      '</div></div><div class="cal-weekdays"><span>Su</span><span>Mo</span><span>Tu</span><span>We</span><span>Th</span><span>Fr</span><span>Sa</span></div><div class="cal-grid">' + cells + "</div>";
    positionCalendarPopover();
  }
  function renderCamerasPopover() {
    if (!state.camerasPopoverOpen) { addClass(els.camerasPopover, "hidden"); return; }
    var prev = els.camerasPopover.querySelector(".cam-pop-list"), prevSc = prev ? prev.scrollTop : 0;
    removeClass(els.camerasPopover, "hidden");
    var cnt = state.selectedCamIds.length, ak = getActiveLayoutKey(), cap = Number(ak), isM = ak !== "1", atCap = isM && cnt >= cap;
    var selCams = [], selMap = {};
    state.selectedCamIds.forEach(function (id) { var c = getCam(id); if (c && !selMap[c.id]) { selMap[c.id] = 1; selCams.push(c); } });
    var avail = state.sortedCameras.filter(function (c) { return !selMap[c.id]; });
    var selHtml = selCams.map(function (c, i) {
      var cr = selCams.length > 1;
      return '<div class="cam-order-row" data-slot-idx="' + i + '" data-cam-id="' + esc(c.id) + '"><button type="button" class="cam-order-main" data-tv-focusable data-action="toggle-cam" data-cam-id="' + esc(c.id) + '" aria-pressed="true"><span class="cam-slot-num">' + (i + 1) + '</span><span class="pulse-dot ' + getCamDot(c) + '"></span><span class="cam-color-swatch" style="background:' + getCamColor(c.id) + '"></span><span class="cam-list-name">' + esc(c.name) + '</span></button><div class="cam-order-ctrls">' +
        (cr ? '<button type="button" class="cam-move-btn" data-tv-focusable data-action="move-cam-slot" data-cam-id="' + esc(c.id) + '" data-dir="-1" ' + (i === 0 ? "disabled " : "") + '>▲</button><button type="button" class="cam-move-btn" data-tv-focusable data-action="move-cam-slot" data-cam-id="' + esc(c.id) + '" data-dir="1" ' + (i === selCams.length - 1 ? "disabled " : "") + '>▼</button>' : "") +
        '<button type="button" class="cam-check-btn selected" data-tv-focusable data-action="toggle-cam" data-cam-id="' + esc(c.id) + '" ' + (cr ? "" : "disabled ") + '>✓</button></div></div>';
    }).join("");
    var avHtml = avail.map(function (c) {
      return '<button type="button" class="cam-list-row' + (atCap ? " is-capped" : "") + '" data-tv-focusable data-action="toggle-cam" data-cam-id="' + esc(c.id) + '" aria-pressed="false"' + (atCap ? ' aria-disabled="true"' : "") + '><span class="cam-list-left"><span class="pulse-dot ' + getCamDot(c) + '"></span><span class="cam-color-swatch" style="background:' + getCamColor(c.id) + '"></span><span class="cam-list-name">' + esc(c.name) + '</span></span><span class="cam-list-check" aria-hidden="true"></span></button>';
    }).join("");
    els.camerasPopover.innerHTML =
      '<div class="cam-pop-head"><div class="pop-seg" role="group" aria-label="Grid Layout">' +
      Object.keys(LAYOUT_NAMES).map(function (k) {
        return '<button type="button" class="pop-seg-btn ' + (ak === k ? "active" : "") + '" data-tv-focusable data-action="preset-layout" data-layout="' + k + '">' + LAYOUT_NAMES[k] + "</button>";
      }).join("") + '</div><div class="cam-pop-head-actions">' +
      (isM ? '<button type="button" class="tv-btn ghost-util" style="height:42px;padding:0 12px;font-size:13.5px" data-tv-focusable data-action="select-all-cams">' + (cap < state.sortedCameras.length ? "Fill " + cap : "All") + "</button>" : "") +
      '<button type="button" class="tv-btn primary" style="height:42px;padding:0 16px;font-size:14px" data-tv-focusable data-action="close-popovers">Done</button></div></div>' +
      '<div class="cam-preferred"><div>Preferred grid<small>On launch and after single view</small></div><div class="pop-seg" role="group" aria-label="Preferred grid">' +
      ["4", "9", "16"].map(function (k) {
        return '<button type="button" class="pop-seg-btn" data-tv-focusable data-action="preferred-grid" data-layout="' + k + '" aria-pressed="' + (k === state.preferredGrid) + '">' + LAYOUT_NAMES[k] + "</button>";
      }).join("") + "</div></div>" +
      '<div class="cam-pop-subhead"><span id="camPopCounter">' + cnt + " / " + cap + ' selected</span><span class="cam-pop-saved-hint' + (atCap ? " is-cap-warn" : "") + '">' + (atCap ? esc(LAYOUT_NAMES[ak]) + " max reached - uncheck one to swap" : esc(LAYOUT_NAMES[ak]) + (isM ? " • Order Auto-Saved" : " • Max 1")) + "</span></div>" +
      '<div class="cam-pop-list" role="listbox"><div class="cam-sec-hdr">Selected • Grid Order 1-' + selCams.length + "</div>" + selHtml + (avail.length ? '<div class="cam-sec-hdr cam-sec-hdr-avail">Available • A-Z (' + avail.length + ")</div>" + avHtml : "") + "</div>";
    var nl = els.camerasPopover.querySelector(".cam-pop-list"); if (nl && prevSc > 0) nl.scrollTop = prevSc;
  }
  function renderDisplayPrefsPopover() {
    if (!state.prefsPopoverOpen) { addClass(els.displayPrefsPopover, "hidden"); return; }
    removeClass(els.displayPrefsPopover, "hidden");
    var isLeg = Boolean(window.SauronTvStream && window.SauronTvStream.isLegacyChromiumWebOS());
    var sLbl = isLeg || state.tvStreamMode === "hls" ? "4K HLS" : "4K MSE";
    var rv = trimStr(state.serverVersion), sv = rv ? (rv.charAt(0).toLowerCase() === "v" ? rv : "v" + rv) : "";
    els.displayPrefsPopover.innerHTML =
      '<button type="button" class="pref-row is-active" data-tv-focusable data-action="cycle-tv-stream"><span>TV Stream Mode</span><span class="pref-val">' + esc(sLbl) + "</span></button>" +
      '<button type="button" class="pref-row ' + (state.startSoloWithSound ? "is-active" : "") + '" role="switch" aria-checked="' + state.startSoloWithSound + '" data-tv-focusable data-action="toggle-solo-sound"><span>Start single-camera views with sound</span><span class="pref-val" aria-hidden="true">' + (state.startSoloWithSound ? "On" : "Off") + "</span></button>" +
      '<button type="button" class="pref-row ' + (state.showAiOutlines ? "is-active" : "") + '" data-tv-focusable data-action="toggle-ai-outlines"><span>AI Outlines</span><span class="pref-val">' + (state.showAiOutlines ? "On" : "Off") + "</span></button>" +
      '<div class="pref-divider" aria-hidden="true"></div><button type="button" class="pref-server-row" data-tv-focusable data-action="open-server-splash">' +
      '<span class="pref-server-meta"><span class="pulse-dot ' + (state.connOffline ? "amber" : "green") + '"></span><span class="pref-server-addr">Server • ' + esc(state.serverDisplay) + '</span></span><span class="pref-server-cta">Switch Server</span></button>' +
      '<div class="pref-version-footer" id="tvPrefsVersion"><div>Sauron NVR TV ' + esc(TV_APP_VERSION) + (sv ? " • Server " + esc(sv) : "") + '</div><div class="pref-version-sub">UbhiTS / sauron-nvr</div></div>';
  }
  function renderServerSplashScreen(preserveInput) {
    if (!els.serverSplashScreen) return;
    if (!state.serverSplashOpen) { addClass(els.serverSplashScreen, "hidden"); return; }
    removeClass(els.serverSplashScreen, "hidden");
    var prevInp = preserveInput ? byId("tvServerAddrInput") : null, inpVal = (prevInp && prevInp.value) ? prevInp.value : state.serverDisplay;
    var discHtml = state.discoveredServers.length ? state.discoveredServers.map(function (srv) {
      return '<div class="server-found-row"><div class="server-found-info"><div class="server-found-title"><span class="pulse-dot"></span><span>' + esc(srv.name) + '</span><span class="server-lan-badge">Trusted LAN</span></div><div class="server-found-sub">' + esc(srv.display) + " • " + esc(srv.cameraCount != null ? srv.cameraCount + " Cameras" : "Ready") + '</div></div><button type="button" class="tv-btn primary" data-tv-focusable data-action="connect-discovered-server" data-url="' + esc(srv.url) + '">Connect</button></div>';
    }).join("") : '<div class="server-found-row" style="background:rgba(255,255,255,0.04);box-shadow:none"><div class="server-found-info"><div class="server-found-title"><span>' + (state.serverScanning ? "Scanning local network..." : "No auto-discovered server responded yet") + '</span></div><div class="server-found-sub">Enter your Sauron NVR IP address and port below (e.g. 192.168.1.100:8090)</div></div></div>';
    els.serverSplashScreen.innerHTML =
      (state.serverConnected ? '<div class="splash-top-nav"><button type="button" class="tv-btn ghost-util" data-tv-focusable data-action="disconnect-server">Disconnect</button><button type="button" class="tv-btn ghost-util" data-tv-focusable data-action="close-server-splash">← Back to Video</button></div>' : "") +
      '<div class="splash-shell"><div class="splash-brand"><div class="splash-eye-wrap"><img class="splash-eye-img" id="splashEyeImg" src="./assets/sauron-eye-logo.png" alt="Eye of Sauron" />' +
      svgTag("120 74", '<defs><radialGradient id="sauronIris" cx="50%" cy="50%" r="50%"><stop offset="0%" stop-color="#fef08a"/><stop offset="36%" stop-color="#f59e0b"/><stop offset="72%" stop-color="#ea580c"/><stop offset="100%" stop-color="#7f1d1d"/></radialGradient></defs><path d="M6 37C22 14 41 6 60 6C79 6 98 14 114 37C98 60 79 68 60 68C41 68 22 60 6 37Z" fill="url(#sauronIris)"/><path d="M60 13.5C65.2 24 65.2 50 60 60.5C54.8 50 54.8 24 60 13.5Z" fill="#050507" stroke="#fef08a" stroke-width="1.2"/>', "splash-eye-svg") +
      '</div><div class="splash-wordmark">SAURON</div><div class="splash-subtitle">Connect to your Sauron NVR</div></div><div class="splash-panel">' +
      (state.serverStatusMsg ? '<div class="splash-status-msg ' + (state.serverStatusOk ? "is-ok" : "") + '">' + esc(state.serverStatusMsg) + "</div>" : "") +
      '<div class="server-section"><div class="server-sec-head"><span class="server-sec-label">Auto-Discovered Local Servers</span><button type="button" class="tv-btn ghost-util" style="height:40px;padding:0 12px;font-size:13.5px" data-tv-focusable data-action="rescan-server">' + (state.serverScanning ? "Scanning LAN…" : "↻ Rescan") + "</button></div>" + discHtml + "</div>" +
      '<div class="server-section"><div class="server-sec-head"><span class="server-sec-label">Manual Server Address (Cross-VLAN)</span></div><div class="server-manual-row"><input type="text" class="server-input" id="tvServerAddrInput" value="' + esc(inpVal) + '" placeholder="192.168.1.100:8090" aria-label="Sauron Server IP and Port" /><button type="button" class="tv-btn" data-tv-focusable data-action="connect-manual-server">Connect</button></div></div></div>' +
      '<div class="splash-version-footer" id="tvSplashVersion">Sauron NVR · ' + esc(TV_APP_VERSION) + "</div></div>";
    var eyeImg = byId("splashEyeImg"), eyeSvg = els.serverSplashScreen.querySelector(".splash-eye-svg");
    if (eyeImg && eyeSvg) eyeImg.addEventListener("error", function () { eyeImg.style.display = "none"; eyeSvg.style.display = "block"; });
  }
  function renderSearchDrawer() {
    if (!state.searchOpen) {
      abortReq(reqs.search); reqs.search = null;
      addClass(els.searchDrawer, "hidden"); els.searchDrawer.innerHTML = ""; return;
    }
    removeClass(els.searchDrawer, "hidden");
    var clips = (state.searchEvents.length ? state.searchEvents : state.timelineEvents.slice(-60).reverse()).filter(function (ev) {
      if (state.searchPersonId && ev.personId !== state.searchPersonId) return false;
      if (state.searchCategory === "all") return true;
      return state.searchCategory === "person" ? (ev.category === "person" || ev.category === "face") : (ev.category === state.searchCategory);
    });
    els.searchDrawer.innerHTML =
      '<div class="search-top-row"><div class="search-faces-strip">' +
      state.people.map(function (p) { return '<button type="button" class="face-pill ' + (state.searchPersonId === p.id ? "active" : "") + '" data-tv-focusable data-action="filter-person" data-person-id="' + esc(p.id) + '">' + (p.avatar ? '<img src="' + esc(p.avatar) + '" alt="" />' : "") + "<span>" + esc(p.shortName) + "</span></button>"; }).join("") +
      '</div><div class="search-objects-strip">' +
      [["all", "All"], ["person", "People"], ["vehicle", "Cars"], ["package", "Packages"], ["pet", "Pets"], ["motion", "Motion"]].map(function (c) {
        return '<button type="button" class="tv-btn ghost-util ' + (state.searchCategory === c[0] ? "active" : "") + '" style="height:44px;padding:0 15px;font-size:14px" data-tv-focusable data-action="filter-cat" data-cat="' + c[0] + '">' + c[1] + "</button>";
      }).join("") + '<button type="button" class="tv-btn ghost-util" style="height:44px;min-width:44px;padding:0 12px;font-size:15px" data-tv-focusable data-action="close-search" aria-label="Close Search">✕</button></div></div>' +
      '<div class="search-clips-rail" id="searchClipsRail">' +
      (clips.length ? clips.map(function (ev) {
        return '<button type="button" class="clip-tile" data-tv-focusable data-action="play-search-clip" data-event-id="' + esc(ev.id) + '"><div class="clip-tile-img-wrap">' + (ev.thumbnail ? '<img src="' + esc(ev.thumbnail) + '" alt="" />' : "") + '<span class="clip-tile-dur">' + formatDur(ev.durationSec) + '</span></div><div class="clip-tile-meta"><div class="clip-tile-title">' + esc(ev.title) + '</div><div class="clip-tile-sub">' + esc(ev.cameraName + " • " + ev.timeStr) + "</div></div></button>";
      }).join("") : '<div style="padding:26px 12px;color:rgba(148,163,184,0.85);font-size:14.5px">No recorded events match this filter yet.</div>') + "</div>";
  }

  function computeExportDerived() {
    var cam = getCam(state.exportCamId) || getVisibleCameras()[0] || { id: "cam", name: "Camera", mainStream: "cam" }, day = state.selectedDateIso;
    var fs = clampNum(Math.floor(state.exportFromSec), 0, 86395), ts = clampNum(Math.floor(state.exportToSec), fs + 4, 86399), dur = Math.max(4, ts - fs);
    var estMb = state.exportResult && state.exportResult.sizeBytes ? (state.exportResult.sizeBytes / 1048576).toFixed(1) : (dur * 0.85).toFixed(1);
    var ws = Math.max(30, state.exportWinMaxSec - state.exportWinMinSec), sp = clampNum(((fs - state.exportWinMinSec) / ws) * 100, 0, 92);
    var fn = (state.exportResult && state.exportResult.filename) || (String(cam.name || "Camera").replace(/[^A-Za-z0-9]+/g, "") + "_" + day + "_" + formatSecToTime24File(fs) + "_to_" + formatSecToTime24File(ts) + ".mp4");
    return {
      cam: cam, exportDir: state.exportDir || "/data/saved", fromClock: formatSecToTime12Sec(fs), toClock: formatSecToTime12Sec(ts),
      dateFull: formatIsoFull(day), dur: dur, estMb: estMb, startPct: sp, widthPct: clampNum((dur / ws) * 100, 6, 100 - sp), fileName: fn,
      cta: state.exportTransferring ? "Exporting Clip..." : ("Save " + estMb + " MB Clip")
    };
  }
  function exportStatusHtml(d) {
    if (state.exportError) return '<div class="splash-status-msg">' + esc(state.exportError) + "</div>";
    if (state.exportResult) return '<div class="export-progress-row"><strong style="font-size:14.5px;color:#6ee7b7">Clip Ready &amp; Saved</strong><div style="font-size:12.5px;color:rgba(203,213,225,0.88);margin-top:3px">' + esc(state.exportResult.savedPath || (d.exportDir + "/" + d.fileName)) + " (" + d.estMb + " MB)</div></div>";
    return "";
  }
  function patchExportModalInPlace() {
    if (!byId("exportRangeSummary")) { renderExportModal(); return; }
    var d = computeExportDerived();
    setText("exportRangeSummary", d.dateFull + " • " + d.fromClock + " → " + d.toClock);
    setText("exportRangeSize", d.dur + "s • " + d.estMb + " MB");
    setText("exportFileName", d.fileName); setText("exportFromReadout", d.fromClock); setText("exportToReadout", d.toClock);
    var tw = byId("exportTrimWin"); if (tw) { tw.style.left = d.startPct.toFixed(1) + "%"; tw.style.width = d.widthPct.toFixed(1) + "%"; }
    var sb = byId("exportStatusBox"); if (sb) sb.innerHTML = exportStatusHtml(d);
    var rb = byId("exportRunBtn"); if (rb) { rb.textContent = d.cta; rb.disabled = state.exportTransferring; }
  }
  function renderExportModal() {
    if (!state.exportOpen) { addClass(els.exportModal, "hidden"); return; }
    removeClass(els.exportModal, "hidden");
    var d = computeExportDerived();
    var snapUrl = (state.frameBank && state.frameBank.getUrl(d.cam.id)) || (state.serverUrl + "/api/stream/snapshot?src=" + encodeURIComponent(d.cam.subStream || d.cam.mainStream || d.cam.id) + "&w=480");
    els.exportModal.innerHTML =
      '<div class="export-card"><div class="export-head"><h2>Save Video Clip</h2><button type="button" class="tv-btn ghost-util" style="height:44px;padding:0 16px" data-tv-focusable data-action="close-export">✕ Close</button></div>' +
      '<div class="export-grid"><div class="export-col-left"><div class="export-thumb-box"><img src="' + esc(snapUrl) + '" alt="' + esc(d.cam.name) + '" /></div>' +
      '<div class="export-range-banner"><span class="export-range-clock" id="exportRangeSummary">' + esc(d.dateFull + " • " + d.fromClock + " → " + d.toClock) + '</span><span class="export-range-size" id="exportRangeSize">' + d.dur + "s • " + d.estMb + " MB</span></div>" +
      '<div class="export-filename" id="exportFileName">' + esc(d.fileName) + '</div><div class="export-trim-bar"><div class="export-trim-window" id="exportTrimWin" style="left:' + d.startPct.toFixed(1) + "%;width:" + d.widthPct.toFixed(1) + '%"></div></div>' +
      '<div class="export-clock-grid"><div class="export-clock-ctrl"><span class="export-clock-lbl is-from">From</span><div class="export-clock-row"><button type="button" class="export-nudge-btn" data-tv-focusable data-action="trim-from" data-delta="-5">−5s</button><span class="export-clock-val" id="exportFromReadout">' + esc(d.fromClock) + '</span><button type="button" class="export-nudge-btn" data-tv-focusable data-action="trim-from" data-delta="5">+5s</button></div></div>' +
      '<div class="export-clock-ctrl"><span class="export-clock-lbl is-to">To</span><div class="export-clock-row"><button type="button" class="export-nudge-btn" data-tv-focusable data-action="trim-to" data-delta="-5">−5s</button><span class="export-clock-val" id="exportToReadout">' + esc(d.toClock) + '</span><button type="button" class="export-nudge-btn" data-tv-focusable data-action="trim-to" data-delta="5">+5s</button></div></div></div></div>' +
      '<div class="export-col-right"><div class="export-dest-info"><strong>NVR Protected Storage</strong><span>' + esc(d.exportDir) + " • Lossless -c copy trim • Immune to auto-pruning</span></div>" +
      '<div id="exportStatusBox">' + exportStatusHtml(d) + '</div><div style="margin-top:auto;display:-webkit-flex;display:flex;-webkit-justify-content:flex-end;justify-content:flex-end"><button type="button" class="tv-btn emerald" id="exportRunBtn" data-tv-focusable data-action="run-export" ' + (state.exportTransferring ? "disabled" : "") + ">" + esc(d.cta) + "</button></div></div></div></div>";
  }
  function runRealExport() {
    if (state.exportTransferring) return;
    var cam = getCam(state.exportCamId) || getVisibleCameras()[0]; if (!cam) return;
    state.exportTransferring = true; state.exportError = ""; state.exportResult = null; patchExportModalInPlace();
    apiRequest(state.serverUrl, "/api/v1/export", {
      method: "POST", timeoutMs: 60000,
      json: { cameraId: cam.id, date: state.selectedDateIso, startSec: Math.floor(state.exportFromSec), endSec: Math.floor(state.exportToSec), destination: "saved" }
    }, function (err, res) {
      state.exportTransferring = false;
      if (err || !res) { state.exportError = (err && err.message) || "Export failed - check that recorded segments exist for this time range."; patchExportModalInPlace(); return; }
      state.exportResult = { id: res.id || "", filename: res.filename || "clip.mp4", sizeBytes: Number(res.sizeBytes || 0), savedPath: res.savedPath || "" };
      patchExportModalInPlace(); showToast("Saved clip to NVR storage", "");
    });
  }

  /* Chrome Sync, Perf HUD & Single-Pass 10-Foot Focus */
  function renderPerfHud() {
    if (!els.perfHud) return;
    if (!state.perfHudOpen) { addClass(els.perfHud, "hidden"); return; }
    removeClass(els.perfHud, "hidden");
    var s = perf.snapshot();
    els.perfHud.innerHTML = '<div class="perf-hud-title">Sauron TV Perf (' + esc(s.version) + " • " + esc(s.layout) + " " + esc(s.mode) + ")</div><div>Click p50/p95/max: " + s.clickP50Ms + " / " + s.clickP95Ms + " / " + s.clickMaxMs + " ms</div><div>API p50/p95: " + s.apiP50Ms + " / " + s.apiP95Ms + " ms • XHRs: " + s.activeXhrs + " (grid " + s.gridXhrs + ")</div><div>Grid swaps: " + s.gridSwaps + " • 304: " + s.snap304 + " • fail/to: " + s.gridFails + "/" + s.gridTimeouts + "</div><div>Blobs: " + s.warmBlobs + " • Stalls/Reconn: " + s.streamStalls + "/" + s.streamReconnects + "</div>";
  }
  function closePopovers() { state.calendarPopoverOpen = state.camerasPopoverOpen = state.prefsPopoverOpen = false; }
  function renderExitModal() {
    if (!els.exitModal) return;
    if (!state.exitModalOpen) { addClass(els.exitModal, "hidden"); return; }
    removeClass(els.exitModal, "hidden");
    if (byId("exitStayBtn")) return;
    els.exitModal.innerHTML =
      '<div class="exit-card">' +
        '<img class="exit-logo" src="./assets/sauron-eye-logo.png" alt="">' +
        '<h2 class="exit-title">Exit Sauron NVR?</h2>' +
        '<p class="exit-version">Sauron TV ' + esc(TV_APP_VERSION) + '</p>' +
        '<div class="exit-actions">' +
          '<button type="button" class="tv-btn" id="exitStayBtn" data-tv-focusable data-action="close-exit-modal">Stay</button>' +
          '<button type="button" class="tv-btn danger" id="exitConfirmBtn" data-tv-focusable data-action="confirm-exit-app">Exit App</button>' +
        '</div>' +
      '</div>';
  }
  function openExitModal() {
    if (state.exitModalOpen) return;
    state.exitModalOpen = true;
    hideEventHoverCard(true);
    syncAllOverlays();
  }
  function closeExitModal() {
    if (!state.exitModalOpen) return;
    state.exitModalOpen = false;
    syncAllOverlays();
  }
  function confirmExitApp() {
    var exited = (window.SauronWebOS && window.SauronWebOS.exitApp) ? window.SauronWebOS.exitApp() : false;
    if (exited) resetConnection();
    else {
      state.exitModalOpen = false;
      syncAllOverlays();
      showToast("Close this browser tab to exit", "amber");
    }
  }
  function syncChromeClasses() {
    syncSoloNav();
    setClass(els.tvScreen, "bar-hidden", state.barHidden);
    setClass(els.summonBarPill, "hidden", !state.barHidden || state.exitModalOpen || state.searchOpen || state.exportOpen || state.serverSplashOpen || !state.cameras.length);
    syncGridSchedulerPause();
  }
  function syncAllOverlays() {
    syncChromeClasses(); renderCalendarPopover(); renderCamerasPopover(); renderDisplayPrefsPopover(); renderSearchDrawer(); renderExportModal(); renderExitModal();
    setClass(els.cinemaBar.querySelector('[data-action="toggle-calendar"]'), "active", state.calendarPopoverOpen);
    setClass(els.cinemaBar.querySelector('[data-action="toggle-cameras"]'), "active", state.camerasPopoverOpen);
    setClass(els.cinemaBar.querySelector('[data-action="toggle-display-prefs"]'), "active", state.prefsPopoverOpen);
    ensureFocus();
  }
  function togglePopover(which) {
    var wasH = state.barHidden, next = !state[which];
    closePopovers(); state[which] = next;
    if (next) state.barHidden = false;
    if (wasH && (!state.barBuilt || state.barDirty)) { syncChromeClasses(); renderCinemaBar(); }
    hideEventHoverCard(true); syncAllOverlays();
    if (which === "camerasPopoverOpen" && state.camerasPopoverOpen) fetchServerLayoutPrefs(true);
    if (which === "calendarPopoverOpen" && state.calendarPopoverOpen && state.daysDirty) fetchRecordedDays();
  }
  function showCinemaBarFast() {
    state.barHidden = false;
    if (state.mode === "live" && !state.timelineManualPan) state.timelineWinStartSec = centerWindowStart(nowSecOfDay(), state.timelineWindowSec);
    syncChromeClasses();
    if (!state.barBuilt || state.barDirty) renderCinemaBar(); else { refreshTrackRect(); patchTimelineTrackOnly(); }
    ensureFocus(); revalidateTimelineInBg(false);
    if (state.daysDirty) fetchRecordedDays();
  }
  function hideCinemaBarFast() { hideEventHoverCard(true); closePopovers(); state.barHidden = true; syncAllOverlays(); }
  function getFocusScope() {
    return state.exitModalOpen ? els.exitModal : state.serverSplashOpen ? els.serverSplashScreen : state.exportOpen ? els.exportModal : state.searchOpen ? els.searchDrawer : state.calendarPopoverOpen ? els.calendarPopover : state.camerasPopoverOpen ? els.camerasPopover : state.prefsPopoverOpen ? els.displayPrefsPopover : els.tvScreen;
  }
  function setFocus(el) {
    if (!el || !el.hasAttribute("data-tv-focusable")) return;
    if (state.focusedEl && state.focusedEl !== el) removeClass(state.focusedEl, "tv-focused");
    state.focusedEl = el; addClass(el, "tv-focused");
    if (closestEl(el, ".search-clips-rail")) { try { el.scrollIntoView(false); } catch (_) {} }
  }
  function ensureFocus() {
    var scope = getFocusScope();
    if (state.focusedEl && scope.contains(state.focusedEl) && !state.focusedEl.disabled && !closestEl(state.focusedEl, ".hidden") && (!state.barHidden || !closestEl(state.focusedEl, ".cinema-bar"))) { setFocus(state.focusedEl); return; }
    if (state.exitModalOpen) { var sb = byId("exitStayBtn"); if (sb) { setFocus(sb); return; } }
    if (state.serverSplashOpen) { var p = els.serverSplashScreen.querySelector('[data-action="connect-discovered-server"]'); if (p) { setFocus(p); return; } }
    var all = scope.querySelectorAll("[data-tv-focusable]");
    for (var i = 0; i < all.length; i++) if (!all[i].disabled && !closestEl(all[i], ".hidden") && (!state.barHidden || !closestEl(all[i], ".cinema-bar"))) { setFocus(all[i]); return; }
  }
  function moveFocus(dir) {
    var scope = getFocusScope(), all = scope.querySelectorAll("[data-tv-focusable]"), items = [], cur = null, i;
    for (i = 0; i < all.length; i++) {
      var el = all[i]; if (el.disabled || closestEl(el, ".hidden") || (state.barHidden && closestEl(el, ".cinema-bar"))) continue;
      var r = el.getBoundingClientRect(); if (r.width > 0 && r.height > 0) { var it = { el: el, rect: r }; items.push(it); if (el === state.focusedEl) cur = it; }
    }
    if (!items.length) return false;
    if (!cur) { setFocus(items[0].el); return true; }
    var cx = cur.rect.left + cur.rect.width / 2, cy = cur.rect.top + cur.rect.height / 2, best = null, bestSc = Infinity;
    for (i = 0; i < items.length; i++) {
      var c = items[i]; if (c === cur) continue;
      var dx = c.rect.left + c.rect.width / 2 - cx, dy = c.rect.top + c.rect.height / 2 - cy, p = 0, x = 0;
      if (dir === "up") { if (dy >= -4) continue; p = -dy; x = Math.abs(dx); }
      else if (dir === "down") { if (dy <= 4) continue; p = dy; x = Math.abs(dx); }
      else if (dir === "left") { if (dx >= -4) continue; p = -dx; x = Math.abs(dy); }
      else if (dir === "right") { if (dx <= 4) continue; p = dx; x = Math.abs(dy); }
      if (p + x * 2.4 < bestSc) { bestSc = p + x * 2.4; best = c.el; }
    }
    if (best) { setFocus(best); return true; }
    return false;
  }

  /* Optimistic <16ms Action Dispatcher (Zero Blocking XHR Before Paint!) */
  function commitCameraViewChange(focusSel) {
    applyTimelineFromCache(state.selectedDateIso);
    reconcileVideoStage(false);
    state.barDirty = true;
    if (!state.barHidden) renderCinemaBar();
    if (state.camerasPopoverOpen) renderCamerasPopover();
    if (focusSel) { var rf = els.camerasPopover.querySelector(focusSel); if (rf && !rf.disabled) setFocus(rf); }
    else ensureFocus();
    revalidateTimelineInBg(false);
  }
  function nudgeExport(isFrom, delta) {
    if (isFrom) { state.exportFromSec = clampNum(state.exportFromSec + delta, 0, state.exportToSec - 4); if (state.exportFromSec < state.exportWinMinSec) state.exportWinMinSec = Math.max(0, state.exportFromSec - 15); }
    else { state.exportToSec = clampNum(state.exportToSec + delta, state.exportFromSec + 4, 86399); if (state.exportToSec > state.exportWinMaxSec) state.exportWinMaxSec = Math.min(86399, state.exportToSec + 15); }
    state.exportResult = null; state.exportError = ""; patchExportModalInPlace();
  }

  function handleAction(act, el) {
    if (!act) return;
    perf.markClick(act);
    switch (act) {
      case "tap-camera": {
        if (state.calendarPopoverOpen || state.camerasPopoverOpen || state.prefsPopoverOpen) { closePopovers(); syncAllOverlays(); break; }
        var cid = getAttr(el, "data-cam-id") || getZoomCamId();
        if (state.selectedCamIds.length > 1) {
          openSolo(cid); commitCameraViewChange(null);
        } else if (getZoom(cid).scale > 1.05) {
          resetCamZoom(cid);
        } else if (state.cameras.length > 1) {
          returnToGrid();
        }
        break;
      }
      case "cycle-camera": if (isSingleCam()) cycleCamera(Number(getAttr(el, "data-dir"))); break;
      case "solo-light": case "solo-siren":
        warningAction(act.slice(5), el); break;
      case "refresh-cameras": hydrateFromServer(function () { showToast(state.cameras.length ? state.cameras.length + " cameras loaded" : "No cameras added yet", "cyan"); }); break;
      case "toggle-calendar": togglePopover("calendarPopoverOpen"); break;
      case "toggle-cameras": togglePopover("camerasPopoverOpen"); break;
      case "toggle-display-prefs": togglePopover("prefsPopoverOpen"); break;
      case "close-popovers": closePopovers(); syncAllOverlays(); break;
      case "step-day": {
        var nextDay = adjacentDay(Number(getAttr(el, "data-delta")));
        if (nextDay) selectRecordedDay(nextDay);
        break;
      }
      case "select-day": selectRecordedDay(getAttr(el, "data-iso")); break;
      case "cycle-tv-stream": {
        if (window.SauronTvStream && window.SauronTvStream.isLegacyChromiumWebOS()) { state.tvStreamMode = "hls"; saveTvState(); renderDisplayPrefsPopover(); showToast("TV Stream: 4K HLS (Hardware Native)", "cyan"); break; }
        state.tvStreamMode = state.tvStreamMode === "hls" ? "mse" : "hls"; saveTvState();
        reconcileVideoStage(true); renderDisplayPrefsPopover();
        showToast("TV Stream: " + (state.tvStreamMode === "hls" ? "4K HLS" : "4K MSE"), "cyan");
        break;
      }
      case "toggle-solo-sound":
        state.startSoloWithSound = !state.startSoloWithSound;
        saveTvState();
        setClass(el, "is-active", state.startSoloWithSound);
        el.setAttribute("aria-checked", String(state.startSoloWithSound));
        el.querySelector(".pref-val").textContent = state.startSoloWithSound ? "On" : "Off";
        break;
      case "toggle-ai-outlines": state.showAiOutlines = !state.showAiOutlines; saveTvState(); reconcileVideoStage(false); renderDisplayPrefsPopover(); break;
      case "open-server-splash":
        closePopovers(); state.searchOpen = state.exportOpen = false; state.serverStatusMsg = ""; state.serverSplashOpen = true;
        syncAllOverlays(); renderServerSplashScreen(false); scanLanServers(); break;
      case "close-server-splash": if (state.serverConnected) { abortLanScans(); state.serverSplashOpen = false; syncChromeClasses(); renderServerSplashScreen(false); ensureFocus(); } break;
      case "disconnect-server": disconnectServer(); showToast("Disconnected from Sauron NVR", "amber"); break;
      case "rescan-server": scanLanServers(); break;
      case "connect-discovered-server": connectAndEnter(getAttr(el, "data-url") || DEFAULT_SERVER); break;
      case "connect-manual-server": { var inp = byId("tvServerAddrInput"), v = inp ? trimStr(inp.value) : ""; state.serverDisplay = displayHostFromUrl(v) || state.serverDisplay; connectAndEnter(v); break; }
      case "preferred-grid": {
        var pref = getAttr(el, "data-layout");
        if (["4", "9", "16"].indexOf(pref) < 0) break;
        state.preferredGrid = pref;
        if (state.eventFocus) state.eventFocus.label = LAYOUT_NAMES[pref];
        saveTvState();
        forEachNode(els.camerasPopover.querySelectorAll('[data-action="preferred-grid"]'), function (button) {
          button.setAttribute("aria-pressed", getAttr(button, "data-layout") === pref ? "true" : "false");
        });
        setFocus(el);
        setText("cbExitEventFocusBtn", "← Back to " + LAYOUT_NAMES[pref]);
        break;
      }
      case "preset-layout": {
        state.eventFocus = null;
        var tk = getAttr(el, "data-layout"); if (!LAYOUT_NAMES[tk]) break;
        if (tk === "1") {
          openSolo(state.selectedCamIds[0] || (state.sortedCameras[0] && state.sortedCameras[0].id));
        } else { state.layoutPreset = tk; var rest = getSavedCams(tk); state.layoutCameraSets[tk] = rest.slice(); setSelectedCameras(rest); }
        commitCameraViewChange('[data-action="preset-layout"][data-layout="' + tk + '"]'); break;
      }
      case "select-all-cams": {
        var fk = getActiveLayoutKey(), fcap = Number(fk), filled = state.selectedCamIds.slice(0, fcap);
        for (var fi = 0; fi < state.sortedCameras.length && filled.length < fcap; fi++) if (filled.indexOf(state.sortedCameras[fi].id) === -1) filled.push(state.sortedCameras[fi].id);
        saveCameraOrder(filled); commitCameraViewChange(null); break;
      }
      case "move-cam-slot": {
        var mc = getAttr(el, "data-cam-id"), md = Number(getAttr(el, "data-dir") || 0), ma = state.selectedCamIds.slice(), mi = ma.indexOf(mc), mn = mi + md;
        if (mi === -1 || mn < 0 || mn >= ma.length) break;
        var tmp = ma[mi]; ma[mi] = ma[mn]; ma[mn] = tmp;
        saveCameraOrder(ma); reconcileVideoStage(false); renderCamerasPopover();
        var nd = (md < 0 && mn === 0) ? "1" : (md > 0 && mn === ma.length - 1) ? "-1" : String(md);
        forEachNode(els.camerasPopover.querySelectorAll('[data-action="move-cam-slot"]'), function (b) { if (getAttr(b, "data-cam-id") === mc && getAttr(b, "data-dir") === nd && !b.disabled) setFocus(b); });
        break;
      }
      case "toggle-cam": {
        var tcid = getAttr(el, "data-cam-id"), ak = getActiveLayoutKey(), cap = Number(ak), arr = state.selectedCamIds.slice(), ix = arr.indexOf(tcid);
        if (ak === "1") { if (ix === -1) { openSolo(tcid); commitCameraViewChange(null); } break; }
        if (ix !== -1) { if (arr.length <= 1) { showToast("Keep at least 1 camera selected", "amber"); break; } arr.splice(ix, 1); }
        else { if (arr.length >= cap) { showToast(LAYOUT_NAMES[ak] + " holds up to " + cap + " cameras - uncheck one to swap", "amber"); break; } arr.push(tcid); }
        saveCameraOrder(arr); commitCameraViewChange(null); break;
      }
      case "pan-timeline": panTimelineWindow(Number(getAttr(el, "data-dir") || 0)); break;
      case "set-tl-zoom": {
        var nw = Number(getAttr(el, "data-win") || 86400);
        setTimelineZoom(nw, centerWindowStart(state.mode === "live" ? nowSecOfDay() : state.playheadSec, nw));
        ensureFocus(); break;
      }
      case "toggle-search": closePopovers(); state.exportOpen = false; state.searchOpen = !state.searchOpen; syncAllOverlays(); if (state.searchOpen) lazyLoadSearchData(); break;
      case "close-search": state.searchOpen = false; syncAllOverlays(); break;
      case "filter-person": { var pid = getAttr(el, "data-person-id"); state.searchPersonId = state.searchPersonId === pid ? null : pid; renderSearchDrawer(); ensureFocus(); break; }
      case "filter-cat": state.searchCategory = getAttr(el, "data-cat"); renderSearchDrawer(); ensureFocus(); break;
      case "play-search-clip": {
        var ev = findIn(state.searchEvents.length ? state.searchEvents : state.timelineEvents, function (x) { return x.id === getAttr(el, "data-event-id"); });
        if (!ev) break;
        state.selectedDateIso = state.playbackDateIso = ev.dateIso || todayIso();
        if (ev.cameraId && getCam(ev.cameraId)) openSolo(ev.cameraId);
        state.mode = "playback"; state.frameIndex = 0; state.frameStepping = false; state.playheadSec = ev.startSec;
        state.timelineWinStartSec = centerWindowStart(ev.startSec, state.timelineWindowSec); state.timelineManualPan = false;
        state.playing = true; state.searchOpen = false; state.barHidden = false;
        applyTimelineFromCache(state.selectedDateIso); syncChromeClasses(); renderSearchDrawer();
        if (!reconcileVideoStage(false)) syncPlaybackSeek();
        renderCinemaBar(); ensureFocus(); revalidateTimelineInBg(false); showToast(ev.title + " • " + ev.timeStr, "amber"); break;
      }
      case "reset-zoom": resetCamZoom(getAttr(el, "data-cam-id")); break;
      case "close-exit-modal": closeExitModal(); break;
      case "confirm-exit-app": confirmExitApp(); break;
      case "open-export": {
        closePopovers(); state.searchOpen = false;
        var ec = getVisibleCameras()[0] || state.cameras[0]; state.exportCamId = ec ? ec.id : "";
        var ctr = state.mode === "playback" ? Math.floor(state.playheadSec) : Math.max(30, nowSecOfDay() - 36);
        state.exportFromSec = clampNum(ctr - 10, 0, 86360); state.exportToSec = Math.min(86399, state.exportFromSec + 36);
        state.exportWinMinSec = Math.max(0, state.exportFromSec - 30); state.exportWinMaxSec = Math.min(86399, state.exportToSec + 30);
        state.exportResult = null; state.exportError = ""; state.exportOpen = true;
        syncAllOverlays(); break;
      }
      case "close-export": state.exportOpen = false; syncAllOverlays(); break;
      case "trim-from": nudgeExport(true, Number(getAttr(el, "data-delta") || 0)); break;
      case "trim-to": nudgeExport(false, Number(getAttr(el, "data-delta") || 0)); break;
      case "run-export": runRealExport(); break;
      case "hide-bar": hideCinemaBarFast(); break;
      case "show-bar": showCinemaBarFast(); break;
      case "jump-live": enterLiveToday("Today • Live"); break;
      case "toggle-audio":
        if (el === byId("soloSpeaker") && !soloButtonVisible(el)) break;
        if (!isSingleCam() || !canListen(getCam(state.selectedCamIds[0]))) break;
        state.audioMuted = !state.audioMuted;
        if (state.player) state.player.setMuted(state.audioMuted);
        updateAudioButtonUi(); showToast(state.audioMuted ? "Audio Muted" : "Audio On", state.audioMuted ? "amber" : "cyan"); break;
      case "exit-event-focus": exitEventFocus(false); break;
      case "focus-hover-event": enterEventFocus([Number(getAttr(el, "data-ev-idx"))]); break;
      case "toggle-play":
        if (state.mode === "live") {
          state.mode = "playback"; state.playbackDateIso = state.selectedDateIso; state.timelineManualPan = false;
          state.playheadSec = Math.max(0, nowSecOfDay() - 60); state.timelineWinStartSec = centerWindowStart(state.playheadSec, state.timelineWindowSec);
          state.frameIndex = 0; state.frameStepping = false; state.playing = true;
          reconcileVideoStage(false); if (!state.barHidden) renderCinemaBar();
        } else {
          state.playing = !state.playing; if (state.playing) { state.frameStepping = false; state.frameIndex = 0; }
          if (state.player) state.player.setPlaying(state.playing);
          setText("cbPlayBtn", state.playing ? "❚❚" : "▶");
        }
        break;
      case "scrub": scrubBySec(Number(getAttr(el, "data-delta") || 0)); break;
      case "step-frame": stepFrame(Number(getAttr(el, "data-delta") || 1)); break;
      case "cycle-speed": {
        var sp = [0.5, 1, 2, 4, 8]; state.speed = sp[(sp.indexOf(state.speed) + 1) % 5];
        if (state.player) state.player.setSpeed(state.speed);
        setText("cbSpeedBtn", state.speed + "×"); break;
      }
    }
  }

  function stepTimelineOrZoom(dir) {
    if (state.serverSplashOpen || state.exitModalOpen) return;
    if (state.searchOpen) { var r = byId("searchClipsRail"); if (r) r.scrollLeft += dir * 240; return; }
    if (state.exportOpen) { nudgeExport(false, dir * 5); return; }
    var cid = getZoomCamId();
    if (isSingleCam() && getZoom(cid).scale > 1.05) { var z = getZoom(cid); setZoom(cid, z.scale + dir * 0.45, z.cx, z.cy); applyZoomInPlace(cid, false); return; }
    scrubBySec(dir * Math.max(10, Math.round(state.timelineWindowSec * 0.015)));
  }

  function handleRemote(cmd) {
    if (cmd === "BACK" && dismissWarnings(soloVisit)) return;
    if ((state.exitModalOpen || state.serverSplashOpen) && ["UP", "DOWN", "LEFT", "RIGHT", "OK", "BACK"].indexOf(cmd) === -1) return;
    var cid = getZoomCamId(), onVid = !hasOverlayOpen();
    function panZ(dx, dy) { var z = getZoom(cid); if (!onVid || !isSingleCam() || z.scale <= 1.05) return false; setZoom(cid, z.scale, z.cx + dx * (14 / z.scale), z.cy + dy * (14 / z.scale)); applyZoomInPlace(cid, false); return true; }
    switch (cmd) {
      case "UP": if (!panZ(0, -1)) moveFocus("up"); break;
      case "DOWN": if (!panZ(0, 1) && !moveFocus("down") && onVid && state.barHidden && state.cameras.length) { showCinemaBarFast(); setFocus(els.cinemaBar.querySelector("[data-tv-focusable]")); } break;
      case "LEFT": case "RIGHT": {
        var dir = cmd === "LEFT" ? -1 : 1;
        if (panZ(dir, 0)) break;
        if (onVid && isSingleCam() && state.barHidden) cycleCamera(dir);
        else moveFocus(cmd === "LEFT" ? "left" : "right");
        break;
      }
      case "OK": if (state.focusedEl) handleAction(getAttr(state.focusedEl, "data-action"), state.focusedEl); break;
      case "DATE": handleAction("toggle-calendar", null); break;
      case "SEARCH": handleAction("toggle-search", null); break;
      case "EXPORT": handleAction("open-export", null); break;
      case "TIMELINE": if (state.barHidden) showCinemaBarFast(); else hideCinemaBarFast(); break;
      case "HOME":
        closePopovers(); state.searchOpen = state.exportOpen = false;
        selectPreferredGrid();
        syncAllOverlays(); enterLiveToday(null); break;
      case "CH_UP": case "CH_DOWN": cycleCamera(cmd === "CH_UP" ? 1 : -1); break;
      case "BACK":
        if (state.exitModalOpen) closeExitModal();
        else if (state.serverSplashOpen) {
          if (state.serverConnected) handleAction("close-server-splash", null);
          else openExitModal();
        }
        else if (state.exportOpen) handleAction("close-export", null);
        else if (state.searchOpen) handleAction("close-search", null);
        else if (state.calendarPopoverOpen || state.camerasPopoverOpen || state.prefsPopoverOpen) handleAction("close-popovers", null);
        else if (isSingleCam() && getZoom(cid).scale > 1.05) resetCamZoom(cid);
        else if (state.cameras.length && (state.eventFocus || getActiveLayoutKey() !== state.preferredGrid ||
          (isSingleCam() && state.cameras.length > 1))) returnToGrid();
        else if (state.mode === "playback") enterLiveToday(null);
        else if (!state.barHidden) hideCinemaBarFast();
        else openExitModal();
        break;
    }
  }

  /* Single Delegated Event Wiring + 24/7 Visibility Lifecycle */
  function setupInteractions() {
    function relPct(r, x, y) { return (!r || r.width <= 0 || r.height <= 0) ? { x: 50, y: 50 } : { x: clampNum(((x - r.left) / r.width) * 100, 0, 100), y: clampNum(((y - r.top) / r.height) * 100, 0, 100) }; }
    function armSuppress() { state.suppressTileClick = true; setTimeout(function () { state.suppressTileClick = false; }, 80); }

    els.cinemaBar.addEventListener("transitionend", function (e) { if (e.target === els.cinemaBar && !state.barHidden) refreshTrackRect(); });
    els.cinemaBar.addEventListener("mousedown", function (e) {
      if (e.button !== 0 || state.barHidden || hasOverlayOpen() || !closestEl(e.target, "#cbTrackWrap")) return;
      e.preventDefault(); e.stopPropagation();
      finishTimelineDrag();
      if (document.activeElement === byId("cbEvLayer")) document.activeElement.blur();
      if (rafState.wheelId) { cancelAnimationFrame(rafState.wheelId); flushTimelineWheelZoom(); }
      hideEventHoverCard(true);
      var r = refreshTrackRect(), win = getVisibleWindowBounds();
      if (!r || r.width <= 0) return;
      var limit = 86400 - win.durSec, head = !!closestEl(e.target, "#cbPlayhead");
      if (state.selectedDateIso === todayIso()) limit = Math.min(limit, Math.max(win.startSec, nowSecOfDay() - win.durSec / 2));
      rafState.drag = { head: head, startX: e.clientX, x: e.clientX, y: e.clientY, rect: r,
        date: state.selectedDateIso, start: win.startSec, span: win.durSec, limit: limit };
      clearTimeout(state.scrubBubbleTimer); state.scrubBubbleVisible = head;
      setClass(byId("cbScrubBubble"), "visible", head);
      if (head) positionPlayheadGpu();
    });
    els.cinemaBar.addEventListener("dblclick", function (e) {
      if (!hasOverlayOpen() && closestEl(e.target, "#cbTrackWrap") && !closestEl(e.target, "#cbPlayhead")) setTimelineZoom(86400, 0);
    });
    function flushTimelineWheelZoom() {
      rafState.wheelId = 0;
      var steps = rafState.wheelSteps, cx = rafState.wheelX;
      rafState.wheelSteps = 0;
      if (!steps || state.barHidden || hasOverlayOpen()) return;
      var t0 = nowMs();
      var r = (rafState.trackRect && rafState.trackRect.width > 0) ? rafState.trackRect : refreshTrackRect();
      if (!r || r.width <= 0) return;
      var win = getVisibleWindowBounds(), curSpan = win.durSec;
      var ratio = clampNum((cx - r.left) / r.width, 0, 1);
      var anchorSec = win.startSec + ratio * curSpan;
      var nextSpan = curSpan, n = Math.min(4, Math.abs(steps)), i;
      for (i = 0; i < n; i++) {
        if (steps < 0) nextSpan = Math.max(60, Math.round(nextSpan * 0.55));
        else nextSpan = nextSpan >= 73440 ? 86400 : Math.min(86400, Math.round(nextSpan / 0.55));
      }
      if (nextSpan === curSpan) return;
      var nextStart = nextSpan >= 86400 ? 0 : clampNum(Math.round(anchorSec - ratio * nextSpan), 0, 86400 - nextSpan);
      setTimelineZoom(nextSpan, nextStart);
      var b = byId("cbScrubBubble");
      if (b) {
        state.scrubBubbleVisible = false;
        setTransform(b, "translate3d(" + clampNum(ratio * r.width, 60, Math.max(60, r.width - 60)).toFixed(1) + "px, 0, 0) translateX(-50%)");
        b.textContent = formatSecToTime12Sec(anchorSec) + " • " + formatSpanLabel(nextSpan);
        addClass(b, "visible"); clearTimeout(state.scrubBubbleTimer);
        state.scrubBubbleTimer = setTimeout(function () { removeClass(byId("cbScrubBubble"), "visible"); }, 1100);
      }
      perf.record("click", { action: "wheel-zoom", ms: Math.round((nowMs() - t0) * 10) / 10 });
    }
    els.cinemaBar.addEventListener("wheel", function (e) {
      if (state.barHidden || hasOverlayOpen() || rafState.drag) return;
      if (!closestEl(e.target, "#cbTrackWrap")) return;
      var dy = typeof e.deltaY === "number" ? e.deltaY : -(e.wheelDelta || 0);
      if (!dy || (typeof e.deltaX === "number" && Math.abs(e.deltaX) > Math.abs(dy))) return;
      e.preventDefault(); e.stopPropagation();
      rafState.wheelSteps = clampNum(rafState.wheelSteps + (dy < 0 ? -1 : 1), -4, 4);
      rafState.wheelX = e.clientX;
      if (!rafState.wheelId) rafState.wheelId = requestAnimationFrame(flushTimelineWheelZoom);
    }, false);
    function flushVideoWheelZoom() {
      rafState.vidWheelId = 0;
      var steps = rafState.vidWheelSteps, ax = rafState.vidWheelX, ay = rafState.vidWheelY;
      rafState.vidWheelSteps = 0;
      if (!steps || !isSingleCam() || hasOverlayOpen()) return;
      var cid = getZoomCamId(); if (!cid) return;
      var t0 = nowMs(), cur = getZoom(cid);
      if (cur.scale <= 1.05 && steps < 0) return;
      var t = tileMap[cid], vr = ((t && t.viewport) || els.videoStage).getBoundingClientRect();
      if (!vr || vr.width <= 0 || vr.height <= 0) return;
      var px = (ax >= 0 && ay >= 0) ? ax : (vr.left + vr.width / 2);
      var py = (ax >= 0 && ay >= 0) ? ay : (vr.top + vr.height / 2);
      var pt = relPct(vr, px, py);
      var nextS = clampNum(cur.scale * Math.pow(1.3, steps), 1, maxZoomScale());
      if (nextS <= 1.05) setZoom(cid, 1, 50, 50);
      else setZoom(cid, nextS, cur.cx + (pt.x - 50) * (1 / cur.scale - 1 / nextS), cur.cy + (pt.y - 50) * (1 / cur.scale - 1 / nextS));
      applyZoomInPlace(cid, false);
      perf.record("click", { action: "video-wheel-zoom", ms: Math.round((nowMs() - t0) * 10) / 10 });
    }
    els.videoStage.addEventListener("wheel", function (e) {
      if (!isSingleCam() || hasOverlayOpen()) return;
      if (!closestEl(e.target, "[data-zoom-surface]")) return;
      var dy = typeof e.deltaY === "number" ? e.deltaY : -(e.wheelDelta || 0);
      if (!dy || (typeof e.deltaX === "number" && Math.abs(e.deltaX) > Math.abs(dy))) return;
      e.preventDefault(); e.stopPropagation();
      rafState.vidWheelSteps = clampNum(rafState.vidWheelSteps + (dy < 0 ? 1 : -1), -4, 4);
      if (e.clientX > 0 || e.clientY > 0) {
        rafState.vidWheelX = e.clientX; rafState.vidWheelY = e.clientY;
      } else if (rafState.lastMouseX >= 0 && (Date.now() - rafState.lastMouseMs) < 8000) {
        rafState.vidWheelX = rafState.lastMouseX; rafState.vidWheelY = rafState.lastMouseY;
      } else {
        rafState.vidWheelX = -1; rafState.vidWheelY = -1;
      }
      if (!rafState.vidWheelId) rafState.vidWheelId = requestAnimationFrame(flushVideoWheelZoom);
    }, false);
    els.cinemaBar.addEventListener("mousemove", function (e) {
      if (rafState.drag || !closestEl(e.target, "#cbTrackWrap")) return;
      rafState.hoverClientX = e.clientX; rafState.hoverClientY = e.clientY;
      if (rafState.hoverMoveId) return;
      rafState.hoverMoveId = requestAnimationFrame(function () {
        rafState.hoverMoveId = 0;
        var near = findNearbyTimelineEvents(rafState.hoverClientX, rafState.hoverClientY, 10);
        if (near.length) showEventHoverCard(near, rafState.hoverClientX);
        else hideEventHoverCard(false);
      });
    });
    els.cinemaBar.addEventListener("mouseleave", function () {
      if (!rafState.drag) hideEventHoverCard(false);
    });
    els.eventHoverCard.addEventListener("mouseenter", function () { if (rafState.hoverHideTimer) { clearTimeout(rafState.hoverHideTimer); rafState.hoverHideTimer = null; } });
    els.eventHoverCard.addEventListener("mouseleave", function () { hideEventHoverCard(false); });

    window.addEventListener("mousemove", function (e) {
      if (e.clientX > 0 || e.clientY > 0) { rafState.lastMouseX = e.clientX; rafState.lastMouseY = e.clientY; rafState.lastMouseMs = Date.now(); }
      if (rafState.drag) {
        if (moveTimelineDrag(rafState.drag, e.clientX) && !rafState.dragId) rafState.dragId = requestAnimationFrame(drawTimelineDrag);
        return;
      }
      if (state.minimapPanning) {
        var mp = state.minimapPanning;
        if (mp.rect.width > 0 && mp.rect.height > 0) { setZoom(mp.camId, getZoom(mp.camId).scale, ((e.clientX - mp.rect.left) / mp.rect.width) * 100, ((e.clientY - mp.rect.top) / mp.rect.height) * 100); applyZoomInPlace(mp.camId, true); }
        return;
      }
      if (state.videoPanning) {
        var vp = state.videoPanning, dx = e.clientX - vp.startX, dy = e.clientY - vp.startY;
        if (!vp.moved && Math.sqrt(dx * dx + dy * dy) < 10) return;
        vp.moved = true; vp.curX = e.clientX; vp.curY = e.clientY;
        if (!rafState.panId) {
          rafState.panId = requestAnimationFrame(function () {
            rafState.panId = 0;
            var p = state.videoPanning;
            if (!p || !p.vpRect || p.vpRect.width <= 0 || p.vpRect.height <= 0) return;
            var nx = p.startCx - (((p.curX - p.startX) / p.vpRect.width) * 100) / p.scale;
            var ny = p.startCy - (((p.curY - p.startY) / p.vpRect.height) * 100) / p.scale;
            setZoom(p.camId, p.scale, nx, ny);
            applyZoomInPlace(p.camId, true);
          });
        }
        return;
      }
      if (e.target === rafState.lastHoverTarget || Date.now() - rafState.lastHoverCheckMs < 45) return;
      rafState.lastHoverTarget = e.target; rafState.lastHoverCheckMs = Date.now();
      var hov = closestEl(e.target, "[data-tv-focusable]");
      if (hov && !closestEl(hov, ".hidden") && getFocusScope().contains(hov) && hov !== state.focusedEl) setFocus(hov);
    });

    els.tvScreen.addEventListener("mousedown", function (e) {
      var mm = closestEl(e.target, "[data-mm-drag]");
      if (mm) {
        e.preventDefault(); e.stopPropagation();
        var cid = getAttr(mm, "data-mm-drag"), rect = mm.getBoundingClientRect(); state.minimapPanning = { camId: cid, rect: rect };
        if (rect.width > 0 && rect.height > 0) { setZoom(cid, getZoom(cid).scale, ((e.clientX - rect.left) / rect.width) * 100, ((e.clientY - rect.top) / rect.height) * 100); applyZoomInPlace(cid, true); }
        return;
      }
      if (closestEl(e.target, "button, a, input, .cinema-bar, .floating-popover, .search-drawer, .export-modal, .server-splash, .exit-modal, .minimap-card, .event-hover-card")) return;
      if (!isSingleCam() || hasOverlayOpen()) return;
      var surf = closestEl(e.target, "[data-zoom-surface]"); if (!surf) return;
      var zc = getAttr(surf, "data-zoom-surface"), cur = getZoom(zc);
      if (cur.scale <= 1.05) return;
      e.preventDefault(); e.stopPropagation();
      var vr = ((tileMap[zc] && tileMap[zc].viewport) || surf).getBoundingClientRect();
      state.videoPanning = { camId: zc, vpRect: vr, startX: e.clientX, startY: e.clientY, curX: e.clientX, curY: e.clientY, startCx: cur.cx, startCy: cur.cy, scale: cur.scale, moved: false };
    });

    window.addEventListener("mouseup", function (e) {
      if (rafState.drag) { if (e.button === 0) finishTimelineDrag(e); return; }
      if (state.minimapPanning) { state.minimapPanning = null; armSuppress(); return; }
      if (state.videoPanning) {
        var p = state.videoPanning; state.videoPanning = null;
        if (rafState.panId) { cancelAnimationFrame(rafState.panId); rafState.panId = 0; }
        if (p.moved) {
          if (p.vpRect && p.vpRect.width > 0 && p.vpRect.height > 0) {
            setZoom(p.camId, p.scale, p.startCx - (((p.curX - p.startX) / p.vpRect.width) * 100) / p.scale, p.startCy - (((p.curY - p.startY) / p.vpRect.height) * 100) / p.scale);
            applyZoomInPlace(p.camId, true);
          }
          armSuppress();
        }
      }
    });

    els.tvScreen.addEventListener("click", function (e) {
      if (state.exitModalOpen && e.target === els.exitModal) { closeExitModal(); return; }
      if (closestEl(e.target, "[data-mm-drag]") || (closestEl(e.target, ".minimap-card") && !closestEl(e.target, "[data-action]"))) return;
      var target = closestEl(e.target, "[data-action]"); if (!target) return;
      var act = getAttr(target, "data-action");
      if (state.suppressTileClick && act === "tap-camera") { state.suppressTileClick = false; return; }
      handleAction(act, target);
    });

    function blockWheel(e) { if (!closestEl(e.target, ".cameras-popover, .search-clips-rail")) e.preventDefault(); }
    els.tvScreen.addEventListener("wheel", blockWheel, false);
    els.tvScreen.addEventListener("mousewheel", blockWheel, false);
    function cancelDrag() {
      finishTimelineDrag();
      state.minimapPanning = state.videoPanning = null;
    }
    window.addEventListener("blur", cancelDrag);
    window.addEventListener("resize", function () {
      cancelDrag();
      requestAnimationFrame(function () { refreshTrackRect(); patchTimelineTrackOnly(); positionCalendarPopover(); });
    });

    window.addEventListener("keydown", function (e) {
      if (rafState.drag) finishTimelineDrag();
      var tag = e.target && e.target.tagName ? e.target.tagName.toUpperCase() : "";
      if (tag === "INPUT" || tag === "TEXTAREA") { if (e.keyCode === 13 && e.target.id === "tvServerAddrInput") { e.preventDefault(); handleAction("connect-manual-server", null); } return; }
      var k = e.key || "", kl = k.toLowerCase(), kc = e.keyCode || 0;
      if (kl === "i" || kc === 73 || kc === 457) { state.perfHudOpen = !state.perfHudOpen; renderPerfHud(); return; }
      if (e.target.id === "cbEvLayer" && !state.barHidden && !hasOverlayOpen() && (kc === 37 || kc === 39 || kc === 13 || kc === 32)) {
        e.preventDefault();
        if (kc === 37 || kc === 39) browseMotion(e.target, kc === 37 ? -1 : 1);
        else enterEventFocus([e.target.motionIndex]);
        return;
      }
      var cmd = KEY_CMDS[kc] || CHAR_CMDS[kl];
      if (cmd) {
        if (kc >= 33 && kc <= 40 || kc === 13 || kc === 27 || kc === 8 || kc === 461) e.preventDefault();
        if (!e.repeat || (cmd !== "BACK" && cmd !== "OK")) handleRemote(cmd);
        return;
      }
      if (state.serverSplashOpen || state.exitModalOpen) return;
      if (kc === 32 || kc === 415 || kc === 19) { e.preventDefault(); handleAction("toggle-play", null); }
      else if (kc === 412) { e.preventDefault(); scrubBySec(-15); }
      else if (kc === 417) { e.preventDefault(); scrubBySec(15); }
      else if (kc === 413) { e.preventDefault(); handleAction("jump-live", null); }
      else if (k === "," || k === "<" || kc === 188) { e.preventDefault(); stepFrame(-1); }
      else if (k === "." || k === ">" || kc === 190) { e.preventDefault(); stepFrame(1); }
      else if (kl === "m" || kc === 77) { if (isSingleCam()) handleAction("toggle-audio", null); }
      else if (kc === 406) handleAction("toggle-ai-outlines", null);
      else if (k === "[" || kc === 219) stepTimelineOrZoom(-1);
      else if (k === "]" || kc === 221) stepTimelineOrZoom(1);
    });

    function onVis(hidden) {
      if (hidden) cancelDrag();
      state.pageHidden = Boolean(hidden); syncGridSchedulerPause(); syncSoloNav();
      if (state.player) state.player.setPaused(state.pageHidden);
      if (!state.pageHidden && state.serverConnected && !state.serverSplashOpen) {
        if (!state.barHidden) { if (state.barDirty) renderCinemaBar(); revalidateTimelineInBg(false); }
        state.connFailures = 0; syncFromServerRevisions(true); if (state.gridScheduler) state.gridScheduler.refreshAllNow();
      }
    }
    document.addEventListener("visibilitychange", function () { onVis(Boolean(document.hidden)); });
    document.addEventListener("webOSRelaunch", function () { onVis(false); });
  }

  /* Quantized Playback Advance & Revision Poll */
  function startLoops() {
    var tick = 0, lastBucket = -1;
    setInterval(function () {
      if (state.pageHidden || state.serverSplashOpen || !state.serverConnected) return;
      tick++;
      if (state.perfHudOpen && tick % 2 === 0) renderPerfHud();
      var now = Date.now();
      if (now >= state.nextSyncDueMs) {
        var base = state.connOffline ? Math.min(20000, 3000 * Math.pow(1.6, Math.min(4, state.connFailures))) : (state.revSupported ? 15000 : 30000);
        state.nextSyncDueMs = now + Math.round(base * (0.9 + Math.random() * 0.2));
        syncFromServerRevisions(false);
      }
      if (state.mode === "live" && !state.timelineManualPan && !rafState.drag) {
        var ct = todayIso(), cn = nowSecOfDay(), cw = getVisibleWindowBounds();
        if (state.selectedDateIso !== ct) {
          state.selectedDateIso = ct; state.timelineWinStartSec = (cn >= state.timelineWindowSec && state.timelineWindowSec < 86400) ? centerWindowStart(cn, state.timelineWindowSec) : 0;
          applyTimelineFromCache(ct); if (!state.barHidden) renderCinemaBar(); revalidateTimelineInBg(true);
        } else if (state.timelineWindowSec < 86400 && cn >= cw.endSec && cw.endSec < 86400) {
          var lc = centerWindowStart(cn, state.timelineWindowSec); if (lc !== cw.startSec) { state.timelineWinStartSec = lc; if (!state.barHidden) patchTimelineTrackOnly(); }
        } else if (tick % 4 === 0 && !state.barHidden) positionPlayheadGpu();
      } else if (state.mode === "live" && tick % 4 === 0 && !state.barHidden) {
        positionPlayheadGpu();
      } else if (state.mode === "playback") {
        if (!isSingleCam() && state.playing && !state.frameStepping && !state.seekPending) {
          var pd = state.playbackDateIso || state.selectedDateIso, np = state.playheadSec + 0.5 * (state.speed || 1);
          if (pd === todayIso() && np >= nowSecOfDay()) { lastBucket = -1; enterLiveToday(null); return; }
          if (np >= 86400 && pd < todayIso()) { maybeAutoAdvancePlaybackWindow(np); lastBucket = -1; if (state.gridScheduler) state.gridScheduler.seekNow(); schedulePlayheadUpdate(); return; }
          state.playheadSec = clampNum(np, 0, 86399);
          if (!state.timelineManualPan) maybeAutoAdvancePlaybackWindow(state.playheadSec);
          schedulePlayheadUpdate();
          var bk = Math.floor(state.playheadSec / (state.selectedCamIds.length > 9 ? 3 : 2));
          if (bk !== lastBucket) { lastBucket = bk; if (state.gridScheduler) state.gridScheduler.refreshAllNow(); }
        } else if (!state.timelineManualPan && !state.frameStepping) maybeAutoAdvancePlaybackWindow(state.playheadSec);
      }
    }, 500);
  }

  /* Bootstrap (1-RTT /api/v1/bootstrap -> Instant Wall Paint!) */
  function initPreferences(url) {
    loadPersistedPrefs(url);
    if (window.SauronTvStream && window.SauronTvStream.createFrameBank) state.frameBank = window.SauronTvStream.createFrameBank(16);
  }
  function init() {
    var saved = normalizeServerUrl(getSavedServerUrl());
    initPreferences(saved); setupInteractions(); watchAudioOutput(); startLoops();
    if (!saved) { state.serverConnected = false; state.serverSplashOpen = true; syncChromeClasses(); renderServerSplashScreen(false); scanLanServers(); return; }
    state.serverDisplay = displayHostFromUrl(saved);
    apiRequest(saved, "/api/v1/bootstrap", { timeoutMs: 3200 }, function (err, boot) {
      if (!err && boot && (Array.isArray(boot.cameras) || boot.serverVersion)) {
        state.serverUrl = saved; state.serverDisplay = displayHostFromUrl(saved);
        state.serverConnected = true; state.serverSplashOpen = false; state.barHidden = true;
        applyBootstrapPayload(boot, true); finishBootPaint(null); return;
      }
      probeServerCandidate(saved, function (info) {
        if (info) {
          syncServerClock(info); state.selectedDateIso = todayIso(); state.serverUrl = info.url; state.serverDisplay = info.display;
          state.serverName = info.name; state.serverVersion = info.version || ""; state.serverConnected = true; state.serverSplashOpen = false; state.barHidden = true;
          hydrateFromServer();
        } else {
          state.serverConnected = false; state.serverSplashOpen = true; state.serverStatusOk = false;
          state.serverStatusMsg = "Could not reach saved server " + displayHostFromUrl(saved) + ".";
          syncChromeClasses(); renderServerSplashScreen(false); scanLanServers();
        }
      });
    });
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", init); else init();
})();
