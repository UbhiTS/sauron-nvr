/* Sauron live camera controls. The AudioWorklet loads this same local script. */
(() => {
  "use strict";
  if (typeof AudioWorkletProcessor !== "undefined") {
    registerProcessor("sauron-mic", class extends AudioWorkletProcessor {
      constructor(options) {
        super();
        this.gain = 10 ** ((options?.processorOptions?.boostDb ?? 12) / 20);
      }
      // Average over each output sample interval, preserving phase across render blocks.
      ratio = sampleRate / 16000;
      remaining = this.ratio;
      sum = 0;
      frame = new DataView(new ArrayBuffer(640));
      offset = 0;
      process(inputs) {
        const samples = inputs[0][0];
        if (!samples) return true;
        for (const sample of samples) {
          let left = 1;
          while (left > 1e-7) {
            const used = Math.min(left, this.remaining);
            left -= used;
            this.sum += sample * used;
            this.remaining -= used;
            if (this.remaining > 1e-7) continue;
            let value = this.sum / this.ratio;
            if (this.gain !== 1) {
              value *= this.gain;
              // Soft-limit above 75% toward 98% of full scale, without lookahead.
              const excess = Math.abs(value) - 0.75;
              if (excess > 0) value = Math.sign(value) * (0.75 + 0.23 * excess / (0.23 + excess));
            }
            const pcm = Math.round(value * 32768);
            this.frame.setInt16(this.offset, Math.max(-32768, Math.min(32767, pcm)), true);
            this.offset += 2;
            if (this.offset === 640) {
              this.port.postMessage(this.frame.buffer, [this.frame.buffer]);
              this.frame = new DataView(new ArrayBuffer(640));
              this.offset = 0;
            }
            this.sum = 0;
            this.remaining = this.ratio;
          }
        }
        return true;
      }
    });
    return;
  }

  const moduleURL = document.currentScript.src;
  const icons = {
    talk: '<rect x="9" y="2" width="6" height="13" rx="3"/><path d="M5 10v2a7 7 0 0 0 14 0v-2M12 19v3"/>',
    light: '<path d="M9 16c0-4-4-4-4-8a7 7 0 1 1 14 0c0 4-4 4-4 8zM9 19h6M11 22h2"/>',
    siren: '<path d="M5 17v-4a7 7 0 0 1 14 0v4M3 17h18v4H3zM12 1v2M3 5l2 2M21 5l-2 2M9 13a3 3 0 0 1 3-3"/>',
  };
  const labels = { talk: "Start talking", light: "Light", siren: "Siren" };
  const stopTracks = stream => stream?.getTracks().forEach(t => t.stop());
  function talkSocket(path) {
    const url = new URL(path, location.href);
    url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
    return new WebSocket(url);
  }

  const canCapture = () => !!(window.isSecureContext && navigator.mediaDevices?.getUserMedia &&
    window.AudioContext && window.AudioWorkletNode && document.featurePolicy?.allowsFeature("microphone") !== false);

  window.SauronCameraControls = (host, { id, name, audioEnabled, controls }, api, toast, onAudioChange, toggleSpeaker, boostDb) => {
    const path = "/api/v1/cameras/" + encodeURIComponent(id);
    const events = new AbortController(), { signal } = events;
    const buttons = {};
    const pulses = new Map();
    const devices = navigator.mediaDevices;
    let caps = controls, speaker, input = false, output = !devices?.enumerateDevices;
    let permission, scan = 0;
    let mic, intro, touchTimer, revealOnly;
    const stage = host.parentElement;
    function reveal(el, visible, fading) {
      el.classList.remove(fading);
      el.classList.add(visible);
      let timer = setTimeout(() => {
        el.classList.replace(visible, fading);
        timer = setTimeout(() => el.classList.remove(fading), 1500);
      }, 1500);
      return () => clearTimeout(timer);
    }
    function firstFrame() {
      if (intro || signal.aborted) return;
      host.classList.add("is-ready");
      intro = reveal(stage, "solo-intro", "solo-fade");
    }
    // A tap on the faded strip reveals it. Only a visible button can start an action.
    host.addEventListener("pointerdown", e => {
      revealOnly = e.pointerType === "touch" && !stage.classList.contains("solo-intro") &&
        !host.classList.contains("touch-open") && !mic && !pulses.size;
      if (e.pointerType !== "touch") return;
      if (revealOnly) {
        e.preventDefault();
        e.stopPropagation();
      }
      touchTimer?.();
      touchTimer = reveal(host, "touch-open", "touch-fade");
    }, { capture: true, signal });
    host.addEventListener("click", e => {
      if (revealOnly && e.detail) { e.preventDefault(); e.stopPropagation(); }
    }, { capture: true, signal });

    function paint() {
      if (signal.aborted) return;
      host.classList.toggle("is-active", !!mic || pulses.size > 0);
      for (const [kind, button] of Object.entries(buttons)) {
        const pulse = pulses.get(kind), talking = kind === "talk", active = talking ? !!mic : !!pulse;
        button.disabled = !!pulse?.stopping;
        button.classList.toggle("is-connecting", talking && !!mic && !mic.ready);
        button.setAttribute("aria-pressed", String(active));
        button.title = !active ? labels[kind] : talking ? (mic.ready ? "Stop talking" : "Cancel talk connection")
          : (pulse.stopping ? "Stopping " : "Stop ") + kind;
        button.setAttribute("aria-label", button.title);
      }
    }

    function release(reason) {
      if (!mic) return;
      const m = mic;
      mic = null;
      clearTimeout(m.timer);
      stopTracks(m.stream);
      m.node?.disconnect();
      m.node?.port.close();
      m.context?.close().catch(() => {});
      if (m.socket) { m.socket.onmessage = m.socket.onerror = m.socket.onclose = null; m.socket.close(); }
      onAudioChange?.();
      paint();
      if (reason) toast(reason, "warn");
    }

    async function toggleTalk() {
      if (mic) return release();
      if (signal.aborted || document.hidden || !input || !canCapture()) return;
      const m = mic = {};
      onAudioChange?.();
      paint();
      const fail = message => { if (m === mic) release(message); };
      m.timer = setTimeout(() => fail("Talk stopped after 30 seconds."), 30000);
      try {
        const context = m.context = new AudioContext();
        await Promise.all([
          context.resume(),
          context.audioWorklet.addModule(moduleURL),
          navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 } }).then(stream => {
            if (m !== mic) return stopTracks(stream);
            m.stream = stream;
            stream.getAudioTracks()[0].onended = () => {
              if (m !== mic) return;
              release("Microphone disconnected.");
              refreshDevices();
            };
          }),
        ]);
        if (m !== mic) return;
        const node = m.node = new AudioWorkletNode(context, "sauron-mic", {
          channelCount: 1, channelCountMode: "explicit", processorOptions: { boostDb },
        });
        node.onprocessorerror = () => fail("Microphone processing stopped.");
        const ws = m.socket = talkSocket(path + "/talk");
        ws.onerror = ws.onclose = () => fail("Talk connection closed.");
        ws.onmessage = event => {
          if (m !== mic) return;
          let reply;
          try { reply = JSON.parse(event.data); } catch { /* invalid response */ }
          if (reply?.ready !== true || reply.error) return fail("Camera unavailable for talk.");
          if (m.ready) return;
          try {
            node.port.onmessage = ({ data }) => {
              if (m === mic && ws.readyState === WebSocket.OPEN && ws.bufferedAmount < 3200) ws.send(data);
            };
            // The worklet writes no audio to its output. Do not monitor the microphone.
            context.createMediaStreamSource(m.stream).connect(node).connect(context.destination);
            m.ready = true;
            paint();
          } catch { fail("Could not connect your microphone."); }
        };
      } catch (error) {
        if (m !== mic) return;
        fail(error.name === "NotAllowedError" ? "Allow microphone access to talk." : "Could not start your microphone.");
        if (error.name === "NotFoundError" || error.name === "NotAllowedError") {
          input = false;
          syncControls();
        }
      }
    }

    function clearPulse(p) {
      clearTimeout(p.timer);
      if (pulses.get(p.kind) === p) {
        pulses.delete(p.kind);
        paint();
      }
    }

    async function stopPulse(p) {
      if (p.stopping) return;
      p.stopping = true;
      paint();
      clearTimeout(p.timer);
      try {
        // Queue stop behind start, including a fast click or a camera change mid-request.
        if (await p.start) await api.post(path + "/deterrence", { kind: p.kind, active: false }, { timeoutMs: 7000 });
      } catch { toast("Could not confirm " + p.kind + " stopped on " + name + ".", "warn"); }
      clearPulse(p);
    }

    function activate(kind) {
      if (signal.aborted || document.hidden) return;
      const current = pulses.get(kind);
      if (current) return stopPulse(current);
      const p = { kind };
      pulses.set(kind, p);
      paint();
      // The server owns the deadline. A stale automatic Off could stop someone else's activation.
      p.timer = setTimeout(() => clearPulse(p), 10000);
      p.start = api.post(path + "/deterrence", { kind, active: true }, { timeoutMs: 4000 }).then(() => true, err => {
        toast(err.status === 409 ? labels[kind] + " already in use." : "Could not confirm " + kind + " activation on " + name + ".", "warn");
        clearPulse(p);
        return false;
      });
    }

    function stop() { release(); pulses.forEach(stopPulse); }
    function syncControls() {
      if (signal.aborted) return;
      if (audioEnabled && output && !speaker) {
        speaker = document.createElement("button");
        speaker.id = "solo-speaker";
        speaker.dataset.kind = "speaker";
        speaker.onclick = toggleSpeaker;
        host.prepend(speaker);
      } else if (speaker && !output) {
        speaker.remove();
        speaker = null;
      }
      if (!input && buttons.talk) {
        buttons.talk.remove();
        delete buttons.talk;
        release("Microphone unavailable.");
      }
      for (const kind of Object.keys(labels)) {
        if (buttons[kind] || caps?.[kind] !== true || (kind === "talk" && !input)) continue;
        const button = buttons[kind] = document.createElement("button");
        button.dataset.kind = kind;
        button.innerHTML = '<svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">' + icons[kind] + '</svg>';
        button.onkeydown = e => { if (e.repeat && e.key === "Enter") e.preventDefault(); };
        button.onclick = kind === "talk" ? toggleTalk : () => activate(kind);
        if (kind === "talk") host.insertBefore(button, buttons.light || buttons.siren || null);
        else host.appendChild(button);
      }
      paint();
    }
    // Discovery must never request capture. Ignore late scans after switching cameras.
    async function refreshDevices() {
      if (signal.aborted || document.hidden || !devices?.enumerateDevices) return;
      const request = ++scan;
      let list;
      try { list = await devices.enumerateDevices(); } catch { /* Keep default playback if enumeration is blocked. */ }
      if (signal.aborted || request !== scan) return;
      const previousOutput = output;
      input = canCapture() && permission?.state !== "denied" && !!list?.some(d => d.kind === "audioinput");
      // A browser may allow default playback while withholding its output list.
      const hiddenOutputs = !("setSinkId" in HTMLMediaElement.prototype) ||
        (devices.selectAudioOutput && list?.every(d => d.deviceId === "" && d.label === ""));
      output = !list || list.some(d => d.kind === "audiooutput") ||
        (!!hiddenOutputs && list.length > 0);
      syncControls();
      if (audioEnabled && output !== previousOutput) onAudioChange?.();
    }
    syncControls();
    if (!controls) api.get(path + "/controls", { abortKey: "camera-controls", silentNetError: true, timeoutMs: 5000 })
      .then(result => { caps = result; syncControls(); }).catch(() => {}); // Legacy recorders may lack the endpoint.
    if (audioEnabled || !controls || controls.talk) {
      devices?.addEventListener?.("devicechange", refreshDevices, { signal });
      if ((!controls || controls.talk) && canCapture() && navigator.permissions?.query) {
        navigator.permissions.query({ name: "microphone" }).then(status => {
          if (signal.aborted) return;
          permission = status;
          status.addEventListener("change", refreshDevices, { signal });
          if (status.state === "denied") refreshDevices();
        }).catch(() => {}); // Microphone permission queries are optional.
      }
      refreshDevices();
    }
    window.addEventListener("blur", () => release(), { signal });
    window.addEventListener("pagehide", stop, { signal });
    document.addEventListener("visibilitychange", () => { if (document.hidden) stop(); else refreshDevices(); }, { signal });
    return {
      id, name, audioEnabled, controls, firstFrame, get talking() { return !!mic; },
      get hasOutput() { return output; },
      destroy() {
        events.abort(); stop(); intro?.(); touchTimer?.();
        stage.classList.remove("solo-intro", "solo-fade");
        host.classList.remove("is-ready", "touch-open", "touch-fade", "is-active");
        host.replaceChildren();
      },
    };
  };

  // Check the authenticated socket and processor without requesting a microphone.
  window.SauronCameraControls.checkConnection = async () => {
    await new Promise((resolve, reject) => {
      const ws = talkSocket("/api/v1/system/control-proxy/test");
      const timer = setTimeout(() => finish(false), 6000);
      function finish(ready) {
        clearTimeout(timer);
        ws.onmessage = ws.onerror = ws.onclose = null;
        ws.close();
        if (ready) resolve(); else reject();
      }
      ws.onerror = ws.onclose = () => finish(false);
      ws.onmessage = e => {
        let ready = false;
        try { ready = JSON.parse(e.data)?.ready === true; } catch {}
        finish(ready);
      };
    });
    if (!canCapture())
      return "Talk connection verified. This browser or site blocks microphone access.";
    let context;
    try {
      context = new AudioContext();
      await context.audioWorklet.addModule(moduleURL);
      const node = new AudioWorkletNode(context, "sauron-mic");
      node.port.close();
      node.disconnect();
    } catch { return "Talk connection verified. This browser could not load the audio processor."; }
    finally { await context?.close().catch(() => {}); }
    return "Secure Talk connection and audio processor verified. Microphone permission is checked when you tap Talk.";
  };
})();
