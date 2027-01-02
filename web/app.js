/* Sauron NVR - High-Performance Desktop & Web Control Plane
   Sub-16ms Keyed Stage • Zero-Teardown 1x1 Drill-In • 1-RTT Bootstrap + SSE */
(function () {
  "use strict";

  const APP_VERSION = "v1.19.0";
  const SPEEDS = [1, 2, 4, 8, 16, 0.5];
  const TL_ZOOMS = [[1440, "24h"], [360, "6h"], [60, "1h"], [15, "15m"], [5, "5m"], [1, "1m"]];
  const COMPUTE_STAGES = [
    ["videoDecode", "4K Video Decode"],
    ["primaryDetection", "Primary 24/7 Detection"],
    ["faceRecognition", "Face ID & Plate OCR"],
    ["semanticVlm", "Local VLM & Semantic Search"],
  ];
  const CATEGORY_COLORS = { face: "#a78bfa", person: "#38bdf8", vehicle: "#f59e0b", package: "#34d399", pet: "#fb7185", motion: "#2dd4bf" };
  const CAMERA_PALETTE = [
    "#f59e0b", "#fb7185", "#34d399", "#c084fc", "#fb923c", "#facc15", "#f472b6", "#a3e635",
    "#2dd4bf", "#818cf8", "#f87171", "#fde047", "#67e8f9", "#e879f9", "#4ade80", "#fdba74",
  ];
  const MONTHS_SHORT = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
  const MONTHS_LONG = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];
  const WEEKDAYS_SHORT = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

  // --- Security, Sanitization & Compact Helpers ---
  const $ = (id) => document.getElementById(id);
  const tryDo = (fn) => { try { return fn(); } catch (_e) { return undefined; } };
  const clamp = (v, lo, hi) => Math.max(lo, Math.min(hi, v));
  const pad2 = (n) => String(n).padStart(2, "0");
  const lsGet = (k, def = "") => tryDo(() => localStorage.getItem(k)) ?? def;
  const lsSet = (k, v) => tryDo(() => (v == null ? localStorage.removeItem(k) : localStorage.setItem(k, String(v))));

  function esc(s) {
    return s == null ? "" : String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
  }
  const sanitizeColor = (c, fb = "#38bdf8") => (/^#[0-9a-fA-F]{3,8}$/.test(String(c || "").trim()) ? String(c).trim() : fb);
  function safeAssetUrl(u, fb = "") {
    const raw = String(u || "").trim();
    if (!raw) return fb;
    if ((raw.startsWith("/") && !raw.startsWith("//")) || raw.startsWith("./")) return raw;
    return tryDo(() => { const p = new URL(raw, window.location.origin); return (p.protocol === "http:" || p.protocol === "https:") ? p.href : fb; }) || fb;
  }
  function num(v, def, min, max) {
    const n = Number(v);
    if (!Number.isFinite(n)) return def;
    return max !== undefined ? clamp(n, min ?? -Infinity, max) : min !== undefined ? Math.max(min, n) : n;
  }
  const hField = (id, lbl, ctrl) => `<div class="field-group"><label for="${id}">${lbl}</label>${ctrl}</div>`;
  const renderSelectOpts = (list, cur, lblFn) => list.map((v) => `<option value="${esc(v)}" ${String(cur) === String(v) ? "selected" : ""}>${esc(lblFn ? lblFn(v) : v)}</option>`).join("");

  // --- Date & Time Utilities ---
  const fmtIso = (d) => `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
  const todayIso = () => fmtIso(new Date());
  function shiftIsoDate(iso, delta) {
    const [y, m, d] = String(iso || todayIso()).split("-").map(Number);
    return fmtIso(new Date(y, (m || 1) - 1, (d || 1) + delta));
  }
  function parseIsoDate(iso) {
    const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(String(iso || ""));
    return m ? new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3])) : new Date();
  }
  function makeDayMeta(iso, extra) {
    const d = parseIsoDate(iso), tIso = todayIso(), isToday = iso === tIso, isYest = iso === shiftIsoDate(tIso, -1);
    const mShort = MONTHS_SHORT[d.getMonth()], wd = WEEKDAYS_SHORT[d.getDay()], dayNum = d.getDate();
    return {
      isoDate: iso, year: d.getFullYear(), month: d.getMonth(), dayNum, weekday: wd, monthShort: mShort,
      label: isToday ? `Today • ${mShort} ${dayNum}` : isYest ? `Yesterday • ${mShort} ${dayNum}` : `${wd}, ${mShort} ${dayNum}`,
      shortLabel: isToday ? "Today" : isYest ? "Yesterday" : `${mShort} ${dayNum}`,
      prettyDate: `${mShort} ${dayNum}, ${d.getFullYear()}`, isToday,
      hasRecording: extra ? extra.hasRecording !== false : false,
      segmentCount: Number(extra?.segmentCount || 0),
      eventCount: Number(extra?.eventCount || 0),
      storageTier: extra?.storageTier || (isToday ? "Active" : "Archive"),
    };
  }
  function ensureRecordedDay(iso) {
    if (!state.recordedDays.some((d) => d.isoDate === iso)) {
      state.recordedDays.push(makeDayMeta(iso, { hasRecording: false }));
      state.recordedDays.sort((a, b) => b.isoDate.localeCompare(a.isoDate));
    }
  }
  const currentSecOfDay = () => { const d = new Date(); return d.getHours() * 3600 + d.getMinutes() * 60 + d.getSeconds(); };
  function secToClock12(sec, withSec = true) {
    const s = ((Math.round(Number(sec) || 0) % 86400) + 86400) % 86400;
    const h24 = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), h12 = h24 % 12 || 12, ap = h24 >= 12 ? "PM" : "AM";
    return withSec ? `${h12}:${pad2(m)}:${pad2(s % 60)} ${ap}` : `${h12}:${pad2(m)} ${ap}`;
  }
  function secToFile24(sec) {
    const s = ((Math.round(Number(sec) || 0) % 86400) + 86400) % 86400;
    return `${pad2(Math.floor(s / 3600))}-${pad2(Math.floor((s % 3600) / 60))}-${pad2(s % 60)}`;
  }
  function formatBytes(b) {
    const n = Number(b) || 0;
    return n >= 1024 ** 3 ? `${(n / 1024 ** 3).toFixed(2)} GB` : n >= 1024 ** 2 ? `${(n / 1024 ** 2).toFixed(1)} MB` : n >= 1024 ? `${(n / 1024).toFixed(0)} KB` : `${n} B`;
  }
  function formatDurationCompact(sec) {
    const s = Math.max(1, Math.round(Number(sec) || 0));
    if (s >= 3600) { const h = Math.floor(s / 3600), m = Math.round((s % 3600) / 60); return m > 0 ? `${h}h ${m}m` : `${h}h`; }
    if (s >= 60) { const m = Math.floor(s / 60), r = s % 60; return r > 0 ? `${m}m ${r}s` : `${m}m`; }
    return `${s}s`;
  }
  const formatIntervalName = (zm) => state.timelineCustomSpanSec != null ? formatDurationCompact(state.timelineCustomSpanSec) : ((Number(zm) || 1440) >= 1440 ? "day" : zm >= 60 ? `${Math.round(zm / 60)}h` : `${zm}m`);

  // --- Client Perf Telemetry Ring Buffer (window.SauronPerf) ---
  const PERF_CAP = 120, perfClicks = [], perfApis = [], perfStreams = [];
  let perf304Hits = 0, perfApiErrors = 0, perfDrawerOpen = false, perfDrawerTimer = null;
  const pushRing = (arr, item) => { arr.push(item); if (arr.length > PERF_CAP) arr.shift(); };
  const pctStat = (vals, p) => vals.length ? vals.slice().sort((a, b) => a - b)[Math.min(vals.length - 1, Math.floor((p / 100) * vals.length))] : 0;

  const SauronPerf = {
    clicks: perfClicks, apis: perfApis, streams: perfStreams,
    markClick(action) {
      const t0 = performance.now();
      requestAnimationFrame(() => pushRing(perfClicks, { action, ms: Number((performance.now() - t0).toFixed(1)), at: Date.now() }));
    },
    recordApi(method, url, ms, status, cached, st) {
      if (cached) perf304Hits++;
      if (status === 0 || status >= 500) perfApiErrors++;
      pushRing(perfApis, { method, path: String(url).split("?")[0], ms: Math.round(ms), status, cached: Boolean(cached), st: st || "", at: Date.now() });
    },
    recordStream(camId, event, ms, detail) { pushRing(perfStreams, { camId, event, ms: Math.round(ms || 0), detail: detail || "", at: Date.now() }); },
    summary() {
      const cMs = perfClicks.map((x) => x.ms), aMs = perfApis.map((x) => x.ms);
      return {
        clickP50: pctStat(cMs, 50), clickP95: pctStat(cMs, 95), apiP50: pctStat(aMs, 50), apiP95: pctStat(aMs, 95),
        notModifiedHits: perf304Hits, apiErrors: perfApiErrors, sseConnected: Boolean(sseSource && sseSource.readyState === 1),
        streams: window.SauronStreamPlayer ? window.SauronStreamPlayer.getAllStats() : [],
        bandwidth: window.SauronStreamPlayer && window.SauronStreamPlayer.getBandwidthSummary ? window.SauronStreamPlayer.getBandwidthSummary() : null,
      };
    },
  };
  window.SauronPerf = SauronPerf;

  let perfTab = "browser", perfFocusCam = "", perfFleetData = null, perfFleetErr = "", perfFleetCtrl = null, perfFleetPollTick = 0;
  let perfRecData = null, perfRecErr = "", perfRecCtrl = null;
  let perfSysData = null, perfSysErr = "", perfSysCtrl = null;
  const perfSort = {
    browser: { key: "bps", dir: -1 },
    fleet: { key: "totalBps", dir: -1 },
    disk: { key: "totalBytes", dir: -1 },
  };

  const fmtBps = (bps) => {
    const v = Number(bps) || 0;
    if (v <= 0) return "0 kb/s";
    if (v < 1000) return `${Math.round(v)} b/s`;
    if (v < 1e6) return `${Math.round(v / 1000)} kb/s`;
    return `${(v / 1e6).toFixed(v >= 1e8 ? 1 : 2)} Mb/s`;
  };
  const fmtBpsShort = (bps) => {
    const v = Number(bps) || 0;
    if (v <= 0) return "-";
    if (v < 1e6) return `${Math.round(v / 1000)}k`;
    return `${(v / 1e6).toFixed(v >= 1e8 ? 1 : 2)}M`;
  };
  const fmtBytesShort = (bytes) => {
    const b = Number(bytes) || 0;
    if (b <= 0) return "0 B";
    if (b < 1024) return `${Math.round(b)} B`;
    if (b < 1048576) return `${Math.round(b / 1024)} KB`;
    if (b < 1073741824) return `${(b / 1048576).toFixed(b >= 100 * 1048576 ? 0 : 1)} MB`;
    if (b < 1099511627776) return `${(b / 1073741824).toFixed(b >= 100 * 1073741824 ? 0 : 1)} GB`;
    return `${(b / 1099511627776).toFixed(2)} TB`;
  };
  const fmtGbDay = (gb) => {
    const v = Number(gb) || 0;
    if (v <= 0) return "-";
    if (v >= 1000) return `${(v / 1000).toFixed(2)} TB/d`;
    return `${v.toFixed(v >= 100 ? 0 : 1)} GB/d`;
  };
  const fmtByteRate = (bytesPerSec) => {
    const b = Number(bytesPerSec) || 0;
    if (b <= 0) return "0 B/s";
    if (b < 1024) return `${Math.round(b)} B/s`;
    if (b < 1048576) return `${Math.round(b / 1024)} KB/s`;
    return `${(b / 1048576).toFixed(b >= 100 * 1048576 ? 0 : 1)} MB/s`;
  };
  const fmtUptime = (sec) => {
    const s = Math.max(0, Math.floor(Number(sec) || 0));
    if (s < 60) return `${s}s`;
    const m = Math.floor(s / 60);
    if (m < 60) return `${m}m ${s % 60}s`;
    const h = Math.floor(m / 60);
    if (h < 24) return `${h}h ${m % 60}m`;
    return `${Math.floor(h / 24)}d ${h % 24}h`;
  };
  const perfCodecKind = (c) => {
    const s = String(c || "").toUpperCase();
    if (s === "HEVC" || s === "H.265" || s === "H265") return "h265";
    if (s === "H.264" || s === "H264" || s === "AVC") return "h264";
    return "other";
  };

  function pollPerfEndpoint(url, force, getCtrl, setCtrl, onData, onErr) {
    if (!perfDrawerOpen) return;
    const prev = getCtrl();
    if (prev) {
      if (!force) return;
      tryDo(() => prev.abort());
    }
    const ac = typeof AbortController !== "undefined" ? new AbortController() : null;
    setCtrl(ac || {});
    const timer = ac ? setTimeout(() => ac.abort(), 8000) : null;
    fetch(url, { credentials: "same-origin", cache: "no-store", signal: ac ? ac.signal : undefined })
      .then((r) => { if (!r.ok) throw new Error(`HTTP ${r.status}`); return r.json(); })
      .then((data) => {
        if (getCtrl() !== (ac || getCtrl())) return;
        onData(data);
        if (perfDrawerOpen) renderPerfDrawer();
      })
      .catch((err) => {
        if (err?.name === "AbortError" || !perfDrawerOpen) return;
        onErr(err?.message || "Unavailable");
        renderPerfDrawer();
      })
      .finally(() => {
        if (timer) clearTimeout(timer);
        if (!ac || getCtrl() === ac) setCtrl(null);
      });
  }
  const pollPerfFleet = (force) => pollPerfEndpoint("/api/v1/system/bandwidth", force, () => perfFleetCtrl, (v) => { perfFleetCtrl = v; }, (d) => { perfFleetData = d; perfFleetErr = ""; }, (e) => { perfFleetErr = e; });
  const pollPerfRec = (force) => pollPerfEndpoint("/api/v1/system/recording-stats", force, () => perfRecCtrl, (v) => { perfRecCtrl = v; }, (d) => { perfRecData = d; perfRecErr = ""; }, (e) => { perfRecErr = e; });
  const pollPerfSys = (force) => pollPerfEndpoint("/api/v1/system/metrics", force, () => perfSysCtrl, (v) => { perfSysCtrl = v; }, (d) => { perfSysData = d; perfSysErr = ""; }, (e) => { perfSysErr = e; });

  function buildPerfMiniSeriesSvg(opts) {
    const W = 280, H = 78, padT = 8, padB = 13, plotH = H - padT - padB;
    const pts = Array.isArray(opts.points) ? opts.points : [];
    const maxSlots = Math.max(2, Number(opts.maxSlots) || 30);
    if (!pts.length) {
      return `<div class="perf-chart-empty is-sm mono t-xxs">${esc(opts.emptyText || "Sampling...")}</div>`;
    }
    const baseY = (padT + plotH).toFixed(1);
    const midY = (padT + plotH / 2).toFixed(1);
    const xAt = (i, len) => (((Math.max(0, maxSlots - len) + i) / (maxSlots - 1)) * W).toFixed(1);
    const yFor = (v, maxV) => (padT + plotH - Math.max(0, Math.min(1, (Number(v) || 0) / maxV)) * plotH).toFixed(1);
    let yMax = Number(opts.fixedMax) || 0;
    if (!yMax) {
      for (const s of opts.series) {
        if (s.scaleMax) continue;
        for (const p of pts) yMax = Math.max(yMax, Number(s.get(p)) || 0);
      }
      yMax = Math.max(Number(opts.minMax) || 1048576, yMax * 1.15);
    }
    const layers = opts.series.map((s) => {
      const m = s.scaleMax || yMax;
      const vals = pts.length > maxSlots ? pts.slice(-maxSlots) : pts;
      const coords = vals.map((p, i) => `${xAt(i, vals.length)},${yFor(s.get(p), m)}`);
      if (coords.length === 1) {
        const [cx, cy] = coords[0].split(",");
        return `<circle cx="${cx}" cy="${cy}" r="2.2" fill="${s.stroke}" />`;
      }
      const firstX = xAt(0, vals.length), lastX = xAt(vals.length - 1, vals.length);
      const area = s.fill ? `<polygon points="${firstX},${baseY} ${coords.join(" ")} ${lastX},${baseY}" fill="${s.fill}" />` : "";
      const dash = s.dash ? ` stroke-dasharray="${s.dash}"` : "";
      return `${area}<polyline points="${coords.join(" ")}" fill="none" stroke="${s.stroke}" stroke-width="${s.width || 1.5}" stroke-linejoin="round" stroke-linecap="round"${dash} />`;
    }).join("");
    const fmtY = opts.fmtY || ((v) => `${Math.round(v)}%`);
    return `<svg class="perf-chart-svg is-sm" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" role="img" aria-label="${esc(opts.ariaLabel || "60s system chart")}">
      <line x1="0" y1="${padT}" x2="${W}" y2="${padT}" stroke="rgba(255,255,255,0.08)" stroke-width="1" />
      <line x1="0" y1="${midY}" x2="${W}" y2="${midY}" stroke="rgba(255,255,255,0.06)" stroke-width="1" stroke-dasharray="3 3" />
      <line x1="0" y1="${baseY}" x2="${W}" y2="${baseY}" stroke="rgba(255,255,255,0.12)" stroke-width="1" />
      ${layers}
      <text x="2" y="${padT + 8}" fill="rgba(248,250,252,0.52)" font-size="8" font-family="monospace">${esc(fmtY(yMax))}</text>
      <text x="2" y="${H - 2}" fill="rgba(248,250,252,0.45)" font-size="8" font-family="monospace">-60s</text>
      <text x="${W - 18}" y="${H - 2}" fill="rgba(248,250,252,0.55)" font-size="8" font-family="monospace">now</text>
    </svg>`;
  }

  function buildPerfDailyChartSvg(days, emptyText) {
    const W = 540, H = 94, padT = 10, padB = 16, plotH = H - padT - padB;
    const list = Array.isArray(days) ? days : [];
    if (!list.length) {
      return `<div class="perf-chart-empty mono t-xxs">${esc(emptyText || "No recorded days indexed yet")}</div>`;
    }
    let peak = 0;
    for (const d of list) peak = Math.max(peak, Number(d.totalBytes) || 0);
    const yMax = Math.max(1048576, peak * 1.15);
    const slotW = W / Math.max(list.length, 7);
    const barW = Math.max(8, Math.min(34, slotW * 0.66));
    const offsetX = W - list.length * slotW;
    const baseY = padT + plotH;
    const midY = (padT + plotH / 2).toFixed(1);
    const bars = list.map((d, i) => {
      const mB = Number(d.mainBytes) || 0, sB = Number(d.subBytes) || 0, tot = mB + sB;
      const totH = Math.max(tot > 0 ? 2 : 0, (tot / yMax) * plotH);
      const mH = tot > 0 ? (mB / tot) * totH : 0;
      const sH = Math.max(0, totH - mH);
      const x = offsetX + i * slotW + (slotW - barW) / 2;
      const mY = baseY - mH;
      const sY = mY - sH;
      const lbl = String(d.date || "").slice(5); // MM-DD
      const showLbl = list.length <= 10 || i === 0 || i === list.length - 1 || i % 2 === 0;
      const tip = `${d.date}: ${fmtBytesShort(tot)} (Main ${fmtBytesShort(mB)}, Sub ${fmtBytesShort(sB)}, ${d.segments || 0} segs)`;
      return `<g><title>${esc(tip)}</title>
        ${mH > 0 ? `<rect x="${x.toFixed(1)}" y="${mY.toFixed(1)}" width="${barW.toFixed(1)}" height="${mH.toFixed(1)}" rx="1" fill="#f59e0b" opacity="0.88" />` : ""}
        ${sH > 0 ? `<rect x="${x.toFixed(1)}" y="${sY.toFixed(1)}" width="${barW.toFixed(1)}" height="${sH.toFixed(1)}" rx="1" fill="#38bdf8" opacity="0.88" />` : ""}
        ${showLbl ? `<text x="${(x + barW / 2).toFixed(1)}" y="${H - 3}" text-anchor="middle" fill="rgba(248,250,252,0.5)" font-size="8" font-family="monospace">${esc(lbl)}</text>` : ""}
      </g>`;
    }).join("");
    return `<svg class="perf-chart-svg" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" role="img" aria-label="Daily recording storage chart">
      <line x1="0" y1="${padT}" x2="${W}" y2="${padT}" stroke="rgba(255,255,255,0.08)" stroke-width="1" />
      <line x1="0" y1="${midY}" x2="${W}" y2="${midY}" stroke="rgba(255,255,255,0.06)" stroke-width="1" stroke-dasharray="3 3" />
      <line x1="0" y1="${baseY}" x2="${W}" y2="${baseY}" stroke="rgba(255,255,255,0.14)" stroke-width="1" />
      ${bars}
      <text x="3" y="${padT + 9}" fill="rgba(248,250,252,0.52)" font-size="9" font-family="monospace">${esc(fmtBytesShort(yMax))}</text>
      <text x="3" y="${Number(midY) - 2}" fill="rgba(248,250,252,0.38)" font-size="8.5" font-family="monospace">${esc(fmtBytesShort(yMax / 2))}</text>
    </svg>`;
  }

  function buildPerfChartSvg(opts) {
    const W = 540, H = 92, padT = 8, padB = 14, plotH = H - padT - padB;
    const pts = Array.isArray(opts.points) ? opts.points : [];
    const maxSlots = Math.max(2, Number(opts.maxSlots) || 60);
    const focus = opts.focus || null;
    if (!pts.length) {
      return `<div class="perf-chart-empty mono t-xxs">${esc(opts.emptyText || "Collecting 1-minute bandwidth samples...")}</div>`;
    }
    let peak = 0;
    for (let i = 0; i < pts.length; i++) {
      const p = pts[i];
      peak = Math.max(peak, Number(p.totalBps) || 0, Number(p.h265Bps) || 0, Number(p.h264Bps) || 0);
    }
    if (focus) {
      for (const arr of [focus.total, focus.h265, focus.h264]) {
        if (Array.isArray(arr)) for (const v of arr) peak = Math.max(peak, Number(v) || 0);
      }
    }
    const yMax = Math.max(100000, peak * 1.15);
    const xAtFor = (idx, len) => {
      const slotOffset = Math.max(0, maxSlots - len) + idx;
      return ((slotOffset / (maxSlots - 1)) * W).toFixed(1);
    };
    const yAt = (v) => (padT + plotH - Math.max(0, Math.min(1, (Number(v) || 0) / yMax)) * plotH).toFixed(1);
    const baseY = (padT + plotH).toFixed(1);

    const buildLineAndArea = (rawVals, stroke, fill, width, opacity, dash) => {
      if (!rawVals || !rawVals.length) return "";
      const vals = rawVals.length > maxSlots ? rawVals.slice(-maxSlots) : rawVals;
      const len = vals.length;
      const coords = vals.map((v, i) => `${xAtFor(i, len)},${yAt(v)}`);
      if (coords.length === 1) {
        const [cx, cy] = coords[0].split(",");
        return `<circle cx="${cx}" cy="${cy}" r="2.8" fill="${stroke}" opacity="${opacity}" />`;
      }
      const firstX = xAtFor(0, len), lastX = xAtFor(len - 1, len);
      const area = fill ? `<polygon points="${firstX},${baseY} ${coords.join(" ")} ${lastX},${baseY}" fill="${fill}" opacity="${opacity}" />` : "";
      const dashAttr = dash ? ` stroke-dasharray="${dash}"` : "";
      return `${area}<polyline points="${coords.join(" ")}" fill="none" stroke="${stroke}" stroke-width="${width}" stroke-linejoin="round" stroke-linecap="round" opacity="${opacity}"${dashAttr} />`;
    };

    const h265Vals = pts.map((p) => Number(p.h265Bps) || 0);
    const h264Vals = pts.map((p) => Number(p.h264Bps) || 0);
    const totVals = pts.map((p) => Number(p.totalBps) || 0);
    const hasBoth = h265Vals.some((v) => v > 0) && h264Vals.some((v) => v > 0);

    let layers = "";
    if (focus) {
      layers += buildLineAndArea(totVals, "#94a3b8", "rgba(148,163,184,0.08)", 1.1, 0.35, "3 3");
      if (focus.dual) {
        if (focus.h265?.some((v) => v > 0)) layers += buildLineAndArea(focus.h265, "#f59e0b", "rgba(245,158,11,0.22)", 1.8, 1);
        if (focus.h264?.some((v) => v > 0)) layers += buildLineAndArea(focus.h264, "#38bdf8", "rgba(56,189,248,0.22)", 1.8, 1);
        if (focus.total?.some((v) => v > 0) && focus.h265?.some((v) => v > 0) && focus.h264?.some((v) => v > 0)) {
          layers += buildLineAndArea(focus.total, "#f8fafc", "", 1.1, 0.7, "2 2");
        }
      } else {
        const col = focus.kind === "h265" ? "#f59e0b" : focus.kind === "h264" ? "#38bdf8" : "#a78bfa";
        const fill = focus.kind === "h265" ? "rgba(245,158,11,0.24)" : focus.kind === "h264" ? "rgba(56,189,248,0.24)" : "rgba(167,139,250,0.24)";
        layers += buildLineAndArea(focus.total || [], col, fill, 2.0, 1);
      }
    } else {
      if (h265Vals.some((v) => v > 0)) layers += buildLineAndArea(h265Vals, "#f59e0b", "rgba(245,158,11,0.20)", 1.6, 1);
      if (h264Vals.some((v) => v > 0)) layers += buildLineAndArea(h264Vals, "#38bdf8", "rgba(56,189,248,0.20)", 1.6, 1);
      if (hasBoth || (!h265Vals.some((v) => v > 0) && !h264Vals.some((v) => v > 0))) {
        layers += buildLineAndArea(totVals, "#e2e8f0", hasBoth ? "" : "rgba(226,232,240,0.12)", 1.2, 0.8, hasBoth ? "3 2" : "");
      }
    }

    const midY = (padT + plotH / 2).toFixed(1);
    return `<svg class="perf-chart-svg" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" role="img" aria-label="Last 60 seconds bandwidth graph">
      <line x1="0" y1="${padT}" x2="${W}" y2="${padT}" stroke="rgba(255,255,255,0.08)" stroke-width="1" />
      <line x1="0" y1="${midY}" x2="${W}" y2="${midY}" stroke="rgba(255,255,255,0.06)" stroke-width="1" stroke-dasharray="3 3" />
      <line x1="0" y1="${baseY}" x2="${W}" y2="${baseY}" stroke="rgba(255,255,255,0.12)" stroke-width="1" />
      ${layers}
      <text x="3" y="${padT + 9}" fill="rgba(248,250,252,0.52)" font-size="9" font-family="monospace">${esc(fmtBps(yMax))}</text>
      <text x="3" y="${Number(midY) - 2}" fill="rgba(248,250,252,0.38)" font-size="8.5" font-family="monospace">${esc(fmtBps(yMax / 2))}</text>
      <text x="2" y="${H - 2}" fill="rgba(248,250,252,0.45)" font-size="8.5" font-family="monospace">-60s</text>
      <text x="${(W / 2 - 12).toFixed(0)}" y="${H - 2}" fill="rgba(248,250,252,0.45)" font-size="8.5" font-family="monospace">-30s</text>
      <text x="${W - 22}" y="${H - 2}" fill="rgba(248,250,252,0.55)" font-size="8.5" font-family="monospace">now</text>
    </svg>`;
  }

  function buildCodecCompareHtml(h265Bps, h264Bps, h265Count, h264Count, extraNote) {
    const sum = (Number(h265Bps) || 0) + (Number(h264Bps) || 0);
    const pct265 = sum > 0 ? Math.round((h265Bps / sum) * 100) : 0;
    const pct264 = sum > 0 ? (100 - pct265) : 0;
    return `<div class="perf-codec-box mono">
      <div class="perf-codec-row">
        <span class="perf-legend"><i class="perf-swatch is-h265"></i>H.265 <strong>${esc(fmtBps(h265Bps))}</strong>${sum > 0 ? ` (${pct265}%)` : ""}${h265Count ? ` · ${h265Count}` : ""}</span>
        <span class="perf-legend"><i class="perf-swatch is-h264"></i>H.264 <strong>${esc(fmtBps(h264Bps))}</strong>${sum > 0 ? ` (${pct264}%)` : ""}${h264Count ? ` · ${h264Count}` : ""}</span>
      </div>
      <div class="perf-split-bar"><span class="perf-split-seg is-h265" style="width:${pct265}%"></span><span class="perf-split-seg is-h264" style="width:${pct264}%"></span></div>
      ${extraNote ? `<div class="t-xxs perf-codec-note">${esc(extraNote)}</div>` : ""}
    </div>`;
  }

  function bindPerfDrawerEvents(el) {
    if (!el || el.dataset.perfBound) return;
    el.dataset.perfBound = "1";
    el.addEventListener("click", (e) => {
      if (e.target.closest("#btn-perf-close")) return togglePerfDrawer(false);
      const tabBtn = e.target.closest("[data-perf-tab]");
      if (tabBtn) {
        const next = tabBtn.dataset.perfTab;
        if (next === "browser" || next === "fleet" || next === "disk" || next === "system") {
          perfTab = next;
          if (perfTab === "fleet" && !perfFleetData) pollPerfFleet(true);
          if (perfTab === "disk" && !perfRecData) pollPerfRec(true);
          if (perfTab === "system" && !perfSysData) pollPerfSys(true);
          renderPerfDrawer();
        }
        return;
      }
      if (e.target.closest("[data-perf-clear-focus]")) {
        perfFocusCam = "";
        return renderPerfDrawer();
      }
      const sortTh = e.target.closest("[data-perf-sort]");
      if (sortTh) {
        const key = sortTh.dataset.perfSort;
        const cur = perfSort[perfTab];
        if (cur.key === key) cur.dir = -cur.dir;
        else { cur.key = key; cur.dir = key === "name" ? 1 : -1; }
        return renderPerfDrawer();
      }
      const row = e.target.closest("tr[data-perf-cam]");
      if (row) {
        const cid = row.dataset.perfCam;
        perfFocusCam = perfFocusCam === cid ? "" : cid;
        renderPerfDrawer();
      }
    });
  }

  function sortPerfRows(rows, sortState, getter) {
    const { key, dir } = sortState;
    return rows.slice().sort((a, b) => {
      const va = getter(a, key), vb = getter(b, key);
      if (typeof va === "string" || typeof vb === "string") return String(va || "").localeCompare(String(vb || "")) * dir;
      return ((Number(va) || 0) - (Number(vb) || 0)) * dir;
    });
  }

  function renderPerfDrawer() {
    const el = $("perf-drawer");
    if (!el || !perfDrawerOpen) return;
    bindPerfDrawerEvents(el);
    const prevScroll = el.querySelector(".table-scroll-wrap")?.scrollTop || 0;
    const s = SauronPerf.summary(), lc = perfClicks[perfClicks.length - 1];
    const bw = s.bandwidth || { series: [], sessionBytes: { total: 0, h265: 0, h264: 0 }, totals: {} };
    const bt = bw.totals || {};
    const thCell = (key, label, cls = "") => {
      const cur = perfSort[perfTab];
      const arrow = cur.key === key ? (cur.dir < 0 ? " ▾" : " ▴") : "";
      return `<th class="perf-th-sort${cls ? ` ${cls}` : ""}${cur.key === key ? " is-sorted" : ""}" data-perf-sort="${key}">${label}${arrow}</th>`;
    };

    const headerHtml = `<div class="row-b perf-hdr">
      <div class="perf-title-grp">
        <strong>Performance &amp; Stream Diagnostics</strong>
        <div class="perf-tabs" role="tablist">
          <button type="button" class="perf-tab${perfTab === "browser" ? " active" : ""}" data-perf-tab="browser" role="tab" aria-selected="${perfTab === "browser"}">Browser (${s.streams.length})</button>
          <button type="button" class="perf-tab${perfTab === "fleet" ? " active" : ""}" data-perf-tab="fleet" role="tab" aria-selected="${perfTab === "fleet"}">NVR Fleet${perfFleetData?.cameras?.length ? ` (${perfFleetData.cameras.length})` : ""}</button>
          <button type="button" class="perf-tab${perfTab === "disk" ? " active" : ""}" data-perf-tab="disk" role="tab" aria-selected="${perfTab === "disk"}">Disk &amp; Rec</button>
          <button type="button" class="perf-tab${perfTab === "system" ? " active" : ""}" data-perf-tab="system" role="tab" aria-selected="${perfTab === "system"}">System</button>
        </div>
      </div>
      <button class="tile-act-btn quiet" id="btn-perf-close" title="Close (Shift+D)">${ICONS.close}</button>
    </div>`;

    let bodyHtml = "";
    if (perfTab === "browser") {
      const streams = s.streams.map((st) => ({
        ...st,
        displayName: cleanCamDisplayName(getCam(st.camId)?.name || st.camId),
        codecKind: perfCodecKind(st.codec || st.transport),
      }));
      const totalDrops = streams.reduce((acc, st) => acc + (Number(st.droppedFrames) || 0), 0);
      const h265Count = streams.filter((st) => st.codecKind === "h265").length;
      const h264Count = streams.filter((st) => st.codecKind === "h264").length;
      const focused = perfFocusCam ? streams.find((st) => st.camId === perfFocusCam) : null;
      const chartPts = bw.series || [];
      const peakBps = chartPts.reduce((m, p) => Math.max(m, Number(p.totalBps) || 0), 0);
      const focusPeak = focused?.seriesBps?.length ? Math.max(...focused.seriesBps) : 0;
      const sess = bw.sessionBytes || { total: 0, h265: 0, h264: 0 };
      const sorted = sortPerfRows(streams, perfSort.browser, (st, k) => k === "name" ? st.displayName : st[k]);
      const maxRowBps = Math.max(1, ...sorted.map((st) => Number(st.bps) || 0));
      const estDayGb = bt.avg1mBps ? (bt.avg1mBps * 10800 / 1e9) : 0;

      const kpiHtml = `<div class="perf-stat-grid is-4 mono">
        <div class="perf-stat-cell"><span class="t-xxs">Browser Rx</span><strong>${esc(fmtBps(bt.totalBps))}</strong><span class="t-xxs perf-sub">1m ${esc(fmtBytesShort(bt.windowBytes))} · ${esc(fmtGbDay(estDayGb))}</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">Session Total</span><strong>${esc(fmtBytesShort(sess.total))}</strong><span class="t-xxs perf-sub">265 ${esc(fmtBytesShort(sess.h265))} · 264 ${esc(fmtBytesShort(sess.h264))}</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">Click / API p95</span><strong>${s.clickP95} / ${s.apiP95} ms</strong><span class="t-xxs perf-sub">p50 ${s.clickP50} / ${s.apiP50} ms</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">304 / SSE / Drop</span><strong>${s.notModifiedHits} / ${s.sseConnected ? "ON" : "POLL"} / ${totalDrops}</strong><span class="t-xxs perf-sub">${lc ? `${esc(lc.action)} ${lc.ms}ms` : `API errs: ${s.apiErrors}`}</span></div>
      </div>`;

      const compareNote = h265Count && h264Count
        ? `Active browser streams: H.265 avg ${fmtBps(bt.h265Bps / h265Count)} vs H.264 avg ${fmtBps(bt.h264Bps / h264Count)}`
        : `Switch to NVR Fleet tab to compare ${state.cameras.length ? `all ${state.cameras.length} cameras'` : "all cameras'"} Main vs Sub streams side-by-side.`;

      const chartHtml = `<div class="perf-chart-card">
        <div class="row-b mono perf-chart-hdr">
          <span>${focused ? `Focused: <strong>${esc(focused.displayName)}</strong> (${esc(focused.codec || focused.transport)}) <button type="button" class="perf-link-btn" data-perf-clear-focus="1">All</button>` : "Last 60s Browser Rx (click row to focus)"}</span>
          <span class="t-xxs">Peak ${esc(fmtBps(focused ? focusPeak : peakBps))} · Avg ${esc(fmtBps(focused ? focused.avg1mBps : bt.avg1mBps))}</span>
        </div>
        ${buildPerfChartSvg({
          points: chartPts,
          maxSlots: bw.windowSec || 60,
          focus: focused ? { dual: false, kind: focused.codecKind, total: focused.seriesBps || [] } : null,
          emptyText: "Streaming... 1-minute graph fills at 1s intervals",
        })}
      </div>`;

      const rowsHtml = sorted.length ? sorted.map((st) => {
        const pct = st.bps > 0 ? Math.max(4, Math.round((st.bps / maxRowBps) * 100)) : 0;
        const res = st.width && st.height ? `${st.width}x${st.height}` : "-";
        const fpsTxt = st.fps ? `${Math.round(st.fps)}${st.droppedFrames ? `<span class="perf-drop">/${st.droppedFrames}</span>` : ""}` : (st.droppedFrames ? `0<span class="perf-drop">/${st.droppedFrames}</span>` : "-");
        const cCls = st.codecKind === "h265" ? "is-h265" : st.codecKind === "h264" ? "is-h264" : "";
        return `<tr class="perf-cam-row${perfFocusCam === st.camId ? " is-focused" : ""}" data-perf-cam="${esc(st.camId)}" title="Click to plot ${esc(st.displayName)} on graph">
          <td class="perf-cam-name">${esc(st.displayName)}</td>
          <td><span class="perf-codec-tag ${cCls}">${esc(st.codec || st.transport || "-")}</span></td>
          <td>${esc(res)}</td>
          <td class="perf-rate-cell"><span>${esc(fmtBpsShort(st.bps))}</span><div class="perf-bar"><i class="${cCls}" style="width:${pct}%"></i></div></td>
          <td>${esc(fmtBytesShort(st.windowBytes))}</td>
          <td>${fpsTxt}</td>
          <td>${st.ttfbMs ? `${st.ttfbMs}ms` : "-"}</td>
          <td>${st.bufferSec ? `${st.bufferSec}s` : "-"}</td>
          <td>${st.reconnects || 0}</td>
        </tr>`;
      }).join("") : `<tr><td colspan="9" class="t-xxs">No active browser streams</td></tr>`;

      const footHtml = sorted.length ? `<tfoot><tr class="perf-total-row"><td>Total (${sorted.length})</td><td></td><td></td><td>${esc(fmtBps(bt.totalBps))}</td><td>${esc(fmtBytesShort(bt.windowBytes))}</td><td>${totalDrops ? `${totalDrops}d` : "-"}</td><td></td><td></td><td>${sorted.reduce((a, x) => a + (x.reconnects || 0), 0)}</td></tr></tfoot>` : "";

      bodyHtml = `${kpiHtml}
        ${buildCodecCompareHtml(bt.h265Bps, bt.h264Bps, h265Count, h264Count, compareNote)}
        ${chartHtml}
        <div class="table-scroll-wrap"><table class="perf-table mono"><thead><tr>
          ${thCell("name", "Camera")}${thCell("codec", "Codec")}${thCell("width", "Res")}${thCell("bps", "Rate")}${thCell("windowBytes", "1m")}${thCell("fps", "FPS")}${thCell("ttfbMs", "TTFB")}${thCell("bufferSec", "Buf")}${thCell("reconnects", "Rec")}
        </tr></thead><tbody>${rowsHtml}</tbody>${footHtml}</table></div>`;
    } else if (perfTab === "fleet") {
      const fd = perfFleetData;
      const ft = fd?.totals || {};
      const cams = (fd?.cameras || []).map((c) => ({
        ...c,
        displayName: cleanCamDisplayName(c.name || getCam(c.camId)?.name || c.camId),
        mainBps: Number(c.main?.bps) || 0,
        subBps: Number(c.sub?.bps) || 0,
      }));
      const focused = perfFocusCam ? cams.find((c) => c.camId === perfFocusCam) : null;
      const series = fd?.series || [];
      const peakBps = series.reduce((m, p) => Math.max(m, Number(p.totalBps) || 0), 0);
      const focusPeak = focused?.seriesBps?.length ? Math.max(...focused.seriesBps) : 0;
      const sorted = sortPerfRows(cams, perfSort.fleet, (c, k) => k === "name" ? c.displayName : c[k]);
      const maxRowBps = Math.max(1, ...sorted.map((c) => Number(c.totalBps) || 0));

      let effNote = "";
      if (ft.h265Pixels > 0 && ft.h264Pixels > 0 && ft.h265Bps > 0 && ft.h264Bps > 0) {
        const bpp265 = ft.h265Bps / (ft.h265Pixels / 1e6), bpp264 = ft.h264Bps / (ft.h264Pixels / 1e6);
        const ratio = bpp264 / bpp265;
        effNote = `Per-cam avg: H.265 ${fmtBps(ft.h265AvgBps)} vs H.264 ${fmtBps(ft.h264AvgBps)} · ${ratio >= 1.05 ? `H.265 is ${ratio.toFixed(1)}x more efficient/px` : `H.264 is ${(1 / Math.max(0.01, ratio)).toFixed(1)}x more efficient/px`}`;
      } else if (ft.h265Streams || ft.h264Streams) {
        effNote = `Per-cam avg: H.265 ${fmtBps(ft.h265AvgBps)} (${ft.h265Streams} active) · H.264 ${fmtBps(ft.h264AvgBps)} (${ft.h264Streams} active)`;
      }

      const kpiHtml = `<div class="perf-stat-grid is-4 mono">
        <div class="perf-stat-cell"><span class="t-xxs">Fleet Ingest</span><strong>${esc(fmtBps(ft.ingestBps))}</strong><span class="t-xxs perf-sub">1m ${esc(fmtBytesShort(ft.windowBytes))} · ${esc(fmtGbDay(ft.estGbPerDay))}</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">H.265 Main</span><strong class="t-h265">${esc(fmtBps(ft.h265Bps))}</strong><span class="t-xxs perf-sub">${ft.h265Streams || 0} cams · ${esc(fmtBps(ft.h265AvgBps))} avg</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">H.264 Sub</span><strong class="t-h264">${esc(fmtBps(ft.h264Bps))}</strong><span class="t-xxs perf-sub">${ft.h264Streams || 0} cams · ${esc(fmtBps(ft.h264AvgBps))} avg</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">NVR Egress</span><strong>${esc(fmtBps(ft.egressBps))}</strong><span class="t-xxs perf-sub">${ft.recorderConsumers || 0} rec · ${ft.viewerConsumers || 0} view (${esc(fmtBpsShort(ft.viewerEgressBps))})</span></div>
      </div>`;

      const chartHtml = `<div class="perf-chart-card">
        <div class="row-b mono perf-chart-hdr">
          <span>${focused ? `Focused: <strong>${esc(focused.displayName)}</strong> (H.265 + H.264) <button type="button" class="perf-link-btn" data-perf-clear-focus="1">All</button>` : "Last 60s Fleet Ingest (H.265 vs H.264)"}</span>
          <span class="t-xxs">Peak ${esc(fmtBps(focused ? focusPeak : peakBps))} · Avg ${esc(fmtBps(focused ? focused.avg1mBps : ft.avg1mIngestBps))}</span>
        </div>
        ${buildPerfChartSvg({
          points: series,
          maxSlots: Math.max(2, Math.round((fd?.windowSec || 60) / (fd?.sampleIntervalSec || 2))),
          focus: focused ? { dual: true, total: focused.seriesBps || [], h265: focused.mainSeriesBps || [], h264: focused.subSeriesBps || [] } : null,
          emptyText: perfFleetErr ? `Fleet telemetry error: ${perfFleetErr}` : (fd?.warming ? "Warming up 60s fleet sampler..." : "Loading NVR fleet bandwidth..."),
        })}
      </div>`;

      const rowsHtml = sorted.length ? sorted.map((c) => {
        const pct = c.totalBps > 0 ? Math.max(4, Math.round((c.totalBps / maxRowBps) * 100)) : 0;
        const mShare = c.totalBps > 0 ? Math.round((c.mainBps / c.totalBps) * 100) : 0;
        const mTitle = c.main?.width ? `${c.main.codec || "Main"} ${c.main.width}x${c.main.height}` : "Main stream";
        const sTitle = c.sub?.width ? `${c.sub.codec || "Sub"} ${c.sub.width}x${c.sub.height}` : "Sub stream";
        return `<tr class="perf-cam-row${perfFocusCam === c.camId ? " is-focused" : ""}" data-perf-cam="${esc(c.camId)}" title="Click to plot ${esc(c.displayName)} Main vs Sub on graph">
          <td class="perf-cam-name">${esc(c.displayName)}</td>
          <td class="t-h265" title="${esc(mTitle)}">${esc(fmtBpsShort(c.mainBps))}</td>
          <td class="t-h264" title="${esc(sTitle)}">${esc(fmtBpsShort(c.subBps))}</td>
          <td class="perf-rate-cell"><span>${esc(fmtBpsShort(c.totalBps))}</span><div class="perf-bar"><i class="is-h265" style="width:${Math.round(pct * mShare / 100)}%"></i><i class="is-h264" style="width:${Math.max(0, pct - Math.round(pct * mShare / 100))}%"></i></div></td>
          <td>${esc(fmtBytesShort(c.windowBytes))}</td>
          <td>${esc(fmtGbDay(c.estGbPerDay))}</td>
          <td title="${c.recorders || 0} recorders, ${c.viewers || 0} viewers">${c.viewers || 0}v/${c.recorders || 0}r</td>
        </tr>`;
      }).join("") : `<tr><td colspan="7" class="t-xxs">${esc(perfFleetErr || (fd?.warming ? "Sampling go2rtc streams..." : "No active fleet streams"))}</td></tr>`;

      const footHtml = sorted.length ? `<tfoot><tr class="perf-total-row"><td>Fleet (${sorted.length})</td><td class="t-h265">${esc(fmtBps(ft.h265Bps))}</td><td class="t-h264">${esc(fmtBps(ft.h264Bps))}</td><td>${esc(fmtBps(ft.ingestBps))}</td><td>${esc(fmtBytesShort(ft.windowBytes))}</td><td>${esc(fmtGbDay(ft.estGbPerDay))}</td><td>${ft.viewerConsumers || 0}v/${ft.recorderConsumers || 0}r</td></tr></tfoot>` : "";

      bodyHtml = `${kpiHtml}
        ${buildCodecCompareHtml(ft.h265Bps, ft.h264Bps, ft.h265Streams, ft.h264Streams, effNote)}
        ${chartHtml}
        <div class="table-scroll-wrap"><table class="perf-table mono"><thead><tr>
          ${thCell("name", "Camera")}${thCell("mainBps", "H.265 Main")}${thCell("subBps", "H.264 Sub")}${thCell("totalBps", "Total")}${thCell("windowBytes", "1m")}${thCell("estGbPerDay", "Est/d")}${thCell("viewers", "Clients")}
        </tr></thead><tbody>${rowsHtml}</tbody>${footHtml}</table></div>`;
    } else if (perfTab === "disk") {
      const rd = perfRecData;
      const dk = rd?.disk || {}, rt = rd?.totals || {}, rc = rd?.recorder || {}, pc = rd?.playbackCache || {}, dio = rd?.diskIo || null;
      const cams = (rd?.cameras || []).map((c) => ({
        ...c,
        displayName: cleanCamDisplayName(c.name || getCam(c.camId)?.name || c.camId),
      }));
      const sorted = sortPerfRows(cams, perfSort.disk, (c, k) => k === "name" ? c.displayName : c[k]);
      const maxCamBytes = Math.max(1, ...sorted.map((c) => Number(c.totalBytes) || 0));
      const volTot = Number(dk.totalBytes) || 0;
      const mainPct = volTot > 0 ? Math.min(100, (Number(dk.mainBytes) || 0) / volTot * 100) : 0;
      const subPct = volTot > 0 ? Math.min(100 - mainPct, (Number(dk.subBytes) || 0) / volTot * 100) : 0;
      const otherPct = volTot > 0 ? Math.min(100 - mainPct - subPct, (Number(dk.otherBytes) || 0) / volTot * 100) : 0;
      const reserveLeft = Math.max(0, Math.min(99, 100 - (Number(dk.reservePct) || 10)));
      const recOk = (rc.failingWorkers || 0) === 0 && (rc.activeWorkers || 0) > 0;
      const daysLbl = rt.recordedDays ? `${rt.recordedDays}d` : "0d";
      const targetLbl = dk.retentionDaysTarget ? `/${dk.retentionDaysTarget}d` : "";
      const spanLbl = rt.oldestDate && rt.newestDate ? `${rt.oldestDate} to ${rt.newestDate}` : "No segments indexed";
      const headroomLbl = dk.estDaysLeft > 0 ? `~${dk.estDaysLeft}d free` : `Reserve ${dk.reservePct || 10}%`;
      const ioLbl = dio ? ` · I/O${dio.device ? ` (${dio.device})` : ""}: W ${fmtByteRate(dio.writeBps)} / R ${fmtByteRate(dio.readBps)} (${dio.busyPct ?? 0}% busy)` : "";

      const kpiHtml = `<div class="perf-stat-grid is-4 mono">
        <div class="perf-stat-cell"><span class="t-xxs">Disk Free</span><strong>${esc(fmtBytesShort(dk.freeBytes))}</strong><span class="t-xxs perf-sub">of ${esc(fmtBytesShort(dk.totalBytes))} · ${dk.usedPct ?? 0}% used</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">Sauron Footage</span><strong>${esc(fmtBytesShort(rt.totalBytes))}</strong><span class="t-xxs perf-sub">${(rt.totalSegments || 0).toLocaleString()} segs · ${daysLbl}${targetLbl} · ${headroomLbl}</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">24h Written / Ev</span><strong>${esc(fmtBytesShort(rt.last24hBytes))}</strong><span class="t-xxs perf-sub">${rt.avgContinuity24hPct ?? 0}% cont · ${(rt.events24h || 0).toLocaleString()} ev (${rt.motionListeners ?? "-"} mot)</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">Recorders</span><strong class="${recOk ? "t-ok" : "t-h265"}">${rc.healthyWorkers ?? "-"}/${rc.activeWorkers ?? "-"} ${recOk ? "OK" : "WARN"}</strong><span class="t-xxs perf-sub">${rc.totalRestarts || 0} rst · ${rc.stallRestarts || 0} stall · ${rc.lastPruneRemoved || 0} pruned</span></div>
      </div>`;

      const volBarHtml = `<div class="perf-codec-box mono">
        <div class="perf-codec-row">
          <span class="perf-legend"><i class="perf-swatch is-h265"></i>Main <strong>${esc(fmtBytesShort(dk.mainBytes))}</strong></span>
          <span class="perf-legend"><i class="perf-swatch is-h264"></i>Sub <strong>${esc(fmtBytesShort(dk.subBytes))}</strong></span>
          <span class="perf-legend"><i class="perf-swatch is-other"></i>Other <strong>${esc(fmtBytesShort(dk.otherBytes))}</strong></span>
          <span class="perf-legend"><i class="perf-swatch is-free"></i>Free <strong>${esc(fmtBytesShort(dk.freeBytes))}</strong></span>
        </div>
        <div class="perf-split-bar is-vol" title="Auto-prune reserve threshold at ${dk.reservePct || 10}% free (${fmtBytesShort(dk.reserveBytes)})">
          <span class="perf-split-seg is-h265" style="width:${mainPct.toFixed(2)}%"></span>
          <span class="perf-split-seg is-h264" style="width:${subPct.toFixed(2)}%"></span>
          <span class="perf-split-seg is-other" style="width:${otherPct.toFixed(2)}%"></span>
          <span class="perf-reserve-tick" style="left:${reserveLeft.toFixed(1)}%"></span>
        </div>
        <div class="t-xxs perf-codec-note">${esc(dk.path || "/data/recordings")} (${esc(dk.fs || "-")}) · ${dk.segmentMinutes || 5}m fMP4 · Headers: ${pc.memoryEntries ?? 0} RAM / ${pc.diskHits ?? 0} disk hits / ${pc.prewarmed ?? 0} warm${esc(ioLbl)}</div>
      </div>`;

      const dailyChartHtml = `<div class="perf-chart-card">
        <div class="row-b mono perf-chart-hdr">
          <span>Daily Storage Written (${(rd?.daily || []).length}d)</span>
          <span class="t-xxs">Avg ${esc(fmtBytesShort(rt.avgDailyBytes))}/d · ${esc(spanLbl)}</span>
        </div>
        ${buildPerfDailyChartSvg(rd?.daily, perfRecErr ? `Recording stats error: ${perfRecErr}` : "Loading daily recording breakdown...")}
      </div>`;

      const rowsHtml = sorted.length ? sorted.map((c) => {
        const pct = c.totalBytes > 0 ? Math.max(4, Math.round((c.totalBytes / maxCamBytes) * 100)) : 0;
        const mShare = c.totalBytes > 0 ? Math.round((c.mainBytes / c.totalBytes) * 100) : 0;
        const wOk = c.workersTotal > 0 && c.workersHealthy === c.workersTotal && !c.workerStalled;
        const wCls = c.workersTotal === 0 ? "perf-sub" : (wOk ? "t-ok" : "t-h265");
        const wTip = c.workersTotal ? `${c.workersHealthy}/${c.workersTotal} healthy, ${c.workerRestarts || 0} restarts${c.workerStalled ? " (stalled)" : ""}${c.workerError ? ` - ${c.workerError}` : ""}` : "No active worker";
        const cont = Number(c.continuity24hPct) || 0;
        const contCls = cont >= 99 ? "t-ok" : cont >= 95 ? "t-h265" : "t-warn-red";
        return `<tr>
          <td class="perf-cam-name" title="${esc(`${c.oldestDate || "-"} to ${c.newestDate || "-"} (${c.recordedHours || 0}h, ${(c.totalSegments || 0).toLocaleString()} segs)`) }">${esc(c.displayName)}</td>
          <td class="t-h265">${esc(fmtBytesShort(c.mainBytes))}</td>
          <td class="t-h264">${esc(fmtBytesShort(c.subBytes))}</td>
          <td class="perf-rate-cell"><span>${esc(fmtBytesShort(c.totalBytes))}</span><div class="perf-bar"><i class="is-h265" style="width:${Math.round(pct * mShare / 100)}%"></i><i class="is-h264" style="width:${Math.max(0, pct - Math.round(pct * mShare / 100))}%"></i></div></td>
          <td>${esc(fmtBytesShort(c.last24hBytes))}</td>
          <td class="${contCls}" title="24-hour recording continuity">${cont > 0 ? `${cont.toFixed(1)}%` : "-"}</td>
          <td>${c.events24h || 0}</td>
          <td class="${wCls}" title="${esc(wTip)}">${c.workersTotal ? `${c.workersHealthy}/${c.workersTotal}${c.workerRestarts ? ` (${c.workerRestarts}r)` : ""}` : "-"}</td>
        </tr>`;
      }).join("") : `<tr><td colspan="8" class="t-xxs">${esc(perfRecErr || "Loading recording & disk stats...")}</td></tr>`;

      const footHtml = sorted.length ? `<tfoot><tr class="perf-total-row"><td>Total (${sorted.length})</td><td class="t-h265">${esc(fmtBytesShort(rt.mainBytes))}</td><td class="t-h264">${esc(fmtBytesShort(rt.subBytes))}</td><td>${esc(fmtBytesShort(rt.totalBytes))}</td><td>${esc(fmtBytesShort(rt.last24hBytes))}</td><td>${rt.avgContinuity24hPct ? `${rt.avgContinuity24hPct}%` : "-"}</td><td>${rt.events24h || 0}</td><td>${rc.healthyWorkers ?? "-"}/${rc.activeWorkers ?? "-"}</td></tr></tfoot>` : "";

      bodyHtml = `${kpiHtml}
        ${volBarHtml}
        ${dailyChartHtml}
        <div class="table-scroll-wrap"><table class="perf-table mono"><thead><tr>
          ${thCell("name", "Camera")}${thCell("mainBytes", "Main")}${thCell("subBytes", "Sub")}${thCell("totalBytes", "Total")}${thCell("last24hBytes", "24h")}${thCell("continuity24hPct", "24h%")}${thCell("events24h", "Ev")}${thCell("workersHealthy", "Rec")}
        </tr></thead><tbody>${rowsHtml}</tbody>${footHtml}</table></div>`;
    } else {
      const sd = perfSysData;
      const sys = sd?.system || {}, rt = sd?.runtime || {}, ca = sd?.caches || {};
      const viewers = Array.isArray(sd?.viewers) ? sd.viewers : [];
      const routes = Array.isArray(sd?.routes) ? sd.routes : [];
      const dbC = ca.db || {}, g2C = ca.go2rtc || {}, pbC = ca.playbackIndex || {}, tlC = ca.timelineCache || {}, frC = ca.frameCache || {}, sem = ca.semaphores || {};
      const series = Array.isArray(sys.series) ? sys.series : [];
      const maxSlots = Math.max(2, Math.round((sys.windowSec || 60) / (sys.sampleIntervalSec || 2)));

      const memRss = sys.cgroupMemRss || 0, memCache = sys.cgroupMemCache || 0, memLim = sys.cgroupMemLimit || 0;
      const memHeadline = memRss > 0 ? `${fmtBytesShort(memRss)} RSS` : (rt.heapAllocMb != null ? `${rt.heapAllocMb} MB heap` : "-");
      const memSub = memLim > 0
        ? `+${fmtBytesShort(memCache)} cache / ${fmtBytesShort(memLim)} · Host ${fmtBytesShort(sys.hostMemAvail)} free`
        : (sys.hostMemTotal ? `Host ${fmtBytesShort(sys.hostMemAvail)} / ${fmtBytesShort(sys.hostMemTotal)} free` : `Go sys ${rt.sysMb ?? "-"} MB`);
      const ioTotIops = Math.round((Number(sys.diskReadIops) || 0) + (Number(sys.diskWriteIops) || 0));
      const busyCls = (sys.diskBusyPct || 0) >= 85 ? "t-warn-red" : (sys.diskBusyPct || 0) >= 55 ? "t-h265" : "t-ok";

      const kpiHtml = `<div class="perf-stat-grid is-4 mono">
        <div class="perf-stat-cell"><span class="t-xxs">CPU / iowait</span><strong>${sys.available ? `${sys.cpuPct}%` : "-"}${sys.available ? ` <span class="t-h265 perf-inline-sm">io ${sys.iowaitPct}%</span>` : ""}</strong><span class="t-xxs perf-sub">Sauron ${sys.containerCpuPct ?? 0}% · load ${sys.load1 ?? 0}/${sys.load5 ?? 0}</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">Container RAM</span><strong>${esc(memHeadline)}</strong><span class="t-xxs perf-sub">${esc(memSub)}</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">Disk I/O${sys.diskDevice ? ` (${esc(sys.diskDevice)})` : ""}</span><strong class="${busyCls}">W ${esc(fmtByteRate(sys.diskWriteBps))}</strong><span class="t-xxs perf-sub">R ${esc(fmtByteRate(sys.diskReadBps))} · ${sys.diskBusyPct ?? 0}% busy · ${ioTotIops} IOPS</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">PIDs &amp; Uptime</span><strong>${sys.pidsCurrent ? `${sys.pidsCurrent}/${sys.pidsMax || "-"}` : `${rt.goroutines ?? "-"} gr`}</strong><span class="t-xxs perf-sub">Up ${esc(fmtUptime(rt.uptimeSec))} · g2 ${rt.go2rtcRestarts || 0}r · ${rt.motionListeners ?? "-"} mot</span></div>
      </div>`;

      const chartsHtml = `<div class="perf-sys-charts">
        <div class="perf-chart-card">
          <div class="row-b mono perf-chart-hdr">
            <span>CPU &amp; iowait (60s)</span>
            <span class="t-xxs"><span class="t-h264">App</span> · <span class="t-h265">IO</span></span>
          </div>
          ${buildPerfMiniSeriesSvg({
            points: series, maxSlots, fixedMax: 100, ariaLabel: "Last 60 seconds CPU and iowait chart",
            emptyText: perfSysErr ? `Error: ${perfSysErr}` : "Sampling CPU...",
            series: [
              { stroke: "#e2e8f0", fill: "rgba(226,232,240,0.08)", width: 1.2, get: (p) => p.cpuPct },
              { stroke: "#38bdf8", fill: "rgba(56,189,248,0.16)", width: 1.5, get: (p) => p.containerCpuPct },
              { stroke: "#f59e0b", fill: "rgba(245,158,11,0.18)", width: 1.5, get: (p) => p.iowaitPct },
            ],
          })}
        </div>
        <div class="perf-chart-card">
          <div class="row-b mono perf-chart-hdr">
            <span>Disk I/O &amp; Busy% (60s)</span>
            <span class="t-xxs"><span class="t-h265">W</span> · <span class="t-h264">R</span> · <span class="t-warn-red">Busy</span></span>
          </div>
          ${buildPerfMiniSeriesSvg({
            points: series, maxSlots, minMax: 2 * 1048576, fmtY: (v) => fmtByteRate(v), ariaLabel: "Last 60 seconds Disk IO chart",
            emptyText: perfSysErr ? `Error: ${perfSysErr}` : "Sampling Disk I/O...",
            series: [
              { stroke: "#f59e0b", fill: "rgba(245,158,11,0.20)", width: 1.6, get: (p) => p.diskWriteBps },
              { stroke: "#38bdf8", fill: "rgba(56,189,248,0.16)", width: 1.4, get: (p) => p.diskReadBps },
              { stroke: "#fb7185", width: 1.1, dash: "3 2", scaleMax: 100, get: (p) => p.diskBusyPct },
            ],
          })}
        </div>
      </div>`;

      const snapTot = (g2C.snapHits || 0) + (g2C.snapStaleHits || 0) + (g2C.snapMisses || 0);
      const snapPct = snapTot > 0 ? `${Math.round(((g2C.snapHits || 0) + (g2C.snapStaleHits || 0)) * 100 / snapTot)}%` : "-";
      const cachesHtml = `<div class="perf-stat-grid is-4 mono">
        <div class="perf-stat-cell"><span class="t-xxs">SQLite DB / WAL</span><strong>${esc(fmtBytesShort(dbC.dbBytes))} / ${esc(fmtBytesShort(dbC.walBytes))}</strong><span class="t-xxs perf-sub">Wr waits: ${dbC.writerWaits || 0} (${dbC.writerWaitMs || 0}ms)</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">Snap Cache</span><strong>${g2C.snapCacheEntries ?? 0} (${esc(fmtBytesShort(g2C.snapCacheBytes))})</strong><span class="t-xxs perf-sub">Hit ${snapPct} · HTTP ${g2C.snapNativeHTTP || 0} / FF ${g2C.snapFFmpegFallback || 0}</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">Header / TL Cache</span><strong>${pbC.memoryEntries ?? 0}R / ${pbC.diskHits ?? 0}D / ${pbC.prewarmed ?? 0}W</strong><span class="t-xxs perf-sub">TL ${tlC.entries ?? 0}/${tlC.maxSize ?? 16} (${esc(fmtBytesShort(tlC.bytes))}) · Fr ${frC.hits || 0}h</span></div>
        <div class="perf-stat-cell"><span class="t-xxs">Semaphores / Go</span><strong>Frame ${sem.frameInUse || 0}/${sem.frameCap || 3}</strong><span class="t-xxs perf-sub">Heap ${rt.heapAllocMb ?? "-"}M · GC ${rt.numGc ?? 0} (${rt.gcPauseTotalMs ?? 0}ms)</span></div>
      </div>`;

      const recWorkerCount = Number(perfFleetData?.totals?.recorderConsumers) || 0;
      const viewersHtml = `<div class="perf-section-box mono">
        <div class="row-b perf-chart-hdr"><strong>Connected Viewers (${viewers.reduce((a, v) => a + (v.streamCount || 0), 0)} streams)</strong><span class="t-xxs">Excludes ${recWorkerCount ? `${recWorkerCount} ` : ""}local recorder workers</span></div>
        ${viewers.length ? `<table class="perf-table mono"><thead><tr><th>Client</th><th>Proto</th><th>Streams</th><th>Egress</th></tr></thead><tbody>
          ${viewers.map((v) => {
            const list = (v.streams || []).slice(0, 4).join(", ") + ((v.streams || []).length > 4 ? ` +${v.streams.length - 4}` : "");
            return `<tr><td title="${esc(v.userAgent || v.remoteIp || "")}">${esc(v.client)}</td><td><span class="perf-codec-tag is-h264">${esc(v.protocol)}</span></td><td class="perf-stream-list" title="${esc((v.streams || []).join(", "))}">${v.streamCount} (${esc(list)})</td><td>${esc(fmtBps(v.egressBps))}</td></tr>`;
          }).join("")}
        </tbody></table>` : `<div class="t-xxs perf-sub" style="padding:3px 0">No external viewers active</div>`}
      </div>`;

      const routesHtml = `<div class="table-scroll-wrap"><table class="perf-table mono"><thead><tr><th>Top API Routes (by p95)</th><th>Cnt</th><th>p50</th><th>p95</th><th>Max</th><th>Err</th></tr></thead><tbody>
        ${routes.length ? routes.map((r) => `<tr><td class="perf-route-name" title="${esc(r.route)}">${esc(r.route)}</td><td>${r.count}</td><td>${r.p50Ms}ms</td><td class="${r.p95Ms >= 300 ? "t-h265" : ""}">${r.p95Ms}ms</td><td>${r.maxMs}ms</td><td class="${r.errors ? "t-warn-red" : ""}">${r.errors || 0}</td></tr>`).join("") : `<tr><td colspan="6" class="t-xxs">${esc(perfSysErr || "Loading server metrics...")}</td></tr>`}
      </tbody></table></div>`;

      bodyHtml = `${kpiHtml}${chartsHtml}${cachesHtml}${viewersHtml}${routesHtml}`;
    }

    const h = perfFleetData?.health;
    const footerHtml = h ? `<div class="perf-footer mono t-xxs">
      <span>Rec: <strong>${h.recordersHealthy ?? "-"}/${h.recordersActive ?? "-"}</strong></span>
      ${h.diskFreeBytes != null ? `<span>Disk: <strong>${esc(fmtBytesShort(h.diskFreeBytes))} free</strong></span>` : ""}
      ${h.diskWriteBps != null ? `<span>I/O: <strong>W ${esc(fmtByteRate(h.diskWriteBps))} (${h.diskBusyPct ?? 0}%)</strong></span>` : ""}
      ${h.cpuPct != null ? `<span>CPU: <strong>${h.cpuPct}%</strong> (io ${h.iowaitPct ?? 0}%)</span>` : `<span>Snap: <strong>${h.snapHitPct != null ? `${h.snapHitPct}%` : "-"}</strong></span>`}
    </div>` : "";

    el.innerHTML = `${headerHtml}${bodyHtml}${footerHtml}`;
    const wrap = el.querySelector(".table-scroll-wrap");
    if (wrap && prevScroll) wrap.scrollTop = prevScroll;
  }
  function togglePerfDrawer(force) {
    perfDrawerOpen = typeof force === "boolean" ? force : !perfDrawerOpen;
    const el = $("perf-drawer");
    if (!el) return;
    el.classList.toggle("hidden", !perfDrawerOpen);
    const railBtn = $("btn-rail-diagnostics");
    if (railBtn) {
      railBtn.classList.toggle("active", perfDrawerOpen);
      railBtn.setAttribute("aria-pressed", String(perfDrawerOpen));
    }
    if (perfDrawerTimer) { clearInterval(perfDrawerTimer); perfDrawerTimer = null; }
    if (!perfDrawerOpen) {
      [perfFleetCtrl, perfRecCtrl, perfSysCtrl].forEach((c) => { if (c && typeof c.abort === "function") tryDo(() => c.abort()); });
      perfFleetCtrl = perfRecCtrl = perfSysCtrl = null;
    }
    window.SauronStreamPlayer?.setTelemetryEnabled?.(perfDrawerOpen);
    if (perfDrawerOpen) {
      perfFleetPollTick = 0;
      pollPerfFleet(true);
      if (perfTab === "disk") pollPerfRec(true);
      if (perfTab === "system") pollPerfSys(true);
      renderPerfDrawer();
      perfDrawerTimer = setInterval(() => {
        if (document.hidden) return;
        perfFleetPollTick++;
        if (perfFleetPollTick % 2 === 0) {
          pollPerfFleet(false);
          if (perfTab === "system") pollPerfSys(false);
        }
        if (perfTab === "disk" && perfFleetPollTick % 10 === 0) pollPerfRec(false);
        renderPerfDrawer();
      }, 1000);
    }
  }

  // --- Resilient API Client (AbortController + Timeout + ETag/304 + Net Banner) ---
  let netFailStreak = 0;
  const abortByKey = new Map(), etagByKey = new Map();

  function syncNetBanner(degraded, msg) {
    const el = $("net-banner");
    if (!el) return;
    if (!degraded) return el.classList.add("hidden");
    el.textContent = msg || "Sauron NVR unreachable - retrying automatically...";
    el.classList.remove("hidden");
  }
  function abortChannel(key) {
    const prev = abortByKey.get(key);
    if (prev) { tryDo(() => prev.abort()); abortByKey.delete(key); }
  }
  async function apiRequest(method, url, body, o = {}) {
    const headers = { Accept: "application/json" };
    // One validator per active dataset. A 304 can only refer to the data still on screen.
    const cached = o.etagKey && etagByKey.get(o.etagKey);
    if (!o.bypassEtag && cached?.url === url) headers["If-None-Match"] = cached.etag;
    let ac = null;
    if (typeof AbortController !== "undefined") {
      if (o.abortKey) abortChannel(o.abortKey);
      ac = new AbortController();
      if (o.abortKey) abortByKey.set(o.abortKey, ac);
    }
    let timedOut = false;
    const timer = ac ? setTimeout(() => { timedOut = true; ac.abort(); }, o.timeoutMs || 12000) : null;
    const fetchOpts = { method, headers, credentials: "same-origin", signal: ac ? ac.signal : undefined };
    if (o.bypassEtag) fetchOpts.cache = "reload";
    if (body !== undefined && body !== null) { headers["Content-Type"] = "application/json"; fetchOpts.body = JSON.stringify(body); }
    const t0 = performance.now();
    try {
      const resp = await fetch(url, fetchOpts);
      const stHdr = resp.headers.get("Server-Timing") || "";
      if (resp.status === 304 && headers["If-None-Match"]) {
        netFailStreak = 0; syncNetBanner(false);
        SauronPerf.recordApi(method, url, performance.now() - t0, 304, true, stHdr);
        return { _notModified: true };
      }
      const json = resp.status === 204 ? null : resp.ok ? await resp.json() : await resp.json().catch(() => null);
      if (ac?.signal.aborted) throw new DOMException("Request cancelled", "AbortError");
      SauronPerf.recordApi(method, url, performance.now() - t0, resp.status, false, stHdr);
      if (!resp.ok) { const err = new Error((json && (json.error || json.message)) || `HTTP ${resp.status} ${resp.statusText}`); err.status = resp.status; throw err; }
      netFailStreak = 0; syncNetBanner(false);
      if (o.etagKey) {
        const etag = resp.headers.get("ETag");
        if (etag) etagByKey.set(o.etagKey, { url, etag }); else etagByKey.delete(o.etagKey);
      }
      return json;
    } catch (err) {
      if (timedOut) err = new Error("Sauron request timed out");
      else if (err?.name === "AbortError") throw err;
      if (!err || !err.status) {
        SauronPerf.recordApi(method, url, performance.now() - t0, 0, false, "");
        if (!o.silentNetError && ++netFailStreak >= 2) syncNetBanner(true);
      }
      throw err;
    } finally {
      if (timer) clearTimeout(timer);
      if (o.abortKey && abortByKey.get(o.abortKey) === ac) abortByKey.delete(o.abortKey);
    }
  }
  const api = {
    get: (u, o) => apiRequest("GET", u, null, o), post: (u, b, o) => apiRequest("POST", u, b, o),
    put: (u, b, o) => apiRequest("PUT", u, b, o), del: (u, o) => apiRequest("DELETE", u, null, o),
  };

  // --- Normalizers & O(1) Camera Indexes ---
  function normCapabilities(raw) {
    const c = raw && typeof raw === "object" && !Array.isArray(raw) ? raw : {};
    return { onvifMotion: Boolean(c.onvifMotion), onvifEncoderControl: Boolean(c.onvifEncoderControl) };
  }
  function extractUrlPart(url, part) {
    const raw = String(url || "").trim();
    if (!raw) return "";
    return tryDo(() => { const p = new URL(raw); return part === "user" ? decodeURIComponent(p.username || "").trim() : String(p.hostname || "").replace(/^\[|\]$/g, ""); })
      ?? (part === "host" ? (raw.match(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\/(?:[^@/\s]+@)?(\[[^\]]+\]|[^:/\s]+)/)?.[1] || "").replace(/^\[|\]$/g, "") : "");
  }
  function formatMacAddress(raw) {
    const s = String(raw || "").trim();
    if (!s) return "";
    const hex = s.replace(/[^0-9a-fA-F]/g, "").toUpperCase();
    return hex.length === 12 ? hex.match(/.{2}/g).join(":") : s.toUpperCase();
  }
  function normCamera(raw) {
    const id = String(raw.id || ""), recRaw = raw.recording || {}, caps = normCapabilities(raw.capabilities);
    const rawRes = String(raw.resolution || recRaw.resolution || "1920x1080").replace("×", "x"), rawCodec = raw.codec || recRaw.codec || "H.264";
    const mainUrl = raw.mainUrl || "", subUrl = raw.subUrl || "";
    const gf = String(raw.gridFit || "stretch").toLowerCase(), recMode = recRaw.mode || "continuous";
    return {
      id, name: raw.name || id || "Camera", location: raw.location || "Local LAN", brand: raw.brand || "", model: raw.model || "",
      ip: String(raw.ip || "").trim() || extractUrlPart(mainUrl, "host") || extractUrlPart(subUrl, "host"),
      macAddress: formatMacAddress(raw.macAddress),
      username: String(raw.username || "").trim() || extractUrlPart(mainUrl, "user") || extractUrlPart(subUrl, "user"),
      mainUrl, subUrl, resolution: rawRes.replace("x", "×"), codec: rawCodec, fps: Number(raw.fps || recRaw.fps || 30),
      bitrateMbps: Number(recRaw.bitrateMbps ?? 4.5),
      status: String(raw.status || "online").toLowerCase(),
      recordingActive: raw.recordingActive !== undefined ? Boolean(raw.recordingActive) : recMode !== "off",
      audioEnabled: recRaw.audio !== undefined ? Boolean(recRaw.audio) : raw.audioEnabled !== false,
      gridFit: ["stretch", "fit", "crop"].includes(gf) ? gf : "stretch",
      encoderCaps: raw.encoderCaps || null, capabilities: caps, controls: raw.controls,
      recording: {
        mode: recMode, streamTier: recRaw.streamTier || (subUrl ? (recMode === "smart-dual" ? "dual" : "main") : "main"),
        motionSource: recRaw.motionSource || (caps.onvifMotion ? "camera-native" : "continuous-only"),
        resolution: rawRes, codec: rawCodec, fps: Number(recRaw.fps || raw.fps || 15),
        bitrateMbps: Number(recRaw.bitrateMbps ?? 6.0),
        keyframeSec: Number(recRaw.keyframeSec ?? 2), quality: Number(recRaw.quality ?? 6) || 6,
        bitrateControl: String(recRaw.bitrateControl || "VBR").toUpperCase() === "CBR" ? "CBR" : "VBR",
        audio: recRaw.audio !== undefined ? Boolean(recRaw.audio) : true,
        preBufferSec: Number(recRaw.preBufferSec ?? 10), postBufferSec: Number(recRaw.postBufferSec ?? 15),
        onvifSynced: Boolean(recRaw.onvifSynced), pushMethod: String(recRaw.pushMethod || ""),
      },
      detections: Array.isArray(raw.detections) ? raw.detections : [],
    };
  }
  function normHardware(raw) {
    if (!raw || typeof raw !== "object") return null;
    const h = raw.host || raw.hardware || raw, rawDevs = h.detectedDevices;
    const devices = Array.isArray(rawDevs) ? rawDevs.map((d) => ({
      id: d.id || "cpu", kind: d.kind || "cpu", name: d.name || d.shortName || "Host CPU", shortName: d.shortName || d.name || "Host CPU",
      vendor: d.vendor || "", runtime: d.runtime || "go2rtc / FFmpeg (-c copy)", spec: d.spec || "",
      utilizationPct: Math.round(Number(d.utilizationPct ?? 0)),
      tempC: d.tempC ?? null, powerW: d.powerW ?? null, inferMs: d.inferMs ?? null,
      memoryLabel: d.memoryLabel || "System RAM", memoryUsedPct: Math.round(Number(d.memoryUsedPct ?? 0)),
      capabilities: Array.isArray(d.capabilities) ? d.capabilities : [],
      loadedModels: Array.isArray(d.loadedModels) ? d.loadedModels : [], note: d.note || "",
    })) : [];
    const modes = Array.isArray(h.availableModes) ? h.availableModes.map((m) => ({
      id: m.id || "default", name: m.name || m.shortName || "Default Mode", shortName: m.shortName || m.name || "Default",
      badge: m.badge || "", powerEstimateW: m.powerEstimateW ?? null, summary: m.summary || "", routing: m.routing || {},
    })) : [];
    const hwEnc = h.hwEncoder && typeof h.hwEncoder === "object" && (h.hwEncoder.id || h.hwEncoder.label)
      ? { id: h.hwEncoder.id || "hw", label: h.hwEncoder.label || h.hwEncoder.id } : null;
    const canRunLocalAi = Boolean(h.canRunLocalAi);
    const activeModeId = h.activeModeId || h.defaultModeId || modes[0]?.id || "recorder-only";
    const routing = h.customRouting || (modes.find((m) => m.id === activeModeId) || modes[0])?.routing || {};
    return {
      hostSummary: h.hostSummary || (canRunLocalAi ? "Local AI Hardware Ready" : "Zero-Transcode Recorder Host"),
      osProbe: h.osProbe || "Linux Runtime Probe", probeLatencyMs: Number(h.probeLatencyMs ?? 0),
      lastScanned: h.lastScanned || "Auto-probed", canRunLocalAi,
      hwEncoder: hwEnc, detectedDevices: devices, availableModes: modes, activeModeId, routing: { ...routing },
    };
  }
  function normStorage(raw) {
    const s = raw && typeof raw === "object" ? raw : {}, ret = s.retention || {}, ds = s.directoryStatus || {};
    return {
      recordingDirectory: s.recordingDirectory || "/data/recordings",
      exportDirectory: s.exportDirectory || "/data/saved",
      segmentMinutes: Number(s.segmentMinutes ?? 5),
      retention: {
        continuousDays: Number(ret.continuousDays ?? s.retentionDaysContinuous ?? 14),
        smartEventDays: Number(ret.smartEventDays ?? s.retentionDaysSmartEvent ?? 30),
        freeSpaceReservePct: Number(ret.freeSpaceReservePct ?? s.freeSpaceReservePct ?? 10),
      },
      directoryStatus: {
        valid: ds.valid !== false, writable: ds.writable !== false,
        freeGb: Number(ds.freeGb ?? 0), totalGb: Number(ds.totalGb ?? 0),
        fs: ds.fs || "local", lastChecked: ds.lastChecked || "Verified • Read/Write OK",
      },
      directoryPresets: Array.isArray(s.directoryPresets) ? s.directoryPresets : [],
      segmentCount: Number(s.segmentCount ?? s.totalSegments ?? 0), totalRecordedGb: Number(s.totalRecordedGb ?? 0),
    };
  }
  function normEvent(raw) {
    const id = String(raw.id || ""), cameraId = String(raw.cameraId || ""), cam = getCam(cameraId);
    const rawStartMs = Number(raw.startMs ?? 0), startMs = Number.isFinite(rawStartMs) ? rawStartMs : 0;
    const rawEndMs = Number(raw.endMs ?? 0), endMs = Number.isFinite(rawEndMs) ? rawEndMs : 0;
    const rawStartSec = Number(raw.startSec ?? -1);
    let startSec = Number.isFinite(rawStartSec) ? rawStartSec : -1;
    if (startSec < 0 && startMs > 0) { const d = new Date(startMs); startSec = d.getHours() * 3600 + d.getMinutes() * 60 + d.getSeconds(); }
    if (!Number.isFinite(startSec) || startSec < 0) startSec = 0;
    const rawDur = Number(raw.durationSec ?? (endMs > startMs ? Math.round((endMs - startMs) / 1000) : 1));
    const durationSec = Math.max(1, Number.isFinite(rawDur) ? rawDur : 1);
    const cat = String(raw.category || "motion").toLowerCase();
    const thumbRaw = raw.thumbnail || (id ? `/api/v1/events/${encodeURIComponent(id)}/thumb` : "");
    return {
      id, cameraId, cameraName: cleanCamDisplayName(raw.cameraName || (cam ? cam.name : cameraId)),
      startSec, durationSec, category: cat, personName: raw.personName || null,
      title: raw.title || `${cat[0].toUpperCase() + cat.slice(1)} Detected`,
      thumbnail: safeAssetUrl(thumbRaw, "./assets/titanium-lens.png"),
      timeStr: raw.timeStr || secToClock12(startSec, true),
    };
  }
  function normSearchEvent(raw) {
    const ev = normEvent(raw), { startSec, durationSec } = ev, dateIso = String(raw.dateIso || todayIso()).slice(0, 10);
    const summary = raw.summary || "", tags = Array.isArray(raw.tags) ? raw.tags.join(" ") : "";
    return {
      ...ev, dateIso, summary, personId: raw.personId || null,
      searchText: `${ev.title} ${summary} ${ev.cameraName} ${ev.personName || ""} ${ev.category} ${tags}`.toLowerCase(),
      endTimeStr: raw.endTimeStr || secToClock12(startSec + durationSec, true),
      relativeTime: `${dateIso} • ${secToClock12(startSec, false)}`,
      sizeMb: Number(Math.max(4, durationSec * 0.65).toFixed(1)),
    };
  }
  function normPerson(raw) {
    const name = raw.name || "Visitor";
    return {
      id: String(raw.id || ""), name, shortName: raw.shortName || String(name).split(" ")[0],
      role: raw.role || "Recognized Face", avatar: safeAssetUrl(raw.avatar, ""),
      sightingsCount: Number(raw.sightingsCount ?? 0),
      muteAlertsWhenHome: Boolean(raw.muteAlertsWhenHome ?? raw.muted), autoBlurInExports: Boolean(raw.autoBlurInExports ?? raw.blurExports),
    };
  }

  // --- Application State & O(1) Maps ---
  const savedGrid = Number(lsGet("sauron-web-preferred-grid"));
  const preferredGrid = [4, 9, 16].includes(savedGrid) ? savedGrid : 16;
  const talkBoostLevels = [0, 6, 12, 18];
  const savedTalkBoost = lsGet("sauron-web-talk-boost");
  const camMap = new Map(), camColorMap = new Map();
  let sortedCamerasCache = [];

  const state = {
    booted: false, bootError: null, serverVersion: "", canRunLocalAiHint: false,
    view: "cameras", settingsTab: "cameras", theme: "dark",
    cameras: [], selectedCameras: [], prevMultiCameras: [], focusedCamId: null, pickerOpen: false,
    recordedDays: [makeDayMeta(todayIso(), { hasRecording: false })], selectedDateIso: todayIso(),
    calendarOpen: false, calMonthCursor: { year: new Date().getFullYear(), month: new Date().getMonth() },
    timelineZoomMins: 1440, timelineCustomSpanSec: null, timelineWinStartSec: 0, timelineManualPan: false,
    timelineSegments: [], timelineEvents: [], timelineLoadedDateIso: "",
    seekEpoch: 0, seekPending: false, seekPendingCams: new Set(), seekBarrierTimer: null, eventFocus: null,
    isLive: true, playheadSec: currentSecOfDay(), playing: true, frameIndex: 0, frameStepMode: false, speedIdx: 0,
    showAiBoxes: true, soloMuted: false, startSoloWithSound: lsGet("sauron-web-solo-sound") !== "false",
    talkBoostDb: talkBoostLevels.find(db => String(db) === savedTalkBoost) ?? 12,
    timelineHidden: false, fullscreen: false, layoutTarget: preferredGrid, preferredGrid,
    layoutCameraSets: {}, layoutPrefsUpdatedAtMs: 0, layoutPrefsBootSynced: false, layoutSetsLoaded: false,
    scrubbing: false, suppressClick: false, cameraZoom: Object.create(null),
    events: [], people: [], peopleLoaded: false, hardwareLoaded: false, storageLoaded: false,
    searchQuery: "", searchCategory: "all", searchPersonId: "all", searchCameraId: "all", previewEventId: null, clipModalCtrl: null,
    hardware: null, rescanningHw: false, storage: normStorage(null), dirBrowseOpen: false,
    dirRecDraft: "/data/recordings", dirExpDraft: "/data/saved", dirError: null, rebuildingIndex: false, rebuildSummary: null,
    settingsCamId: null, settingsCamsExpanded: true, pushNameToCamera: true, camSnapTs: Date.now(), recMaxQualityPreset: false,
    addCamOpen: false, addCamTab: "discover", lanScanning: false, lanScanned: false, lanScanSubnet: lsGet("sauron-scan-subnet", ""),
    lanScanMeta: null, lanCredUser: "admin", lanDiscovered: [], lanScanError: null,
    ipProbeAddr: "", ipProbeUser: "admin", ipProbing: false, ipProbeError: null, ipIdentified: null,
    manCamName: "", manCamLoc: "", manCamRtsp: "", manCamSub: "", manTesting: false, manTestStatus: null,
    exportCtx: null, exportDest: "computer", exportRunning: false, exportResult: null, exportError: null,
  };

  // Coalesce pointer motion, but commit the actual release position even between frames.
  let cancelDrag;
  function bindWindowDrag({ pointerId }, paint, commit, cleanup) {
    let frame = 0, latest;
    const move = ev => {
      if (ev.pointerId !== pointerId) return;
      latest = ev;
      if (!frame) frame = requestAnimationFrame(() => { frame = 0; paint(latest); });
    };
    const finish = ev => {
      if (ev?.pointerId != null && ev.pointerId !== pointerId) return;
      cancelAnimationFrame(frame);
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", finish);
      window.removeEventListener("pointercancel", finish);
      window.removeEventListener("blur", finish);
      cancelDrag = null;
      try { if (ev?.type === "pointerup") commit(ev); }
      finally { cleanup?.(); }
    };
    cancelDrag = finish;
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", finish);
    window.addEventListener("pointercancel", finish);
    window.addEventListener("blur", finish);
  }

  // --- Compact Inline SVG Icons ---
  const svgI = (body, sw = 1.7) => `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="${sw}" stroke-linecap="round" stroke-linejoin="round">${body}</svg>`;
  const svgF = (body) => `<svg viewBox="0 0 24 24" fill="currentColor">${body}</svg>`;
  const ICONS = {
    play: svgF('<polygon points="6 4 20 12 6 20 6 4"/>'),
    pause: svgF('<rect x="6" y="4" width="4" height="16" rx="1"/><rect x="14" y="4" width="4" height="16" rx="1"/>'),
    prevFrame: svgF('<rect x="5" y="5" width="2.4" height="14" rx="0.8"/><polygon points="18 5 9 12 18 19 18 5"/>'),
    nextFrame: svgF('<polygon points="6 5 15 12 6 19 6 5"/><rect x="16.6" y="5" width="2.4" height="14" rx="0.8"/>'),
    expand: svgI('<path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7"/>'),
    minimize: svgI('<path d="M8 3v3a2 2 0 0 1-2 2H3M21 8h-3a2 2 0 0 1-2-2V3M3 16h3a2 2 0 0 1 2 2v3M16 21v-3a2 2 0 0 1 2-2h3"/>'),
    fullscreen: svgI('<path d="M8 3H5a2 2 0 0 0-2 2v3M21 8V5a2 2 0 0 0-2-2h-3M3 16v3a2 2 0 0 0 2 2h3M16 21h3a2 2 0 0 0 2-2v-3"/>'),
    eye: svgI('<path d="M2 12s3.8-7 10-7 10 7 10 7-3.8 7-10 7-10-7-10-7z"/><circle cx="12" cy="12" r="3"/>'),
    download: svgI('<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/>'),
    tv: svgI('<rect x="2" y="4" width="20" height="13" rx="2.5"/><path d="M8 20h8M12 17v3"/>'),
    layers: svgI('<polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 12 12 17 22 12"/>'),
    check: svgI('<polyline points="20 6 9 17 4 12"/>', 2.2),
    close: svgI('<line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/>', 1.8),
    search: svgI('<circle cx="11" cy="11" r="7"/><path d="M20 20l-3.8-3.8"/>'),
    reset: svgI('<path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/>', 1.8),
    sun: svgI('<circle cx="12" cy="12" r="4.5"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/>', 1.65),
    moon: svgI('<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/>', 1.65),
    camera: svgI('<rect x="2" y="6" width="14" height="12" rx="2"/><polygon points="22 8 16 12 22 16 22 8"/>'),
    users: svgI('<circle cx="9" cy="8" r="3.5"/><path d="M2.5 19.5a6.5 6.5 0 0 1 13 0"/><circle cx="17.5" cy="9.5" r="2.5"/><path d="M16.5 15a5 5 0 0 1 5 4.5"/>'),
    cpu: svgI('<rect x="6" y="6" width="12" height="12" rx="2"/><rect x="9.5" y="9.5" width="5" height="5" rx="0.8"/><path d="M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4"/>'),
    harddrive: svgI('<line x1="22" y1="12" x2="2" y2="12"/><path d="M5.45 5.11L2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/>'),
    copy: svgI('<rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>'),
    plus: svgI('<line x1="12" y1="5" x2="12" y2="19"/><line x1="5" y1="12" x2="19" y2="12"/>', 2),
    trash: svgI('<polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/>'),
    calendar: svgI('<rect x="3" y="4" width="18" height="18" rx="3"/><line x1="16" y1="2" x2="16" y2="6"/><line x1="8" y1="2" x2="8" y2="6"/><line x1="3" y1="10" x2="21" y2="10"/>'),
    folder: svgI('<path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/>'),
    refresh: svgI('<polyline points="23 4 23 10 17 10"/><polyline points="1 20 1 14 7 14"/><path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15"/>'),
    lock: svgI('<rect x="3" y="11" width="18" height="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>'),
    info: svgI('<circle cx="12" cy="12" r="10"/><line x1="12" y1="16" x2="12" y2="12"/><line x1="12" y1="8" x2="12.01" y2="8"/>'),
    volumeOn: svgI('<polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/><path d="M15.54 8.46a5 5 0 0 1 0 7.07"/><path d="M19.07 4.93a10 10 0 0 1 0 14.14"/>'),
    volumeOff: svgI('<polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/><line x1="23" y1="9" x2="17" y2="15"/><line x1="17" y1="9" x2="23" y2="15"/>'),
    chevRight: svgI('<polyline points="9 18 15 12 9 6"/>', 2),
  };

  // --- Camera Lookups, Capability Matrix & Toasts ---
  const cleanCamDisplayName = (name) => String(name || "").trim().replace(/\s*\(\s*\d{1,3}(?:\.\d{1,3}){3}\s*\)\s*$/, "").trim() || String(name || "").trim() || "Camera";
  function parseIpv4Sortable(ip) {
    const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(String(ip || "").trim());
    if (!m) return null;
    const o = [Number(m[1]), Number(m[2]), Number(m[3]), Number(m[4])];
    return o.some((n) => n < 0 || n > 255) ? null : o;
  }
  const compareText = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" }).compare;
  function compareCamerasByNameThenIp(a, b) {
    const cmp = compareText(cleanCamDisplayName(a.name), cleanCamDisplayName(b.name));
    if (cmp !== 0) return cmp;
    const ipA = a.ip, ipB = b.ip;
    const oA = parseIpv4Sortable(ipA), oB = parseIpv4Sortable(ipB);
    if (oA && oB) { for (let i = 0; i < 4; i++) if (oA[i] !== oB[i]) return oA[i] - oB[i]; }
    else if (oA !== oB) return oA ? -1 : 1;
    else if (ipA !== ipB) return compareText(ipA, ipB);
    return compareText(a.id, b.id);
  }
  function rebuildCameraIndexes() {
    camMap.clear(); camColorMap.clear();
    state.cameras.forEach((c) => camMap.set(c.id, c));
    sortedCamerasCache = state.cameras.slice().sort(compareCamerasByNameThenIp);
    sortedCamerasCache.forEach((c, idx) => camColorMap.set(c.id, CAMERA_PALETTE[idx % CAMERA_PALETTE.length]));
  }
  const getCam = (id) => camMap.get(String(id || ""));
  const getCameraColor = (cid) => camColorMap.get(String(cid || "")) || CAMERA_PALETTE[0];
  const getPerson = (id) => state.people.find((p) => p.id === id);
  const getEvent = (id) => state.events.find((e) => e.id === id);
  const catHex = (cat) => CATEGORY_COLORS[String(cat || "").toLowerCase()] || "#f59e0b";

  function getCamHealthClass(cam) {
    if (!cam) return "health-offline";
    const st = String(cam.status || "online").toLowerCase();
    if (st === "offline" || st === "disconnected" || st === "error") return "health-offline";
    const recOff = Boolean(cam.recording && cam.recording.mode === "off");
    const recActive = cam.recordingActive !== undefined ? Boolean(cam.recordingActive) : !recOff;
    return st === "degraded" || st === "reconnecting" || recOff || !recActive ? "health-degraded" : "health-online";
  }
  const getCamHealthTitle = (cam) => {
    const c = getCamHealthClass(cam);
    return c === "health-offline" ? "Camera offline / disconnected" : c === "health-degraded" ? "Camera online - not recording or reconnecting" : "Camera online & recording";
  };
  const shortDetLabel = (d) => d.category === "face" ? String(d.label || "Face").split(" ")[0] : d.category === "pet" ? "Pet" : d.label || (d.category === "vehicle" ? "Vehicle" : "Object");
  const getSelectedDay = () => state.recordedDays.find((d) => d.isoDate === state.selectedDateIso) || state.recordedDays[0] || makeDayMeta(todayIso());
  const formatPlaybackStamp = (sec, day, withF) => {
    const t = secToClock12(sec, true) + (withF && state.frameStepMode ? ` • f${pad2(state.frameIndex)}` : "");
    return day && !day.isToday ? `${day.shortLabel} • ${t}` : t;
  };
  const syncStampText = () => { const p = document.querySelector(".js-pill-mode"); if (p) p.textContent = formatPlaybackStamp(state.playheadSec, getSelectedDay(), true); };

  function toast(text, tone = "primary") {
    const stack = $("toast-stack");
    if (!stack) return;
    while (stack.children.length >= 2) stack.firstElementChild.remove();
    const color = tone === "live" ? "var(--v-live)" : tone === "warn" ? "var(--v-vehicle)" : "var(--v-primary)";
    const el = document.createElement("div");
    el.className = "toast";
    el.innerHTML = `<span class="chip-dot" style="background:${color};box-shadow:0 0 8px ${color}"></span><span>${esc(text)}</span>`;
    stack.appendChild(el);
    setTimeout(() => { el.style.opacity = "0"; el.style.transition = "opacity 0.2s ease"; setTimeout(() => el.remove(), 220); }, 2800);
  }

  // Host x Camera Capability Matrix
  const hostSupportsLocalAi = () => Boolean(state.hardware ? state.hardware.canRunLocalAi : state.canRunLocalAiHint);
  const getCamCapabilities = (cam) => (cam && cam.capabilities) || { onvifMotion: false, onvifEncoderControl: false };

  function getValidMotionSourceOptions(cam) {
    const caps = getCamCapabilities(cam);
    if (hostSupportsLocalAi()) {
      const opts = [];
      if (caps.onvifMotion) {
        opts.push({ id: "camera-native-ai", label: "Camera Native → Sauron AI", hint: "Camera ONVIF motion wakes Sauron AI (~0% idle NVR CPU • recommended)." });
        opts.push({ id: "camera-native", label: "Camera Native (ONVIF)", hint: "Uses camera's built-in ONVIF motion trigger without local AI verification." });
      }
      opts.push({ id: "sauron-motion", label: "Sauron Sub-Stream Motion", hint: "Sauron decodes the low-res sub-stream for motion gating before local AI." });
      opts.push({ id: "always-ai", label: "Always-On Local AI", hint: "Runs continuous local AI object detection without motion gating." });
      opts.push({ id: "off", label: "Off", hint: "Motion detection disabled for this camera." });
      return opts;
    }
    return [
      caps.onvifMotion
        ? { id: "camera-native", label: "Camera Native (ONVIF)", hint: "Uses this camera's native ONVIF PullPoint motion trigger (0% server AI CPU)." }
        : { id: "continuous-only", label: "Continuous Only (No ONVIF Motion on Camera)", hint: "This camera exposes basic RTSP without ONVIF motion - zero-transcode recording only." },
      { id: "off", label: "Off", hint: "Motion triggers disabled for this camera." },
    ];
  }
  const getValidRecordingModes = (cam) => !hostSupportsLocalAi() && !getCamCapabilities(cam).onvifMotion ? [["continuous", "24/7"], ["off", "Off"]] : [["continuous", "24/7"], ["smart-dual", "Smart Dual"], ["events", "Events"], ["off", "Off"]];

  function ensureCamRecording(cam) {
    if (!cam) return null;
    const caps = getCamCapabilities(cam), hasAi = hostSupportsLocalAi();
    if (!cam.recording) {
      cam.recording = {
        mode: "continuous", streamTier: cam.subUrl ? "dual" : "main",
        motionSource: hasAi ? (caps.onvifMotion ? "camera-native-ai" : "sauron-motion") : caps.onvifMotion ? "camera-native" : "continuous-only",
        resolution: (cam.resolution || "1920x1080").replace("×", "x"), codec: cam.codec || "H.264", fps: cam.fps || 15,
        bitrateMbps: cam.bitrateMbps || 6.0, keyframeSec: 2, quality: 6, bitrateControl: "VBR",
        audio: cam.audioEnabled !== false, preBufferSec: 10, postBufferSec: 15,
        onvifSynced: false, pushMethod: "",
      };
    }
    const r = cam.recording, vm = getValidRecordingModes(cam).map(([id]) => id), vmo = getValidMotionSourceOptions(cam).map((o) => o.id);
    if (!vm.includes(r.mode)) r.mode = vm[0];
    if (!["dual", "main", "sub"].includes(r.streamTier)) r.streamTier = cam.subUrl ? "dual" : "main";
    if (!cam.subUrl) r.streamTier = "main";
    if (!vmo.includes(r.motionSource)) r.motionSource = vmo[0];
    return r;
  }
  function estimateCamStorage(rec) {
    if (!rec || rec.mode === "off") return { gbDay: 0, gb30: 0, tb30: "0.00", savingsPct: 100 };
    const resF = rec.resolution === "3840x2160" ? 1.0 : rec.resolution === "2560x1440" ? 0.72 : 0.48;
    const full = ((Number(rec.bitrateMbps) || 4.5) * resF * (rec.codec === "H.264" ? 1.25 : 1.0) * Math.max(0.3, (Number(rec.fps) || 30) / 30) * 86400) / 8000;
    const sub = rec.mode === "events" ? 1.2 : 3.8, mf = rec.mode === "events" ? 0.16 : 1.0;
    const eff = rec.streamTier === "sub" ? sub : rec.streamTier === "dual" ? full * mf + sub : full * mf;
    const gbDay = Number(eff.toFixed(1)), gb30 = Math.round(gbDay * 30);
    return { gbDay, gb30, tb30: (gb30 / 1000).toFixed(2), savingsPct: full > 0 ? clamp(Math.round((1 - eff / full) * 100), 0, 98) : 0 };
  }
  const formatStreamTier = (rec, compact) => !rec || rec.mode === "off" ? "Off" : rec.streamTier === "dual" ? (compact ? "4K+Sub" : "4K + Sub") : rec.streamTier === "sub" ? (compact ? "480p" : "480p Sub") : (compact ? "4K" : "4K Main");

  // --- Server Hydration, Layout Prefs & SSE Push ---
  function migrateLayoutTarget(raw, camCount) {
    const s = String(raw ?? "").trim().toLowerCase();
    if (["1", "single", "grid-1"].includes(s)) return 1;
    if (["4", "2x2", "2×2", "grid-4"].includes(s)) return 4;
    if (["6", "3x2", "3×2", "grid-6"].includes(s)) return camCount <= 4 ? 4 : 9;
    if (["9", "3x3", "3×3", "grid-9"].includes(s)) return 9;
    if (["16", "4x4", "4×4", "grid-16"].includes(s)) return 16;
    return null;
  }
  const multiLayoutKeyForCount = (n) => (Number(n) || 0) <= 1 ? null : n <= 4 ? "4" : n <= 9 ? "9" : "16";
  const isSolo = () => state.layoutTarget === 1;
  const soloHasAudio = () => isSolo() && getCam(state.selectedCameras[0])?.audioEnabled;
  const soloCanListen = () => soloHasAudio() && camStage.controls?.hasOutput !== false;
  const layoutLabelForMax = (m) => m === 1 ? "Single" : m === 4 ? "2×2" : m === 9 ? "3×3" : "4×4";

  const getSavedLayoutCameras = size => state.layoutCameraSets[size]?.filter(getCam) || [];
  function saveLayoutCameraSetFor(key, camIds) {
    const k = String(key || "");
    if (!["4", "9", "16"].includes(k)) return;
    const cap = Number(k), clean = Array.from(new Set((Array.isArray(camIds) ? camIds : []).filter((id) => camMap.has(id)))).slice(0, cap);
    if (clean.length) state.layoutCameraSets[k] = clean;
  }
  function saveLayoutPrefs(pushServerKey) {
    if (!state.cameras.length) return;
    // A drill-down or event is temporary. Never persist it as a wall.
    if (!isSolo() && !state.eventFocus) {
      lsSet("sauron-web-selected-cams", JSON.stringify(state.selectedCameras));
      lsSet("sauron-web-layout", state.layoutTarget);
    }
    const toStore = {};
    ["4", "9", "16"].forEach((k) => { if (state.layoutCameraSets?.[k]?.length) toStore[k] = state.layoutCameraSets[k]; });
    lsSet("sauron-web-layout-sets", JSON.stringify(toStore));
    if (pushServerKey) {
      const partial = {}, keys = pushServerKey === "all" ? ["4", "9", "16"] : ["4", "9", "16"].includes(String(pushServerKey)) ? [String(pushServerKey)] : [];
      keys.forEach((k) => { if (state.layoutCameraSets?.[k]?.length) partial[k] = state.layoutCameraSets[k].slice(); });
      if (Object.keys(partial).length) {
        api.put("/api/v1/layout-prefs", { layoutCameraSets: partial }, { silentNetError: true })
          .then((res) => { if (res && typeof res.updatedAtMs === "number") state.layoutPrefsUpdatedAtMs = Math.max(state.layoutPrefsUpdatedAtMs, res.updatedAtMs); })
          .catch(() => {});
      }
    }
  }
  function applyServerLayoutPrefs(res, applyToLiveView) {
    if (!res || typeof res !== "object") return;
    const srvSets = res.layoutCameraSets || {}, srvTs = Number(res.updatedAtMs || 0);
    const serverHasAny = ["4", "9", "16"].some((k) => Array.isArray(srvSets[k]) && srvSets[k].length);
    if (serverHasAny && srvTs >= state.layoutPrefsUpdatedAtMs) {
      state.layoutPrefsUpdatedAtMs = srvTs;
      ["4", "9", "16"].forEach((k) => {
        if (Array.isArray(srvSets[k])) saveLayoutCameraSetFor(k, srvSets[k]);
      });
      if (!state.eventFocus && !isSolo() && state.layoutCameraSets[state.layoutTarget]?.length) {
        const nextIds = getSavedLayoutCameras(state.layoutTarget);
        if (nextIds.join(",") !== state.selectedCameras.join(",")) {
          state.selectedCameras = nextIds;
          if (applyToLiveView && state.view === "cameras") { reconcileCameraStage(); refreshTimelineAsync(); }
        }
      }
      saveLayoutPrefs(null);
    } else if (!serverHasAny && !state.layoutPrefsBootSynced && ["4", "9", "16"].some((k) => state.layoutCameraSets?.[k]?.length)) {
      saveLayoutPrefs("all");
    }
    state.layoutPrefsBootSynced = true;
  }
  async function fetchLayoutPrefs(applyToLiveView) {
    try {
      const res = await api.get("/api/v1/layout-prefs", { abortKey: "layoutPrefs", etagKey: "layoutPrefs", silentNetError: true });
      if (res && !res._notModified) applyServerLayoutPrefs(res, applyToLiveView);
    } catch (_e) {}
  }
  function syncSelectedCameras(fromPoll) {
    rebuildCameraIndexes();
    if (state.cameras.length && !state.layoutSetsLoaded) {
      state.layoutSetsLoaded = true;
      const sets = tryDo(() => JSON.parse(lsGet("sauron-web-layout-sets", "{}")));
      for (const k of ["4", "9", "16"]) saveLayoutCameraSetFor(k, sets?.[k]);
      // Recover the order from clients predating per-grid sets. Ignore saved solo views.
      const oldGrid = migrateLayoutTarget(lsGet("sauron-web-layout"), state.cameras.length);
      if (oldGrid > 1 && !state.layoutCameraSets[oldGrid]) {
        const saved = tryDo(() => JSON.parse(lsGet("sauron-web-selected-cams", "[]")));
        if (Array.isArray(saved) && saved.length > 1) saveLayoutCameraSetFor(oldGrid, saved);
      }
    }
    if (state.cameras.length) for (const k of Object.keys(state.layoutCameraSets)) {
      const ids = getSavedLayoutCameras(k);
      if (ids.length) state.layoutCameraSets[k] = ids; else delete state.layoutCameraSets[k];
    }
    const current = state.selectedCameras[0];
    state.selectedCameras = state.selectedCameras.filter(getCam);
    if (isSolo() && !state.selectedCameras.length) {
      const next = adjacentCamera(1, current);
      if (next) selectSolo(next); else selectWall(state.preferredGrid);
    }
    state.prevMultiCameras = state.prevMultiCameras.filter(getCam);
    if (!state.selectedCameras.length && state.cameras.length) selectWall(state.eventFocus ? state.preferredGrid : state.layoutTarget);
    for (const id of Object.keys(state.cameraZoom)) if (!camMap.has(id)) delete state.cameraZoom[id];
    if (!state.focusedCamId || !camMap.has(state.focusedCamId)) state.focusedCamId = state.selectedCameras[0] || state.cameras[0]?.id || null;
    if (!state.settingsCamId || !camMap.has(state.settingsCamId)) state.settingsCamId = state.cameras[0]?.id || null;
    state.cameras.forEach(c => ensureCamRecording(c));
    if (!fromPoll) saveLayoutPrefs();
  }
  function syncVersionBadgesDom() {
    const srv = state.serverVersion, tip = srv && srv !== APP_VERSION ? `Sauron NVR ${APP_VERSION} • Server ${srv}` : `Sauron NVR ${APP_VERSION}`;
    const r = $("rail-version-tag"); if (r) { r.textContent = APP_VERSION; r.title = tip; }
    const f = $("settings-version-foot"); if (f) { f.textContent = tip; f.title = tip; }
  }
  function applyRecordedDaysList(rawDays) {
    const byIso = new Map();
    (Array.isArray(rawDays) ? rawDays : []).forEach((d) => {
      const iso = typeof d === "string" ? d.slice(0, 10) : String(d?.isoDate || d?.date || "").slice(0, 10);
      if (iso) byIso.set(iso, makeDayMeta(iso, typeof d === "object" ? d : { hasRecording: true }));
    });
    const tIso = todayIso();
    if (!byIso.has(tIso)) byIso.set(tIso, makeDayMeta(tIso, { hasRecording: false }));
    state.recordedDays = Array.from(byIso.values()).sort((a, b) => b.isoDate.localeCompare(a.isoDate));
    if (!byIso.has(state.selectedDateIso)) ensureRecordedDay(state.selectedDateIso);
  }

  async function fetchCameras(fromPoll) {
    if (fromPoll && abortByKey.has("cameras")) return false;
    const res = await api.get("/api/v1/cameras", { etagKey: "cameras", abortKey: "cameras", silentNetError: Boolean(fromPoll) });
    if (res && res._notModified) return false;
    const cameras = Array.isArray(res) ? res : res?.cameras;
    if (!Array.isArray(cameras)) throw new Error("Invalid camera list");
    state.cameras = cameras.map(normCamera);
    syncSelectedCameras(Boolean(fromPoll));
    return true;
  }
  async function fetchHardware(rescan) {
    const res = await api.get(rescan ? "/api/v1/system/hardware?rescan=1" : "/api/v1/system/hardware", { timeoutMs: rescan ? 25000 : 12000 });
    state.hardware = normHardware(res); state.hardwareLoaded = true;
    state.cameras.forEach((c) => ensureCamRecording(c));
  }
  async function fetchStorage() {
    const res = await api.get("/api/v1/storage");
    state.storage = normStorage(res); state.storageLoaded = true;
    state.dirRecDraft = state.storage.recordingDirectory; state.dirExpDraft = state.storage.exportDirectory;
  }
  async function fetchRecordedDays() {
    const res = await api.get("/api/v1/recordings/days", { etagKey: "days", silentNetError: true });
    const days = Array.isArray(res) ? res : res?.days;
    if (Array.isArray(days)) applyRecordedDaysList(days);
  }

  let timelineRequest = null;
  function fetchTimeline(dateIso, opts = {}) {
    const iso = dateIso || state.selectedDateIso || todayIso();
    const ids = state.eventFocus ? state.eventFocus.prevSelectedCams.filter(getCam) : getVisibleCams().map((c) => c.id);
    if (!ids.length) {
      timelineRequest = null; abortChannel("timeline"); etagByKey.delete("timeline");
      state.timelineSegments = []; state.timelineEvents = []; state.timelineLoadedDateIso = "";
      return Promise.resolve(true);
    }
    const url = `/api/v1/timeline?date=${encodeURIComponent(iso)}&cameras=${encodeURIComponent(ids.join(","))}&compact=1`;
    if (!opts.bypassEtag && timelineRequest?.url === url) return timelineRequest.promise;
    const req = timelineRequest = { url };
    req.promise = loadTimeline(req, iso, opts);
    return req.promise;
  }
  async function loadTimeline(req, iso, opts) {
    try {
      const res = await api.get(req.url, {
        abortKey: "timeline", etagKey: "timeline", bypassEtag: opts.bypassEtag, silentNetError: opts.silent,
      });
      if (req !== timelineRequest || res?._notModified) return false;
      const segments = [];
      const add = (sg, cid) => {
        let sSec = Number(sg.startSec ?? -1), eSec = Number(sg.endSec ?? -1);
        if (sSec < 0 && sg.startMs) { const d = new Date(sg.startMs); sSec = d.getHours() * 3600 + d.getMinutes() * 60 + d.getSeconds(); }
        if (eSec < 0 && sg.endMs) { const d = new Date(sg.endMs); eSec = d.getHours() * 3600 + d.getMinutes() * 60 + d.getSeconds(); }
        if (sSec < 0) sSec = 0;
        if (eSec <= sSec) eSec = Math.min(86400, sSec + 300);
        segments.push({ cameraId: sg.cameraId || cid, startSec: sSec, endSec: Math.min(86400, eSec), tier: sg.tier || "continuous", codec: String(sg.codec || "").toLowerCase(), segmentCount: Number(sg.segmentCount || 1) });
      };
      if (Array.isArray(res?.segments)) res.segments.forEach((sg) => add(sg, ""));
      else for (const [cid, list] of Object.entries(res?.segments || {})) if (Array.isArray(list)) list.forEach((sg) => add(sg, cid));
      state.timelineSegments = segments.sort((a, b) => a.startSec - b.startSec);
      state.timelineEvents = (Array.isArray(res?.events) ? res.events : []).map(normEvent).sort((a, b) => a.startSec - b.startSec);
      state.timelineLoadedDateIso = iso;
      return true;
    } catch (_e) {
      if (req === timelineRequest) etagByKey.delete("timeline");
      return false;
    } finally { if (req === timelineRequest) timelineRequest = null; }
  }
  function findTimelineSegment(camId, dateIso, sec) {
    if (state.timelineLoadedDateIso !== dateIso || !state.timelineSegments.length) return null;
    for (const sg of state.timelineSegments) { if (sg.cameraId === camId && sec >= sg.startSec && sec < sg.endSec) return sg; }
    return null;
  }
  async function fetchEvents() {
    try {
      const res = await api.get("/api/v1/events", { abortKey: "events", etagKey: "events" });
      if (!res || res._notModified) return false;
      state.events = (Array.isArray(res) ? res : Array.isArray(res.events) ? res.events : []).map(normSearchEvent);
      return true;
    } catch (_e) { return false; }
  }
  async function fetchPeople() {
    try {
      const res = await api.get("/api/v1/people", { abortKey: "people", etagKey: "people" });
      if (res && !res._notModified) { state.people = (Array.isArray(res) ? res : Array.isArray(res?.people) ? res.people : []).map(normPerson); state.peopleLoaded = true; }
    } catch (_e) {}
  }

  // --- SSE Push Client (Aligned with server /api/v1/stream/events) ---
  let sseSource = null, sseFailures = 0, sseRetryTimer = null, sseCamTmr = null, sseEvTmr = null;
  let heartbeat = null, lastHeartbeatAt = 0;

  function closeEventStream() {
    [sseRetryTimer, sseCamTmr, sseEvTmr].forEach((t) => { if (t) clearTimeout(t); });
    sseRetryTimer = sseCamTmr = sseEvTmr = null;
    if (sseSource) { tryDo(() => sseSource.close()); sseSource = null; }
  }
  function scheduleSseCamSync() {
    if (sseCamTmr) return;
    sseCamTmr = setTimeout(() => { sseCamTmr = null; refreshCameraHealth(); }, 600);
  }
  function scheduleSseEventSync() {
    if (sseEvTmr) return;
    const view = state.view;
    sseEvTmr = setTimeout(() => {
      sseEvTmr = null;
      if (document.hidden || state.view !== view) return;
      if (state.view === "cameras" && (state.selectedDateIso === todayIso() || !etagByKey.has("timeline"))) {
        if (state.scrubbing || timelineRequest) scheduleSseEventSync(); else refreshTimelineAsync();
      }
      else if (state.view === "search") fetchEvents().then((changed) => { if (changed && state.view === "search") patchSearchResultsDom(); });
    }, 800);
  }
  function connectEventStream() {
    if (document.hidden || typeof EventSource === "undefined") return;
    if (sseSource && sseSource.readyState !== 2) return;
    closeEventStream();
    try {
      sseSource = new EventSource("/api/v1/stream/events");
      sseSource.onopen = () => { sseFailures = 0; };
      sseSource.addEventListener("camera_health", scheduleSseCamSync);
      sseSource.addEventListener("event", scheduleSseEventSync);
      sseSource.addEventListener("layout_prefs", (ev) => { const d = tryDo(() => JSON.parse(ev.data)); if (d) applyServerLayoutPrefs(d, true); });
      sseSource.addEventListener("heartbeat", (ev) => {
        const hb = tryDo(() => JSON.parse(ev.data));
        if (!hb) return;
        const prev = heartbeat;
        heartbeat = hb; lastHeartbeatAt = Date.now();
        if (!prev) return;
        const restarted = hb.startedAtMs !== prev.startedAtMs;
        if (restarted) etagByKey.clear();
        if (restarted || hb.camerasRev !== prev.camerasRev) scheduleSseCamSync();
        if (restarted || hb.eventsRev !== prev.eventsRev || (state.view === "cameras" && hb.segmentsRev !== prev.segmentsRev)) scheduleSseEventSync();
        if (restarted || hb.layoutRev !== prev.layoutRev) fetchLayoutPrefs(true);
        if (restarted || hb.daysRev !== prev.daysRev) fetchRecordedDays().catch(() => {});
      });
      sseSource.onerror = (ev) => {
        if (sseSource !== ev.target) return;
        closeEventStream();
        sseFailures = Math.min(sseFailures + 1, 5);
        sseRetryTimer = setTimeout(connectEventStream, (2 ** sseFailures) * (850 + Math.random() * 300));
      };
    } catch (_e) { closeEventStream(); }
  }

  let booting = false, bootRetryTimer = null;
  async function bootstrap() {
    if (booting || document.hidden) return;
    if (bootRetryTimer) { clearTimeout(bootRetryTimer); bootRetryTimer = null; }
    booting = true; state.bootError = null;
    try {
      const boot = await api.get("/api/v1/bootstrap", { timeoutMs: 8000 });
      if (!Array.isArray(boot?.cameras)) throw new Error("Invalid Sauron startup response");
      if (boot.serverVersion || boot.version) { state.serverVersion = String(boot.serverVersion || boot.version).trim(); syncVersionBadgesDom(); }
      if (boot.canRunLocalAi !== undefined) state.canRunLocalAiHint = Boolean(boot.canRunLocalAi);
      state.cameras = boot.cameras.map(normCamera); syncSelectedCameras(false);
      if (boot.layoutPrefs) applyServerLayoutPrefs(boot.layoutPrefs, false);
      if (Array.isArray(boot.days)) applyRecordedDaysList(boot.days);
      if (boot.storage) { state.storage = normStorage(boot.storage); state.storageLoaded = true; state.dirRecDraft = state.storage.recordingDirectory; state.dirExpDraft = state.storage.exportDirectory; }
      if (boot.hardware) { state.hardware = normHardware(boot.hardware); state.hardwareLoaded = true; state.cameras.forEach((c) => ensureCamRecording(c)); }
      state.booted = true;
      render();
      connectEventStream();
      // Bootstrap already includes the AI capability hint. Probe hardware only in Settings.
      refreshTimelineAsync();
    } catch (err) {
      state.bootError = err.message || "Unable to connect to Sauron NVR server.";
      state.booted = true;
      render();
      if (!bootRetryTimer) bootRetryTimer = setTimeout(() => { bootRetryTimer = null; if (state.bootError) bootstrap(); }, 5000);
    } finally { booting = false; }
  }

  // --- Cursor-Anchored Wheel Zoom + Direct Drag-to-Pan + Mini-Map Engine (1x - 8x) ---
  const getZoom = (cid) => state.cameraZoom[cid] || (state.cameraZoom[cid] = { scale: 1, cx: 0.5, cy: 0.5 });
  function clampZoom(scale, cx, cy) {
    const s = clamp(Number(scale) || 1, 1, 8);
    if (s <= 1.05) return { scale: 1, cx: 0.5, cy: 0.5 };
    const h = 0.5 / s;
    return { scale: s, cx: clamp(cx, h, 1 - h), cy: clamp(cy, h, 1 - h) };
  }
  const zoomCss = (z) => `translate3d(${((0.5 - z.cx * z.scale) * 100).toFixed(3)}%, ${((0.5 - z.cy * z.scale) * 100).toFixed(3)}%, 0) scale(${z.scale.toFixed(4)})`;
  const resetAllZooms = () => { state.cameraZoom = Object.create(null); };

  function applyZoomDomOnly(camId, animate = true) {
    const entry = camStage.tiles.get(camId), tileEl = entry?.tileEl;
    if (!tileEl) return;
    const z = getZoom(camId), isSingle = isSolo(), zoomed = isSingle && z.scale > 1.05;
    if (entry.stageEl) {
      entry.stageEl.classList.toggle("no-transition", !animate);
      entry.stageEl.style.transform = zoomCss(z);
      entry.stageEl.style.setProperty("--inv-zoom", (1 / z.scale).toFixed(4));
    }
    tileEl.classList.toggle("is-zoomed", zoomed);
    if (isSingle) tileEl.title = zoomed ? "Scroll to zoom • Drag to pan • Click to reset 1×" : "Scroll wheel to zoom • Click to return to Multi-View";
    const mult = tileEl.querySelector(".js-zoom-mult"); if (mult) mult.textContent = `${z.scale.toFixed(1)}×`;
    const crop = tileEl.querySelector(".zoom-minimap-crop");
    if (crop) Object.assign(crop.style, { left: `${((z.cx - 0.5 / z.scale) * 100).toFixed(2)}%`, top: `${((z.cy - 0.5 / z.scale) * 100).toFixed(2)}%`, width: `${(100 / z.scale).toFixed(2)}%`, height: `${(100 / z.scale).toFixed(2)}%` });
  }
  function resetZoom(camId) { state.cameraZoom[camId] = { scale: 1, cx: 0.5, cy: 0.5 }; applyZoomDomOnly(camId); renderZoomHudForTile(camId); }

  function renderZoomHudForTile(camId) {
    const entry = camStage.tiles.get(camId), tileEl = entry?.tileEl;
    if (!tileEl) return;
    tileEl.querySelector(".zoom-hud")?.remove();
    const z = getZoom(camId);
    if (z.scale <= 1.05 || !isSolo()) return;
    const mmSnap = (entry.ctrl?.captureFrame && entry.ctrl.captureFrame()) || `/api/stream/snapshot?src=${encodeURIComponent(camId)}&w=320`;
    const hud = document.createElement("div");
    hud.className = "zoom-hud";
    hud.innerHTML = `<button class="zoom-reset-btn" data-reset-zoom="${esc(camId)}">${ICONS.reset.replace("<svg ", '<svg style="width:11px;height:11px" ')}<span class="js-zoom-mult">${z.scale.toFixed(1)}×</span><span>Reset</span></button>
      <div class="zoom-minimap" data-minimap="${esc(camId)}" title="Drag to pan"><img src="${esc(mmSnap)}" alt="" decoding="async" /><div class="zoom-minimap-crop" style="left:${((z.cx - 0.5 / z.scale) * 100).toFixed(2)}%;top:${((z.cy - 0.5 / z.scale) * 100).toFixed(2)}%;width:${(100 / z.scale).toFixed(2)}%;height:${(100 / z.scale).toFixed(2)}%"></div></div>`;
    tileEl.appendChild(hud);
    hud.querySelector("[data-reset-zoom]")?.addEventListener("click", (e) => { e.stopPropagation(); resetZoom(camId); });
    const mm = hud.querySelector(".zoom-minimap");
    mm?.addEventListener("pointerdown", (e) => {
      if (cancelDrag || e.button !== 0) return;
      e.stopPropagation(); e.preventDefault();
      const z0 = getZoom(camId), rect = mm.getBoundingClientRect();
      const apply = (ev) => { state.cameraZoom[camId] = clampZoom(z0.scale, (ev.clientX - rect.left) / (rect.width || 1), (ev.clientY - rect.top) / (rect.height || 1)); applyZoomDomOnly(camId, false); };
      apply(e);
      bindWindowDrag(e, apply, apply);
    });
  }

  function bindTileZoom(tileEl, camId) {
    let wRaf = 0, wFactor = 1, wClientX = 0, wClientY = 0, wStep = false;
    tileEl.addEventListener("wheel", (e) => {
      if (!isSolo()) return;
      const dy = typeof e.deltaY === "number" ? e.deltaY : -(e.wheelDelta || 0);
      if (!dy || (typeof e.deltaX === "number" && Math.abs(e.deltaX) > Math.abs(dy))) return;
      e.preventDefault();
      const stepped = Math.abs(dy) >= 40 || e.deltaMode !== 0;
      const step = stepped ? (dy < 0 ? 1.28 : 1 / 1.28) : Math.exp(-dy * 0.0065);
      wFactor = clamp(wFactor * step, 0.125, 8);
      wClientX = e.clientX; wClientY = e.clientY; wStep = stepped;
      if (wRaf) return;
      wRaf = requestAnimationFrame(() => {
        wRaf = 0;
        const factor = wFactor, steppedAnim = wStep;
        wFactor = 1;
        if (!isSolo() || state.selectedCameras[0] !== camId) return;
        const cur = getZoom(camId), wasZoomed = cur.scale > 1.05;
        if (!wasZoomed && factor < 1) return;
        const r = tileEl.getBoundingClientRect();
        if (!r || r.width <= 0 || r.height <= 0) return;
        const nextS = clamp(cur.scale * factor, 1, 8);
        const rx = clamp((wClientX - r.left) / r.width, 0, 1);
        const ry = clamp((wClientY - r.top) / r.height, 0, 1);
        const next = nextS <= 1.05
          ? { scale: 1, cx: 0.5, cy: 0.5 }
          : clampZoom(nextS, cur.cx + (rx - 0.5) * (1 / cur.scale - 1 / nextS), cur.cy + (ry - 0.5) * (1 / cur.scale - 1 / nextS));
        state.cameraZoom[camId] = next;
        const nowZoomed = next.scale > 1.05;
        applyZoomDomOnly(camId, steppedAnim);
        if (wasZoomed !== nowZoomed || (nowZoomed && !tileEl.querySelector(".zoom-hud"))) renderZoomHudForTile(camId);
        SauronPerf.markClick("video-wheel-zoom");
      });
    }, { passive: false });

    tileEl.addEventListener("pointerdown", (e) => {
      if (cancelDrag || e.button !== 0 || !isSolo() || e.target.closest(".tile-hover-actions, .zoom-hud, .tile-label-pill")) return;
      const cur = getZoom(camId);
      if (cur.scale <= 1.05) return;
      e.preventDefault();
      const r = tileEl.getBoundingClientRect(), sx = e.clientX, sy = e.clientY, sc = cur.scale, startCx = cur.cx, startCy = cur.cy;
      let moved = false;
      const applyPan = (mv) => {
        if (!r || r.width <= 0 || r.height <= 0) return;
        const dx = mv.clientX - sx, dy = mv.clientY - sy;
        if (!moved && Math.hypot(dx, dy) < 6) return;
        if (!moved) { moved = true; tileEl.classList.add("is-panning"); }
        state.cameraZoom[camId] = clampZoom(sc, startCx - (dx / r.width) / sc, startCy - (dy / r.height) / sc);
        applyZoomDomOnly(camId, false);
      };
      bindWindowDrag(e, applyPan, (up) => {
        applyPan(up);
        if (moved) { state.suppressClick = true; setTimeout(() => { state.suppressClick = false; }, 110); }
      }, () => tileEl.classList.remove("is-panning"));
    });
  }

  // --- Persistent Keyed Cameras Stage + Zero-Teardown Grid <-> 1x1 ---
  const makeCameraStage = () => ({
    mounted: false, stageEl: null, gridEl: null, railEl: null, fillEl: null, headEl: null, futureMaskEl: null,
    dragSelEl: null, dragBadgeEl: null, tipEl: null, hoverCardEl: null, rulerEl: null, railRo: null,
    railRect: { left: 0, width: 1 }, tiles: new Map(), visibleRects: [],
  });
  let camStage = makeCameraStage();
  const getVisibleCams = () => { const l = state.selectedCameras.map(getCam).filter(Boolean); return l.length ? l : state.cameras.slice(0, 1); };
  const activePlaybackCtrls = () => { const out = []; camStage.tiles.forEach((e) => { if (!e.parked && e.ctrl?.kind === "playback") out.push(e.ctrl); }); return out; };
  function renderMinimalAiBoxes(dets) {
    if (!hostSupportsLocalAi() || !state.showAiBoxes || !dets?.length) return "";
    const hasPerson = dets.some((d) => d.category === "person");
    return dets.map((d) => {
      const x = num(d.x, 0, 0, 100), y = num(d.y, 0, 0, 100), w = num(d.w, 0, 0, 100), h = num(d.h, 0, 0, 100);
      const rc = num(d.confidence, 0, 0, 100), conf = `${rc <= 1 ? Math.round(rc * 100) : Math.round(rc)}%`, cat = String(d.category || "motion").replace(/[^a-z0-9_-]/gi, "");
      return `<div class="ai-box cat-${esc(cat)}" style="left:${x}%;top:${y}%;width:${w}%;height:${h}%"><span class="ai-corner tl"></span><span class="ai-corner tr"></span><span class="ai-corner bl"></span><span class="ai-corner br"></span><div class="ai-tag ${x > 52 ? "align-right" : ""} ${cat === "face" && hasPerson ? "offset-up" : ""}"><span class="ai-tag-dot"></span><span>${esc(shortDetLabel(d))}</span><span class="ai-tag-extra">${esc(conf)}</span></div></div>`;
    }).join("");
  }

  function syncSeekPendingDom() {
    if (camStage.headEl) camStage.headEl.classList.toggle("is-seeking", Boolean(state.seekPending));
    $("tl-seeking-pill")?.classList.toggle("hidden", !state.seekPending);
  }
  function cancelSeekBarrier() {
    state.seekEpoch++;
    if (state.seekBarrierTimer) { clearTimeout(state.seekBarrierTimer); state.seekBarrierTimer = null; }
    state.seekPending = false; state.seekPendingCams.clear(); syncSeekPendingDom();
  }
  function releaseSeekBarrier(epoch) {
    if (epoch !== state.seekEpoch) return;
    if (state.seekBarrierTimer) { clearTimeout(state.seekBarrierTimer); state.seekBarrierTimer = null; }
    state.seekPending = false; state.seekPendingCams.clear(); syncSeekPendingDom();
    if (state.playing && !state.isLive && !state.frameStepMode) activePlaybackCtrls().forEach((c) => c.setPlaying(true));
  }
  function beginSeekBarrier(camIds) {
    const epoch = ++state.seekEpoch, list = (Array.isArray(camIds) ? camIds : []).filter(Boolean);
    if (state.seekBarrierTimer) { clearTimeout(state.seekBarrierTimer); state.seekBarrierTimer = null; }
    if (!list.length) { state.seekPending = false; state.seekPendingCams.clear(); syncSeekPendingDom(); return epoch; }
    state.seekPending = true; state.seekPendingCams = new Set(list); syncSeekPendingDom();
    state.seekBarrierTimer = setTimeout(() => releaseSeekBarrier(epoch), 4000);
    return epoch;
  }
  function markTileSeekReady(epoch, camId) {
    if (epoch !== state.seekEpoch || !state.seekPending) return;
    state.seekPendingCams.delete(camId);
    if (state.seekPendingCams.size === 0) releaseSeekBarrier(epoch);
  }
  function updateTileOverlayState(camId, status, label) {
    const e = camStage.tiles.get(camId);
    if (!e) return;
    if (status === "live" && camStage.controls?.id === camId && !e.upgradeCtrl) camStage.controls.firstFrame();
    if (e.dotEl && (status === "offline" || status === "live")) e.dotEl.className = `status-dot ${status === "offline" ? "health-offline" : getCamHealthClass(getCam(camId))}`;
    if (!e.overlayEl) return;
    if (status === "live" || status === "playback" || status === "snapshot") return e.overlayEl.classList.add("is-hidden");
    e.overlayEl.classList.remove("is-hidden");
    const isStatic = status === "no-recording" || status === "offline" || status === "unsupported";
    if (e.overlayLensEl) { e.overlayLensEl.classList.toggle("is-static", isStatic); e.overlayLensEl.classList.toggle("is-loading", !isStatic); }
    if (e.overlayTextEl) {
      e.overlayTextEl.classList.toggle("is-offline", status === "offline" || status === "unsupported");
      e.overlayTextEl.textContent = status === "no-recording" ? "No recording at this time" : status === "unsupported" ? (label || "H.265 (HEVC) not supported in this browser") : status === "offline" ? "Camera stream offline" : label || "Connecting...";
    }
  }
  function clearUpgradeState(e) {
    if (e.upgradeTimer) { clearTimeout(e.upgradeTimer); e.upgradeTimer = null; }
    if (e.upgradeCtrl) { tryDo(() => e.upgradeCtrl.destroy()); e.upgradeCtrl = null; }
  }
  function destroyTileEntry(cid) {
    const e = camStage.tiles.get(cid);
    if (!e) return;
    clearTimeout(e.parkTimer);
    clearUpgradeState(e);
    if (e.ctrl) tryDo(() => e.ctrl.destroy());
    e.tileEl.remove(); camStage.tiles.delete(cid);
  }
  function unmountCamerasStage() {
    if (!camStage.mounted) return;
    camStage.controls?.destroy();
    cancelDrag?.(); cancelSeekBarrier();
    camStage.railRo?.disconnect();
    camStage.tiles.forEach((_, cid) => destroyTileEntry(cid));
    camStage = makeCameraStage();
  }

  function createTileEntry(c) {
    const tileEl = document.createElement("article");
    tileEl.className = "cam-tile multi-clickable";
    tileEl.dataset.cam = c.id;
    tileEl.innerHTML = `<div class="zoom-stage">
        <img class="cam-snap-layer" alt="" decoding="async" />
        <video class="cam-stream-video" data-stream-video="${esc(c.id)}" autoplay muted playsinline></video>
        <video class="cam-stream-video is-standby" autoplay muted playsinline></video>
        <div class="tile-vignette"></div>
        <div class="ai-overlay-layer">${renderMinimalAiBoxes(c.detections)}</div>
      </div>
      <div class="cam-state-overlay"><img class="cam-state-lens is-loading" src="./assets/titanium-lens.png" alt="" decoding="async" /><span class="cam-state-text">Connecting...</span></div>
      <div class="tile-label-pill"><span class="status-dot ${getCamHealthClass(c)}" title="${esc(getCamHealthTitle(c))}"></span><span class="cam-color-swatch" style="background:${esc(getCameraColor(c.id))}" title="Timeline color for ${esc(cleanCamDisplayName(c.name))}"></span><span class="tile-cam-name">${esc(cleanCamDisplayName(c.name))}</span></div>
      <div class="tile-hover-actions">
        <button class="tile-act-btn" data-tile-act="solo" data-cam="${esc(c.id)}" title="Focus Camera">${ICONS.expand}</button>
        <button class="tile-act-btn" data-tile-act="export" data-cam="${esc(c.id)}" title="Export Clip">${ICONS.download}</button>
        <a class="tile-act-btn" href="/tv/" title="Open in TV View">${ICONS.tv}</a>
      </div>`;
    const vids = tileEl.querySelectorAll("video.cam-stream-video");
    const entry = {
      camId: c.id, tileEl, stageEl: tileEl.querySelector(".zoom-stage"), videoEl: vids[0], standbyVideoEl: vids[1],
      snapEl: tileEl.querySelector("img.cam-snap-layer"), overlayEl: tileEl.querySelector(".cam-state-overlay"),
      overlayLensEl: tileEl.querySelector(".cam-state-lens"), overlayTextEl: tileEl.querySelector(".cam-state-text"),
      aiLayerEl: tileEl.querySelector(".ai-overlay-layer"),
      dotEl: tileEl.querySelector(".tile-label-pill .status-dot"), swatchEl: tileEl.querySelector(".tile-label-pill .cam-color-swatch"),
      nameEl: tileEl.querySelector(".tile-cam-name"), soloBtnEl: tileEl.querySelector('[data-tile-act="solo"]'),
      ctrl: null, upgradeCtrl: null, upgradeTimer: null, streamKey: "", parked: false,
    };
    bindTileZoom(tileEl, c.id);
    camStage.tiles.set(c.id, entry);
    return entry;
  }

  function attachLiveToEntry(entry, c, isSingle) {
    if (!window.SauronStreamPlayer) return;
    // 1x1 always uses Main (4K); multi-cam grids use _sub when available.
    const streamSrc = !isSingle && c.subUrl ? `${c.id}_sub` : c.id;
    const includeAudio = isSingle && Boolean(c.audioEnabled);
    const wantMuted = !includeAudio || camStage.controls?.hasOutput === false || state.soloMuted || !!camStage.controls?.talking;
    const liveOptions = { group: "grid", streamSrc, includeAudio, muted: wantMuted, snapWidth: isSingle ? 960 : 480 };
    const desiredKey = `live:${streamSrc}:${includeAudio ? 1 : 0}`;
    if (entry.ctrl?.kind === "live" && entry.streamKey === desiredKey) {
      clearUpgradeState(entry);
      entry.ctrl.setMuted(wantMuted);
      if (entry.parked) entry.ctrl.setSuspended(false);
      entry.ctrl.catchUpLive();
      if (isSingle && entry.videoEl.readyState >= 2 && entry.videoEl.videoWidth) camStage.controls?.firstFrame();
      return;
    }
    clearUpgradeState(entry);
    if (!entry.parked && entry.ctrl?.kind === "live" && entry.videoEl.readyState >= 2) {
      const targetVid = entry.standbyVideoEl;
      targetVid.style.opacity = "0"; targetVid.classList.add("is-standby");
      let promoted = false, newCtrl = null;
      const promote = (isLiveFrame, ctrlArg) => {
        const activeCtrl = newCtrl || ctrlArg;
        if (promoted || (entry.upgradeCtrl && activeCtrl && entry.upgradeCtrl !== activeCtrl)) return;
        promoted = true;
        if (entry.upgradeTimer) { clearTimeout(entry.upgradeTimer); entry.upgradeTimer = null; }
        const oldCtrl = entry.ctrl, oldVid = entry.videoEl;
        targetVid.classList.remove("is-standby");
        targetVid.setAttribute("data-stream-video", c.id);
        oldVid.classList.add("is-standby"); oldVid.style.opacity = "0";
        oldVid.removeAttribute("data-stream-video");
        entry.videoEl = targetVid; entry.standbyVideoEl = oldVid; entry.ctrl = activeCtrl; entry.upgradeCtrl = null; entry.streamKey = desiredKey;
        if (activeCtrl?.setSnapshotImg) activeCtrl.setSnapshotImg(entry.snapEl);
        if (oldCtrl) tryDo(() => oldCtrl.destroy());
        if (isLiveFrame) {
          targetVid.style.opacity = "1";
          if (entry.snapEl) entry.snapEl.style.opacity = "0";
          updateTileOverlayState(c.id, "live", activeCtrl.getTransport());
        } else {
          // Never leave low-res _sub masquerading as 4K if 4K Main failed/timed out!
          targetVid.style.opacity = "0";
          if (entry.snapEl) entry.snapEl.style.opacity = "0";
          updateTileOverlayState(c.id, "connecting", isSingle ? "Reconnecting 4K..." : "Reconnecting...");
        }
      };
      newCtrl = window.SauronStreamPlayer.attachLive(targetVid, c.id, {
        ...liveOptions, skipPoster: true,
        onAutoplayMuted: () => onAutoplayMuted(c.id),
        onFirstFrame: () => {
          if (!promoted) promote(true);
          else if (entry.ctrl === newCtrl) { targetVid.style.opacity = "1"; if (entry.snapEl) entry.snapEl.style.opacity = "0"; updateTileOverlayState(c.id, "live", newCtrl.getTransport()); }
        },
        onUpgradeFailed: (_err, ctrlArg) => promote(false, ctrlArg),
        onState: (st, lbl) => { if (promoted) updateTileOverlayState(c.id, st, lbl); },
      });
      if (!promoted) {
        entry.upgradeCtrl = newCtrl; entry.ctrl.setMuted(true);
        entry.upgradeTimer = setTimeout(() => promote(false), 9000);
      }
      return;
    }
    if (entry.ctrl) {
      // Only preserve warm frame across same-tier reconnect; never masquerade low-res _sub as 1x1 4K!
      const sameTier = entry.ctrl.streamSrc === streamSrc;
      const frozen = sameTier && entry.ctrl.captureFrame ? entry.ctrl.captureFrame() : "";
      if (frozen && entry.snapEl) { entry.snapEl.src = frozen; entry.snapEl.style.opacity = "1"; }
      else if (entry.snapEl) entry.snapEl.style.opacity = "0";
      tryDo(() => entry.ctrl.destroy()); entry.ctrl = null;
    }
    entry.streamKey = desiredKey;
    entry.ctrl = window.SauronStreamPlayer.attachLive(entry.videoEl, c.id, {
      ...liveOptions, snapshotImgEl: entry.snapEl,
      onAutoplayMuted: () => onAutoplayMuted(c.id),
      onState: (st, lbl) => updateTileOverlayState(c.id, st, lbl),
    });
  }

  function attachPlaybackToEntry(entry, c, isSingle, selDay, primaryCamId, seekEpochForAttach) {
    if (!window.SauronStreamPlayer) return;
    entry.primary = c.id === primaryCamId;
    const tier = isSingle ? "main" : "sub", wantMuted = !isSingle || !c.audioEnabled || state.soloMuted, desiredKey = `pb:${tier}`;
    clearUpgradeState(entry);
    if (entry.ctrl?.kind === "playback" && entry.streamKey === desiredKey) {
      entry.ctrl.setMuted(wantMuted); entry.ctrl.setSpeed(SPEEDS[state.speedIdx]);
      entry.ctrl.loadAt(selDay.isoDate, state.playheadSec, state.playing, false, { epoch: seekEpochForAttach, holdPlay: true });
      return;
    }
    if (entry.ctrl) { tryDo(() => entry.ctrl.destroy()); entry.ctrl = null; }
    if (entry.snapEl) entry.snapEl.style.opacity = "0";
    entry.streamKey = desiredKey;
    entry.ctrl = window.SauronStreamPlayer.attachPlayback(entry.videoEl, {
      group: "grid", camId: c.id, dateIso: selDay.isoDate, startSec: state.playheadSec, tier, speed: SPEEDS[state.speedIdx],
      playing: state.playing, muted: wantMuted, holdPlay: true, seekEpoch: seekEpochForAttach, findSegment: findTimelineSegment,
      onAutoplayMuted: () => onAutoplayMuted(c.id),
      onSeekReady: (ep) => markTileSeekReady(ep, c.id),
      onState: (st, lbl) => updateTileOverlayState(c.id, st, lbl),
      onTimeUpdate: (absSec) => {
        if (!entry.primary || state.seekPending || state.scrubbing || state.frameStepMode) return;
        const sn = getSelectedDay();
        if (absSec >= 86400 && !sn.isToday) return rollPlaybackDay(1, Math.min(86399, Math.round(absSec - 86400)));
        const sec = clamp(Math.round(absSec), 0, 86399);
        if (state.playheadSec === sec) return;
        state.playheadSec = sec;
        if (followPlaybackWindowIfNeeded()) syncStampText(); else syncPlayheadIndicatorsOnly();
      },
      onEnded: (nextSec) => {
        if (!entry.primary || state.seekPending) return;
        const sn = getSelectedDay();
        if (nextSec >= 86395) { if (sn.isToday) jumpToLive(); else rollPlaybackDay(1, 0); }
        else seekPlaybackToSec(nextSec, true, { ensureVisible: !state.timelineManualPan });
      },
    });
  }

  function reconcileCameraStage() {
    if (!camStage.mounted || !camStage.gridEl) return;
    if (!state.cameras.length) return renderWelcomeEmptyState($("view-root"));

    const cams = getVisibleCams(), visSet = new Set(cams.map((c) => c.id)), isSingle = isSolo();
    const selDay = getSelectedDay(), liveMode = state.isLive && selDay.isToday;
    syncCameraControls(isSingle && liveMode ? cams[0] : null);
    const primaryCamId = state.focusedCamId && visSet.has(state.focusedCamId) ? state.focusedCamId : cams[0]?.id;
    if (liveMode) state.playheadSec = currentSecOfDay();
    camStage.gridEl.className = `video-grid grid-${state.layoutTarget}`;

    const parkSet = new Set(liveMode && isSingle ? state.prevMultiCameras.filter((id) => camMap.has(id) && !visSet.has(id)) : []);
    camStage.tiles.forEach((e, cid) => {
      if (visSet.has(cid)) return;
      // Keep the wall's substreams warm, never a growing collection of 4K solo feeds.
      if (parkSet.has(cid) && e.ctrl?.kind === "live" && !e.tileEl.classList.contains("single-zoomable")) {
        if (e.parked) return;
        e.parked = true; e.tileEl.classList.add("is-parked");
        if (e.ctrl?.setMuted) e.ctrl.setMuted(true);
        clearUpgradeState(e);
        e.parkTimer = setTimeout(() => e.ctrl.setSuspended(true), 45000);
      } else destroyTileEntry(cid);
    });

    const seekEp = !liveMode ? beginSeekBarrier(cams.map((c) => c.id)) : (cancelSeekBarrier(), 0);
    const desiredDom = [];
    cams.forEach((c) => {
      const e = camStage.tiles.get(c.id) || createTileEntry(c);
      clearTimeout(e.parkTimer);
      e.tileEl.classList.remove("is-parked");
      const z = isSingle ? getZoom(c.id) : { scale: 1, cx: 0.5, cy: 0.5 }, zoomed = isSingle && z.scale > 1.05, gf = c.gridFit || "stretch";
      e.tileEl.classList.toggle("single-zoomable", isSingle); e.tileEl.classList.toggle("multi-clickable", !isSingle);
      e.tileEl.classList.toggle("fit-crop", !isSingle && gf === "crop"); e.tileEl.classList.toggle("fit-stretch", !isSingle && gf === "stretch");
      e.tileEl.classList.toggle("is-zoomed", zoomed);
      e.tileEl.title = isSingle ? (zoomed ? "Scroll to zoom • Drag to pan • Click to reset 1×" : "Scroll wheel to zoom • Click to return to Multi-View") : "Click to open single camera view";
      if (e.soloBtnEl) { e.soloBtnEl.title = isSingle ? "Back to Multi-View" : "Focus Camera"; e.soloBtnEl.innerHTML = isSingle ? ICONS.minimize : ICONS.expand; }
      if (e.stageEl) { e.stageEl.style.transform = zoomCss(z); e.stageEl.style.setProperty("--inv-zoom", (1 / z.scale).toFixed(4)); }
      if (zoomed) renderZoomHudForTile(c.id); else e.tileEl.querySelector(".zoom-hud")?.remove();
      desiredDom.push(e.tileEl);
      if (liveMode) attachLiveToEntry(e, c, isSingle); else attachPlaybackToEntry(e, c, isSingle, selDay, primaryCamId, seekEp);
      e.parked = false;
    });

    let cursor = camStage.gridEl.firstElementChild;
    for (const target of desiredDom) {
      if (cursor !== target) camStage.gridEl.insertBefore(target, cursor); else cursor = cursor.nextElementSibling;
      const vid = camStage.tiles.get(target.dataset.cam)?.videoEl;
      if (vid && vid.paused && (liveMode || (state.playing && !state.seekPending))) vid.play().catch(() => {});
    }
    syncSoloNav(); syncBottomChromeDom(); syncCamerasPopoverDom(); syncCalendarPopoverDom(); refreshTimelineTrackDom();
    if (perfDrawerOpen) renderPerfDrawer();
  }

  async function refreshTimelineAsync() {
    if (!camStage.mounted || state.timelineHidden) return;
    if (await fetchTimeline(state.selectedDateIso, { silent: true })) refreshTimelineTrackDom();
  }
  function selectWall(size) {
    const saved = getSavedLayoutCameras(size);
    state.selectedCameras = saved.length ? saved : state.cameras.slice(0, size).map(c => c.id);
    state.layoutTarget = size; state.eventFocus = null; state.prevMultiCameras = [];
    if (!state.selectedCameras.includes(state.focusedCamId)) state.focusedCamId = state.selectedCameras[0];
    resetAllZooms();
  }
  function returnToWall() {
    SauronPerf.markClick("tile-return-grid");
    selectWall(state.preferredGrid);
    reconcileCameraStage(); refreshTimelineAsync();
  }
  function selectSolo(id) {
    // Mute choices and browser autoplay restrictions last for this visit, including seeks.
    if (!isSolo() || state.selectedCameras[0] !== id || state.view !== "cameras") state.soloMuted = !state.startSoloWithSound;
    // Freeze the source order even if another client edits this wall while we browse.
    if (!isSolo()) state.prevMultiCameras = state.selectedCameras.slice();
    state.layoutTarget = 1; state.selectedCameras = [id]; state.focusedCamId = id;
    if (state.eventFocus) state.eventFocus.focusCamIds = [id];
    resetAllZooms();
  }
  function adjacentCamera(dir, current = state.selectedCameras[0]) {
    const ids = state.prevMultiCameras, index = ids.indexOf(current);
    // Search can open a camera outside the source wall. Start at its first/last slot.
    const start = index < 0 && dir < 0 ? ids.length : index;
    for (let i = 1; i <= ids.length; i++) {
      const id = ids[(start + dir * i + ids.length) % ids.length];
      if (id !== current && camMap.has(id)) return id;
    }
  }
  function stepSolo(dir) {
    if (!isSolo() || state.scrubbing || cancelDrag) return;
    const next = adjacentCamera(dir);
    if (!next) return;
    SauronPerf.markClick("camera-step");
    selectSolo(next);
    reconcileCameraStage();
    if (!state.eventFocus) refreshTimelineAsync();
  }
  function syncSoloNav() {
    const nav = $("solo-nav");
    if (!nav) return;
    const status = $("solo-current"), name = isSolo() ? cleanCamDisplayName(getCam(state.selectedCameras[0])?.name) : "";
    if (status.textContent !== name) status.textContent = name;
    nav.hidden = !isSolo() || !adjacentCamera(1);
    if (nav.hidden) return;
    for (const btn of nav.children) {
      const camera = getCam(adjacentCamera(Number(btn.dataset.step)));
      btn.title = btn.getAttribute("aria-label") + " · " + cleanCamDisplayName(camera.name);
    }
  }
  function enterEventFocus(focusCamIds, startSec, label) {
    SauronPerf.markClick("event-focus");
    const ids = Array.from(new Set((Array.isArray(focusCamIds) ? focusCamIds : []).filter((id) => camMap.has(id))));
    if (!ids.length) return seekPlaybackToSec(startSec, true, { ensureVisible: false });
    if (isSolo() && ids.length === 1 && state.selectedCameras[0] === ids[0]) return seekPlaybackToSec(startSec, true, { ensureVisible: false });
    const prevLayout = state.eventFocus?.prevLayout || state.layoutTarget;
    const prevSelectedCams = state.eventFocus ? state.eventFocus.prevSelectedCams.slice() : state.selectedCameras.slice();
    state.eventFocus = { prevLayout, prevSelectedCams, focusCamIds: ids.slice(), label: label || "" };
    if (ids.length === 1) selectSolo(ids[0]);
    else { resetAllZooms(); state.selectedCameras = ids; state.layoutTarget = Number(multiLayoutKeyForCount(ids.length)); }
    state.focusedCamId = ids[0]; state.isLive = false; state.timelineManualPan = false; state.frameStepMode = false; state.frameIndex = 0;
    const selDay = getSelectedDay();
    state.playheadSec = clamp(Math.round(startSec), 0, selDay.isToday ? Math.max(1, currentSecOfDay()) : 86399);
    state.playing = true; reconcileCameraStage();
  }
  function exitEventFocus(opts) {
    if (!state.eventFocus) return false;
    SauronPerf.markClick("exit-event-focus");
    const prev = state.eventFocus;
    if (isSolo() || prev.prevLayout === 1) selectWall(state.preferredGrid);
    else {
      selectWall(prev.prevLayout);
      const rest = prev.prevSelectedCams.filter(getCam);
      if (rest.length) { state.selectedCameras = rest; state.focusedCamId = rest[0]; }
    }
    if (!opts?.skipRender) { reconcileCameraStage(); refreshTimelineAsync(); }
    return true;
  }

  // --- Fast Timeline Engine (Merged Segments, Coalesced Events, GPU Transforms) ---
  const getZoomSpanSec = (zm) => clamp(Math.round((Number(zm) || 1440) * 60), 60, 86400);
  const getActiveTimelineSpanSec = () => state.timelineCustomSpanSec != null ? clamp(Math.round(Number(state.timelineCustomSpanSec)), 15, 86400) : getZoomSpanSec(state.timelineZoomMins);
  function centerWinStartSec(anchor) {
    const span = getActiveTimelineSpanSec();
    if (span >= 86400) return 0;
    const snap = state.timelineCustomSpanSec != null ? 1 : span >= 21600 ? 1800 : span >= 3600 ? 300 : span >= 900 ? 60 : span >= 300 ? 30 : 10;
    return clamp(Math.round((clamp(Number(anchor) || 0, 0, 86399) - span / 2) / snap) * snap, 0, 86400 - span);
  }
  function getAnchoredTimelineWindow(day) {
    const spanSec = getActiveTimelineSpanSec();
    if (spanSec >= 86400) { state.timelineWinStartSec = 0; return { startSec: 0, endSec: 86400, spanSec: 86400 }; }
    let s = state.timelineWinStartSec;
    if (s == null || !Number.isFinite(Number(s))) s = state.timelineWinStartSec = centerWinStartSec(state.isLive && day?.isToday ? currentSecOfDay() : state.playheadSec);
    s = clamp(Math.round(Number(s)), 0, 86400 - spanSec);
    return { startSec: s, endSec: s + spanSec, spanSec };
  }
  function buildRulerLabels(win) {
    const ticks = win.spanSec === 900 || win.spanSec === 300 ? 5 : 6, showSec = win.spanSec <= 600, out = [];
    for (let i = 0; i <= ticks; i++) {
      const sec = Math.round(win.startSec + (win.spanSec * i) / ticks);
      out.push(sec >= 86400 ? (showSec ? "12:00:00 AM" : "12:00 AM") : secToClock12(sec, showSec));
    }
    return out;
  }
  const canPanTimelineNext = (win, day) => (!day || day.isToday) ? (win.spanSec < 86400 && win.endSec < currentSecOfDay()) : day.isoDate < todayIso();
  function updateCachedRailRect() {
    if (!camStage.railEl) return;
    const { left, width } = camStage.railEl.getBoundingClientRect(), scale = window.devicePixelRatio || 1;
    if (width <= 0) return;
    const old = camStage.railRect;
    camStage.railRect = { left, width, scale };
    if (camStage.visibleRects.length && (old.width !== width || old.scale !== scale)) drawEventMarkers();
  }
  function positionPlayheadGpu(sec, win, day) {
    if (!camStage.railEl || !win) return;
    const w = camStage.railRect.width || camStage.railEl.clientWidth || 1, s = Number(sec) || 0;
    const inWin = s >= win.startSec - 0.5 && s <= win.endSec + 0.5, ratio = clamp((s - win.startSec) / (win.spanSec || 1), 0, 1);
    if (camStage.fillEl) camStage.fillEl.style.transform = `scaleX(${ratio.toFixed(5)})`;
    if (camStage.headEl) { camStage.headEl.style.opacity = inWin ? "1" : "0"; if (inWin) camStage.headEl.style.transform = `translate3d(${(ratio * w).toFixed(2)}px,0,0)`; }
    if (camStage.futureMaskEl) {
      if (day?.isToday) {
        const now = currentSecOfDay();
        if (now < win.endSec) {
          const lr = clamp((now - win.startSec) / win.spanSec, 0, 1);
          camStage.futureMaskEl.style.transform = `translate3d(${(lr * w).toFixed(2)}px,0,0) scaleX(${Math.max(0, 1 - lr).toFixed(5)})`;
          return camStage.futureMaskEl.classList.remove("hidden");
        }
      }
      camStage.futureMaskEl.classList.add("hidden");
    }
  }
  function computeVisibleTimelineItems(win) {
    if (state.timelineLoadedDateIso !== state.selectedDateIso) return { visibleSegs: [], visibleRects: [] };
    const activeIds = new Set(state.eventFocus?.prevSelectedCams || state.selectedCameras);
    const merged = [], gap = Math.max(2, win.spanSec * 0.0012);
    for (const sg of state.timelineSegments) {
      if (sg.startSec > win.endSec) break;
      if (sg.endSec < win.startSec || (sg.cameraId && !activeIds.has(sg.cameraId))) continue;
      const s = Math.max(win.startSec, sg.startSec), e = Math.min(win.endSec, sg.endSec), isEv = sg.tier === "event";
      const p = merged[merged.length - 1];
      if (p && s <= p.end + gap) { if (e > p.end) p.end = e; if (isEv) p.tier = "event"; }
      else merged.push({ start: s, end: e, tier: isEv ? "event" : "continuous" });
    }
    const visibleSegs = merged.map((m) => {
      const l = ((m.start - win.startSec) / win.spanSec) * 100, r = ((m.end - win.startSec) / win.spanSec) * 100;
      return { leftPct: l, widthPct: Math.max(0.15, r - l), tier: m.tier };
    });

    const focusedIds = state.eventFocus ? new Set(state.eventFocus.focusCamIds) : null;
    const coalGap = win.spanSec * 0.0018, lastByCam = new Map(), rawItems = [];
    for (const ev of state.timelineEvents) {
      if (ev.startSec > win.endSec) break;
      const s = ev.startSec, e = s + ev.durationSec;
      if (e < win.startSec || (ev.cameraId && !activeIds.has(ev.cameraId))) continue;
      const vs = Math.max(win.startSec, s), ve = Math.min(win.endSec, e), prev = lastByCam.get(ev.cameraId);
      if (prev && vs <= prev.visEnd + coalGap) {
        prev.visEnd = Math.max(prev.visEnd, ve); prev.durationSec = Math.max(prev.durationSec, e - prev.startSec);
        prev.widthPct = clamp(((prev.visEnd - prev.visStart) / win.spanSec) * 100, 0, 100 - prev.leftPct);
        continue;
      }
      const lp = clamp(((vs - win.startSec) / win.spanSec) * 100, 0, 99.85);
      const item = { ...ev, visStart: vs, visEnd: ve, leftPct: lp, widthPct: clamp(((ve - vs) / win.spanSec) * 100, 0, 100 - lp), camColor: getCameraColor(ev.cameraId), dimmed: Boolean(focusedIds && ev.cameraId && !focusedIds.has(ev.cameraId)), bandTop: 1, bandHeight: 13 };
      rawItems.push(item); lastByCam.set(ev.cameraId, item);
    }
    const pad = Math.max(1, win.spanSec * 0.0018);
    for (let cs = 0; cs < rawItems.length; ) {
      let ce = cs, maxE = rawItems[cs].visEnd + pad;
      while (ce + 1 < rawItems.length && rawItems[ce + 1].visStart <= maxE) maxE = Math.max(maxE, rawItems[++ce].visEnd + pad);
      if (ce > cs) {
        const camOrder = [];
        for (let i = cs; i <= ce; i++) { const cid = rawItems[i].cameraId || ""; if (!camOrder.includes(cid)) camOrder.push(cid); }
        const lanes = Math.min(3, camOrder.length);
        if (lanes > 1) {
          const lh = lanes === 2 ? 6 : 4;
          for (let i = cs; i <= ce; i++) { rawItems[i].bandTop = 1 + (camOrder.indexOf(rawItems[i].cameraId || "") % lanes) * (lh + 1); rawItems[i].bandHeight = lh; }
        }
      }
      cs = ce + 1;
    }
    return { visibleSegs, visibleRects: rawItems };
  }
  function getClusterForEvent(ev) {
    const tol = (6 / (camStage.railRect.width || 1)) * 100, evL = ev.leftPct, evR = ev.leftPct + Math.max(ev.widthPct, tol * 0.35);
    const list = camStage.visibleRects.filter((o) => o.leftPct + Math.max(o.widthPct, tol * 0.35) >= evL - tol && o.leftPct <= evR + tol);
    return list.length ? list : [ev];
  }
  // Keep the rail at one paint surface. The 5px x 4px margin is also the hit target padding.
  function drawEventMarkers() {
    const canvas = $("tl-markers"), ctx = canvas.getContext("2d");
    if (!ctx) return;
    const { width, scale = 1 } = camStage.railRect, w = width - 2;
    const cw = Math.round((w + 10) * scale), ch = Math.round(22 * scale);
    if (canvas.width !== cw || canvas.height !== ch) { canvas.width = cw; canvas.height = ch; }
    ctx.setTransform(scale, 0, 0, scale, 0, 0);
    ctx.clearRect(0, 0, w + 10, 22);
    for (const ev of camStage.visibleRects) {
      const x = ev.leftPct * w / 100 + 5, y = ev.bandTop + 4, size = Math.max(2, ev.widthPct * w / 100);
      ctx.fillStyle = ev.camColor; ctx.globalAlpha = ev.dimmed ? 0.32 : 0.96;
      if (ctx.roundRect) { ctx.beginPath(); ctx.roundRect(x, y, size, ev.bandHeight, 1.5); ctx.fill(); }
      else ctx.fillRect(x, y, size, ev.bandHeight);
    }
  }
  function markerAt(e) {
    if (e.target.id !== "tl-markers") return camStage.visibleRects[e.target.dataset?.evIdx];
    // A pointer event may precede ResizeObserver on the first frame after a resize.
    const x = e.offsetX - 5, y = e.offsetY - 4, w = e.target.clientWidth - 10;
    let nearby;
    for (let i = camStage.visibleRects.length - 1; i >= 0; i--) {
      const ev = camStage.visibleRects[i], left = ev.leftPct * w / 100;
      if (x < left - 5) continue;
      const right = left + Math.max(2, ev.widthPct * w / 100), bottom = ev.bandTop + ev.bandHeight;
      if (x > right + 5 || y < ev.bandTop - 4 || y > bottom + 4) continue;
      if (x >= left && x <= right && y >= ev.bandTop && y <= bottom) return ev;
      nearby ||= ev;
    }
    return nearby;
  }
  function syncEventButtons(rects, old) {
    const list = $("tl-ev-layer");
    let item = list.firstElementChild;
    for (let i = 0; i < rects.length; i++) {
      const ev = rects[i], p = old[i];
      if (!item) {
        item = document.createElement("button"); item.className = "tl-event-rect";
        item.dataset.evIdx = i; item.tabIndex = i === 0 ? 0 : -1;
        list.appendChild(item);
      }
      if (!p || p.title !== ev.title || p.cameraName !== ev.cameraName || p.timeStr !== ev.timeStr || p.durationSec !== ev.durationSec)
        item.setAttribute("aria-label", `${ev.title} on ${ev.cameraName} at ${ev.timeStr} (${ev.durationSec}s)`);
      item = item.nextElementSibling;
    }
    while (list.childElementCount > rects.length) list.lastElementChild.remove();
  }
  function hideEventHoverCard() {
    if (!camStage.hoveredEvent) return;
    camStage.hoveredEvent = null;
    camStage.hoverCardEl.classList.add("hidden");
    $("tl-marker-highlight").classList.add("hidden");
    $("tl-markers").style.cursor = "";
  }
  function showEventHoverCard(ev) {
    const hc = camStage.hoverCardEl;
    if (!ev || !hc || state.scrubbing || camStage.hoveredEvent === ev) return;
    camStage.hoveredEvent = ev;
    const rw = camStage.railRect.width || camStage.railEl.clientWidth || 1, cx = ((ev.leftPct + ev.widthPct / 2) / 100) * rw;
    const list = getClusterForEvent(ev), col = sanitizeColor(ev.camColor || catHex(ev.category), "#f59e0b");
    const catLbl = ev.category[0].toUpperCase() + ev.category.slice(1);
    const range = `${secToClock12(ev.startSec, true)} → ${secToClock12(ev.startSec + Math.max(1, ev.durationSec), true)}`;
    const extra = list.length > 1 ? `<div class="ehc-cluster-list">${list.slice(0, 5).map((it) => `<div class="ehc-cluster-row" data-cluster-cam="${esc(it.cameraId)}" data-cluster-sec="${it.startSec}" title="Focus ${esc(it.cameraName)} in 1×1 4K"><span class="ehc-cluster-cam"><span class="cam-color-swatch" style="background:${esc(sanitizeColor(it.camColor || catHex(it.category)))}"></span><span>${esc(it.cameraName)}</span></span><span class="ehc-cluster-time">${esc(secToClock12(it.startSec, true))} (${it.durationSec}s)</span></div>`).join("")}${list.length > 5 ? `<div class="ehc-cluster-time" style="text-align:right">+${list.length - 5} more events</div>` : ""}</div>` : "";
    hc.innerHTML = `<div class="ehc-thumb"><img src="${esc(ev.thumbnail)}" data-hide-on-error alt="${esc(ev.title)}" decoding="async" /><span class="ehc-cat-pill" style="--cat-color:${esc(col)}"><span class="chip-dot" style="background:${esc(col)}"></span>${esc(catLbl)}${list.length > 1 ? ` • ${list.length}` : ""}</span><span class="ehc-dur-pill">${ev.durationSec}s</span></div><div class="ehc-body"><div class="ehc-title row-sm"><span class="cam-color-swatch" style="background:${esc(col)}"></span><span>${esc(ev.cameraName)}${ev.personName ? ` • ${esc(ev.personName)}` : ""}</span></div><div class="ehc-meta"><span>${esc(ev.title)}</span><span class="ehc-time">${esc(range)}</span></div>${extra}</div>`;
    hc.classList.remove("hidden"); camStage.tipEl?.classList.add("hidden");
    hc.style.transform = `translate3d(${clamp(cx - 152, 4, rw - 308).toFixed(1)}px,0,0)`;
    const highlight = $("tl-marker-highlight");
    Object.assign(highlight.style, { left: ev.leftPct + "%", width: ev.widthPct + "%", top: ev.bandTop + "px", height: ev.bandHeight + "px", color: col, opacity: ev.dimmed ? 0.92 : 1 });
    highlight.classList.remove("hidden");
    $("tl-markers").style.cursor = "pointer";
  }
  function refreshTimelineTrackDom() {
    if (!camStage.mounted || state.timelineHidden) return;
    const selDay = getSelectedDay(), win = getAnchoredTimelineWindow(selDay), { visibleSegs, visibleRects } = computeVisibleTimelineItems(win);
    // Segment-only heartbeats should leave the event nodes and active hover target in place.
    const old = camStage.visibleRects;
    const changed = old.length !== visibleRects.length || visibleRects.some((ev, i) => {
      const p = old[i];
      return ev.id !== p.id || ev.cameraId !== p.cameraId || ev.leftPct !== p.leftPct || ev.widthPct !== p.widthPct ||
        ev.bandTop !== p.bandTop || ev.bandHeight !== p.bandHeight || ev.camColor !== p.camColor || ev.dimmed !== p.dimmed ||
        ev.category !== p.category || ev.title !== p.title || ev.cameraName !== p.cameraName || ev.timeStr !== p.timeStr || ev.durationSec !== p.durationSec;
    });
    camStage.railEl._tlWin = win; camStage.visibleRects = visibleRects;
    const sl = $("tl-seg-layer");
    if (sl) sl.innerHTML = visibleSegs.map((sg) => `<div class="tl-segment-bar tier-${esc(sg.tier)}" style="left:${sg.leftPct.toFixed(3)}%;width:${sg.widthPct.toFixed(3)}%"></div>`).join("");
    if (changed) { hideEventHoverCard(); drawEventMarkers(); syncEventButtons(visibleRects, old); }
    camStage.rulerEl.innerHTML = buildRulerLabels(win).map((l) => `<span>${esc(l)}</span>`).join("");
    const iv = formatIntervalName(state.timelineZoomMins), pb = $("btn-tl-win-prev"), nb = $("btn-tl-win-next");
    if (pb) { pb.title = `Previous ${iv}`; pb.setAttribute("aria-label", `Previous ${iv}`); pb.disabled = false; }
    if (nb) { nb.title = `Next ${iv}`; nb.setAttribute("aria-label", `Next ${iv}`); nb.disabled = !canPanTimelineNext(win, selDay); }
    const dl = $("date-pill-label"); if (dl) dl.textContent = selDay.shortLabel;
    const isCustom = state.timelineCustomSpanSec != null;
    document.querySelectorAll("[data-tl-zoom]").forEach((b) => b.classList.toggle("active", !isCustom && Number(b.dataset.tlZoom) === state.timelineZoomMins));
    positionPlayheadGpu(state.playheadSec, win, selDay);
  }
  function syncPlayheadIndicatorsOnly() {
    const selDay = getSelectedDay(), win = getAnchoredTimelineWindow(selDay);
    if (camStage.railEl) camStage.railEl._tlWin = win;
    positionPlayheadGpu(state.playheadSec, win, selDay);
    syncStampText();
  }
  function followPlaybackWindowIfNeeded() {
    if (state.isLive || state.timelineManualPan) return false;
    const win = getAnchoredTimelineWindow(getSelectedDay());
    if (win.spanSec >= 86400 || (state.playheadSec >= win.startSec && state.playheadSec < win.endSec)) return false;
    const ns = centerWinStartSec(state.playheadSec);
    if (ns === win.startSec) return false;
    state.timelineWinStartSec = ns; refreshTimelineTrackDom(); return true;
  }
  function panTimelineInterval(dir) {
    SauronPerf.markClick("timeline-pan");
    const selDay = getSelectedDay(), span = getActiveTimelineSpanSec(), win = getAnchoredTimelineWindow(selDay), tIso = todayIso();
    const syncPan = (iso, s) => { state.timelineManualPan = state.isLive ? !(iso === tIso && s + span >= currentSecOfDay()) : !(state.playheadSec >= s && state.playheadSec < s + span); };
    const crossDay = (iso, s) => {
      state.selectedDateIso = iso; ensureRecordedDay(iso); state.timelineWinStartSec = s; syncPan(iso, s);
      syncBottomChromeDom(); refreshTimelineTrackDom();
      refreshTimelineAsync();
    };
    if (span >= 86400) { const ti = shiftIsoDate(selDay.isoDate, dir); if (dir > 0 && ti > tIso) return; state.timelineManualPan = state.isLive ? ti !== tIso : true; return crossDay(ti, 0); }
    if (dir < 0) {
      if (win.startSec > 0) { const ns = Math.max(0, win.startSec - span); state.timelineWinStartSec = ns; syncPan(selDay.isoDate, ns); refreshTimelineTrackDom(); }
      else crossDay(shiftIsoDate(selDay.isoDate, -1), Math.max(0, 86400 - span));
    } else if ((selDay.isToday && win.endSec < currentSecOfDay()) || (!selDay.isToday && win.endSec < 86400)) {
      const ns = Math.min(86400 - span, win.startSec + span); state.timelineWinStartSec = ns; syncPan(selDay.isoDate, ns); refreshTimelineTrackDom();
    } else if (!selDay.isToday) {
      const ni = shiftIsoDate(selDay.isoDate, 1); if (ni <= tIso) crossDay(ni, 0);
    }
  }
  function rollPlaybackDay(delta, landSec) {
    const ti = shiftIsoDate(getSelectedDay().isoDate, delta);
    if (delta > 0 && ti > todayIso()) return jumpToLive();
    state.selectedDateIso = ti; ensureRecordedDay(ti);
    const span = getActiveTimelineSpanSec(), sec = clamp(Math.round(Number(landSec) || 0), 0, 86399);
    state.playheadSec = sec; state.timelineManualPan = false;
    state.timelineWinStartSec = span >= 86400 ? 0 : delta > 0 ? 0 : Math.max(0, 86400 - span);
    const ctrls = activePlaybackCtrls();
    const ep = beginSeekBarrier(ctrls.map((c) => c.camId));
    ctrls.forEach((c) => c.loadAt(ti, sec, state.playing, false, { epoch: ep, holdPlay: true }));
    syncBottomChromeDom(); refreshTimelineTrackDom(); syncStampText();
    refreshTimelineAsync();
  }
  function seekPlaybackToSec(targetSec, keepPlaying, opts) {
    SauronPerf.markClick("timeline-seek");
    const selDay = getSelectedDay(), clamped = clamp(Math.round(targetSec), 0, selDay.isToday ? Math.max(1, currentSecOfDay()) : 86399);
    const wasLive = state.isLive && selDay.isToday;
    state.isLive = false; state.timelineManualPan = false; state.frameStepMode = false; state.frameIndex = 0; state.playheadSec = clamped;
    if (typeof keepPlaying === "boolean") state.playing = keepPlaying;
    let shifted = false;
    if (opts?.ensureVisible) {
      const win = getAnchoredTimelineWindow(selDay);
      if (win.spanSec < 86400 && (clamped < win.startSec || clamped >= win.endSec)) {
        const ns = centerWinStartSec(clamped);
        if (ns !== win.startSec) { state.timelineWinStartSec = ns; shifted = true; }
      }
    }
    const ctrls = activePlaybackCtrls();
    if (wasLive || !ctrls.length) return reconcileCameraStage();
    const ep = beginSeekBarrier(ctrls.map((c) => c.camId));
    ctrls.forEach((c) => c.loadAt(selDay.isoDate, clamped, state.playing, false, { epoch: ep, holdPlay: true }));
    if (shifted) refreshTimelineTrackDom(); else syncPlayheadIndicatorsOnly();
  }
  function stepFrame(delta) {
    const selDay = getSelectedDay();
    if (state.isLive && selDay.isToday) return seekPlaybackToSec(Math.max(0, currentSecOfDay() - 2), false, { ensureVisible: true });
    state.playing = false; state.frameStepMode = true; state.timelineManualPan = false;
    let nf = state.frameIndex + delta;
    if (nf >= 30) { nf = 0; if (state.playheadSec >= 86399 && !selDay.isToday) { state.frameIndex = 0; return rollPlaybackDay(1, 0); } state.playheadSec = Math.min(86399, state.playheadSec + 1); }
    else if (nf < 0) { nf = 29; if (state.playheadSec <= 0) { state.frameIndex = 29; return rollPlaybackDay(-1, 86399); } state.playheadSec = Math.max(0, state.playheadSec - 1); }
    state.frameIndex = nf;
    camStage.tiles.forEach((e) => {
      if (!e.parked && e.ctrl?.kind === "playback") e.ctrl.stepFrame(delta);
      if (!e.parked && e.tileEl?.animate) e.tileEl.animate([{ borderColor: "rgba(56,189,248,0.72)" }, { borderColor: "rgba(255,255,255,0.07)" }], { duration: 140 });
    });
    const pb = $("btn-tl-play"); if (pb) pb.innerHTML = ICONS.play;
    if (followPlaybackWindowIfNeeded()) syncStampText(); else syncPlayheadIndicatorsOnly();
  }
  function jumpToLive() {
    SauronPerf.markClick("jump-live");
    cancelSeekBarrier();
    const hadEf = Boolean(state.eventFocus);
    if (hadEf) exitEventFocus({ skipRender: true });
    const tIso = todayIso();
    let hasLive = false; camStage.tiles.forEach((e) => { if (!e.parked && e.ctrl?.kind === "live") hasLive = true; });
    const alreadyLive = !hadEf && state.isLive && hasLive, changedDay = state.selectedDateIso !== tIso;
    state.selectedDateIso = tIso; state.calendarOpen = false; state.isLive = true; state.timelineManualPan = false;
    state.frameStepMode = false; state.frameIndex = 0; state.playheadSec = currentSecOfDay();
    state.timelineWinStartSec = centerWinStartSec(state.playheadSec);
    state.playing = true; state.speedIdx = 0;
    if (alreadyLive) { syncBottomChromeDom(); syncCalendarPopoverDom(); refreshTimelineTrackDom(); } else reconcileCameraStage();
    if (changedDay || hadEf) refreshTimelineAsync();
    toast("Live", "live");
  }
  function selectRecordedDay(isoDate) {
    SauronPerf.markClick("select-day");
    const day = state.recordedDays.find((d) => d.isoDate === isoDate) || makeDayMeta(isoDate);
    state.selectedDateIso = day.isoDate; state.calMonthCursor = { year: day.year, month: day.month };
    state.calendarOpen = false; state.frameStepMode = false; state.frameIndex = 0; state.timelineManualPan = false; state.playing = true;
    if (day.isToday) {
      state.isLive = true; state.playheadSec = currentSecOfDay(); state.timelineWinStartSec = centerWinStartSec(state.playheadSec);
      reconcileCameraStage(); refreshTimelineAsync();
    } else {
      state.isLive = false; state.playheadSec = 43200; state.timelineWinStartSec = centerWinStartSec(43200);
      syncBottomChromeDom(); syncCalendarPopoverDom(); refreshTimelineTrackDom();
      const epoch = state.seekEpoch;
      fetchTimeline(day.isoDate).then(() => {
        if (state.view !== "cameras" || state.selectedDateIso !== day.isoDate) return;
        if (epoch !== state.seekEpoch) return refreshTimelineTrackDom();
        const loaded = state.timelineLoadedDateIso === day.isoDate;
        const fe = loaded && state.timelineEvents[0], fs = loaded && state.timelineSegments[0];
        state.playheadSec = fe ? fe.startSec : fs ? fs.startSec : 43200;
        state.timelineWinStartSec = centerWinStartSec(state.playheadSec);
        reconcileCameraStage();
      });
    }
    toast(day.isToday ? "Today - Live view" : day.label, day.isToday ? "live" : "primary");
  }

  // --- Bottom Chrome, Popovers & Stage Mounting ---
  function syncBottomChromeDom() {
    if (!camStage.mounted) return;
    const cams = getVisibleCams(), isSingle = isSolo(), days = state.recordedDays;
    const dayIdx = Math.max(0, days.findIndex((d) => d.isoDate === state.selectedDateIso)), selDay = getSelectedDay(), liveActive = state.isLive && selDay.isToday;
    if (!liveActive || !isSingle) syncCameraControls(null);
    const prevD = $("btn-prev-day"), nextD = $("btn-next-day");
    if (prevD) prevD.disabled = !(dayIdx < days.length - 1);
    if (nextD) nextD.disabled = !(dayIdx > 0);
    const dl = $("date-pill-label"); if (dl) dl.textContent = selDay.shortLabel;
    const pb = $("btn-tl-play"); if (pb) pb.innerHTML = state.playing ? ICONS.pause : ICONS.play;
    const sb = $("btn-tl-speed"); if (sb) sb.textContent = `${SPEEDS[state.speedIdx]}×`;
    const lb = $("btn-tl-live");
    if (lb) { lb.classList.toggle("live-on", liveActive); lb.title = liveActive ? "Live View" : "Jump back to Live"; lb.innerHTML = liveActive ? `<span class="status-dot sm health-online"></span> LIVE` : "LIVE"; }
    const pw = $("tl-playback-wrap"); if (pw) { pw.classList.toggle("hidden", liveActive); if (!liveActive) syncStampText(); }
    const bb = $("btn-event-focus-back");
    if (bb) {
      bb.classList.toggle("hidden", !state.eventFocus);
      if (state.eventFocus) bb.textContent = `← Back to ${layoutLabelForMax(isSingle || state.eventFocus.prevLayout === 1 ? state.preferredGrid : state.eventFocus.prevLayout)}`;
    }
    const pc = $("btn-cam-picker-label"); if (pc) pc.textContent = `Cameras (${cams.length})`;
    syncAudioToggleDom();
    const ai = $("btn-ai-toggle"); if (ai) { ai.classList.toggle("hidden", !hostSupportsLocalAi()); ai.classList.toggle("active", Boolean(state.showAiBoxes)); }
    syncSeekPendingDom(); syncTimelineHiddenDom(); syncFullscreenDom();
  }

  function renderCalendarPopover(selDay) {
    const daysByIso = new Map(state.recordedDays.map((d) => [d.isoDate, d])), { year: y, month: m } = state.calMonthCursor;
    const firstWd = new Date(y, m, 1).getDay(), dim = new Date(y, m + 1, 0).getDate(), tIso = todayIso(), cells = [];
    for (let i = 0; i < firstWd; i++) cells.push(`<span class="cal-cell disabled"></span>`);
    for (let d = 1; d <= dim; d++) {
      const iso = `${y}-${pad2(m + 1)}-${pad2(d)}`, rec = daysByIso.get(iso);
      cells.push(rec ? `<button class="cal-cell recorded ${rec.isoDate === selDay.isoDate ? "selected" : ""} ${iso === tIso ? "today-mark" : ""}" data-cal-date="${esc(rec.isoDate)}" title="${esc(rec.label)}${rec.eventCount ? ` • ${rec.eventCount} events` : ""}"><span>${d}</span></button>` : `<button class="cal-cell disabled" disabled>${d}</button>`);
    }
    const cnt = state.recordedDays.filter((d) => d.hasRecording || d.isToday).length;
    return `<div class="calendar-popover" id="calendar-popover" role="dialog" aria-label="Select Recording Date">
      <div class="cal-head"><div class="row-sm"><button class="date-step-btn" data-cal-nav="-1" title="Previous Month">◀</button><span>${MONTHS_LONG[m]} ${y}</span><button class="date-step-btn" data-cal-nav="1" title="Next Month">▶</button></div><span class="badge-pill ${selDay.isToday ? "live" : "primary"}">${esc(selDay.storageTier)}</span></div>
      <div class="cal-weekdays"><span>Su</span><span>Mo</span><span>Tu</span><span>We</span><span>Th</span><span>Fr</span><span>Sa</span></div>
      <div class="cal-grid">${cells.join("")}</div>
      <div class="cal-foot"><span>${esc(selDay.label)}${selDay.eventCount ? ` • ${selDay.eventCount} events` : ""}</span><span>${cnt} ${cnt === 1 ? "day" : "days"}</span></div>
    </div>`;
  }

  function renderCamerasPopoverHtml() {
    const sel = getVisibleCams(), maxCap = state.layoutTarget, atCap = sel.length >= maxCap;
    const selSet = new Set(sel.map((c) => c.id)), avail = sortedCamerasCache.filter((c) => !selSet.has(c.id)), showReord = sel.length > 1;
    const layouts = [1, 4, 9, 16];
    return `<div class="cam-picker-popover" id="cam-picker-popover" role="dialog" aria-label="Layout and Camera Selection">
      <div class="picker-head">
        <div class="row-sm min0"><strong style="font-size:12.5px">Cameras</strong><span class="picker-cap-pill mono ${atCap && maxCap > 1 ? "at-cap" : ""}" id="picker-cap-pill">${sel.length} / ${maxCap} selected</span></div>
        <div class="row-xs"><button class="pill-btn xs" data-set-preset="all">All (${Math.min(16, state.cameras.length)})</button><button class="pill-btn xs" id="btn-picker-add">+ Add</button></div>
      </div>
      <div class="picker-layout-row"><span class="picker-section-lbl">Layout</span><div class="seg-well picker-layout-well" role="group" aria-label="Camera Layout">${layouts.map(n => `<button class="pill-btn seg-btn ${maxCap === n ? "active" : ""}" data-cam-layout="${n}" aria-pressed="${maxCap === n}" title="${n === 1 ? "Single Camera (4K Main)" : "Up to " + n + " cameras"}">${layoutLabelForMax(n)}</button>`).join("")}</div></div>
      <div class="picker-layout-row">
        <span class="picker-section-lbl">Preferred grid<small>On launch and after Single</small></span>
        <div class="seg-well picker-layout-well picker-default" role="group" aria-label="Preferred grid on this device">${layouts.slice(1).map(n => `<button class="pill-btn seg-btn ${state.preferredGrid === n ? "active" : ""}" data-preferred-grid="${n}" aria-pressed="${state.preferredGrid === n}">${layoutLabelForMax(n)}</button>`).join("")}</div>
      </div>
      <div class="picker-cam-list" id="picker-cam-list">
        <div class="picker-subhead"><span>Selected • Grid Order 1-${sel.length}</span>${showReord ? `<span style="font-weight:500;text-transform:none;letter-spacing:0;opacity:0.78">Drag or ▲▼</span>` : ""}</div>
        ${sel.map((c, i) => {
          const nm = cleanCamDisplayName(c.name);
          return `<div class="picker-slot-row" data-slot-cam="${esc(c.id)}" data-slot-idx="${i}" draggable="${showReord ? "true" : "false"}">
            <div class="picker-slot-main"><span class="slot-idx-badge" title="Grid Slot ${i + 1}">${i + 1}</span><span class="status-dot sm ${getCamHealthClass(c)}"></span><span class="cam-color-swatch" style="background:${esc(getCameraColor(c.id))}"></span><span class="picker-cam-name" title="${esc(nm)}">${esc(nm)}</span></div>
            <div class="picker-slot-actions">
              ${showReord ? `<button class="slot-move-btn" data-move-cam="${esc(c.id)}" data-move-dir="-1" title="Move Up" aria-label="Move ${esc(nm)} Up" ${i === 0 ? "disabled" : ""}>▲</button><button class="slot-move-btn" data-move-cam="${esc(c.id)}" data-move-dir="1" title="Move Down" aria-label="Move ${esc(nm)} Down" ${i === sel.length - 1 ? "disabled" : ""}>▼</button>` : ""}
              <button class="picker-toggle-btn checked" data-pick-cam="${esc(c.id)}" title="${sel.length <= 1 ? "At least 1 camera required" : "Remove from layout"}" aria-label="Remove ${esc(nm)}" ${sel.length <= 1 ? "disabled" : ""}><span class="check-sq">${ICONS.check}</span></button>
            </div></div>`;
        }).join("")}
        ${avail.length ? `<div class="picker-subhead picker-subhead-avail"><span>Available • A-Z</span>${atCap && maxCap > 1 ? `<span class="picker-cap-hint">Max ${maxCap} • uncheck one to swap</span>` : ""}</div>${avail.map((c) => {
          const nm = cleanCamDisplayName(c.name), dis = maxCap > 1 && atCap, tip = dis ? `${layoutLabelForMax(maxCap)} holds up to ${maxCap} cameras - uncheck one to swap` : `Add ${nm}`;
          return `<button class="picker-check ${dis ? "at-cap" : ""}" data-pick-cam="${esc(c.id)}" aria-disabled="${dis}" title="${esc(tip)}"><span class="row-sm min0"><span class="status-dot sm ${getCamHealthClass(c)}"></span><span class="cam-color-swatch" style="background:${esc(getCameraColor(c.id))}"></span><span class="picker-cam-name">${esc(nm)}</span></span><span class="check-sq"></span></button>`;
        }).join("")}` : ""}
      </div></div>`;
  }

  function moveSelectedCameraToIndex(cid, toIdx) {
    const from = state.selectedCameras.indexOf(cid), to = clamp(toIdx, 0, state.selectedCameras.length - 1);
    if (from < 0 || to === from) return;
    SauronPerf.markClick("reorder-cam");
    const sc = $("picker-cam-list")?.scrollTop || 0, next = state.selectedCameras.slice();
    next.splice(to, 0, next.splice(from, 1)[0]);
    state.selectedCameras = next;
    const cap = state.layoutTarget;
    if ([4, 9, 16].includes(cap)) { saveLayoutCameraSetFor(String(cap), next); }
    saveLayoutPrefs([4, 9, 16].includes(cap) ? String(cap) : null);
    reconcileCameraStage(); syncCamerasPopoverDom(sc);
  }

  function syncCamerasPopoverDom(restoreScroll) {
    const anchor = $("cam-picker-anchor"), btn = $("btn-cam-picker");
    if (btn) { btn.classList.toggle("active", Boolean(state.pickerOpen)); btn.setAttribute("aria-expanded", String(Boolean(state.pickerOpen))); }
    if (!anchor) return;
    const prevScroll = typeof restoreScroll === "number" ? restoreScroll : anchor.querySelector("#picker-cam-list")?.scrollTop || 0;
    anchor.querySelector("#cam-picker-popover")?.remove();
    if (!state.pickerOpen) return;
    anchor.insertAdjacentHTML("beforeend", renderCamerasPopoverHtml());
    const pop = $("cam-picker-popover");
    if (!pop) return;
    const listEl = pop.querySelector("#picker-cam-list"); if (listEl && prevScroll > 0) listEl.scrollTop = prevScroll;

    pop.addEventListener("click", (e) => {
      e.stopPropagation();
      const pref = e.target.closest("[data-preferred-grid]");
      if (pref) {
        state.preferredGrid = Number(pref.dataset.preferredGrid);
        lsSet("sauron-web-preferred-grid", state.preferredGrid);
        for (const b of pref.parentElement.children) {
          b.classList.toggle("active", b === pref);
          b.setAttribute("aria-pressed", String(b === pref));
        }
        syncBottomChromeDom();
        return;
      }
      const lb = e.target.closest("[data-cam-layout]");
      if (lb) {
        SauronPerf.markClick("layout-switch");
        const n = Number(lb.dataset.camLayout);
        state.eventFocus = null; state.pickerOpen = false;
        if (n === 1) {
          selectSolo(state.selectedCameras.includes(state.focusedCamId) ? state.focusedCamId : state.selectedCameras[0]);
        } else selectWall(n);
        saveLayoutPrefs(); reconcileCameraStage(); refreshTimelineAsync(); return;
      }
      if (e.target.closest("#btn-picker-add")) { state.pickerOpen = false; syncCamerasPopoverDom(); return openAddCameraModal(false); }
      if (e.target.closest("[data-set-preset='all']")) {
        SauronPerf.markClick("preset-all"); state.eventFocus = null; resetAllZooms();
        state.selectedCameras = state.cameras.slice(0, 16).map((c) => c.id);
        const bk = multiLayoutKeyForCount(state.selectedCameras.length);
        state.layoutTarget = Number(bk) || state.preferredGrid;
        if (bk) saveLayoutCameraSetFor(bk, state.selectedCameras);
        saveLayoutPrefs(bk || null); reconcileCameraStage(); refreshTimelineAsync(); return;
      }
      const mb = e.target.closest("[data-move-cam]");
      if (mb) { const i = state.selectedCameras.indexOf(mb.dataset.moveCam), d = Number(mb.dataset.moveDir) || 0; if (i >= 0 && d) moveSelectedCameraToIndex(mb.dataset.moveCam, i + d); return; }
      const pb = e.target.closest("[data-pick-cam]");
      if (!pb) return;
      SauronPerf.markClick("picker-toggle-cam"); state.eventFocus = null;
      const cid = pb.dataset.pickCam, cap = state.layoutTarget;
      if (state.selectedCameras.includes(cid)) { if (state.selectedCameras.length <= 1) return; state.selectedCameras = state.selectedCameras.filter((x) => x !== cid); }
      else if (cap === 1) { selectSolo(cid); reconcileCameraStage(); refreshTimelineAsync(); return; }
      else { if (state.selectedCameras.length >= cap) return toast(`${layoutLabelForMax(cap)} holds up to ${cap} cameras - uncheck one to swap`, "warn"); state.selectedCameras.push(cid); }
      state.layoutTarget = cap;
      if ([4, 9, 16].includes(cap)) { resetAllZooms(); saveLayoutCameraSetFor(String(cap), state.selectedCameras); }
      saveLayoutPrefs([4, 9, 16].includes(cap) ? String(cap) : null); reconcileCameraStage(); refreshTimelineAsync();
    });

    let dragCid = null;
    pop.addEventListener("dragstart", (e) => { const r = e.target.closest(".picker-slot-row[draggable='true']"); if (!r) return; dragCid = r.dataset.slotCam; r.classList.add("dragging"); if (e.dataTransfer) { e.dataTransfer.effectAllowed = "move"; tryDo(() => e.dataTransfer.setData("text/plain", dragCid)); } });
    pop.addEventListener("dragover", (e) => { const r = e.target.closest(".picker-slot-row[draggable='true']"); if (!r || !dragCid || r.dataset.slotCam === dragCid) return; e.preventDefault(); if (e.dataTransfer) e.dataTransfer.dropEffect = "move"; r.classList.add("drag-over"); });
    pop.addEventListener("dragleave", (e) => e.target.closest(".picker-slot-row")?.classList.remove("drag-over"));
    pop.addEventListener("drop", (e) => {
      const r = e.target.closest(".picker-slot-row[draggable='true']"); if (!r) return;
      e.preventDefault(); e.stopPropagation(); r.classList.remove("drag-over");
      const src = dragCid || e.dataTransfer?.getData("text/plain") || "", ti = Number(r.dataset.slotIdx); dragCid = null;
      if (src && Number.isFinite(ti)) moveSelectedCameraToIndex(src, ti);
    });
    pop.addEventListener("dragend", () => { dragCid = null; pop.querySelectorAll(".picker-slot-row").forEach((r) => r.classList.remove("dragging", "drag-over")); });
  }

  function syncCalendarPopoverDom() {
    const group = $("date-nav-group"), btn = $("btn-date-pill");
    if (btn) btn.classList.toggle("active", Boolean(state.calendarOpen));
    if (!group) return;
    group.querySelector("#calendar-popover")?.remove();
    if (!state.calendarOpen) return;
    group.insertAdjacentHTML("beforeend", renderCalendarPopover(getSelectedDay()));
    $("calendar-popover")?.addEventListener("click", (e) => {
      e.stopPropagation();
      const nav = e.target.closest("[data-cal-nav]");
      if (nav) { let { year, month } = state.calMonthCursor; month += Number(nav.dataset.calNav); if (month < 0) { month = 11; year--; } else if (month > 11) { month = 0; year++; } state.calMonthCursor = { year, month }; return syncCalendarPopoverDom(); }
      const db = e.target.closest("[data-cal-date]"); if (db) selectRecordedDay(db.dataset.calDate);
    });
  }
  function syncTimelineHiddenDom() {
    if (!camStage.mounted || camStage.stageEl.classList.contains("timeline-hidden") === state.timelineHidden) return;
    camStage.stageEl?.classList.toggle("timeline-hidden", Boolean(state.timelineHidden));
    if (state.timelineHidden) {
      if (state.pickerOpen) { state.pickerOpen = false; syncCamerasPopoverDom(); }
      if (state.calendarOpen) { state.calendarOpen = false; syncCalendarPopoverDom(); }
    } else { updateCachedRailRect(); refreshTimelineTrackDom(); refreshTimelineAsync(); }
  }
  function syncFullscreenDom() {
    $("app-shell")?.classList.toggle("is-fullscreen", state.view === "cameras" && Boolean(state.fullscreen));
    const b = $("btn-fullscreen"); if (b) { b.classList.toggle("active", Boolean(state.fullscreen)); b.innerHTML = state.fullscreen ? ICONS.minimize : ICONS.fullscreen; }
  }
  function syncCameraControls(camera) {
    if (camera?.status === "offline") camera = null;
    const current = camStage.controls;
    if (current?.id === camera?.id && current?.name === camera?.name && current?.audioEnabled === camera?.audioEnabled &&
        current?.controls?.light === camera?.controls?.light && current?.controls?.siren === camera?.controls?.siren &&
        current?.controls?.talk === camera?.controls?.talk) return;
    current?.destroy();
    camStage.controls = camera && window.SauronCameraControls?.($("camera-controls"), camera, api, toast, applySoloAudio, toggleSingleAudio, state.talkBoostDb);
    if (camStage.controls) {
      syncAudioToggleDom();
      // Health updates may restore controls while the same main stream is already playing.
      const tile = camStage.tiles.get(camera.id);
      if (tile?.ctrl?.kind === "live" && !tile.parked && !tile.upgradeCtrl &&
          tile.streamKey === `live:${camera.id}:${camera.audioEnabled ? 1 : 0}` &&
          tile.videoEl.readyState >= 2 && tile.videoEl.videoWidth) camStage.controls.firstFrame();
    }
  }
  function onAutoplayMuted(id) {
    if (!isSolo() || state.selectedCameras[0] !== id) return;
    state.soloMuted = true;
    syncAudioToggleDom();
  }
  function applySoloAudio() {
    if (!isSolo()) return;
    const tile = camStage.tiles.get(state.selectedCameras[0]);
    // During a tier switch the old grid player must stay silent.
    if (tile && !tile.parked) (tile.upgradeCtrl || tile.ctrl)?.setMuted(!soloCanListen() || state.soloMuted || !!camStage.controls?.talking);
    syncAudioToggleDom();
  }
  function syncAudioToggleDom() {
    const audio = soloCanListen();
    const talking = !!camStage.controls?.talking, muted = !audio || talking || state.soloMuted;
    $("btn-audio-toggle")?.classList.toggle("hidden", !audio);
    for (const b of [$("btn-audio-toggle"), $("solo-speaker")]) {
      if (!b) continue;
      b.disabled = talking;
      b.classList.toggle("active", !muted);
      b.innerHTML = muted ? ICONS.volumeOff : ICONS.volumeOn;
      b.title = muted ? "Unmute audio (M)" : "Mute audio (M)";
      b.setAttribute("aria-label", muted ? "Unmute audio" : "Mute audio");
    }
  }
  function toggleSingleAudio() {
    if (!soloCanListen() || camStage.controls?.talking) return;
    SauronPerf.markClick("toggle-audio");
    state.soloMuted = !state.soloMuted;
    applySoloAudio();
  }
  function syncAiOverlayDom() {
    $("btn-ai-toggle")?.classList.toggle("active", Boolean(state.showAiBoxes));
    camStage.tiles.forEach((e, cid) => { const c = getCam(cid); if (c && e.aiLayerEl) e.aiLayerEl.innerHTML = renderMinimalAiBoxes(c.detections); });
  }
  async function refreshCameraHealth() {
    if (document.hidden || state.view !== "cameras" || !state.booted || state.bootError) return;
    const previous = isSolo() && getCam(state.selectedCameras[0]);
    if (!await fetchCameras(true).catch(() => false) || state.view !== "cameras") return;
    if ((!camStage.mounted && state.cameras.length) || [...camStage.tiles.keys()].some((id) => !camMap.has(id))) {
      mountCamerasStage($("view-root"));
      refreshTimelineAsync();
    }
    syncSoloNav();
    const isSingle = isSolo();
    if (previous && isSingle && previous.id === state.selectedCameras[0] && previous.audioEnabled !== soloHasAudio()) {
      if (state.isLive) return reconcileCameraStage();
      applySoloAudio();
    }
    syncCameraControls(isSingle && state.isLive && getSelectedDay().isToday ? getVisibleCams()[0] : null);
    camStage.tiles.forEach((e, cid) => {
      const c = getCam(cid); if (!c) return;
      if (e.dotEl) { e.dotEl.className = `status-dot ${getCamHealthClass(c)}`; e.dotEl.title = getCamHealthTitle(c); }
      if (e.swatchEl) e.swatchEl.style.background = getCameraColor(cid);
      if (e.nameEl) e.nameEl.textContent = cleanCamDisplayName(c.name);
      const gf = c.gridFit || "stretch";
      e.tileEl.classList.toggle("fit-stretch", !isSingle && gf === "stretch");
      e.tileEl.classList.toggle("fit-crop", !isSingle && gf === "crop");
    });
  }

  function renderWelcomeEmptyState(root) {
    unmountCamerasStage();
    root.innerHTML = `<div class="welcome-empty-stage" id="welcome-empty-stage"><div class="welcome-card">
      <div class="welcome-eye-wrap"><img src="./assets/sauron-eye-logo.png" data-hide-on-error alt="Sauron" decoding="async" /></div>
      <div class="col-sm"><h1 style="margin:0;font-size:22px;font-weight:700;letter-spacing:-0.02em">Welcome to Sauron</h1><p class="t-sub" style="margin:0;max-width:460px;line-height:1.5">${esc(state.bootError || "Your 100% local, zero-transcode NVR is online. Scan your LAN or enter a camera IP to start live viewing and crash-safe 5-minute fMP4 recording.")}</p></div>
      <div class="welcome-actions"><button class="btn btn-primary" data-wact="scan">${ICONS.refresh} Scan Network for Cameras</button><button class="btn" data-wact="ip">${ICONS.search} Add Camera by IP</button><button class="btn" data-wact="manual">${ICONS.plus} Manual RTSP / ONVIF</button></div>
      <div class="welcome-meta-strip"><span class="badge-pill live">0 KB Cloud • Local Only</span><span class="badge-pill">${esc(state.hardware?.hostSummary || "Connected to Local Sauron Server")}</span><button class="badge-pill primary" data-wact="storage" title="Configure Recording Directory">${esc(state.storage.recordingDirectory || "/data/recordings")}</button></div>
    </div></div>`;
    $("welcome-empty-stage")?.addEventListener("click", (e) => {
      const b = e.target.closest("[data-wact]"); if (!b) return;
      if (b.dataset.wact === "storage") { state.settingsTab = "streaming"; return setView("settings"); }
      state.addCamTab = b.dataset.wact === "scan" ? "discover" : b.dataset.wact; openAddCameraModal(b.dataset.wact === "scan");
    });
  }

  function mountCamerasStage(root) {
    if (!state.cameras.length) return renderWelcomeEmptyState(root);
    if (camStage.mounted) return reconcileCameraStage();
    root.innerHTML = `<div class="cameras-stage ${state.timelineHidden ? "timeline-hidden" : ""}" id="cameras-stage">
      <section class="video-grid" id="video-grid"></section>
      <div id="camera-controls" role="group" aria-label="Live camera controls"></div>
      <span id="solo-current" role="status"></span>
      <nav id="solo-nav" aria-label="Browse selected cameras" hidden>
        <button class="solo-step" data-step="-1" aria-label="Previous camera" aria-keyshortcuts="ArrowLeft">${ICONS.chevRight}</button>
        <button class="solo-step" data-step="1" aria-label="Next camera" aria-keyshortcuts="ArrowRight">${ICONS.chevRight}</button>
      </nav>
      <div class="floating-timeline-bar" id="floating-timeline-bar" aria-label="Multi-Day Playback Timeline">
        <div class="tl-fullwidth-row"><div class="tl-track-with-arrows">
          <button class="tl-nav-arrow" id="btn-tl-win-prev" title="Previous" aria-label="Previous">‹</button>
          <div class="tl-scrub-area" id="tl-scrub-area"><div class="tl-track-rail" id="tl-track-rail">
            <div id="tl-seg-layer"></div><div class="tl-track-fill" id="tl-track-fill"></div><div class="tl-lane-divider" aria-hidden="true"></div>
            <div class="tl-future-mask hidden" id="tl-future-mask"></div>
            <canvas id="tl-markers" aria-hidden="true"></canvas><div id="tl-marker-highlight" class="hidden"></div>
            <div id="tl-ev-layer" role="group" aria-label="Timeline events. Use arrow keys to move and Enter to open."></div>
            <div class="tl-playhead" id="tl-playhead" title="Drag to scrub"></div>
            <div class="tl-drag-zoom-sel hidden" id="tl-drag-zoom-sel"></div><div class="tl-drag-zoom-badge hidden" id="tl-drag-zoom-badge"></div>
            <div class="tl-hover-tip hidden" id="tl-hover-tip"></div><div class="event-hover-card hidden" id="event-hover-card" role="tooltip"></div>
          </div><div class="tl-ruler-mini" id="tl-ruler-mini"></div></div>
          <button class="tl-nav-arrow" id="btn-tl-win-next" title="Next" aria-label="Next">›</button>
        </div></div>
        <div class="tl-controls-row">
          <div class="tl-ctrl-group tl-ctrl-left">
            <div class="date-nav-group" id="date-nav-group">
              <button class="date-step-btn" id="btn-prev-day" title="Previous Day" aria-label="Previous Day">◀</button>
              <button class="date-pill-btn" id="btn-date-pill" title="Choose Recording Date">${ICONS.calendar}<span id="date-pill-label">Today</span></button>
              <button class="date-step-btn" id="btn-next-day" title="Next Day" aria-label="Next Day">▶</button>
            </div>
            <button class="tl-icon-btn tl-ghost" id="btn-tl-back" title="Back 15s">−15s</button>
            <button class="tl-icon-btn tl-ghost tl-frame-btn" id="btn-tl-prev-frame" title="Previous Frame (−1f • ,)" aria-label="Previous Frame">${ICONS.prevFrame}</button>
            <button class="tl-icon-btn primary" id="btn-tl-play" title="Play / Pause (Space)">${ICONS.pause}</button>
            <button class="tl-icon-btn tl-ghost tl-frame-btn" id="btn-tl-next-frame" title="Next Frame (+1f • .)" aria-label="Next Frame">${ICONS.nextFrame}</button>
            <button class="tl-icon-btn tl-ghost" id="btn-tl-fwd" title="Forward 15s">+15s</button>
            <div class="tl-zoom-group" role="group" aria-label="Timeline Zoom Scale">${TL_ZOOMS.map(([m, l]) => `<button class="tl-zoom-btn" data-tl-zoom="${m}">${l}</button>`).join("")}</div>
            <button class="tl-icon-btn live-on" id="btn-tl-live" title="Live View"><span class="status-dot sm health-online"></span> LIVE</button>
            <span class="row-xs hidden" id="tl-playback-wrap"><span class="tl-playback-mode-tag">PLAYBACK</span><span class="tl-playback-stamp mono js-pill-mode"></span><span class="tl-seeking-pill hidden" id="tl-seeking-pill">Seeking…</span></span>
          </div>
          <div class="tl-ctrl-group tl-ctrl-right">
            <button class="tl-icon-btn tl-event-back-btn hidden" id="btn-event-focus-back" title="Return to camera grid (Esc)"></button>
            <div class="cam-picker-anchor" id="cam-picker-anchor"><button class="tl-icon-btn" id="btn-cam-picker" title="Choose layout &amp; cameras" aria-expanded="false">${ICONS.layers}<span id="btn-cam-picker-label">Cameras</span></button></div>
            <button class="tl-icon-btn tl-ghost mono" id="btn-tl-speed" title="Playback Speed">1×</button>
            <button class="tl-icon-btn" id="btn-tl-export" title="Save Video Clip">${ICONS.download} Save Clip</button>
            <button class="tl-icon-btn tl-ghost tl-frame-btn hidden" id="btn-audio-toggle" title="Mute / Unmute audio (M)"></button>
            <button class="tl-icon-btn tl-ghost hidden" id="btn-ai-toggle" title="Toggle subtle AI boxes (A)">${ICONS.eye} <span>AI</span></button>
            <button class="tl-icon-btn tl-ghost tl-frame-btn" id="btn-fullscreen" title="Fullscreen edge-to-edge video (F)" aria-label="Fullscreen">${ICONS.fullscreen}</button>
            <button class="tl-icon-btn tl-ghost" id="btn-tl-hide" title="Hide timeline bar (T)">Hide Bar</button>
          </div>
        </div>
      </div>
      <button class="show-timeline-pill" id="btn-show-timeline" title="Show timeline bar (T)"><span class="show-tl-chevron" aria-hidden="true">▲</span> Timeline</button>
    </div>`;

    Object.assign(camStage, {
      mounted: true, stageEl: $("cameras-stage"), gridEl: $("video-grid"), railEl: $("tl-track-rail"),
      fillEl: $("tl-track-fill"), headEl: $("tl-playhead"), futureMaskEl: $("tl-future-mask"),
      dragSelEl: $("tl-drag-zoom-sel"), dragBadgeEl: $("tl-drag-zoom-badge"), tipEl: $("tl-hover-tip"),
      hoverCardEl: $("event-hover-card"), rulerEl: $("tl-ruler-mini"),
    });
    updateCachedRailRect();
    if (typeof ResizeObserver !== "undefined" && camStage.railEl) {
      camStage.railRo = new ResizeObserver(() => { updateCachedRailRect(); const d = getSelectedDay(); positionPlayheadGpu(state.playheadSec, camStage.railEl?._tlWin || getAnchoredTimelineWindow(d), d); });
      camStage.railRo.observe(camStage.railEl);
    }

    $("solo-nav").addEventListener("click", e => {
      const btn = e.target.closest("[data-step]");
      if (btn) stepSolo(Number(btn.dataset.step));
    });
    camStage.gridEl.addEventListener("click", (e) => {
      const action = e.target.closest("[data-tile-act]")?.dataset.tileAct;
      if (action) e.stopPropagation();
      else if (state.suppressClick || e.target.closest(".tile-hover-actions, .zoom-hud")) return;
      const tile = e.target.closest(".cam-tile[data-cam]"); if (!tile) return;
      const cid = tile.dataset.cam;
      if (action === "export") return openExportFromPlayhead(getCam(cid));
      if (!isSolo()) {
        SauronPerf.markClick(action ? "tile-solo-btn" : "tile-drill-in");
        selectSolo(cid);
        reconcileCameraStage(); refreshTimelineAsync();
      } else if (!action && getZoom(cid).scale > 1.05) { SauronPerf.markClick("zoom-reset"); resetZoom(cid); toast("Zoom reset to 1×"); }
      else returnToWall();
    });

    const choices = $("tl-ev-layer");
    let pressedMarker = null;
    choices.addEventListener("focusin", e => showEventHoverCard(markerAt(e)));
    choices.addEventListener("focusout", hideEventHoverCard);
    choices.addEventListener("keydown", (e) => {
      if (e.key === " ") e.stopPropagation();
      const next = e.key === "ArrowRight" ? e.target.nextElementSibling : e.key === "ArrowLeft" ? e.target.previousElementSibling :
        e.key === "Home" ? choices.firstElementChild : e.key === "End" ? choices.lastElementChild : null;
      if (next) { e.preventDefault(); next.focus({ preventScroll: true }); }
    });
    camStage.railEl.addEventListener("click", (e) => {
      const cr = e.target.closest(".ehc-cluster-row[data-cluster-cam]");
      if (cr) { e.stopPropagation(); hideEventHoverCard(); return enterEventFocus([cr.dataset.clusterCam], Number(cr.dataset.clusterSec), cr.dataset.clusterCam); }
      const ev = markerAt(e);
      if (!ev || (e.target.id === "tl-markers" && (ev.cameraId !== pressedMarker?.cameraId || ev.startSec !== pressedMarker?.startSec))) return;
      e.stopPropagation(); hideEventHoverCard();
      const cc = Array.from(new Set(getClusterForEvent(ev).map((c) => c.cameraId).filter(Boolean)));
      enterEventFocus(cc.length ? cc : [ev.cameraId], ev.startSec, ev.title);
    });

    const scrub = $("tl-scrub-area");
    const clientXToSec = (cx) => {
      const win = camStage.railEl._tlWin || getAnchoredTimelineWindow(getSelectedDay()), { left, width } = camStage.railRect, w = width || 1;
      const ratio = clamp((cx - left) / w, 0, 1);
      return { sec: clamp(Math.round(win.startSec + ratio * win.spanSec), 0, 86399), localX: ratio * w, railW: w, win };
    };
    let hoverRaf = 0, hoverX = 0;
    scrub.addEventListener("pointermove", (e) => {
      if (state.scrubbing || e.target.closest(".event-hover-card")) return;
      const ev = markerAt(e);
      if (ev) return showEventHoverCard(ev);
      hideEventHoverCard(); hoverX = e.clientX;
      if (!hoverRaf) hoverRaf = requestAnimationFrame(() => {
        hoverRaf = 0; if (state.scrubbing || camStage.hoveredEvent || !camStage.tipEl) return;
        const d = getSelectedDay(), { sec, localX, railW } = clientXToSec(hoverX);
        camStage.tipEl.classList.remove("hidden");
        camStage.tipEl.textContent = d.isToday && sec >= currentSecOfDay() ? "Live" : formatPlaybackStamp(sec, d, false);
        camStage.tipEl.style.transform = `translate3d(${clamp(localX - 48, 6, railW - 110).toFixed(1)}px,0,0)`;
      });
    });
    scrub.addEventListener("pointerleave", (e) => { if (e.relatedTarget && camStage.hoverCardEl?.contains(e.relatedTarget)) return; if (!state.scrubbing) camStage.tipEl?.classList.add("hidden"); hideEventHoverCard(); });
    scrub.addEventListener("dblclick", (e) => { if (markerAt(e) || e.target.closest(".event-hover-card")) return; e.preventDefault(); state.timelineCustomSpanSec = null; state.timelineZoomMins = 1440; state.timelineWinStartSec = 0; state.timelineManualPan = false; refreshTimelineTrackDom(); });

    let wheelScheduled = false, wheelFactor = 1, wheelClientX = 0;
    scrub.addEventListener("wheel", (e) => {
      if (state.timelineHidden || state.scrubbing || state.pickerOpen || state.calendarOpen || state.addCamOpen || state.exportCtx || state.previewEventId) return;
      if (e.target.closest(".event-hover-card, .cam-picker-popover, .calendar-popover")) return;
      if (!e.deltaY || Math.abs(e.deltaX) > Math.abs(e.deltaY)) return;
      e.preventDefault();
      e.stopPropagation();
      const step = Math.abs(e.deltaY) >= 40 ? (e.deltaY < 0 ? 0.55 : 1 / 0.55) : Math.exp(clamp(e.deltaY, -120, 120) * 0.0055);
      wheelFactor *= step;
      wheelClientX = e.clientX;
      if (wheelScheduled) return;
      wheelScheduled = true;
      requestAnimationFrame(() => {
        wheelScheduled = false;
        const factor = wheelFactor; wheelFactor = 1;
        if (!camStage.mounted || state.scrubbing || state.timelineHidden) return;
        if (camStage.railRect.width <= 1) updateCachedRailRect();
        const d = getSelectedDay(), win = camStage.railEl?._tlWin || getAnchoredTimelineWindow(d);
        const { left, width } = camStage.railRect, rw = width || 1;
        const ratio = clamp((wheelClientX - left) / rw, 0, 1);
        const anchorSec = win.startSec + ratio * win.spanSec;
        let nextSpan = clamp(Math.round(win.spanSec * factor), 60, 86400);
        if (factor > 1 && nextSpan >= 79000) nextSpan = 86400;
        if (nextSpan === win.spanSec) return;
        const nextStart = nextSpan >= 86400 ? 0 : clamp(Math.round(anchorSec - ratio * nextSpan), 0, 86400 - nextSpan);
        SauronPerf.markClick("timeline-wheel-zoom");
        state.timelineCustomSpanSec = nextSpan >= 86400 ? null : nextSpan;
        if (nextSpan >= 86400) state.timelineZoomMins = 1440;
        state.timelineWinStartSec = nextStart;
        state.timelineManualPan = nextSpan < 86400
          ? (state.isLive ? !(d.isToday && nextStart + nextSpan >= currentSecOfDay()) : !(state.playheadSec >= nextStart && state.playheadSec < nextStart + nextSpan))
          : false;
        hideEventHoverCard();
        refreshTimelineTrackDom();
        if (camStage.tipEl) {
          const tipSec = clamp(Math.round(nextStart + ratio * nextSpan), 0, 86399);
          camStage.tipEl.classList.remove("hidden");
          camStage.tipEl.textContent = d.isToday && tipSec >= currentSecOfDay() ? "Live" : formatPlaybackStamp(tipSec, d, false);
          camStage.tipEl.style.transform = `translate3d(${clamp(ratio * rw - 48, 6, rw - 110).toFixed(1)}px,0,0)`;
        }
      });
    }, { passive: false });

    scrub.addEventListener("pointerdown", (e) => {
      if (cancelDrag || e.button !== 0 || e.target.closest(".event-hover-card")) return;
      pressedMarker = markerAt(e);
      if (pressedMarker) return;
      e.preventDefault(); updateCachedRailRect(); hideEventHoverCard();
      const seek = sec => getSelectedDay().isToday && sec >= currentSecOfDay() - 1 ? jumpToLive() : seekPlaybackToSec(sec, true);
      const cleanup = () => { state.scrubbing = false; camStage.tipEl?.classList.add("hidden"); };
      if (e.target.closest("#tl-playhead")) {
        state.scrubbing = true;
        const paint = ({ clientX }) => {
          const d = getSelectedDay(), { sec, localX, railW, win } = clientXToSec(clientX), now = currentSecOfDay();
          const preview = d.isToday ? Math.min(now, sec) : sec;
          positionPlayheadGpu(preview, win, d);
          const stamp = document.querySelector(".js-pill-mode"); if (stamp) stamp.textContent = formatPlaybackStamp(preview, d, false);
          camStage.tipEl.classList.remove("hidden");
          camStage.tipEl.textContent = d.isToday && sec >= now - 1 ? "Live" : formatPlaybackStamp(preview, d, false);
          camStage.tipEl.style.transform = `translate3d(${clamp(localX - 48, 6, railW - 110).toFixed(1)}px,0,0)`;
        };
        paint(e);
        bindWindowDrag(e, paint, up => seek(clientXToSec(up.clientX).sec), () => { cleanup(); syncPlayheadIndicatorsOnly(); });
        return;
      }
      const downX = e.clientX;
      const paintRange = ({ clientX: lastX }) => {
        if (!state.scrubbing && Math.abs(lastX - downX) < 10) return;
        state.scrubbing = true;
        const { left, width: rw } = camStage.railRect, x1 = clamp(Math.min(downX, lastX) - left, 0, rw), x2 = clamp(Math.max(downX, lastX) - left, 0, rw);
        const aS = clientXToSec(Math.min(downX, lastX)).sec, bS = clientXToSec(Math.max(downX, lastX)).sec;
        if (camStage.dragSelEl) { camStage.dragSelEl.classList.remove("hidden"); camStage.dragSelEl.style.transform = `translate3d(${x1.toFixed(1)}px,0,0) scaleX(${(Math.max(2, x2 - x1) / (rw || 1)).toFixed(5)})`; }
        if (camStage.dragBadgeEl) { camStage.dragBadgeEl.classList.remove("hidden"); camStage.dragBadgeEl.textContent = `${secToClock12(aS, true)} → ${secToClock12(bS, true)} (${formatDurationCompact(Math.max(1, bS - aS))})`; camStage.dragBadgeEl.style.transform = `translate3d(${clamp((x1 + x2) / 2 - 90, 4, rw - 220).toFixed(1)}px,0,0)`; }
        camStage.tipEl?.classList.add("hidden");
      };
      bindWindowDrag(e, paintRange, ({ clientX }) => {
        const a = clientXToSec(downX).sec, b = clientXToSec(clientX).sec;
        if (!state.scrubbing && Math.abs(clientX - downX) < 10) return seek(a);
        const span = Math.max(15, Math.abs(b - a));
        state.timelineCustomSpanSec = span;
        state.timelineWinStartSec = clamp(Math.round((a + b - span) / 2), 0, 86400 - span);
        state.timelineManualPan = true;
        refreshTimelineTrackDom();
      }, () => { cleanup(); camStage.dragSelEl?.classList.add("hidden"); camStage.dragBadgeEl?.classList.add("hidden"); });
    });

    $("floating-timeline-bar").addEventListener("click", (e) => {
      const zb = e.target.closest("[data-tl-zoom]");
      if (zb) {
        SauronPerf.markClick("timeline-zoom"); const nz = Number(zb.dataset.tlZoom), d = getSelectedDay(), anc = state.isLive && d.isToday ? currentSecOfDay() : state.playheadSec;
        state.timelineZoomMins = nz; state.timelineCustomSpanSec = null; state.timelineManualPan = false;
        if (state.isLive && d.isToday) state.playheadSec = anc;
        state.timelineWinStartSec = centerWinStartSec(anc); return refreshTimelineTrackDom();
      }
      const btn = e.target.closest("button"); if (!btn?.id) return;
      const days = state.recordedDays, di = Math.max(0, days.findIndex((d) => d.isoDate === state.selectedDateIso)), selDay = getSelectedDay(), live = state.isLive && selDay.isToday;
      const acts = {
        "btn-tl-win-prev": () => { e.stopPropagation(); panTimelineInterval(-1); },
        "btn-tl-win-next": () => { e.stopPropagation(); panTimelineInterval(1); },
        "btn-prev-day": () => { e.stopPropagation(); if (di < days.length - 1) selectRecordedDay(days[di + 1].isoDate); },
        "btn-next-day": () => { e.stopPropagation(); if (di > 0) selectRecordedDay(days[di - 1].isoDate); },
        "btn-date-pill": () => { e.stopPropagation(); state.pickerOpen = false; syncCamerasPopoverDom(); state.calendarOpen = !state.calendarOpen; state.calMonthCursor = { year: selDay.year, month: selDay.month }; syncCalendarPopoverDom(); },
        "btn-cam-picker": () => { e.stopPropagation(); state.calendarOpen = false; syncCalendarPopoverDom(); state.pickerOpen = !state.pickerOpen; syncCamerasPopoverDom(); if (state.pickerOpen) fetchLayoutPrefs(true).then(() => { if (state.pickerOpen) syncCamerasPopoverDom(); }); },
        "btn-tl-play": () => {
          SauronPerf.markClick("play-pause");
          if (live) return seekPlaybackToSec(Math.max(0, currentSecOfDay() - 30), false, { ensureVisible: true });
          state.playing = !state.playing; if (state.playing) state.frameStepMode = false;
          activePlaybackCtrls().forEach((c) => c.setPlaying(state.playing));
          btn.innerHTML = state.playing ? ICONS.pause : ICONS.play;
        },
        "btn-tl-prev-frame": () => stepFrame(-1), "btn-tl-next-frame": () => stepFrame(1),
        "btn-tl-back": () => { const n = state.playheadSec - 15; if (n < 0) rollPlaybackDay(-1, 86400 + n); else seekPlaybackToSec(n, state.playing, { ensureVisible: true }); },
        "btn-tl-fwd": () => { const n = state.playheadSec + 15; if (selDay.isToday && n >= currentSecOfDay() - 2) jumpToLive(); else if (!selDay.isToday && n >= 86400) rollPlaybackDay(1, n - 86400); else seekPlaybackToSec(Math.min(86399, n), state.playing, { ensureVisible: true }); },
        "btn-tl-live": () => jumpToLive(),
        "btn-tl-speed": () => { state.speedIdx = (state.speedIdx + 1) % SPEEDS.length; const sp = SPEEDS[state.speedIdx]; activePlaybackCtrls().forEach((c) => c.setSpeed(sp)); btn.textContent = `${sp}×`; },
        "btn-tl-export": () => { const cams = getVisibleCams(); openExportFromPlayhead((getCam(state.focusedCamId) && state.selectedCameras.includes(state.focusedCamId) ? getCam(state.focusedCamId) : cams[0])); },
        "btn-event-focus-back": () => exitEventFocus(), "btn-audio-toggle": () => toggleSingleAudio(),
        "btn-ai-toggle": () => { state.showAiBoxes = !state.showAiBoxes; syncAiOverlayDom(); },
        "btn-fullscreen": () => { SauronPerf.markClick("fullscreen"); state.fullscreen = !state.fullscreen; syncFullscreenDom(); },
        "btn-tl-hide": () => { SauronPerf.markClick("hide-bar"); state.timelineHidden = true; syncTimelineHiddenDom(); },
      };
      if (acts[btn.id]) acts[btn.id]();
    });
    $("btn-show-timeline")?.addEventListener("click", () => { SauronPerf.markClick("show-bar"); state.timelineHidden = false; syncTimelineHiddenDom(); });
    reconcileCameraStage();
  }

  function openExportFromPlayhead(cam) {
    if (!cam) return;
    const d = getSelectedDay(), endSec = clamp(state.isLive && d.isToday ? currentSecOfDay() : state.playheadSec, 30, 86399), startSec = Math.max(0, endSec - 30);
    openExportModal({
      cameraId: cam.id, cameraName: cleanCamDisplayName(cam.name), dateIso: d.isoDate, datePretty: d.prettyDate, startSec, endSec, durationSec: endSec - startSec,
      thumbnail: `/api/stream/snapshot?src=${encodeURIComponent(cam.subUrl ? `${cam.id}_sub` : cam.id)}&w=384`, sizeMb: Number((((cam.bitrateMbps || 4.5) * (endSec - startSec)) / 8).toFixed(1)),
    });
  }

  // --- View 2: Unified Search (Surgical Updates + Lazy Thumbs) ---
  function filteredEvents() {
    const q = state.searchQuery.trim().toLowerCase(), toks = q ? q.split(/\s+/) : null;
    return state.events.filter((ev) => (state.searchCategory === "all" || ev.category === state.searchCategory)
      && (state.searchPersonId === "all" || ev.personId === state.searchPersonId)
      && (state.searchCameraId === "all" || ev.cameraId === state.searchCameraId)
      && (!toks || toks.every((t) => ev.searchText.includes(t))));
  }
  function patchSearchResultsDom() {
    const region = $("search-results-region"); if (!region) return;
    const list = filteredEvents(), hasF = Boolean(state.searchQuery || state.searchCategory !== "all" || state.searchPersonId !== "all" || state.searchCameraId !== "all");
    $("btn-search-clear")?.classList.toggle("hidden", !state.searchQuery);
    $("btn-search-reset")?.classList.toggle("hidden", !hasF);
    region.innerHTML = `<div class="t-sm" style="color:var(--v-muted);margin-bottom:16px">${list.length} ${list.length === 1 ? "event" : "events"} stored locally</div>
      ${list.length ? `<section class="clips-grid">${list.map((ev) => `<article class="clip-card" data-ev-open="${esc(ev.id)}"><div class="clip-thumb"><img src="${esc(ev.thumbnail)}" data-hide-on-error alt="${esc(ev.title)}" loading="lazy" decoding="async" /><span class="clip-cat-dot" style="--cat-color:${catHex(ev.category)}"><span class="chip-dot" style="background:${catHex(ev.category)}"></span>${esc(ev.category)}</span><span class="clip-dur">${ev.durationSec}s</span></div><div class="clip-info"><div class="clip-title">${esc(ev.title)}</div><div class="clip-meta"><span>${esc(ev.cameraName)}</span><span class="mono">${esc(ev.relativeTime)}</span></div></div></article>`).join("")}</section>`
      : `<div class="empty-state-card"><strong style="font-size:14.5px;color:var(--v-text)">No motion or AI events yet</strong><span class="t-sub" style="max-width:420px">${hasF ? "No recorded events match your active filters. Try clearing your search." : "As cameras trigger ONVIF motion or local AI detections, every indexed event and thumbnail appears here automatically."}</span></div>`}`;
  }
  function renderSearchView(root) {
    const cats = [["all", "All", null], ["person", "People", "#38bdf8"], ["vehicle", "Vehicles", "#f59e0b"], ["package", "Packages", "#34d399"], ["pet", "Pets", "#fb7185"], ["motion", "Motion", "#2dd4bf"]];
    root.innerHTML = `<div class="search-page" id="search-page">
      <div class="search-header-center"><h1 class="search-title">Search Events &amp; Faces</h1>
        <div class="calm-search-bar">${ICONS.search}<input type="text" id="search-input" value="${esc(state.searchQuery)}" placeholder="Search locally… e.g. 'person at front porch', 'vehicle', 'package'" autocomplete="off" /><button class="tile-act-btn quiet ${state.searchQuery ? "" : "hidden"}" id="btn-search-clear">${ICONS.close}</button></div>
        ${state.people.length ? `<div class="face-strip" id="search-face-strip" aria-label="Filter by person">${state.people.map((p) => `<button class="face-pill ${state.searchPersonId === p.id ? "active" : ""}" data-sperson="${esc(p.id)}"><span class="face-ring">${p.avatar ? `<img src="${esc(p.avatar)}" alt="${esc(p.name)}" loading="lazy" decoding="async" />` : `<strong style="font-size:16px;color:var(--v-primary)">${esc((p.name || "?").slice(0, 1).toUpperCase())}</strong>`}</span><span>${esc(p.shortName)}</span></button>`).join("")}</div>` : ""}
      </div>
      <div class="search-filters-bar">
        <div class="chip-row" id="search-cat-chips" aria-label="Filter by type">${cats.map(([id, l, c]) => `<button class="chip ${state.searchCategory === id ? "active" : ""}" data-scat="${id}">${c ? `<span class="chip-dot" style="background:${c}"></span>` : ""}${l}</button>`).join("")}</div>
        <div class="row"><select id="search-cam-sel" class="btn btn-sm" aria-label="Filter by camera"><option value="all">All Cameras</option>${sortedCamerasCache.map((c) => `<option value="${esc(c.id)}" ${state.searchCameraId === c.id ? "selected" : ""}>${esc(cleanCamDisplayName(c.name))}</option>`).join("")}</select><button class="btn btn-sm hidden" id="btn-search-reset">Reset</button></div>
      </div>
      <div id="search-results-region"></div></div>`;
    patchSearchResultsDom();
    const inp = $("search-input");
    inp?.addEventListener("input", (e) => { state.searchQuery = e.target.value; patchSearchResultsDom(); });
    $("search-cam-sel")?.addEventListener("change", (e) => { state.searchCameraId = e.target.value; patchSearchResultsDom(); });
    $("search-page")?.addEventListener("click", (e) => {
      if (e.target.closest("#btn-search-clear")) { state.searchQuery = ""; if (inp) { inp.value = ""; inp.focus(); } return patchSearchResultsDom(); }
      if (e.target.closest("#btn-search-reset")) { state.searchQuery = ""; state.searchCategory = state.searchPersonId = state.searchCameraId = "all"; return renderSearchView(root); }
      const cb = e.target.closest("[data-scat]"); if (cb) { state.searchCategory = cb.dataset.scat; document.querySelectorAll("#search-cat-chips [data-scat]").forEach((b) => b.classList.toggle("active", b.dataset.scat === state.searchCategory)); return patchSearchResultsDom(); }
      const pb = e.target.closest("[data-sperson]"); if (pb) { state.searchPersonId = state.searchPersonId === pb.dataset.sperson ? "all" : pb.dataset.sperson; document.querySelectorAll("#search-face-strip [data-sperson]").forEach((b) => b.classList.toggle("active", b.dataset.sperson === state.searchPersonId)); return patchSearchResultsDom(); }
      const card = e.target.closest("[data-ev-open]"); if (card) openClipModal(card.dataset.evOpen);
    });
  }

  function openClipModal(evId) { state.previewEventId = evId; $("clip-modal-backdrop").classList.remove("hidden"); renderClipModal(); }
  function closeClipModal() {
    state.previewEventId = null;
    state.clipModalCtrl?.destroy(); state.clipModalCtrl = null;
    $("clip-modal-backdrop").classList.add("hidden"); $("clip-modal").textContent = "";
  }
  function renderClipModal() {
    const modal = $("clip-modal"), ev = getEvent(state.previewEventId); if (!modal || !ev) return;
    if (state.clipModalCtrl) { tryDo(() => state.clipModalCtrl.destroy()); state.clipModalCtrl = null; }
    modal.innerHTML = `<div class="modal-head"><div><div style="font-size:15.5px;font-weight:700">${esc(ev.title)}</div><div class="t-sm">${esc(ev.cameraName)} • ${esc(ev.dateIso)} • ${esc(ev.timeStr)} - ${esc(ev.endTimeStr)} (${ev.durationSec}s)</div></div><button class="tile-act-btn quiet" id="btn-clip-close">${ICONS.close}</button></div>
      <div class="modal-body"><div class="clip-preview-stage"><video id="clip-modal-video" poster="${esc(ev.thumbnail)}" controls autoplay muted playsinline></video></div>${ev.summary ? `<div class="t-sm">${esc(ev.summary)}</div>` : ""}</div>
      <div class="modal-foot"><button class="btn btn-sm" id="btn-clip-timeline">Open on Timeline</button><button class="btn btn-sm btn-primary" id="btn-clip-export">${ICONS.download} Save Clip</button></div>`;
    const vid = $("clip-modal-video");
    if (vid && window.SauronStreamPlayer) state.clipModalCtrl = window.SauronStreamPlayer.attachPlayback(vid, { group: "modal", camId: ev.cameraId, dateIso: ev.dateIso, startSec: Math.max(0, ev.startSec - 3), tier: "main", playing: true, muted: true });
    $("btn-clip-close")?.addEventListener("click", closeClipModal);
    $("btn-clip-timeline")?.addEventListener("click", () => {
      closeClipModal();
      if (!camMap.has(ev.cameraId)) return toast("This camera is no longer available", "warn");
      state.eventFocus = null; state.frameStepMode = false; state.frameIndex = 0; selectSolo(ev.cameraId);
      state.selectedDateIso = ev.dateIso; ensureRecordedDay(ev.dateIso); state.isLive = false; state.timelineManualPan = false;
      state.playheadSec = ev.startSec; state.timelineWinStartSec = centerWinStartSec(ev.startSec); state.playing = true;
      setView("cameras", { openClip: true });
    });
    $("btn-clip-export")?.addEventListener("click", () => {
      closeClipModal();
      openExportModal({ cameraId: ev.cameraId, cameraName: ev.cameraName, dateIso: ev.dateIso, datePretty: makeDayMeta(ev.dateIso).prettyDate, startSec: ev.startSec, endSec: ev.startSec + ev.durationSec, durationSec: ev.durationSec, thumbnail: ev.thumbnail, sizeMb: ev.sizeMb });
    });
  }

  // --- Navigation & View Router ---
  function setView(v, opts) {
    SauronPerf.markClick(`view-${v}`);
    if (v === "cameras" && isSolo() && !opts?.openClip) selectWall(state.preferredGrid);
    if (state.view === "cameras" && v !== "cameras") unmountCamerasStage();
    state.view = v;
    if (v !== "cameras") { state.fullscreen = state.pickerOpen = state.calendarOpen = false; $("app-shell").classList.remove("is-fullscreen"); }
    document.querySelectorAll(".rail-btn[data-view]").forEach((b) => b.classList.toggle("active", b.dataset.view === v));
    const root = $("view-root"); root.classList.toggle("scrollable", v === "search"); render(); root.scrollTop = 0;
    if (v === "cameras") refreshTimelineAsync();
    else if (v === "search") Promise.allSettled([fetchEvents(), fetchPeople()]).then(() => { if (state.view === "search") renderSearchView(root); });
    else if (v === "settings") {
      const t = []; if (!state.hardwareLoaded) t.push(fetchHardware(false)); if (!state.storageLoaded) t.push(fetchStorage()); if (!state.peopleLoaded) t.push(fetchPeople());
      if (t.length) Promise.allSettled(t).then(() => { if (state.view === "settings") renderSettingsTabContent(); });
    }
  }
  function render() {
    const root = $("view-root"); if (!root) return;
    $("app-shell").classList.toggle("is-fullscreen", state.view === "cameras" && state.fullscreen);
    if (!state.booted) { root.innerHTML = `<div class="welcome-empty-stage"><div class="col-md" style="align-items:center;color:var(--v-text-2)"><span class="cam-state-spinner" style="width:24px;height:24px"></span><span style="font-size:13px">Connecting to Sauron NVR…</span></div></div>`; return; }
    if (state.view === "cameras") mountCamerasStage(root);
    else if (state.view === "search") renderSearchView(root);
    else if (state.view === "settings") renderSettingsView(root);
  }

  // --- View 3: Settings Hub (Cameras, People, Compute, Streaming, TV & Appearance, About) ---
  function renderSettingsCamTreeItemsHtml() {
    const activeId = (getCam(state.settingsCamId) || sortedCamerasCache[0] || {}).id || "";
    return sortedCamerasCache.map((c) => {
      const cr = ensureCamRecording(c), tierCls = cr.mode === "off" ? "off" : cr.streamTier || "main", nm = cleanCamDisplayName(c.name);
      return `<button class="settings-cam-item ${c.id === activeId ? "active" : ""}" data-scam="${esc(c.id)}" title="${esc(nm)}${c.ip ? ` • ${esc(c.ip)}` : ""} • ${esc(formatStreamTier(cr, false))}"><span class="status-dot sm ${getCamHealthClass(c)}"></span><span class="settings-cam-name">${esc(nm)}</span><span class="cam-tier-chip settings-cam-tier ${esc(tierCls)}">${esc(formatStreamTier(cr, true))}</span></button>`;
    }).join("");
  }
  function syncSettingsCamTreeDom() {
    const nav = $("settings-nav"); if (!nav) return;
    const cBtn = nav.querySelector('[data-stab="cameras"]'), exp = state.settingsTab === "cameras" && state.settingsCamsExpanded && state.cameras.length > 0;
    if (cBtn) { cBtn.setAttribute("aria-expanded", String(exp)); cBtn.querySelector(".settings-tab-chev")?.classList.toggle("open", exp); }
    let tree = $("settings-cam-tree");
    if (!exp) return tree?.remove();
    const sc = tree ? tree.scrollTop : 0;
    if (!tree && cBtn) {
      tree = document.createElement("div"); tree.id = "settings-cam-tree"; tree.className = "settings-cam-tree";
      tree.setAttribute("role", "list"); tree.setAttribute("aria-label", "Cameras"); cBtn.insertAdjacentElement("afterend", tree);
    }
    if (tree) { tree.innerHTML = renderSettingsCamTreeItemsHtml(); tree.scrollTop = sc; }
  }
  function renderSettingsTabContent(preserveScroll) {
    const pane = $("settings-content"); if (!pane) return;
    const sc = preserveScroll ? pane.scrollTop : 0;
    pane.onclick = pane.onchange = pane.oninput = pane.onkeydown = null;
    const map = { cameras: () => renderSettingsCameras(pane, false), people: () => renderSettingsPeople(pane), compute: () => renderSettingsCompute(pane), streaming: () => renderSettingsStreaming(pane), tvs: () => renderSettingsTvs(pane), remote: () => renderRemoteControls(pane), about: () => renderSettingsAbout(pane) };
    (map[state.settingsTab] || map.cameras)();
    if (preserveScroll) pane.scrollTop = sc;
  }
  function renderSettingsView(root) {
    const tabs = [["cameras", "Cameras", ICONS.camera], ["people", "People & Faces", ICONS.users], ["compute", "AI Compute", ICONS.cpu], ["streaming", "Streaming & Storage", ICONS.harddrive], ["tvs", "LG TV & Appearance", ICONS.tv], ["remote", "Remote Controls", ICONS.lock], ["about", "About", ICONS.info]];
    const isExp = state.settingsTab === "cameras" && state.settingsCamsExpanded && state.cameras.length > 0;
    const verLbl = `Sauron NVR ${APP_VERSION}${state.serverVersion && state.serverVersion !== APP_VERSION ? ` • Server ${state.serverVersion}` : ""}`;
    root.innerHTML = `<div class="settings-shell"><aside class="settings-nav" id="settings-nav"><div class="settings-nav-title">Settings</div>
      ${tabs.map(([id, lbl, ic]) => {
        const isC = id === "cameras";
        return `<button class="settings-tab ${state.settingsTab === id ? "active" : ""} ${isC ? "has-sublist" : ""}" data-stab="${id}"${isC ? ` aria-expanded="${isExp}"` : ""}>${ic}<span class="settings-tab-label">${lbl}</span>${isC && state.cameras.length ? `<span class="settings-tab-count mono">${state.cameras.length}</span><span class="settings-tab-chev ${isExp ? "open" : ""}" aria-hidden="true">${ICONS.chevRight}</span>` : ""}</button>${isC && isExp ? `<div class="settings-cam-tree" id="settings-cam-tree" role="list" aria-label="Cameras">${renderSettingsCamTreeItemsHtml()}</div>` : ""}`;
      }).join("")}
      <div class="settings-version-foot mono" id="settings-version-foot" title="${esc(verLbl)}">${esc(verLbl)}</div>
    </aside><section class="settings-content" id="settings-content"></section></div>`;

    $("settings-nav").addEventListener("click", (e) => {
      const sc = e.target.closest("[data-scam]");
      if (sc) { state.settingsCamId = sc.dataset.scam; state.camSnapTs = Date.now(); return renderSettingsCameras($("settings-content"), false); }
      const tb = e.target.closest("[data-stab]"); if (!tb) return;
      const t = tb.dataset.stab;
      if (t === "cameras" && state.settingsTab === "cameras") { if (state.cameras.length) { state.settingsCamsExpanded = !state.settingsCamsExpanded; syncSettingsCamTreeDom(); } return; }
      SauronPerf.markClick(`settings-${t}`); state.settingsTab = t; if (t === "cameras") state.settingsCamsExpanded = true;
      document.querySelectorAll("#settings-nav [data-stab]").forEach((b) => b.classList.toggle("active", b.dataset.stab === t));
      syncSettingsCamTreeDom(); renderSettingsTabContent(false);
    });
    renderSettingsTabContent(false);
  }

  async function renderRemoteControls(pane) {
    const path = "/api/v1/system/control-proxy";
    pane.innerHTML = `<div><h2 class="t-title">Remote Controls</h2>
      <div class="t-sub">Choose which camera controls are available through your signed-in HTTPS site.</div></div>
      <form class="card col" id="proxy-panel">Loading settings…</form>`;
    const form = $("proxy-panel");
    let config;
    try { config = await api.get(path, { silentNetError: true, timeoutMs: 6000 }); } catch {}
    if (!form.isConnected) return;
    if (!config?.proxy) {
      form.textContent = "Remote control settings are unavailable here. Open the recorder’s direct LAN address to check the trusted proxy and site.";
      return;
    }
    const { editable, proxy } = config;
    const disabled = editable ? "" : "disabled";
    const toggle = (key, label) => `<div class="row-b"><label for="proxy-${key}">${label}</label>
      <button type="button" id="proxy-${key}" role="switch" class="toggle ${proxy[key] ? "on" : ""}" aria-checked="${proxy[key]}" ${disabled}></button></div>`;
    form.innerHTML = `<strong>Trusted reverse proxy</strong>
      <div class="t-sub">${editable ? "Only use a proxy that requires sign-in and replaces forwarded headers. Everyone who can sign in can use the controls you enable." : "To change these settings, open the recorder’s direct LAN address."}</div>
      ${hField("proxy-address", "Proxy LAN IP", `<input class="dir-input" id="proxy-address" placeholder="192.168.1.10" value="${esc(proxy.address)}" ${disabled} />`)}
      ${hField("proxy-origin", "HTTPS site", `<input class="dir-input" id="proxy-origin" type="url" placeholder="https://cameras.example.com" value="${esc(proxy.origin)}" ${disabled} />`)}
      ${toggle("talk", "Talk")}${toggle("warnings", "Light and Siren")}
      ${editable ? '<div class="row"><button class="btn btn-primary" id="proxy-save">Save changes</button></div>' :
        proxy.talk ? '<div class="row row-w"><button type="button" class="btn" id="proxy-test">Test Talk connection</button><span class="t-sm">Uses no microphone or camera.</span></div>' : ""}
      <div class="t-sub" role="status" id="proxy-status"></div>`;
    const status = $("proxy-status"), test = $("proxy-test");
    if (test) test.onclick = async () => {
      test.disabled = true;
      status.textContent = "Testing secure connection…";
      try { status.textContent = await window.SauronCameraControls.checkConnection(); }
      catch { status.textContent = "Talk connection failed. Check your sign-in and WebSocket forwarding on the proxy."; }
      finally { test.disabled = false; }
    };
    if (!editable) return;
    const save = $("proxy-save");
    for (const btn of form.querySelectorAll('[role="switch"]')) {
      btn.onclick = () => btn.setAttribute("aria-checked", String(btn.classList.toggle("on")));
    }
    form.onsubmit = async e => {
      e.preventDefault();
      if (save.disabled) return;
      const next = {
        address: $("proxy-address").value.trim(), origin: $("proxy-origin").value.trim().toLowerCase().replace(/\/$/, ""),
        talk: $("proxy-talk").classList.contains("on"), warnings: $("proxy-warnings").classList.contains("on"),
      };
      save.disabled = true;
      try {
        const result = await api.put(path, next);
        if (!form.isConnected) return;
        $("proxy-origin").value = result.proxy.origin;
        status.textContent = result.proxy.talk ? "Saved. Open Remote Controls on the HTTPS site to test Talk." : "Remote controls saved.";
      } catch (err) { status.textContent = err.message || "Unable to save remote controls."; }
      finally { save.disabled = false; }
    };
  }

  function renderSettingsAbout(pane) {
    const srvVer = state.serverVersion || APP_VERSION;
    const oss = [
      ["Go", "Backend control plane, HTTP API, ONVIF/CGI discovery & fMP4 recorder", "BSD-3-Clause"],
      ["go2rtc (AlexxIT)", "Zero-transcode RTSP / WebRTC / MSE camera streaming proxy", "MIT"],
      ["FFmpeg", "Lossless -c copy fMP4 segmenting, clip export & stream probing", "LGPL / GPL"],
      ["SQLite & modernc.org/sqlite", "Pure-Go embedded WAL database for timeline & event indexing", "Public Domain / BSD-3-Clause"],
      ["ONVIF", "Open Network Video Interface Forum device discovery, OSD & encoder control", "Open Standard"],
      ["LG webOS TV SDK", "Companion TV application runtime for LG OLED / UHD TVs", "Apache-2.0"],
    ];
    pane.innerHTML = `<div class="row-b row-w"><div><h2 class="t-title">About Sauron NVR</h2><div class="t-sub">100% local, zero-cloud home NVR built for speed, clarity, and privacy.</div></div><button class="btn btn-sm" id="btn-open-perf-drawer">Live Perf Diagnostics (Shift+D)</button></div>
      <div class="card about-hero" id="about-hero-card"><img class="about-logo" src="./assets/sauron-eye-logo.png" alt="Sauron NVR" decoding="async" /><div class="col-sm f1" style="min-width:220px"><div class="row row-w"><strong style="font-size:17px;letter-spacing:-0.02em">Sauron NVR</strong><span class="badge-pill primary mono" id="about-web-ver">Web UI ${esc(APP_VERSION)}</span><span class="badge-pill live mono" id="about-srv-ver">Server ${esc(srvVer)}</span><span class="badge-pill mono">LG TV Companion ${esc(APP_VERSION)}</span></div><div class="t-sub">Zero-transcode dual-stream 4K + 480p recording, fused two-lane motion timeline, native camera ONVIF/CGI events, and dedicated LG webOS TV app.</div></div></div>
      <div class="card col" id="about-author-card"><strong style="font-size:14px">Author &amp; Repository</strong><div class="row-item compact"><span class="t-sub">Maintainer</span><strong style="font-size:13px">UbhiTS</strong></div><div class="row-item compact"><span class="t-sub">GitHub Repository</span><a class="about-link mono" href="https://github.com/UbhiTS/sauron-nvr" target="_blank" rel="noopener noreferrer" style="font-size:12px">https://github.com/UbhiTS/sauron-nvr ↗</a></div><div class="row-item compact"><span class="t-sub">Release Versioning</span><span class="mono" style="font-size:12px">${esc(APP_VERSION)} • Incremented on every release</span></div></div>
      <div class="card col" id="about-oss-card"><div class="row-b row-w"><strong style="font-size:14px">Open Source Attributions</strong><span class="badge-pill">100% Local • Zero Cloud Telemetry</span></div><div class="table-scroll-wrap"><table class="table-clean"><thead><tr><th>Component</th><th>Role in Sauron NVR</th><th>License</th></tr></thead><tbody>${oss.map(([n, r, l]) => `<tr><td><strong>${esc(n)}</strong></td><td class="t-sm">${esc(r)}</td><td class="mono t-xs" style="white-space:nowrap">${esc(l)}</td></tr>`).join("")}</tbody></table></div></div>`;
    $("btn-open-perf-drawer")?.addEventListener("click", () => togglePerfDrawer());
  }

  // --- Settings Sub-Tab 1: Cameras & Recording Profiles ---
  const formatBitrateLabel = (mbps, ec) => ec?.maxBitrateKbps > 0 && Math.abs(mbps * 1000 - ec.maxBitrateKbps) <= 95
    ? `${mbps.toFixed(1)} Mbps (${ec.maxBitrateKbps} kbps Max)` : `${mbps.toFixed(1)} Mbps`;

  function renderSettingsCameras(pane, keepSnapshot) {
    if (!pane) return;
    if (!state.cameras.length) {
      pane.innerHTML = `<div class="row-b row-w"><div><h2 class="t-title">Cameras</h2><div class="t-sub">No cameras configured yet. Discover cameras on your LAN or add one by IP / RTSP URL.</div></div><button class="btn btn-sm btn-primary" data-cact="add-cam">${ICONS.plus} Add Camera</button></div>
        <div class="empty-state-card"><strong style="font-size:14.5px;color:var(--v-text)">Add your first camera</strong><span class="t-sub">Sauron auto-probes ONVIF capabilities, recording streams, and zero-transcode profiles automatically.</span><div class="row mt-xs"><button class="btn btn-sm btn-primary" data-cact="scan">${ICONS.refresh} Scan LAN</button><button class="btn btn-sm" data-cact="ip">${ICONS.search} By IP Address</button></div></div>`;
      pane.onclick = (e) => { const b = e.target.closest("[data-cact]"); if (!b) return; state.addCamTab = b.dataset.cact === "scan" ? "discover" : b.dataset.cact === "ip" ? "ip" : state.addCamTab; openAddCameraModal(b.dataset.cact === "scan"); };
      return;
    }

    const prevScroll = pane.scrollTop, cam = getCam(state.settingsCamId) || state.cameras[0];
    state.settingsCamId = cam.id;
    const caps = getCamCapabilities(cam), hasAi = hostSupportsLocalAi(), rec = ensureCamRecording(cam), est = estimateCamStorage(rec);
    const motionOpts = getValidMotionSourceOptions(cam), activeMo = motionOpts.find((o) => o.id === rec.motionSource) || motionOpts[0];
    const validRecModes = getValidRecordingModes(cam);
    const ec = cam.encoderCaps?.probed ? cam.encoderCaps : null, curRes = String(rec.resolution || "3840x2160").replace("×", "x");
    const resList = ec?.resolutions?.length ? ec.resolutions.slice() : ["3840x2160", "2560x1440", "1920x1080"];
    if (!resList.includes(curRes)) resList.unshift(curRes);
    const resN = { "3840x2160": "4K UHD (3840×2160)", "1520x2688": "4MP Portrait (1520×2688)", "2688x1520": "4MP (2688×1520)", "2560x1440": "2K QHD (2560×1440)", "1440x2560": "2K Portrait (1440×2560)", "1920x1080": "1080p Full HD (1920×1080)", "1080x1920": "1080p Portrait (1080×1920)", "1280x720": "720p HD (1280×720)" };
    const maxFps = ec?.maxFps > 0 ? ec.maxFps : 30, fpsList = Array.from(new Set([maxFps, Number(rec.fps), 30, 25, 20, 15, 10].filter((f) => f > 0 && (f <= maxFps || f === Number(rec.fps))))).sort((a, b) => b - a);
    const minM = ec?.minBitrateKbps > 0 ? Math.max(0.5, Math.round((ec.minBitrateKbps / 1000) * 10) / 10) : 1.0;
    const maxM = ec?.maxBitrateKbps > 0 ? Math.max(minM, Math.round((ec.maxBitrateKbps / 1000) * 10) / 10) : 12.0;
    const curM = clamp(Number(rec.bitrateMbps) || maxM, minM, maxM), curQ = num(rec.quality, 6, 1, 6), curBrc = String(rec.bitrateControl || "VBR").toUpperCase() === "CBR" ? "CBR" : "VBR";
    const capsSum = ec ? `${ec.isPortrait ? `Portrait (Rotate ${ec.rotate90 === 1 ? "90°" : "270°"}) • ` : ""}${ec.maxFps} FPS max • ${(ec.minBitrateKbps / 1000).toFixed(1)}-${(ec.maxBitrateKbps / 1000).toFixed(1)} Mbps • Quality 1-${ec.maxQuality || 6}` : "Probing camera hardware caps...";
    const hdrLbl = ec?.source === "dahua-cgi" ? "Camera Encoder Profile (CGI • Zero-Transcode)" : caps.onvifEncoderControl ? "Camera Encoder Profile (ONVIF • Zero-Transcode)" : "Stream Recording Profile (RTSP • Zero-Transcode)";
    const selF = (id, lbl, f, opts, isN) => hField(id, lbl, `<select id="${id}" class="btn btn-sm sel-full" data-rec-field="${f}"${isN ? ' data-num="1"' : ""}>${opts}</select>`);

    const inspHtml = `<div class="col-sm"><div class="row-b"><span class="t-lbl">Recording Mode</span><span class="badge-pill ${rec.onvifSynced ? "live" : "primary"}" id="rec-sync-badge">${caps.onvifEncoderControl ? (rec.onvifSynced ? "ONVIF Synced • -c copy" : "Unsaved Changes") : "RTSP Stream • -c copy"}</span></div>
        <div class="rec-seg-strip" role="group" aria-label="Recording Mode">${validRecModes.map(([id, l]) => `<button class="rec-seg-btn ${rec.mode === id ? "active" : ""}" data-rec-mode="${id}">${l}</button>`).join("")}</div>
        <div class="t-xs">${rec.mode === "smart-dual" ? "Smart Dual-Tier: 24/7 continuous recording paired with motion/AI event markers." : rec.mode === "continuous" ? "Continuous 24/7 zero-transcode stream-copy recording (-c copy)." : rec.mode === "events" ? "Records clips on motion / AI events (with pre/post buffers)." : "Recording paused (live viewing remains active)."}</div></div>
      <div class="col-sm" id="rec-stream-tier-section"><div class="row-b"><span class="t-lbl">Recording Stream</span><span class="badge-pill ${rec.mode !== "off" && rec.streamTier !== "sub" ? "live" : ""}" id="rec-tier-badge">${esc(formatStreamTier(rec, false))}</span></div>
        <div class="rec-seg-strip" role="group" aria-label="Recording Stream Quality"><button class="rec-seg-btn ${rec.streamTier === "dual" ? "active" : ""}" data-rec-tier="dual" id="btn-rec-tier-dual" ${cam.subUrl ? "" : "disabled"}>Dual (4K + Sub)</button><button class="rec-seg-btn ${rec.streamTier === "main" ? "active" : ""}" data-rec-tier="main" id="btn-rec-tier-main">Main Only (4K)</button><button class="rec-seg-btn ${rec.streamTier === "sub" ? "active" : ""}" data-rec-tier="sub" id="btn-rec-tier-sub" ${cam.subUrl ? "" : "disabled"}>Sub Only (480p)</button></div>
        <div class="t-xs">${rec.streamTier === "dual" ? "Recommended: 4K Main (Single view) + 480p Sub (grid playback). Zero CPU (-c copy); hot-switches on Save." : rec.streamTier === "sub" ? "Space Saver: lightweight 480p sub-stream only (-c copy) for ~10× longer disk retention." : "Records full-resolution 4K Main stream only (-c copy)."}</div></div>
      <div class="col-xs" id="rec-motion-section"><div class="row-b"><label for="rec-motion-source" class="t-lbl">Motion Detection Source</label><span class="badge-pill ${caps.onvifMotion ? "live" : ""}">${hasAi ? (caps.onvifMotion ? "ONVIF + Local AI" : "RTSP + Local AI") : caps.onvifMotion ? "Camera Native Only" : "No ONVIF Motion"}</span></div>
        <select id="rec-motion-source" class="btn btn-sm sel-full" data-rec-field="motionSource">${motionOpts.map((o) => `<option value="${esc(o.id)}" ${rec.motionSource === o.id ? "selected" : ""}>${esc(o.label)}</option>`).join("")}</select><div class="t-xs" id="rec-motion-hint">${esc(activeMo?.hint || "")}</div></div>
      <div class="rec-est-box" id="rec-estimator"><div><div class="t-xxs">Est. Storage (${esc(cleanCamDisplayName(cam.name))})</div><div class="mono" style="font-size:14px;font-weight:700" id="rec-est-day">${est.gbDay.toFixed(1)} GB/day</div></div><div style="text-align:right"><div class="mono t-primary" style="font-size:11.5px;font-weight:650" id="rec-est-30d">${est.gb30 >= 1000 ? `${est.tb30} TB` : `${est.gb30} GB`} / 30d</div>${est.savingsPct > 0 && rec.mode !== "off" ? `<span class="badge-pill live" style="margin-top:2px">−${est.savingsPct}% vs 24/7</span>` : `<span class="t-xxs">${rec.mode === "off" ? "Recording Off" : "Full 24/7"}</span>`}</div></div>
      <div class="col-sm"><div class="row-b"><div class="t-lbl">${hdrLbl}</div><button class="btn btn-xs" id="btn-rec-max-quality" title="Set highest supported hardware quality">Max Quality</button></div><div class="mono t-xxs" style="margin-top:-2px">${esc(capsSum)}</div>
        <div class="form-grid-2">
          ${selF("rec-res", "Resolution", "resolution", renderSelectOpts(resList, curRes, (r) => resN[r] || r.replace("x", "×")))}
          ${selF("rec-codec", "Codec", "codec", renderSelectOpts(["H.265", "H.264"], rec.codec, (c) => c === "H.265" ? "H.265 (HEVC)" : "H.264 (AVC)"))}
          ${selF("rec-fps", "Frame Rate", "fps", renderSelectOpts(fpsList, rec.fps, (f) => `${f} FPS${ec && f === ec.maxFps ? " (Max)" : ""}`), true)}
          ${selF("rec-keyframe", "Keyframe (GOP)", "keyframeSec", renderSelectOpts([1, 2], rec.keyframeSec, (k) => k === 1 ? "1s (Fastest Scrub)" : "2s (Balanced - Sharpest)"), true)}
          ${selF("rec-brc", "Bitrate Control", "bitrateControl", renderSelectOpts(["VBR", "CBR"], curBrc, (b) => b === "VBR" ? "VBR (Recommended)" : "CBR (Constant)"))}
          ${selF("rec-quality", "Quality Tier (1-6)", "quality", renderSelectOpts([6, 5, 4, 3, 2, 1], curQ, (q) => `${q} (${["", "Lowest", "Low", "Medium", "Standard", "High", "Highest"][q]})`), true)}
        </div>
        <div><div class="row-b t-lbl" style="font-weight:500;margin-bottom:4px"><span>Target Bitrate</span><strong class="mono" id="rec-bitrate-val">${esc(formatBitrateLabel(curM, ec))}</strong></div><input type="range" class="slider" id="rec-bitrate" min="${minM}" max="${maxM}" step="0.1" value="${curM.toFixed(1)}" /></div>
        <div class="form-grid-2">${selF("rec-pre", "Pre-Event Buffer", "preBufferSec", renderSelectOpts([5, 10, 15], rec.preBufferSec, (s) => `${s}s before`), true)}${selF("rec-post", "Post-Event Buffer", "postBufferSec", renderSelectOpts([10, 15, 30], rec.postBufferSec, (s) => `${s}s after`), true)}</div>
        <div class="row-item compact"><span style="font-size:12px">Audio Recording (${rec.audio ? "On - AAC" : "Off"})</span><button class="toggle ${rec.audio ? "on" : ""}" id="rec-audio-toggle" title="Toggle Audio Recording"></button></div>
      </div>
      <div class="row mt-xs"><button class="btn btn-sm btn-primary f1" id="btn-rec-push">${ICONS.check} ${ec?.source === "dahua-cgi" ? "Push to Camera (CGI)" : caps.onvifEncoderControl ? "Push to Camera" : "Save & Push Profile"}</button><button class="btn btn-sm" id="btn-rec-apply-all">Apply to All</button></div>`;

    const exStage = $("cam-preview-stage");
    if (keepSnapshot && exStage && exStage.dataset.cam === cam.id) {
      const ic = $("cam-inspector-card"); if (ic) ic.innerHTML = inspHtml;
      pane.querySelectorAll("[data-cam-gridfit]").forEach((b) => b.classList.toggle("active", (cam.gridFit || "stretch") === b.dataset.camGridfit));
    } else {
      const primarySrc = cam.subUrl ? `${cam.id}_sub` : cam.id;
      pane.innerHTML = `<div class="row-b row-w"><div><h2 class="t-title">Cameras &amp; Recording Profiles</h2><div class="t-sub">Configure camera names, credentials, multi-cam framing, and zero-transcode encoder profiles.</div></div><button class="btn btn-sm btn-primary" id="btn-add-camera">${ICONS.plus} Add Camera</button></div>
        <div class="cam-settings-grid"><div class="card card-tight">
          <div class="cam-preview-stage" id="cam-preview-stage" data-cam="${esc(cam.id)}">
            <img id="cam-snap-img" src="/api/stream/snapshot?src=${encodeURIComponent(primarySrc)}&amp;w=960&amp;t=${state.camSnapTs}" alt="${esc(cleanCamDisplayName(cam.name))}" decoding="async" />
            <div class="cam-snap-loader" id="cam-snap-loader"><img class="cam-state-lens is-loading" src="./assets/titanium-lens.png" alt="" decoding="async" /><span id="cam-snap-loader-txt" class="cam-state-text">Loading frame...</span></div>
          </div>
          <div class="cam-rename-bar" id="cam-rename-bar"><input type="text" id="cam-rename-input" class="cam-rename-input" value="${esc(cleanCamDisplayName(cam.name))}" placeholder="Camera name (e.g. Front Porch)" maxlength="48" aria-label="Camera Name" /><label class="cam-push-check" title="Push new name to camera OSD &amp; ONVIF device scope"><input type="checkbox" id="cam-push-name-chk" ${state.pushNameToCamera !== false ? "checked" : ""} /><span>Push to camera (OSD / ONVIF)</span></label><button class="btn btn-sm btn-primary" id="btn-cam-rename-save">${ICONS.check} Save Name</button></div>
          <div class="cam-creds-bar" id="cam-creds-bar"><span class="cam-creds-lbl" title="Camera RTSP / ONVIF Credentials">${ICONS.lock}</span><input type="text" id="cam-cred-user" class="cam-rename-input cam-cred-input" value="${esc(cam.username || "")}" placeholder="Username (e.g. admin)" autocomplete="off" aria-label="Camera Username" /><div class="cam-pass-wrap"><input type="password" id="cam-cred-pass" class="cam-rename-input cam-cred-input" placeholder="New password…" autocomplete="new-password" aria-label="Camera Password" /><button type="button" class="cam-pass-eye" id="btn-cam-cred-eye" title="Show / hide password" aria-label="Show or hide password">${ICONS.eye}</button></div><button class="btn btn-sm" id="btn-cam-creds-save">${ICONS.check} Save Credentials</button></div>
          <div class="cam-gridfit-bar" id="cam-gridfit-bar"><span class="cam-gridfit-lbl">Multi-Cam Display (2x2 / 3x3 / 4x4)</span><div class="cam-gridfit-controls"><div class="cam-gridfit-seg" role="group" aria-label="Multi-Cam Display Mode">${[["stretch", "Stretch"], ["fit", "Fit"], ["crop", "Crop"]].map(([m, l]) => `<button type="button" class="cam-gridfit-btn ${(cam.gridFit || "stretch") === m ? "active" : ""}" data-cam-gridfit="${m}">${l}</button>`).join("")}</div><button type="button" class="btn btn-sm" id="btn-cam-gridfit-all">Apply to All</button></div></div>
          <div class="row-b row-w mt-sm"><span class="mono t-xs">${esc(cam.brand || cam.location)}${cam.model ? ` • ${esc(cam.model)}` : ""}${cam.ip ? ` • ${esc(cam.ip)}` : ""}${cam.macAddress ? ` • ${esc(cam.macAddress)}` : ""}</span><div class="row-sm"><button class="btn btn-sm" id="btn-cam-refresh-snap">${ICONS.refresh} Refresh Frame</button><button class="btn btn-sm btn-danger" id="btn-cam-del" title="Remove Camera">${ICONS.trash} Remove</button></div></div>
        </div><div class="card card-insp" id="cam-inspector-card">${inspHtml}</div></div>`;

      const img = $("cam-snap-img"), loader = $("cam-snap-loader"), lTxt = $("cam-snap-loader-txt");
      if (img) {
        let retries = 0, rTmr = null;
        const hideL = () => { if (rTmr) clearTimeout(rTmr); img.style.opacity = "1"; loader?.classList.add("is-hidden"); };
        if (img.complete && img.naturalWidth > 0) hideL();
        else {
          img.style.opacity = "0"; img.addEventListener("load", hideL);
          img.addEventListener("error", () => {
            if (!img.isConnected) return;
            img.style.opacity = "0"; loader?.classList.remove("is-hidden");
            if (retries < 4) { retries++; rTmr = setTimeout(() => { if (img.isConnected) img.src = `/api/stream/snapshot?src=${encodeURIComponent(retries % 2 === 1 ? cam.id : primarySrc)}&w=960&t=${Date.now()}`; }, retries * 400); }
            else if (lTxt) { lTxt.textContent = "Frame unavailable - click Refresh Frame"; loader?.querySelector(".cam-state-lens")?.classList.replace("is-loading", "is-static"); }
          });
        }
      }
    }

    syncSettingsCamTreeDom();
    if (!cam.encoderCaps && !cam._capsFetching) {
      cam._capsFetching = true;
      api.get(`/api/v1/cameras/${encodeURIComponent(cam.id)}/encoder-caps`, { silentNetError: true })
        .then((res) => { cam._capsFetching = false; if (res?.encoderCaps?.probed) { cam.encoderCaps = res.encoderCaps; if (state.view === "settings" && state.settingsTab === "cameras" && state.settingsCamId === cam.id) renderSettingsCameras(pane, true); } })
        .catch(() => { cam._capsFetching = false; });
    }
    wireCamerasPaneEvents(cam, pane, rec);
    pane.scrollTop = prevScroll;
  }

  function wireCamerasPaneEvents(cam, pane, rec) {
    const gfLbl = (m) => m === "crop" ? "Crop" : m === "fit" ? "Fit" : "Stretch";
    const saveRename = async () => {
      const inp = $("cam-rename-input"), chk = $("cam-push-name-chk"), btn = $("btn-cam-rename-save"), nm = String(inp?.value || "").trim();
      if (!nm) return toast("Please enter a camera name", "warn");
      state.pushNameToCamera = chk ? Boolean(chk.checked) : true; if (btn) btn.disabled = true;
      try {
        const res = await api.put(`/api/v1/cameras/${encodeURIComponent(cam.id)}`, { name: nm, pushNameToCamera: state.pushNameToCamera });
        cam.name = nm; await fetchCameras(false); renderSettingsCameras(pane, true);
        const pushed = Boolean(res?.pushed || res?.namePush?.pushed), meths = res?.methods || res?.namePush?.methods || [], warn = res?.warning || res?.namePush?.warning || "";
        toast(state.pushNameToCamera && pushed ? `Renamed to "${nm}" & pushed${meths.length ? ` (${meths.join(" + ")})` : ""}` : state.pushNameToCamera && warn ? `Saved "${nm}" locally (${warn})` : `Renamed camera to "${nm}"`, state.pushNameToCamera && warn && !pushed ? "primary" : "live");
      } catch (err) { toast(`Failed to rename camera: ${err.message}`, "warn"); if (btn) btn.disabled = false; }
    };
    const saveCreds = async () => {
      const uI = $("cam-cred-user"), pI = $("cam-cred-pass"), btn = $("btn-cam-creds-save");
      const username = String(uI?.value || "").trim(), password = String(pI?.value || "");
      if (!username && !password) return toast("Enter a username or new password", "warn");
      if (btn) btn.disabled = true;
      try {
        await api.put(`/api/v1/cameras/${encodeURIComponent(cam.id)}`, { username, reprobe: true, ...(password ? { password } : {}) });
        if (pI) pI.value = ""; state.camSnapTs = Date.now(); await fetchCameras(false); renderSettingsCameras(pane, false);
        toast(`Saved credentials & reconnected "${cleanCamDisplayName(cam.name)}"`, "live");
      } catch (err) { toast(`Failed to update credentials: ${err.message}`, "warn"); if (btn) btn.disabled = false; }
    };

    pane.onclick = async (e) => {
      const t = e.target;
      const gf = t.closest("[data-cam-gridfit]");
      if (gf) {
        const nm = ["fit", "crop"].includes(gf.dataset.camGridfit) ? gf.dataset.camGridfit : "stretch", prev = cam.gridFit || "stretch";
        if (prev === nm) return;
        cam.gridFit = nm; renderSettingsCameras(pane, true);
        try { await api.put(`/api/v1/cameras/${encodeURIComponent(cam.id)}`, { gridFit: nm }); toast(`Saved "${cleanCamDisplayName(cam.name)}" multi-cam display: ${gfLbl(nm)}`, "live"); }
        catch (err) { cam.gridFit = prev; renderSettingsCameras(pane, true); toast(`Failed to save display mode: ${err.message}`, "warn"); }
        return;
      }
      const rm = t.closest("[data-rec-mode]"); if (rm) { rec.mode = rm.dataset.recMode; rec.onvifSynced = false; return renderSettingsCameras(pane, true); }
      const rt = t.closest("[data-rec-tier]"); if (rt && !rt.disabled) { rec.streamTier = ["dual", "sub"].includes(rt.dataset.recTier) ? rt.dataset.recTier : "main"; rec.onvifSynced = false; return renderSettingsCameras(pane, true); }
      const btn = t.closest("button"); if (!btn?.id) return;
      if (btn.id === "btn-add-camera") openAddCameraModal(false);
      else if (btn.id === "btn-cam-refresh-snap") { state.camSnapTs = Date.now(); renderSettingsCameras(pane, false); }
      else if (btn.id === "btn-cam-rename-save") saveRename();
      else if (btn.id === "btn-cam-creds-save") saveCreds();
      else if (btn.id === "btn-cam-cred-eye") { const pi = $("cam-cred-pass"); if (pi) { const s = pi.type === "text"; pi.type = s ? "password" : "text"; btn.classList.toggle("active", !s); } }
      else if (btn.id === "btn-cam-gridfit-all") {
        const mode = ["fit", "crop"].includes(cam.gridFit) ? cam.gridFit : "stretch"; btn.disabled = true;
        try {
          await api.put("/api/v1/cameras/bulk", { gridFit: mode });
          state.cameras.forEach((c) => { c.gridFit = mode; }); toast(`Applied ${gfLbl(mode)} to all ${state.cameras.length} cameras`, "live");
        } catch (err) { toast(`Failed to apply display mode: ${err.message}`, "warn"); } finally { btn.disabled = false; }
      } else if (btn.id === "btn-cam-del") {
        try { await api.del(`/api/v1/cameras/${encodeURIComponent(cam.id)}`); const n = cleanCamDisplayName(cam.name); await fetchCameras(false); renderSettingsCameras(pane, false); toast(`Removed ${n}`); }
        catch (err) { toast(`Could not remove camera: ${err.message}`, "warn"); }
      } else if (btn.id === "rec-audio-toggle") { rec.audio = !rec.audio; cam.audioEnabled = rec.audio; rec.onvifSynced = false; renderSettingsCameras(pane, true); }
      else if (btn.id === "btn-rec-max-quality") {
        const ec = cam.encoderCaps?.probed ? cam.encoderCaps : null;
        rec.resolution = ec ? (ec.isPortrait && ec.currentResolution ? ec.currentResolution : ec.resolutions?.[0] || rec.resolution) : "3840x2160";
        rec.fps = ec?.maxFps > 0 ? ec.maxFps : 15; rec.bitrateMbps = ec?.maxBitrateKbps > 0 ? Math.round((ec.maxBitrateKbps / 1000) * 100) / 100 : 6.9;
        rec.codec = "H.265"; rec.keyframeSec = 2; rec.bitrateControl = "VBR"; rec.quality = 6;
        cam.resolution = rec.resolution.replace("x", "×"); cam.codec = rec.codec; cam.fps = rec.fps; cam.bitrateMbps = rec.bitrateMbps;
        rec.onvifSynced = false; state.recMaxQualityPreset = true; renderSettingsCameras(pane, true);
        toast(`Loaded hardware Max Quality for ${cleanCamDisplayName(cam.name)} - click Push to Camera`, "primary");
      } else if (btn.id === "btn-rec-push" || btn.id === "btn-rec-apply-all") {
        const all = btn.id === "btn-rec-apply-all"; btn.disabled = true;
        try {
          const res = await api.put(`/api/v1/cameras/${encodeURIComponent(cam.id)}/recording`, { ...rec, pushOnvif: true, pushToCamera: true, applyAll: all, ...(all ? { maxQuality: Boolean(state.recMaxQualityPreset) } : {}) }, { timeoutMs: all ? 60000 : 25000 });
          state.recMaxQualityPreset = false;
          if (all) {
            await fetchCameras(false); renderSettingsCameras(pane, true);
            const pN = Number(res?.pushedCount || 0), fN = Number(res?.failedCount || 0), tN = Number(res?.appliedCount || state.cameras.length);
            toast(fN > 0 ? `Applied to ${tN} cameras: ${pN} pushed, ${fN} failed${res?.warnings?.[0] ? ` (${res.warnings[0]})` : ""}` : `Pushed & verified profile across all ${pN || tN} cameras`, fN > 0 ? "warn" : "live");
          } else {
            if (res?.recording) { Object.assign(rec, res.recording); cam.resolution = String(rec.resolution || cam.resolution).replace("x", "×"); cam.codec = rec.codec || cam.codec; cam.fps = rec.fps || cam.fps; cam.bitrateMbps = rec.bitrateMbps || cam.bitrateMbps; }
            if (res?.encoderCaps) cam.encoderCaps = res.encoderCaps;
            rec.onvifSynced = Boolean(res?.pushed || res?.onvifSynced); renderSettingsCameras(pane, true);
            const pErr = res?.pushError || res?.onvifError || "";
            toast(res?.pushed ? `Pushed ${String(rec.resolution).replace("x", "×")} ${rec.codec} ${rec.fps}fps ${Number(rec.bitrateMbps).toFixed(1)} Mbps Q${rec.quality || 6} to ${cleanCamDisplayName(cam.name)}${res.pushMethod ? ` via ${res.pushMethod}` : ""}` : pErr ? `Saved in Sauron, but push failed: ${pErr}` : `Saved ${formatStreamTier(rec, false)} profile for ${cleanCamDisplayName(cam.name)}`, pErr && !res?.pushed ? "warn" : "live");
          }
        } catch (err) { toast(`Failed to save profile: ${err.message}`, "warn"); btn.disabled = false; }
      }
    };
    pane.onchange = (e) => {
      const el = e.target;
      if (el.id === "cam-push-name-chk") { state.pushNameToCamera = Boolean(el.checked); return; }
      const f = el.dataset?.recField;
      if (f) {
        const val = el.dataset.num ? Number(el.value) : el.value; rec[f] = val;
        if (f === "resolution") cam.resolution = String(val).replace("x", "×"); else if (f === "codec") cam.codec = val; else if (f === "fps") cam.fps = Number(val);
        rec.onvifSynced = false; renderSettingsCameras(pane, true);
      }
    };
    pane.oninput = (e) => {
      if (e.target.id !== "rec-bitrate") return;
      rec.bitrateMbps = cam.bitrateMbps = Number(e.target.value); rec.onvifSynced = false; state.recMaxQualityPreset = false;
      const ec = cam.encoderCaps?.probed ? cam.encoderCaps : null, ne = estimateCamStorage(rec);
      const vEl = $("rec-bitrate-val"), dEl = $("rec-est-day"), d30 = $("rec-est-30d");
      if (vEl) vEl.textContent = formatBitrateLabel(rec.bitrateMbps, ec);
      if (dEl) dEl.textContent = `${ne.gbDay.toFixed(1)} GB/day`;
      if (d30) d30.textContent = `${ne.gb30 >= 1000 ? `${ne.tb30} TB` : `${ne.gb30} GB`} / 30d`;
    };
    pane.onkeydown = (e) => {
      if (e.key !== "Enter") return;
      if (e.target.id === "cam-rename-input") { e.preventDefault(); saveRename(); }
      else if (e.target.id === "cam-cred-user" || e.target.id === "cam-cred-pass") { e.preventDefault(); saveCreds(); }
    };
  }

  // --- Settings Sub-Tab 2: People & Faces Vault ---
  function renderSettingsPeople(pane) {
    const hasAi = hostSupportsLocalAi();
    pane.innerHTML = `<div><h2 class="t-title">People &amp; Faces Vault</h2><div class="t-sub">100% local on-device face recognition. Label visitors or silence home arrival notifications.</div></div>
      ${!hasAi ? `<div class="cam-capability-banner recorder-only"><span>Local Face Recognition is paused - no local AI hardware (AVX2 / GPU / NPU) was detected on this server.</span><span class="badge-pill">Zero-Transcode Recorder</span></div>` : ""}
      ${state.people.length ? `<div class="people-grid">${state.people.map((p) => `<div class="card card-insp"><div class="row-md">${p.avatar ? `<img class="person-avatar" src="${esc(p.avatar)}" alt="${esc(p.name)}" loading="lazy" decoding="async" />` : `<div class="person-avatar-init">${esc((p.name || "?").slice(0, 1).toUpperCase())}</div>`}<div class="f1"><input type="text" class="cam-rename-input w-full" value="${esc(p.name)}" data-pname="${esc(p.id)}" /><div class="t-xs mt-xs">${esc(p.role)} • ${p.sightingsCount} sightings</div></div><button class="btn btn-sm btn-primary" data-psave="${esc(p.id)}">Save</button></div><div class="row-item"><span class="t-sub" style="color:var(--v-text)">Mute alerts when home</span><button class="toggle ${p.muteAlertsWhenHome ? "on" : ""}" data-pmute="${esc(p.id)}"></button></div><div class="row-item"><span class="t-sub" style="color:var(--v-text)">Auto-blur in exported clips</span><button class="toggle ${p.autoBlurInExports ? "on" : ""}" data-pblur="${esc(p.id)}"></button></div></div>`).join("")}</div>` : `<div class="empty-state-card"><strong style="font-size:14px;color:var(--v-text)">No faces enrolled yet</strong><span class="t-sub" style="max-width:420px">${hasAi ? "Detected faces appear here automatically as cameras spot visitors locally. Zero images ever leave your LAN." : "Connect a host with AVX2, Intel iGPU, NVIDIA GPU, or Edge TPU to enable local Face ID."}</span></div>`}`;
    const persist = async (p) => { try { await api.put(`/api/v1/people/${encodeURIComponent(p.id)}`, { name: p.name, role: p.role, muted: p.muteAlertsWhenHome, muteAlertsWhenHome: p.muteAlertsWhenHome, blurExports: p.autoBlurInExports, autoBlurInExports: p.autoBlurInExports }); } catch (err) { toast(`Failed to update person: ${err.message}`, "warn"); } };
    pane.onclick = async (e) => {
      const sb = e.target.closest("[data-psave]"); if (sb) { const p = getPerson(sb.dataset.psave), inp = pane.querySelector(`[data-pname="${CSS.escape(sb.dataset.psave)}"]`); if (p && inp?.value.trim()) { p.name = inp.value.trim(); p.shortName = p.name.split(" ")[0]; await persist(p); toast(`Saved "${p.name}" locally`, "live"); } return; }
      const mb = e.target.closest("[data-pmute]"); if (mb) { const p = getPerson(mb.dataset.pmute); if (p) { p.muteAlertsWhenHome = !p.muteAlertsWhenHome; mb.classList.toggle("on", p.muteAlertsWhenHome); await persist(p); } return; }
      const bb = e.target.closest("[data-pblur]"); if (bb) { const p = getPerson(bb.dataset.pblur); if (p) { p.autoBlurInExports = !p.autoBlurInExports; bb.classList.toggle("on", p.autoBlurInExports); await persist(p); } }
    };
  }

  // --- Settings Sub-Tab 3: Runtime Hardware Auto-Discovery ---
  function renderSettingsCompute(pane) {
    const host = state.hardware;
    if (!host) { pane.innerHTML = `<div class="empty-state-card"><span>Loading hardware telemetry from server…</span></div>`; return; }
    const routed = new Set(Object.values(host.routing || {}));
    pane.innerHTML = `<div class="row-b row-w"><div><h2 class="t-title">AI Compute - Auto-Detected Hardware</h2><div class="t-sub">Sauron probes this machine at runtime and exposes strictly the modes supported by detected local hardware.</div></div><div class="row row-w"><button class="btn btn-sm" id="btn-rescan-hw" ${state.rescanningHw ? "disabled" : ""}>${ICONS.refresh} ${state.rescanningHw ? "Scanning..." : "Rescan Hardware"}</button><span class="badge-pill live">0 KB Cloud • Local Only</span></div></div>
      <div class="host-switcher-bar"><div class="col-xs"><span style="font-size:12px;font-weight:650">${esc(host.hostSummary)}</span><span class="mono t-xs">${esc(host.osProbe)}${host.probeLatencyMs ? ` • ${host.probeLatencyMs}ms` : ""} (${esc(host.lastScanned)})</span></div><div class="row-sm row-w"><span class="badge-pill ${host.canRunLocalAi ? "live" : ""}">${host.canRunLocalAi ? "Local AI Capable" : "Camera-Native Recorder"}</span><span class="badge-pill">${host.hwEncoder ? esc(host.hwEncoder.label) : "No HW Encoder"}</span></div></div>
      <div class="col"><strong style="font-size:13.5px">Detected Hardware on This Machine (${host.detectedDevices.length} ${host.detectedDevices.length === 1 ? "Device" : "Devices"})</strong><div class="${host.detectedDevices.length <= 1 ? "" : "hw-2col"}">${host.detectedDevices.map((d) => {
        const act = routed.has(d.id) || host.detectedDevices.length === 1;
        return `<div class="card col" style="${act ? "" : "opacity:0.72"}"><div class="row-b"><div><strong>${esc(d.name)}</strong><div class="t-xs mt-xs">${esc(d.runtime)}</div></div><span class="badge-pill ${act ? "live" : ""}">${act ? "ACTIVE" : "STANDBY"}</span></div>${d.spec ? `<div class="t-sm">${esc(d.spec)}</div>` : ""}<div class="hw-3col"><div class="row-item compact col-xs" style="align-items:flex-start"><span class="t-xxs">Inference</span><strong class="mono" style="font-size:12px">${d.inferMs != null ? `${d.inferMs} ms` : "Off (No AI)"}</strong></div><div class="row-item compact col-xs" style="align-items:flex-start"><span class="t-xxs">Load / Temp</span><strong class="mono" style="font-size:12px">${d.utilizationPct}%${d.tempC != null ? ` • ${d.tempC}°C` : ""}</strong></div><div class="row-item compact col-xs" style="align-items:flex-start"><span class="t-xxs">Power</span><strong class="mono" style="font-size:12px">${d.powerW != null ? `${d.powerW} W` : "-"}</strong></div></div><div><div class="row-b t-xs" style="margin-bottom:4px"><span>${esc(d.memoryLabel)}</span><span class="mono">${d.memoryUsedPct}%</span></div><div class="hw-meter-track"><div class="hw-meter-fill" style="width:${num(d.memoryUsedPct, 0, 0, 100)}%"></div></div></div>${d.loadedModels.length ? `<div class="row-sm row-w">${d.loadedModels.map((m) => `<span class="badge-pill">${esc(m)}</span>`).join("")}</div>` : ""}${d.note ? `<div class="t-xs">${esc(d.note)}</div>` : ""}</div>`;
      }).join("")}</div></div>
      ${host.availableModes.length ? `<div class="col"><strong style="font-size:13.5px">Available Compute Modes (${host.availableModes.length})</strong><div class="preset-grid">${host.availableModes.map((m) => `<button class="preset-card ${host.activeModeId === m.id ? "active" : ""}" data-cmode="${esc(m.id)}"><strong style="font-size:12.5px">${esc(m.name)}</strong>${m.badge ? `<span class="badge-pill ${host.activeModeId === m.id ? "primary" : ""} w-fit">${esc(m.badge)}</span>` : ""}<div class="t-xs" style="color:var(--v-text-2);line-height:1.38">${esc(m.summary)}</div>${m.powerEstimateW != null ? `<div class="mono t-live mt-xs" style="margin-top:auto;font-size:11px">~${m.powerEstimateW} W</div>` : ""}</button>`).join("")}</div></div>` : ""}
      <div class="card">${hostSupportsLocalAi() ? `<div class="row-b row-w" style="margin-bottom:10px"><strong style="font-size:13px">Per-Stage Pipeline Routing</strong><span class="t-xs">Only devices detected on this machine appear below</span></div><div class="route-4col">${COMPUTE_STAGES.map(([id, lbl]) => { const el = host.detectedDevices.filter((d) => (d.capabilities || []).includes(id)), cur = host.routing[id] || el[0]?.id || ""; return `<div class="col-sm"><label class="t-xs" style="font-weight:600">${esc(lbl)}</label><select class="btn btn-sm sel-full" data-rstage="${id}" ${el.length <= 1 ? "disabled" : ""}>${el.length ? el.map((d) => `<option value="${esc(d.id)}" ${cur === d.id ? "selected" : ""}>${esc(d.shortName)}</option>`).join("") : `<option value="none" selected>Disabled</option>`}</select></div>`; }).join("")}</div>` : `<div class="row-b row-w" style="margin-bottom:8px"><strong style="font-size:13px">Pipeline Mode - Zero-Transcode Recorder Only</strong><span class="badge-pill">Camera-Native Features Only</span></div><div class="t-sm" style="line-height:1.48">No AVX2 SIMD, GPU, or NPU was detected on this machine. All server-side AI stages are hidden - Sauron records zero-transcode streams (<span class="mono">-c copy</span>) and uses native camera ONVIF/CGI features.</div>`}</div>`;

    pane.onclick = async (e) => {
      if (e.target.closest("#btn-rescan-hw")) {
        if (state.rescanningHw) return;
        state.rescanningHw = true; renderSettingsCompute(pane);
        try { await fetchHardware(true); toast(`Hardware rescanned: ${state.hardware.detectedDevices.map((d) => d.shortName).join(" + ")}`, "live"); }
        catch (err) { toast(`Rescan failed: ${err.message}`, "warn"); } finally { state.rescanningHw = false; renderSettingsCompute(pane); }
        return;
      }
      const mb = e.target.closest("[data-cmode]");
      if (mb) {
        const m = host.availableModes.find((x) => x.id === mb.dataset.cmode); if (!m) return;
        host.activeModeId = m.id; if (m.routing) host.routing = { ...m.routing };
        try { await api.put("/api/v1/system/compute", { activeModeId: m.id, modeId: m.id, customRouting: host.routing }); renderSettingsCompute(pane); toast(`Compute mode set to ${m.shortName}`, "live"); }
        catch (err) { toast(`Could not update compute mode: ${err.message}`, "warn"); }
      }
    };
    pane.onchange = async (e) => {
      const sel = e.target.closest("[data-rstage]"); if (!sel) return;
      host.routing[sel.dataset.rstage] = sel.value;
      try { await api.put("/api/v1/system/compute", { activeModeId: host.activeModeId, modeId: host.activeModeId, customRouting: host.routing }); renderSettingsCompute(pane); toast("Pipeline routing saved", "live"); }
      catch (err) { toast(`Failed to update routing: ${err.message}`, "warn"); }
    };
  }

  // --- Settings Sub-Tab 4: Streaming (go2rtc) & Local Storage ---
  function renderSettingsStreaming(pane) {
    const st = state.storage, ds = st.directoryStatus, presets = st.directoryPresets || [];
    const estTb = ((state.cameras.reduce((sum, c) => sum + estimateCamStorage(ensureCamRecording(c)).gbDay, 0) * st.retention.continuousDays) / 1000).toFixed(2);
    const origin = window.location.origin, rtspHost = window.location.hostname || "localhost";
    pane.innerHTML = `<div><h2 class="t-title">Streaming (Embedded go2rtc) &amp; Local Storage</h2><div class="t-sub">Configure your recording directory (<span class="mono">YYYY/MM/DD/&lt;CameraId&gt;/HH-MM-SS.mp4</span>), 5-min fMP4 segments, and zero-transcode streams.</div></div>
      <div class="card col-md"><strong>Playback</strong>
        <div class="row-b row-w"><div><label for="st-solo-sound">Start single-camera views with sound</label>
          <div class="t-sm" id="st-solo-sound-help">Applies to live and recorded video in this browser. The speaker button changes only the current view.</div></div>
          <button type="button" role="switch" id="st-solo-sound" class="toggle ${state.startSoloWithSound ? "on" : ""}" aria-checked="${state.startSoloWithSound}" aria-describedby="st-solo-sound-help"></button>
        </div>
        <div class="row-b row-w"><div><label for="st-talk-boost">Talk microphone boost</label>
          <div class="t-sm" id="st-talk-boost-help">Raises your voice at the camera speaker when you use Talk in this browser.</div></div>
          <select class="btn btn-sm" id="st-talk-boost" aria-describedby="st-talk-boost-help">
            ${talkBoostLevels.map(db => `<option value="${db}" ${db === state.talkBoostDb ? "selected" : ""}>${db ? "+" : ""}${db} dB</option>`).join("")}
          </select>
        </div></div>
      <div class="card col-md"><div class="row-b row-w"><div><strong>Recording &amp; Export Directories</strong><div class="t-sm">Choose any local drive, mounted RAID/SMB volume, or NAS share. Protected exports live in <span class="mono">saved/</span>.</div></div><span class="badge-pill ${ds.valid && ds.writable ? "live" : ""}" id="dir-verified-badge">${ds.valid && ds.writable ? (ds.freeGb > 0 ? `Writable • ${ds.freeGb.toLocaleString()} GB free (${esc(ds.fs)})` : `Writable (${esc(ds.fs)})`) : "Path Needs Verification"}</span></div>
        <div class="col-sm"><label for="st-rec-dir" class="t-lbl">Recording Directory</label><div class="dir-input-row"><input type="text" id="st-rec-dir" class="dir-input" value="${esc(state.dirRecDraft)}" placeholder="/data/recordings" />${presets.length ? `<button class="btn btn-sm" id="btn-browse-rec">${ICONS.folder} Presets</button>` : ""}<button class="btn btn-sm btn-primary" id="btn-verify-rec">${ICONS.check} Verify &amp; Save</button></div><div class="${state.dirError ? "t-err" : "t-xs t-live"}" id="dir-status-msg">${state.dirError ? esc(state.dirError) : `Active: <span class="mono">${esc(st.recordingDirectory)}</span> - ${esc(ds.lastChecked)}${ds.totalGb > 0 ? ` (${ds.freeGb.toLocaleString()} / ${ds.totalGb.toLocaleString()} GB free)` : ""}`}</div>${state.dirBrowseOpen && presets.length ? `<div class="dir-presets-tray" id="dir-presets-tray">${presets.map((pr) => `<button class="dir-preset-btn" data-dir-preset="${esc(pr.path)}"><strong style="font-size:12px">${esc(pr.label || pr.path)}</strong><span class="mono t-primary" style="font-size:11px">${esc(pr.path)}</span></button>`).join("")}</div>` : ""}</div>
        <div class="col-sm bt"><label for="st-exp-dir" class="t-lbl">Protected Clip Export Directory</label><div class="dir-input-row"><input type="text" id="st-exp-dir" class="dir-input" value="${esc(state.dirExpDraft)}" placeholder="/data/saved" /><button class="btn btn-sm" id="btn-save-exp-dir">${ICONS.check} Save Export Path</button></div></div></div>
      <div class="card col-md"><div class="row-b row-w"><div><strong>Crash-Safe fMP4 Segments &amp; Retention Policy</strong><div class="t-sm">Auto-prunes oldest <span class="mono">YYYY/MM/DD/</span> folders safely while keeping <span class="mono">saved/</span> clips forever.</div></div><span class="badge-pill live">0 KB Sent to Cloud</span></div>
        <div class="row-b row-w"><div><strong style="font-size:12.5px">fMP4 Segment Duration</strong><div class="t-xs">5 min default balances low file count (288/cam/day) with instant byte-range seeking.</div></div><div class="rec-seg-strip" style="width:220px" role="group" aria-label="Segment Duration">${[2, 5, 10].map((m) => `<button class="rec-seg-btn ${Number(st.segmentMinutes) === m ? "active" : ""}" data-seg-mins="${m}">${m} min</button>`).join("")}</div></div>
        <div><div class="row-b" style="font-size:12.5px;margin-bottom:5px"><span>Continuous Recording Retention</span><strong class="mono">${st.retention.continuousDays} days (~${estTb} TB est.)</strong></div><input type="range" class="slider" id="st-ret-cont" min="1" max="90" value="${st.retention.continuousDays}" /></div>
        <div><div class="row-b" style="font-size:12.5px;margin-bottom:5px"><span>Smart Event Clips Retention</span><strong class="mono">${st.retention.smartEventDays} days</strong></div><input type="range" class="slider" id="st-ret-ev" min="7" max="180" value="${st.retention.smartEventDays}" /></div>
        <div class="row-item row-w"><div><strong style="font-size:12.5px">SQLite WAL Index Disaster Recovery</strong><div class="t-xs" id="rebuild-index-msg">${state.rebuildSummary ? esc(state.rebuildSummary) : `Scans ${esc(st.recordingDirectory)} for <span class="mono">YYYY/MM/DD/&lt;CameraId&gt;/*.mp4</span> and rebuilds the timeline index.`}</div></div><button class="btn btn-sm" id="btn-rebuild-index" ${state.rebuildingIndex ? "disabled" : ""}>${ICONS.refresh} ${state.rebuildingIndex ? "Scanning Disk..." : "Rebuild Index from Disk"}</button></div></div>
      <div class="card"><div class="row-b row-w" style="margin-bottom:10px"><strong>Active Camera Streams (${state.cameras.length})</strong><span class="badge-pill live">Zero-Transcode go2rtc Proxy</span></div>
        ${state.cameras.length ? `<div class="table-scroll-wrap"><table class="table-clean streams-table" id="active-streams-table"><thead><tr><th>Camera</th><th>IP Address</th><th>MAC Address</th><th>Profile</th><th>Recording</th><th>Stream Endpoints</th></tr></thead><tbody>${sortedCamerasCache.map((c) => {
          const ip = c.ip || extractUrlPart(c.mainUrl, "host") || extractUrlPart(c.subUrl, "host"), mac = formatMacAddress(c.macAddress);
          return `<tr><td class="stream-cam-cell"><strong>${esc(cleanCamDisplayName(c.name))}</strong></td><td class="mono stream-net-cell">${ip ? esc(ip) : `<span class="stream-dash">-</span>`}</td><td class="mono stream-net-cell">${mac ? esc(mac) : `<span class="stream-dash" title="Probing camera NIC MAC">-</span>`}</td><td class="mono stream-meta-cell">${esc(c.resolution)} • ${esc(c.codec)}</td><td class="mono stream-meta-cell">${esc(c.recording.mode)}</td><td class="stream-ep-cell"><div class="stream-ep-actions"><button class="btn btn-sm" data-copy-url="${esc(`rtsp://${rtspHost}:8554/${c.id}`)}">${ICONS.copy} RTSP</button><button class="btn btn-sm" data-copy-url="${esc(`${origin}/api/stream/webrtc?src=${encodeURIComponent(c.id)}`)}">${ICONS.copy} WebRTC</button><button class="btn btn-sm" data-copy-url="${esc(`${origin.replace(/^http/, "ws")}/api/stream/mse?src=${encodeURIComponent(c.id)}`)}">${ICONS.copy} MSE</button></div></td></tr>`;
        }).join("")}</tbody></table></div>` : `<div class="t-sm">No cameras configured yet. Add a camera to publish live RTSP, WebRTC, and MSE streams.</div>`}</div>`;

    const savePatch = async (patch, msg) => {
      try { const res = await api.put("/api/v1/storage", patch); state.storage = normStorage(res || { ...state.storage, ...patch }); state.dirRecDraft = state.storage.recordingDirectory; state.dirExpDraft = state.storage.exportDirectory; renderSettingsStreaming(pane); if (msg) toast(msg, "live"); }
      catch (err) { toast(`Failed to save storage settings: ${err.message}`, "warn"); }
    };
    pane.oninput = (e) => { if (e.target.id === "st-rec-dir") state.dirRecDraft = e.target.value; else if (e.target.id === "st-exp-dir") state.dirExpDraft = e.target.value; };
    pane.onchange = (e) => {
      if (e.target.id === "st-talk-boost") {
        state.talkBoostDb = Number(e.target.value);
        lsSet("sauron-web-talk-boost", state.talkBoostDb);
        return;
      }
      if (e.target.id === "st-ret-cont") { st.retention.continuousDays = Number(e.target.value); savePatch({ retention: st.retention }, `Continuous retention set to ${st.retention.continuousDays} days`); }
      else if (e.target.id === "st-ret-ev") { st.retention.smartEventDays = Number(e.target.value); savePatch({ retention: st.retention }, `Event retention set to ${st.retention.smartEventDays} days`); }
    };
    pane.onclick = async (e) => {
      const pr = e.target.closest("[data-dir-preset]"); if (pr) { state.dirRecDraft = pr.dataset.dirPreset; state.dirError = null; return renderSettingsStreaming(pane); }
      const sg = e.target.closest("[data-seg-mins]"); if (sg) { st.segmentMinutes = Number(sg.dataset.segMins); return savePatch({ segmentMinutes: st.segmentMinutes }, `fMP4 segment duration set to ${st.segmentMinutes} min`); }
      const cp = e.target.closest("[data-copy-url]");
      if (cp) {
        const text = cp.dataset.copyUrl || "";
        const fallbackCopy = () => {
          const ta = document.createElement("textarea");
          ta.value = text; ta.setAttribute("readonly", ""); ta.style.cssText = "position:fixed;opacity:0;pointer-events:none";
          document.body.appendChild(ta); ta.select();
          const ok = tryDo(() => document.execCommand("copy"));
          ta.remove();
          return Boolean(ok);
        };
        if (navigator.clipboard?.writeText) {
          navigator.clipboard.writeText(text).then(() => toast("Stream URL copied", "live"), () => {
            const ok = fallbackCopy();
            toast(ok ? "Stream URL copied" : "Clipboard blocked — copy URL manually", ok ? "live" : "warn");
          });
        } else {
          const ok = fallbackCopy();
          toast(ok ? "Stream URL copied" : "Clipboard unavailable on plain HTTP", ok ? "live" : "warn");
        }
        return;
      }
      const btn = e.target.closest("button"); if (!btn?.id) return;
      if (btn.id === "st-solo-sound") {
        state.startSoloWithSound = !state.startSoloWithSound;
        lsSet("sauron-web-solo-sound", state.startSoloWithSound);
        btn.classList.toggle("on", state.startSoloWithSound);
        btn.setAttribute("aria-checked", String(state.startSoloWithSound));
      } else if (btn.id === "btn-browse-rec") { state.dirBrowseOpen = !state.dirBrowseOpen; renderSettingsStreaming(pane); }
      else if (btn.id === "btn-verify-rec") {
        const cand = String($("st-rec-dir")?.value ?? state.dirRecDraft).trim(); state.dirRecDraft = cand;
        if (!cand) { state.dirError = "Enter an absolute local or mounted recording path."; return renderSettingsStreaming(pane); }
        try {
          const chk = await api.post("/api/v1/storage/validate", { path: cand });
          if (chk && chk.valid === false) { state.dirError = chk.error || "Directory is not writable or does not exist."; return renderSettingsStreaming(pane); }
          state.dirError = null; state.dirBrowseOpen = false; await savePatch({ recordingDirectory: cand }, `Recording directory verified: ${cand}`);
        } catch (err) { state.dirError = err.message; renderSettingsStreaming(pane); }
      } else if (btn.id === "btn-save-exp-dir") {
        const cand = String($("st-exp-dir")?.value ?? state.dirExpDraft).trim(); if (!cand) return;
        try {
          const chk = await api.post("/api/v1/storage/validate", { path: cand });
          if (chk && chk.valid === false) return toast(chk.error || "Export path not writable", "warn");
          await savePatch({ exportDirectory: cand }, `Export directory saved: ${cand}`);
        } catch (err) { toast(`Export path error: ${err.message}`, "warn"); }
      } else if (btn.id === "btn-rebuild-index") {
        state.rebuildingIndex = true; renderSettingsStreaming(pane);
        try {
          const res = await api.post("/api/v1/storage/rebuild-index", {}, { timeoutMs: 120000 });
          const segs = Number(res?.indexedSegments ?? 0), cams = Array.isArray(res?.camerasFound) ? res.camerasFound.length : 0;
          state.rebuildSummary = `Index rebuilt cleanly: ${segs} fMP4 segments indexed${cams ? ` across ${cams} camera${cams === 1 ? "" : "s"}` : ""}${res?.durationMs ? ` (${res.durationMs}ms)` : ""}.`;
          await Promise.allSettled([fetchRecordedDays(), fetchTimeline(state.selectedDateIso, { bypassEtag: true })]);
          toast(state.rebuildSummary, "live");
        } catch (err) { state.rebuildSummary = `Rebuild failed: ${err.message}`; toast(state.rebuildSummary, "warn"); } finally { state.rebuildingIndex = false; renderSettingsStreaming(pane); }
      }
    };
  }

  // --- Settings Sub-Tab 5: LG TV & Appearance ---
  function renderSettingsTvs(pane) {
    pane.innerHTML = `<div><h2 class="t-title">LG TV &amp; Appearance</h2><div class="t-sub">Customize your desktop theme or launch the dedicated LG webOS TV viewer on your trusted LAN.</div></div>
      <div class="card row-b row-w"><div><strong>Appearance Theme</strong><div class="t-sm">Switch between low-glare Obsidian Cinema and crisp Daylight Studio.</div></div><div class="row"><button class="btn btn-sm ${state.theme === "dark" ? "btn-primary" : ""}" data-set-theme="dark">${ICONS.moon} Obsidian</button><button class="btn btn-sm ${state.theme === "light" ? "btn-primary" : ""}" data-set-theme="light">${ICONS.sun} Daylight</button></div></div>
      <div class="card col-md"><div class="row-b row-w"><div><strong>LG webOS TV Companion</strong><div class="t-sm">LG TVs on your local LAN connect automatically as pure read-only viewers and clip exporters - all NVR administration stays here on Desktop.</div></div><a href="/tv/" class="btn btn-sm btn-primary">${ICONS.tv} Open LG TV View (/tv/) ↗</a></div>
        <div class="row-sm row-w"><span class="badge-pill live">Trusted LAN • Zero Login Wall</span><span class="badge-pill primary">Read-Only TV Viewer</span><span class="badge-pill mono">LG webOS 3.9+ / 5.x</span></div></div>`;
    pane.onclick = (e) => { const th = e.target.closest("[data-set-theme]"); if (th) { applyTheme(th.dataset.setTheme); renderSettingsTvs(pane); } };
  }

  // --- Add Camera Modal (Zero Retained Passwords + Bulk Add) ---
  function buildCameraPayload(item, creds) {
    return {
      name: (item.camName || item.name || item.model || "Camera").trim(), location: (item.location || "Local LAN").trim(),
      ip: item.ip || undefined, macAddress: item.macAddress || undefined, brand: item.brand || undefined, model: item.model || undefined,
      resolution: item.resolution || undefined, codec: item.codec || undefined, fps: item.fps || undefined,
      username: creds ? creds.username : undefined, password: creds ? creds.password : undefined, onvifPort: item.onvifPort || undefined,
      mainUrl: item.mainStream || item.mainUrl || "", subUrl: item.subStream || item.subUrl || "", capabilities: item.capabilities,
    };
  }
  function openAddCameraModal(autoScan) {
    state.addCamOpen = true; state.manTestStatus = state.ipProbeError = state.lanScanError = null;
    $("add-cam-modal-backdrop").classList.remove("hidden"); renderAddCameraModal();
    if (autoScan && state.addCamTab === "discover") runLanDiscovery();
  }
  function closeAddCameraModal() {
    abortChannel("discover"); abortChannel("probeIp");
    state.addCamOpen = state.lanScanning = state.ipProbing = false; state.ipIdentified = null;
    ["lan-cred-pass", "ip-probe-pass"].forEach((id) => { const el = $(id); if (el) el.value = ""; });
    $("add-cam-modal-backdrop").classList.add("hidden");
  }
  async function runLanDiscovery() {
    const subnet = String($("discover-subnet-input")?.value ?? state.lanScanSubnet).trim();
    const username = String($("lan-cred-user")?.value ?? state.lanCredUser).trim(), password = String($("lan-cred-pass")?.value || "");
    state.lanScanSubnet = subnet; state.lanCredUser = username; lsSet("sauron-scan-subnet", subnet);
    state.lanScanning = true; state.lanScanError = state.lanScanMeta = null; renderAddCameraModal();
    const t0 = performance.now();
    try {
      const res = await api.post("/api/v1/cameras/discover", { subnet, username, password }, { abortKey: "discover", timeoutMs: 60000 });
      const list = Array.isArray(res) ? res : Array.isArray(res?.cameras || res?.discovered) ? (res.cameras || res.discovered) : [];
      const exIps = new Set(state.cameras.map((c) => c.ip).filter(Boolean)), exUrls = new Set(state.cameras.map((c) => c.mainUrl).filter(Boolean));
      state.lanDiscovered = list.map((it, idx) => {
        const mainUrl = it.mainStream || it.mainUrl || "";
        return {
          id: it.id || `disc-${idx}-${Date.now()}`, name: it.name || it.model || it.brand || `Camera ${it.ip || idx + 1}`,
          brand: it.brand || "", model: it.model || it.brand || "IP Camera", location: it.location || "Local LAN", ip: it.ip || "",
          macAddress: formatMacAddress(it.macAddress), onvifPort: Number(it.onvifPort || it.port || 0),
          protocolBadge: it.protocol || it.protocolBadge || "ONVIF / RTSP", resolution: it.resolution || "", codec: it.codec || "",
          fps: Number(it.fps || 0) || undefined, mainUrl, subUrl: it.subStream || it.subUrl || "",
          authRequired: Boolean(it.authRequired), capabilities: normCapabilities(it.capabilities),
          added: Boolean((it.ip && exIps.has(it.ip)) || (mainUrl && exUrls.has(mainUrl))),
        };
      });
      const elapsedMs = Number(res?.elapsedMs ?? Math.round(performance.now() - t0));
      const scannedSubnets = Array.isArray(res?.scannedSubnets) && res.scannedSubnets.length ? res.scannedSubnets : subnet ? [subnet] : ["Local LAN"];
      state.lanScanMeta = { scannedSubnets, scannedHosts: Number(res?.scannedHosts ?? 0), elapsedMs }; state.lanScanned = true;
      toast(`Scanned ${scannedSubnets.join(", ")}${state.lanScanMeta.scannedHosts ? ` (${state.lanScanMeta.scannedHosts} hosts)` : ""} in ${(elapsedMs / 1000).toFixed(1)}s • Found ${state.lanDiscovered.length} camera${state.lanDiscovered.length === 1 ? "" : "s"}`, "live");
    } catch (err) {
      if (err?.name === "AbortError") return;
      state.lanScanError = err.message; state.lanScanned = true;
    } finally {
      state.lanScanning = false; renderAddCameraModal();
      const pEl = $("lan-cred-pass"); if (pEl && password) pEl.value = password;
    }
  }
  async function finalizeAddedCameras(newIds) {
    await fetchCameras(false);
    const cap = state.layoutTarget;
    newIds.forEach((id) => { if (id && camMap.has(id)) { state.settingsCamId = id; if (!state.selectedCameras.includes(id) && state.selectedCameras.length < cap) state.selectedCameras.push(id); } });
    if ([4, 9, 16].includes(state.layoutTarget)) saveLayoutCameraSetFor(String(state.layoutTarget), state.selectedCameras);
    saveLayoutPrefs(); render(); refreshTimelineAsync();
  }
  async function submitNewCameraToServer(payload) {
    const created = await api.post("/api/v1/cameras", payload);
    await finalizeAddedCameras([created?.id || created?.camera?.id]);
    return created;
  }

  function renderAddCameraModal() {
    const modal = $("add-cam-modal"); if (!modal || !state.addCamOpen) return;
    const prevLanPass = $("lan-cred-pass")?.value || "", prevIpPass = $("ip-probe-pass")?.value || "";
    const rem = state.lanDiscovered.filter((d) => !d.added), idCam = state.ipIdentified, sm = state.lanScanMeta;
    const scanSum = sm ? `Scanned ${sm.scannedSubnets.join(", ")}${sm.scannedHosts ? ` (${sm.scannedHosts} hosts)` : ""} in ${(sm.elapsedMs / 1000).toFixed(1)}s • Found ${state.lanDiscovered.length} camera${state.lanDiscovered.length === 1 ? "" : "s"}` : `Found ${state.lanDiscovered.length} camera${state.lanDiscovered.length === 1 ? "" : "s"}`;

    modal.innerHTML = `<div class="modal-head"><div><div style="font-size:15.5px;font-weight:700">Add Cameras to Sauron</div><div class="t-sm">Zero-transcode go2rtc ingest • Supports LAN &amp; Custom VLAN CIDR Scan, Single-IP Fingerprinting &amp; Manual RTSP/ONVIF.</div></div><button class="tile-act-btn quiet" id="btn-addcam-close">${ICONS.close}</button></div>
      <div class="modal-tabs" role="tablist">${[["discover", "Auto-Discover (LAN / VLAN)"], ["ip", "By IP Address"], ["manual", "Manual URL (RTSP / ONVIF)"]].map(([t, l]) => `<button class="modal-tab-btn ${state.addCamTab === t ? "active" : ""}" data-addcam-tab="${t}" role="tab">${l}</button>`).join("")}</div>
      <div class="modal-body">${state.addCamTab === "discover"
        ? `<div class="row-sm row-w"><span class="badge-pill">ONVIF UDP 3702</span><span class="badge-pill">mDNS UDP 5353</span><span class="badge-pill">VLAN CIDR / Range Scan</span><span class="badge-pill">RTSP 554/8554/8000/9000</span></div>
          ${hField("discover-subnet-input", "Network Space (CIDR / Range)", `<div class="dir-input-row"><input type="text" id="discover-subnet-input" class="dir-input md" value="${esc(state.lanScanSubnet)}" placeholder="Auto (Local LAN) or e.g. 192.168.50.0/24" /><button class="btn btn-sm btn-primary" id="btn-scan-lan" style="height:35px" ${state.lanScanning ? "disabled" : ""}>${ICONS.refresh} ${state.lanScanning ? "Scanning..." : state.lanScanned ? "Rescan Network" : "Scan Network"}</button></div><div class="t-xs">Leave blank for local LAN, or enter routed camera subnets/ranges (e.g. <span class="mono">192.168.50.0/24</span>).</div>`)}
          <div class="form-grid-2">${hField("lan-cred-user", "Shared Camera Username (optional)", `<input type="text" id="lan-cred-user" class="dir-input sm" value="${esc(state.lanCredUser)}" placeholder="admin" />`)}${hField("lan-cred-pass", "Shared Camera Password", `<input type="password" id="lan-cred-pass" class="dir-input sm" placeholder="••••••••" autocomplete="new-password" />`)}</div>
          ${state.lanScanError ? `<div id="lan-scan-error" class="t-err">${esc(state.lanScanError)}</div>` : ""}
          ${state.lanScanning ? `<div class="row-item" id="lan-scan-progress" style="justify-content:center;padding:18px"><span class="cam-state-spinner"></span><span>Scanning <strong class="mono">${esc(state.lanScanSubnet || "Local LAN")}</strong> across ONVIF, RTSP &amp; vendor ports…</span></div>`
          : state.lanScanned ? (state.lanDiscovered.length
            ? `<div class="col-sm" id="lan-discovered-list"><div class="row-b row-w"><span id="lan-scan-summary" class="mono t-xs t-live">${esc(scanSum)}</span>${rem.length ? `<button class="btn btn-sm btn-primary" id="btn-add-all-disc">${ICONS.plus} Add All (${rem.length})</button>` : `<span class="badge-pill live">All Added</span>`}</div>${state.lanDiscovered.map((it) => `<div class="disc-row ${it.added ? "added" : ""}" data-disc-item="${esc(it.id)}"><div class="min0"><div style="font-size:13px;font-weight:650">${esc(it.name)} <span class="t-sm">• ${esc(it.model)}</span></div><div class="mono t-xs mt-xs">${esc(it.ip || it.mainUrl)} • ${esc(it.protocolBadge)}</div></div>${it.added ? `<span class="badge-pill live">${ICONS.check} Added</span>` : `<button class="btn btn-sm btn-primary" data-add-disc="${esc(it.id)}">${ICONS.plus} Add</button>`}</div>`).join("")}</div>`
            : `<div class="row-item col-sm" style="padding:16px;text-align:center"><span id="lan-scan-summary" class="mono t-xs">${esc(scanSum)}</span><span class="t-sub">No cameras responded. Verify routing/subnet CIDR or add directly via <strong>By IP Address</strong>.</span></div>`)
          : `<div class="row-item" style="justify-content:center;padding:16px"><span class="t-sub">Enter a camera VLAN subnet or leave blank for local LAN, then click <strong>Scan Network</strong>.</span></div>`}`
        : state.addCamTab === "ip"
        ? `<div class="t-sub" style="line-height:1.45">Enter the camera IP address and credentials so Sauron can authenticate via ONVIF &amp; RTSP to pull the real camera name, MAC, streams, and native capabilities.</div>
          ${hField("ip-probe-addr", "Camera IP Address or Hostname", `<input type="text" id="ip-probe-addr" class="dir-input md" value="${esc(state.ipProbeAddr)}" placeholder="192.168.50.10 or camera.local" />`)}
          <div class="form-grid-2">${hField("ip-probe-user", "Camera Username", `<input type="text" id="ip-probe-user" class="dir-input sm" value="${esc(state.ipProbeUser)}" placeholder="admin" />`)}${hField("ip-probe-pass", "Camera Password", `<input type="password" id="ip-probe-pass" class="dir-input sm" placeholder="••••••••" autocomplete="new-password" />`)}</div>
          <div class="row-end"><button class="btn btn-sm btn-primary" id="btn-identify-ip" ${state.ipProbing ? "disabled" : ""}>${ICONS.search} ${state.ipProbing ? "Identifying..." : idCam ? "Re-Identify Camera" : "Identify Camera"}</button></div>
          ${state.ipProbeError ? `<div id="ip-probe-error" class="t-err">${esc(state.ipProbeError)}</div>` : ""}
          ${idCam ? `<div class="card col" id="ip-identified-card" style="padding:13px 15px;background:var(--v-tonal-well)">
            <div class="row-b row-w"><div><div style="font-size:14px;font-weight:700">${esc(idCam.model || idCam.brand || "Identified Camera")}</div><div class="mono t-xs mt-xs">${esc(idCam.ip)}${idCam.macAddress ? ` • ${esc(idCam.macAddress)}` : ""}${idCam.resolution ? ` • ${esc(idCam.resolution.replace("x", "×"))}${idCam.codec ? ` ${esc(idCam.codec)}` : ""}` : ""} • ${esc(idCam.protocol || "ONVIF / RTSP")}</div></div>${idCam.authRequired || !idCam.mainStream ? `<span class="badge-pill warn" id="ip-auth-badge">Auth Required</span>` : `<span class="badge-pill live" id="ip-ok-badge">${ICONS.check} Identified</span>`}</div>
            ${idCam.authRequired || idCam.warning || !idCam.mainStream ? `<div id="ip-probe-warning" class="warn-callout">${esc(idCam.warning || "Camera requires valid username & password for ONVIF & live RTSP.")}</div>` : ""}
            ${idCam.mainStream ? `<div class="col-xs" style="font-size:11.5px"><div class="row-item compact" style="background:var(--v-surface)"><span class="t-xs">Main Stream</span><span class="mono t-primary trunc" style="max-width:74%" title="${esc(idCam.mainStream)}">${esc(idCam.mainStream)}</span></div>${idCam.subStream ? `<div class="row-item compact" style="background:var(--v-surface)"><span class="t-xs">Sub Stream</span><span class="mono t-sm trunc" style="max-width:74%" title="${esc(idCam.subStream)}">${esc(idCam.subStream)}</span></div>` : ""}</div>` : ""}
            <div class="row-sm row-w">${idCam.capabilities.onvifMotion ? `<span class="badge-pill primary">ONVIF Motion</span>` : `<span class="badge-pill">No ONVIF Motion</span>`}${idCam.capabilities.onvifEncoderControl ? `<span class="badge-pill primary">ONVIF Encoder</span>` : ""}<span class="badge-pill live">Zero-Transcode</span></div>
            <div class="form-grid-2 mt-xs">${hField("ip-cam-name", "Camera Name", `<input type="text" id="ip-cam-name" class="dir-input sm" value="${esc(idCam.camName)}" />`)}${hField("ip-cam-loc", "Location", `<input type="text" id="ip-cam-loc" class="dir-input sm" value="${esc(idCam.location)}" />`)}</div>
            <div class="row-end mt-xs"><button class="btn btn-sm btn-primary" id="btn-add-ip-cam" ${state.ipProbing ? "disabled" : ""}>${ICONS.plus} Add Camera</button></div>
          </div>` : `<div class="row-item" style="justify-content:center;padding:16px"><span class="t-sub">Enter the camera IP + username/password and click <strong>Identify Camera</strong>.</span></div>`}`
        : `<div class="form-grid-2">${hField("man-cam-name", "Camera Name", `<input type="text" id="man-cam-name" class="dir-input md" value="${esc(state.manCamName)}" placeholder="e.g. Front Porch" />`)}${hField("man-cam-loc", "Location", `<input type="text" id="man-cam-loc" class="dir-input md" value="${esc(state.manCamLoc)}" placeholder="e.g. Front Entry • Exterior" />`)}</div>
          ${hField("man-cam-rtsp", "Main Stream URL (RTSP / ONVIF / HTTP)", `<input type="text" id="man-cam-rtsp" class="dir-input md" value="${esc(state.manCamRtsp)}" placeholder="rtsp://user:pass@192.168.1.50:554/stream1" />`)}
          ${hField("man-cam-sub", "Sub-Stream URL (optional)", `<input type="text" id="man-cam-sub" class="dir-input md" value="${esc(state.manCamSub)}" placeholder="rtsp://user:pass@192.168.1.50:554/stream2" />`)}
          ${state.manTestStatus ? `<div id="man-test-msg" class="${state.manTestStatus.ok ? "t-sm t-live" : "t-err"}">${esc(state.manTestStatus.msg)}</div>` : ""}
          <div class="row-b mt-xs"><button class="btn btn-sm" id="btn-test-stream" ${state.manTesting ? "disabled" : ""}>${ICONS.refresh} ${state.manTesting ? "Probing Stream..." : "Test Stream (ffprobe)"}</button><button class="btn btn-sm btn-primary" id="btn-add-manual-cam">${ICONS.plus} Add Camera</button></div>`}
      </div>`;

    if (state.addCamTab === "discover" && prevLanPass) { const el = $("lan-cred-pass"); if (el) el.value = prevLanPass; }
    if (state.addCamTab === "ip" && prevIpPass) { const el = $("ip-probe-pass"); if (el) el.value = prevIpPass; }

    const runIpIdentify = async (silent) => {
      const ip = String($("ip-probe-addr")?.value ?? state.ipProbeAddr).trim(), username = String($("ip-probe-user")?.value ?? state.ipProbeUser).trim(), password = String($("ip-probe-pass")?.value || "");
      state.ipProbeAddr = ip; state.ipProbeUser = username;
      if (!ip) { state.ipProbeError = "Enter an IPv4 address or local hostname."; renderAddCameraModal(); return null; }
      state.ipProbeError = null; state.ipProbing = true; renderAddCameraModal();
      try {
        const res = await api.post("/api/v1/cameras/probe-ip", { ip, username, password }, { abortKey: "probeIp", timeoutMs: 25000 });
        const mainStream = res.mainStream || res.mainUrl || "", subStream = res.subStream || res.subUrl || "";
        const authReq = Boolean(res.authRequired || res.needsAuth), warn = String(res.warning || res.message || "").trim();
        if (!mainStream && !authReq && res.ok === false) throw new Error(res.error || "Could not identify RTSP/ONVIF stream on that IP.");
        const idObj = {
          ip: res.ip || ip, macAddress: formatMacAddress(res.macAddress), brand: res.brand || "", model: res.model || res.brand || "IP Camera",
          protocol: res.protocol || "ONVIF / RTSP", resolution: res.resolution || "", codec: res.codec || "", fps: Number(res.fps || 0) || undefined,
          onvifPort: Number(res.onvifPort || 0), mainStream, subStream, authRequired: authReq, warning: warn, probedIp: ip, probedUser: username,
          capabilities: normCapabilities(res.capabilities), camName: cleanCamDisplayName(res.name || `${res.brand || "Camera"} ${ip.split(".").slice(-1)[0] || ""}`.trim()), location: res.location || "Local LAN",
        };
        state.ipIdentified = idObj;
        if (!silent) toast(authReq || !mainStream ? `Camera at ${ip} requires valid credentials` : `Identified ${idObj.camName} (${idObj.model}) at ${ip}`, authReq || !mainStream ? "warn" : "live");
        return idObj;
      } catch (err) { if (err?.name !== "AbortError") state.ipProbeError = err.message; return null; }
      finally { state.ipProbing = false; renderAddCameraModal(); const p = $("ip-probe-pass"); if (p && password) p.value = password; }
    };

    const inputMap = { "discover-subnet-input": (v) => { state.lanScanSubnet = v; lsSet("sauron-scan-subnet", v.trim()); }, "lan-cred-user": (v) => { state.lanCredUser = v; }, "ip-probe-addr": (v) => { state.ipProbeAddr = v; }, "ip-probe-user": (v) => { state.ipProbeUser = v; }, "ip-cam-name": (v) => { if (state.ipIdentified) state.ipIdentified.camName = v; }, "ip-cam-loc": (v) => { if (state.ipIdentified) state.ipIdentified.location = v; }, "man-cam-name": (v) => { state.manCamName = v; }, "man-cam-loc": (v) => { state.manCamLoc = v; }, "man-cam-rtsp": (v) => { state.manCamRtsp = v; }, "man-cam-sub": (v) => { state.manCamSub = v; } };
    modal.oninput = (e) => { if (inputMap[e.target.id]) inputMap[e.target.id](e.target.value); };
    modal.onkeydown = (e) => {
      if (e.key !== "Enter") return;
      if ((e.target.id === "discover-subnet-input" || e.target.id === "lan-cred-pass") && !state.lanScanning) runLanDiscovery();
      else if (["ip-probe-addr", "ip-probe-user", "ip-probe-pass"].includes(e.target.id) && !state.ipProbing) runIpIdentify(false);
    };
    modal.onclick = async (e) => {
      const tab = e.target.closest("[data-addcam-tab]"); if (tab) { state.addCamTab = tab.dataset.addcamTab; return renderAddCameraModal(); }
      const addD = e.target.closest("[data-add-disc]");
      if (addD) {
        const it = state.lanDiscovered.find((d) => d.id === addD.dataset.addDisc); if (!it || it.added) return;
        try { await submitNewCameraToServer(buildCameraPayload(it, { username: state.lanCredUser.trim(), password: String($("lan-cred-pass")?.value || "") })); it.added = true; renderAddCameraModal(); toast(`Added ${it.name}`, "live"); }
        catch (err) { toast(`Add failed: ${err.message}`, "warn"); }
        return;
      }
      const btn = e.target.closest("button"); if (!btn?.id) return;
      if (btn.id === "btn-addcam-close") return closeAddCameraModal();
      if (btn.id === "btn-scan-lan") return runLanDiscovery();
      if (btn.id === "btn-identify-ip") return runIpIdentify(false);
      if (btn.id === "btn-add-all-disc") {
        const toAdd = state.lanDiscovered.filter((d) => !d.added); if (!toAdd.length) return;
        btn.disabled = true;
        const creds = { username: state.lanCredUser.trim(), password: String($("lan-cred-pass")?.value || "") }, addedIds = [], bulkErrors = [];
        let addedCount = 0;
        try {
          const bulk = await api.post("/api/v1/cameras/bulk", { cameras: toAdd.map((it) => buildCameraPayload(it, creds)) }, { timeoutMs: 60000 });
          const created = Array.isArray(bulk?.created) ? bulk.created : Array.isArray(bulk?.cameras) ? bulk.cameras : Array.isArray(bulk) ? bulk : [];
          if (Array.isArray(bulk?.errors)) bulk.errors.filter(Boolean).forEach((e) => bulkErrors.push(String(e)));
          const createdIps = new Set(), createdNames = new Set();
          created.forEach((c) => {
            if (c?.id) addedIds.push(c.id);
            if (c?.ip) createdIps.add(String(c.ip).trim());
            if (c?.name) createdNames.add(String(c.name).trim());
          });
          toAdd.forEach((it) => {
            const nm = String(it.camName || it.name || it.model || "Camera").trim();
            if ((it.ip && createdIps.has(String(it.ip).trim())) || (nm && createdNames.has(nm))) it.added = true;
          });
          addedCount = created.length;
        } catch (bulkErr) {
          bulkErrors.push(bulkErr ? bulkErr.message : "Bulk add failed");
        }
        if (addedCount > 0) await finalizeAddedCameras(addedIds);
        renderAddCameraModal();
        if (addedCount > 0) toast(`Added ${addedCount} camera${addedCount === 1 ? "" : "s"} to Sauron`, "live");
        if (bulkErrors.length) toast(`${bulkErrors.length} camera${bulkErrors.length === 1 ? "" : "s"} failed: ${bulkErrors[0]}`, "warn");
      } else if (btn.id === "btn-add-ip-cam") {
        if (!state.ipIdentified || state.ipProbing) return;
        const ip = state.ipProbeAddr.trim(), user = state.ipProbeUser.trim(), pass = String($("ip-probe-pass")?.value || "");
        let info = state.ipIdentified;
        if (info.authRequired || !info.mainStream || info.probedIp !== ip || info.probedUser !== user) { info = await runIpIdentify(true); if (!info) return; }
        if (info.authRequired || !info.mainStream) { state.ipProbeError = info.warning || "Camera requires valid credentials."; return renderAddCameraModal(); }
        try { await submitNewCameraToServer(buildCameraPayload(info, { username: user, password: pass })); const nm = info.camName; state.ipProbeAddr = ""; closeAddCameraModal(); toast(`Added "${nm}"`, "live"); }
        catch (err) { state.ipProbeError = err.message; renderAddCameraModal(); }
      } else if (btn.id === "btn-test-stream") {
        const url = state.manCamRtsp.trim();
        if (!/^(rtsp|rtsps|onvif|http|https):\/\/.+/i.test(url)) { state.manTestStatus = { ok: false, msg: "Enter a valid rtsp:// or onvif:// stream URL." }; return renderAddCameraModal(); }
        state.manTesting = true; state.manTestStatus = null; renderAddCameraModal();
        try {
          const res = await api.post("/api/v1/cameras/test-stream", { url }, { timeoutMs: 25000 });
          state.manTestStatus = res && res.ok === false ? { ok: false, msg: res.error || "Stream probe failed." } : { ok: true, msg: `Stream OK • ${res.codec || "H.264"} ${res.width && res.height ? `${res.width}×${res.height}` : "Video OK"}${res.fps ? ` @ ${Math.round(Number(res.fps))}fps` : ""}${res.audio ? ` • Audio: ${res.audioCodec || "Yes"}` : ""}${res.latencyMs ? ` • ${res.latencyMs}ms` : ""} • Zero-Transcode Ready` };
          if (state.manTestStatus.ok) toast("Stream verified via ffprobe", "live");
        } catch (err) { state.manTestStatus = { ok: false, msg: err.message }; } finally { state.manTesting = false; renderAddCameraModal(); }
      } else if (btn.id === "btn-add-manual-cam") {
        const name = state.manCamName.trim(), url = state.manCamRtsp.trim();
        if (!name || !/^(rtsp|rtsps|onvif|http|https):\/\/.+/i.test(url)) { state.manTestStatus = { ok: false, msg: "Camera name and valid rtsp:// or onvif:// URL required." }; return renderAddCameraModal(); }
        const onvif = /^onvif:/i.test(url);
        try { await submitNewCameraToServer({ name, location: state.manCamLoc.trim() || "Local LAN", mainUrl: url, subUrl: state.manCamSub.trim() || "", capabilities: { onvifMotion: onvif, onvifEncoderControl: onvif } }); state.manCamName = state.manCamLoc = state.manCamRtsp = state.manCamSub = ""; state.manTestStatus = null; closeAddCameraModal(); toast(`Added "${name}"`, "live"); }
        catch (err) { state.manTestStatus = { ok: false, msg: err.message }; renderAddCameraModal(); }
      }
    };
  }

  // --- From -> To Clip Export Modal (In-Place Slider Updates) ---
  function openExportModal(ctx) { state.exportCtx = ctx; state.exportRunning = false; state.exportResult = state.exportError = null; $("export-modal-backdrop").classList.remove("hidden"); renderExportModal(); }
  function closeExportModal() { state.exportCtx = null; state.exportRunning = false; $("export-modal-backdrop").classList.add("hidden"); }
  function computeExportMeta(ctx) {
    ctx.startSec = clamp(Math.round(ctx.startSec), 0, 86394); ctx.endSec = clamp(Math.round(ctx.endSec), ctx.startSec + 5, 86399); ctx.durationSec = ctx.endSec - ctx.startSec;
    const dateIso = ctx.dateIso || todayIso(), datePretty = ctx.datePretty || makeDayMeta(dateIso).prettyDate, fromClock = secToClock12(ctx.startSec), toClock = secToClock12(ctx.endSec);
    return { dateIso, datePretty, fromClock, toClock, estMb: Math.max(1, (ctx.sizeMb || 18) * (ctx.durationSec / 30)).toFixed(1), fileName: `${String(ctx.cameraName || "Camera").replace(/[^a-zA-Z0-9]+/g, "")}_${dateIso}_${secToFile24(ctx.startSec)}_to_${secToFile24(ctx.endSec)}.mp4` };
  }
  function syncExportTimeFieldsDom() {
    const ctx = state.exportCtx; if (!ctx) return;
    const m = computeExportMeta(ctx);
    const wr = $("exp-wall-range"); if (wr) wr.textContent = `${m.datePretty} • ${m.fromClock} → ${m.toClock} (${ctx.durationSec}s • ~${m.estMb} MB)`;
    const fn = $("exp-filename"); if (fn) { fn.textContent = m.fileName; fn.title = m.fileName; }
    const ft = $("exp-from-time"), tt = $("exp-to-time"), dv = $("exp-dur-val"), sl = $("exp-dur");
    if (ft) ft.textContent = m.fromClock; if (tt) tt.textContent = m.toClock; if (dv) dv.textContent = `${ctx.durationSec}s`;
    if (sl && document.activeElement !== sl) sl.value = String(Math.min(300, ctx.durationSec));
  }
  function renderExportModal() {
    const modal = $("export-modal"), ctx = state.exportCtx; if (!modal || !ctx) return;
    const m = computeExportMeta(ctx), expPath = state.storage.exportDirectory || "/data/saved", safeThumb = safeAssetUrl(ctx.thumbnail, ""), safeDl = safeAssetUrl(state.exportResult?.downloadUrl, "");
    modal.innerHTML = `<div class="modal-head"><div class="min0"><div style="font-size:15.5px;font-weight:700">Save Video Clip</div><div class="mono t-primary mt-xs" id="exp-wall-range" style="font-size:11.5px">${esc(m.datePretty)} • ${esc(m.fromClock)} → ${esc(m.toClock)} (${ctx.durationSec}s • ~${m.estMb} MB)</div></div><button class="tile-act-btn quiet" id="btn-exp-close">${ICONS.close}</button></div>
      <div class="modal-body">
        <div class="row-md"><img class="exp-thumb" src="${esc(safeThumb)}" alt="" decoding="async" /><div class="col-xs f1"><strong style="font-size:13px">${esc(ctx.cameraName)}</strong><div class="mono t-xxs trunc" id="exp-filename" title="${esc(m.fileName)}">${esc(m.fileName)}</div><div class="row mt-xs"><span class="t-xs" style="color:var(--v-text-2);white-space:nowrap">Length</span><input type="range" class="slider" id="exp-dur" min="5" max="300" value="${Math.min(300, ctx.durationSec)}" /><strong class="mono" id="exp-dur-val" style="font-size:11.5px;white-space:nowrap">${ctx.durationSec}s</strong></div></div></div>
        <div class="form-grid-2">
          <div class="row-item compact"><div class="min0"><div class="t-xxs" style="text-transform:uppercase;letter-spacing:0.04em">From</div><strong class="mono" id="exp-from-time" style="font-size:12px">${esc(m.fromClock)}</strong></div><div class="row-xs shrink0"><button class="btn btn-xs" data-exp-adj="start:-5">−5s</button><button class="btn btn-xs" data-exp-adj="start:5">+5s</button></div></div>
          <div class="row-item compact"><div class="min0"><div class="t-xxs" style="text-transform:uppercase;letter-spacing:0.04em">To</div><strong class="mono" id="exp-to-time" style="font-size:12px">${esc(m.toClock)}</strong></div><div class="row-xs shrink0"><button class="btn btn-xs" data-exp-adj="end:-5">−5s</button><button class="btn btn-xs" data-exp-adj="end:5">+5s</button></div></div>
        </div>
        <div class="col-sm">
          <button class="dest-option ${state.exportDest === "computer" ? "selected" : ""}" data-edest="computer"><div><strong style="font-size:13px">Download MP4 to Computer</strong><div class="t-xs" style="color:var(--v-text-2)">Zero-copy ffmpeg -c copy trim &amp; immediate browser download</div></div><span class="badge-pill primary">Instant</span></button>
          <button class="dest-option ${state.exportDest === "storage" ? "selected" : ""}" data-edest="storage"><div><strong style="font-size:13px">Save to NVR Protected Folder</strong><div class="mono t-xs" style="color:var(--v-text-2)">${esc(expPath)} (immune to auto-pruning)</div></div><span class="badge-pill live">Protected</span></button>
        </div>
        ${state.exportError ? `<div class="t-err">${esc(state.exportError)}</div>` : ""}
        ${state.exportResult ? `<div class="row-item exp-ok-box"><strong class="t-live" style="font-size:12.5px">Clip Ready: ${esc(state.exportResult.filename || m.fileName)}</strong><div class="mono t-xs" style="color:var(--v-text-2)">${state.exportResult.sizeBytes ? `${formatBytes(state.exportResult.sizeBytes)} • ` : ""}${esc(state.exportResult.savedPath || expPath)}</div>${safeDl ? `<a href="${esc(safeDl)}" download class="btn btn-sm btn-primary mt-xs">${ICONS.download} Download MP4 Again</a>` : ""}</div>` : ""}
      </div>
      <div class="modal-foot"><button class="btn btn-sm" id="btn-exp-cancel">Close</button><button class="btn btn-sm btn-primary" id="btn-exp-go" ${state.exportRunning ? "disabled" : ""}>${ICONS.download} ${state.exportRunning ? "Exporting..." : "Save Clip"}</button></div>`;
    if (state.exportRunning) modal.querySelectorAll("[data-edest], [data-exp-adj], #exp-dur").forEach(el => { el.disabled = true; });
    $("exp-dur")?.addEventListener("input", (e) => { ctx.endSec = Math.min(86399, ctx.startSec + clamp(Number(e.target.value), 5, 300)); syncExportTimeFieldsDom(); });
    modal.onclick = async (e) => {
      const dest = e.target.closest("[data-edest]"); if (dest) { state.exportDest = dest.dataset.edest; return modal.querySelectorAll("[data-edest]").forEach((b) => b.classList.toggle("selected", b.dataset.edest === state.exportDest)); }
      const adj = e.target.closest("[data-exp-adj]");
      if (adj) { const [w, ds] = adj.dataset.expAdj.split(":"), d = Number(ds); if (w === "start") ctx.startSec = clamp(ctx.startSec + d, 0, ctx.endSec - 5); else ctx.endSec = clamp(ctx.endSec + d, ctx.startSec + 5, 86399); return syncExportTimeFieldsDom(); }
      const btn = e.target.closest("button"); if (!btn?.id) return;
      if (btn.id === "btn-exp-close" || btn.id === "btn-exp-cancel") closeExportModal();
      else if (btn.id === "btn-exp-go" && !state.exportRunning) {
        state.exportRunning = true; state.exportError = state.exportResult = null; renderExportModal();
        const cm = computeExportMeta(ctx), destination = state.exportDest;
        try {
          const res = await api.post("/api/v1/export", { cameraId: ctx.cameraId, date: cm.dateIso, startSec: ctx.startSec, endSec: ctx.endSec, destination }, { timeoutMs: 120000 });
          if (state.exportCtx === ctx) state.exportResult = res || { filename: cm.fileName, savedPath: expPath };
          toast(`Clip exported (${cm.fromClock} → ${cm.toClock})`, "live");
          const dl = safeAssetUrl(res?.downloadUrl, "");
          if (destination === "computer" && dl) { const a = document.createElement("a"); a.href = dl; a.download = res.filename || cm.fileName; document.body.appendChild(a); a.click(); a.remove(); }
        } catch (err) {
          if (state.exportCtx === ctx) state.exportError = err.message; else toast(`Export failed: ${err.message}`, "warn");
        } finally { if (state.exportCtx === ctx) { state.exportRunning = false; renderExportModal(); } }
      }
    };
  }

  // --- Theme, 24/7 Visibility Lifecycle, Background Poll & Global Shortcuts ---
  function applyTheme(theme, persist = true) {
    state.theme = theme === "light" ? "light" : "dark";
    document.documentElement.setAttribute("data-theme", state.theme);
    if (persist) lsSet("sauron-theme", state.theme);
    const ic = $("rail-theme-icon"); if (ic) ic.innerHTML = state.theme === "dark" ? ICONS.moon : ICONS.sun;
  }
  let calendarDate = todayIso();
  function tickLiveTimelineAutoAdvance() {
    if (document.hidden || state.view !== "cameras" || !state.cameras.length || state.scrubbing) return;
    const nowIso = todayIso();
    if (calendarDate !== nowIso) {
      calendarDate = nowIso;
      applyRecordedDaysList(state.recordedDays);
      if (!state.isLive || state.timelineManualPan) { syncBottomChromeDom(); refreshTimelineTrackDom(); }
    }
    if (!state.isLive) return;
    const nowSec = currentSecOfDay(), selDay = getSelectedDay();
    if (state.selectedDateIso !== nowIso) {
      if (state.timelineManualPan) return;
      state.selectedDateIso = nowIso; ensureRecordedDay(nowIso); state.playheadSec = nowSec;
      const sp = getActiveTimelineSpanSec();
      state.timelineWinStartSec = sp >= 86400 ? 0 : Math.floor(nowSec / sp) * sp;
      syncBottomChromeDom(); refreshTimelineTrackDom(); return refreshTimelineAsync();
    }
    state.playheadSec = nowSec;
    const win = getAnchoredTimelineWindow(selDay);
    if (!state.timelineManualPan && win.spanSec < 86400 && nowSec >= win.endSec) {
      const ns = centerWinStartSec(nowSec);
      if (ns !== win.startSec) { state.timelineWinStartSec = ns; return refreshTimelineTrackDom(); }
    }
    if (camStage.railEl && !state.timelineHidden) {
      positionPlayheadGpu(state.playheadSec, win, selDay);
      const nb = $("btn-tl-win-next"); if (nb) nb.disabled = !canPanTimelineNext(win, selDay);
    }
  }

  function refreshBackground(force = false) {
    if (document.hidden || state.view !== "cameras" || !state.booted || state.bootError || state.scrubbing) return;
    refreshCameraHealth();
    const healthy = sseSource?.readyState === 1 && Date.now() - lastHeartbeatAt < 60000;
    if (force || !etagByKey.has("timeline") || (getSelectedDay().isToday && (!healthy || heartbeat?.segmentsRev == null))) refreshTimelineAsync();
    if (!healthy) { fetchLayoutPrefs(true); fetchRecordedDays().catch(() => {}); }
  }
  function startBackgroundRefresh() {
    let hiddenSuspendTimer = null, tabSuspended = false, pausedClip = null;
    setInterval(tickLiveTimelineAutoAdvance, 1000);
    setInterval(refreshBackground, 30000);

    document.addEventListener("visibilitychange", () => {
      if (document.hidden) {
        cancelDrag?.();
        closeEventStream();
        if (state.clipModalCtrl && !$("clip-modal-video")?.paused) {
          pausedClip = state.clipModalCtrl; pausedClip.setSuspended(true);
        }
        if (state.view === "cameras" && !hiddenSuspendTimer) {
          hiddenSuspendTimer = setTimeout(() => {
            hiddenSuspendTimer = null;
            if (document.hidden && window.SauronStreamPlayer) { tabSuspended = true; window.SauronStreamPlayer.setGroupSuspended("grid", true); }
          }, 30000);
        }
      } else {
        if (hiddenSuspendTimer) { clearTimeout(hiddenSuspendTimer); hiddenSuspendTimer = null; }
        if (pausedClip && state.clipModalCtrl === pausedClip) pausedClip.setSuspended(false);
        pausedClip = null;
        if (!state.booted || state.bootError || booting) return bootstrap();
        connectEventStream();
        if (state.view === "cameras" && window.SauronStreamPlayer) {
          if (tabSuspended) {
            tabSuspended = false;
            camStage.tiles.forEach((e) => {
              if (!e.parked) { e.ctrl?.setSuspended?.(false); e.upgradeCtrl?.setSuspended?.(false); }
            });
          }
          else window.SauronStreamPlayer.catchUpGroup("grid");
          tickLiveTimelineAutoAdvance();
          refreshBackground(true);
        }
      }
    });
  }

  function wireGlobal() {
    document.addEventListener("error", (e) => {
      if (e.target?.matches?.("img[data-hide-on-error]")) e.target.style.display = "none";
    }, true);

    $("btn-rail-home")?.addEventListener("click", () => setView("cameras"));
    document.querySelectorAll(".rail-btn[data-view]").forEach((b) => b.addEventListener("click", () => setView(b.dataset.view)));
    $("btn-rail-diagnostics")?.addEventListener("click", () => togglePerfDrawer());
    $("btn-rail-theme")?.addEventListener("click", () => { const n = state.theme === "dark" ? "light" : "dark"; applyTheme(n); toast(n === "dark" ? "Obsidian Cinema" : "Daylight Studio"); });
    window.addEventListener("resize", () => {
      if (state.view === "cameras" && camStage.railEl) {
        updateCachedRailRect();
        const d = getSelectedDay(); positionPlayheadGpu(state.playheadSec, camStage.railEl._tlWin || getAnchoredTimelineWindow(d), d);
      }
    });
    $("clip-modal-backdrop")?.addEventListener("click", (e) => { if (e.target.id === "clip-modal-backdrop") closeClipModal(); });
    $("export-modal-backdrop")?.addEventListener("click", (e) => { if (e.target.id === "export-modal-backdrop") closeExportModal(); });
    $("add-cam-modal-backdrop")?.addEventListener("click", (e) => { if (e.target.id === "add-cam-modal-backdrop") closeAddCameraModal(); });
    document.addEventListener("click", (e) => {
      if (state.pickerOpen && !e.target.closest("#cam-picker-popover, #btn-cam-picker")) { state.pickerOpen = false; syncCamerasPopoverDom(); }
      if (state.calendarOpen && !e.target.closest("#date-nav-group")) { state.calendarOpen = false; syncCalendarPopoverDom(); }
    });
    document.addEventListener("keydown", (e) => {
      const inInput = ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement?.tagName);
      if (e.key === "Escape") {
        if (perfDrawerOpen) return togglePerfDrawer(false);
        if (state.addCamOpen) return closeAddCameraModal();
        if (state.exportCtx) return closeExportModal();
        if (state.previewEventId) return closeClipModal();
        if (state.pickerOpen) { state.pickerOpen = false; return syncCamerasPopoverDom(); }
        if (state.calendarOpen) { state.calendarOpen = false; return syncCalendarPopoverDom(); }
        if (state.view !== "cameras") return;
        if (cancelDrag) return cancelDrag();
        if (isSolo() && getZoom(state.selectedCameras[0]).scale > 1.05) return resetZoom(state.selectedCameras[0]);
        if (state.fullscreen) { state.fullscreen = false; return syncFullscreenDom(); }
        if (state.eventFocus) return exitEventFocus();
        if (state.layoutTarget !== state.preferredGrid) return returnToWall();
        return;
      }
      if (inInput) return;
      if (e.key === " " && e.target.closest?.("button")) return;
      if ((e.key === "ArrowLeft" || e.key === "ArrowRight") && state.view === "cameras" && isSolo() &&
          !e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && !e.defaultPrevented && !e.target.closest?.("#tl-ev-layer") &&
          !state.pickerOpen && !state.calendarOpen && !state.exportCtx && !state.addCamOpen && !state.previewEventId && !perfDrawerOpen) {
        e.preventDefault(); return stepSolo(e.key === "ArrowRight" ? 1 : -1);
      }
      if (e.shiftKey && e.key.toLowerCase() === "d") { e.preventDefault(); return togglePerfDrawer(); }
      const k = e.key.toLowerCase();
      if (k === "1") setView("cameras");
      else if (k === "2" || k === "/") { e.preventDefault(); setView("search"); setTimeout(() => $("search-input")?.focus(), 20); }
      else if (k === "3") setView("settings");
      else if (k === "a" && state.view === "cameras" && hostSupportsLocalAi()) { state.showAiBoxes = !state.showAiBoxes; syncAiOverlayDom(); }
      else if (k === "m" && state.view === "cameras" && isSolo()) toggleSingleAudio();
      else if (k === "t" && state.view === "cameras") { state.timelineHidden = !state.timelineHidden; syncTimelineHiddenDom(); }
      else if (k === "f" && state.view === "cameras") { state.fullscreen = !state.fullscreen; syncFullscreenDom(); }
      else if (e.key === "," && state.view === "cameras") { e.preventDefault(); stepFrame(-1); }
      else if (e.key === "." && state.view === "cameras") { e.preventDefault(); stepFrame(1); }
      else if (e.key === " " && state.view === "cameras") { e.preventDefault(); $("btn-tl-play")?.click(); }
    });
  }

  applyTheme(lsGet("sauron-theme", "dark"), false);
  syncVersionBadgesDom();
  wireGlobal();
  render();
  bootstrap();
  startBackgroundRefresh();
})();
