/* ============================================================================
   Kernus Cinema Assets — Glossy 3D Bots, Libraries.dev ThinkingOrb & Cute Synth
   ============================================================================ */

export const KERNUS_BOTS = {
  sentinel: { name: 'Sentinel', role: 'OOM & Crash Guard', shape: 'drop',  cTop: '#ff8a65', cMid: '#ff5252', cDark: '#9a1b2f', rim: '#ffd6cc' },
  pulse:    { name: 'Pulse',    role: 'Spike Watcher',     shape: 'star',  cTop: '#fde047', cMid: '#f59e0b', cDark: '#92400e', rim: '#fef9c3' },
  ghost:    { name: 'Ghost',    role: 'Log Archivist',     shape: 'ghost', cTop: '#67e8f9', cMid: '#06b6d4', cDark: '#164e63', rim: '#cffafe' },
  mint:     { name: 'Mint',     role: 'Uptime Keeper',     shape: 'hex',   cTop: '#6ee7b7', cMid: '#10b981', cDark: '#065f46', rim: '#d1fae5' }
};

export class CuteRobotSynth {
  constructor() {
    this.ctx = null;
    this.master = null;
    this.recDest = null;
    this.muted = false;
    this.lastSyllableAt = 0;
  }

  unlock() {
    if (!this.ctx) {
      const AC = window.AudioContext || window.webkitAudioContext;
      if (AC) {
        this.ctx = new AC();
        this.master = this.ctx.createGain();
        this.master.gain.value = 1;
        this.master.connect(this.ctx.destination);
        this.recDest = this.ctx.createMediaStreamDestination();
        this.master.connect(this.recDest);
      }
    }
    if (this.ctx && this.ctx.state === 'suspended') this.ctx.resume().catch(() => {});
  }

  getAudioStream() {
    this.unlock();
    return this.recDest ? this.recDest.stream : null;
  }

  startRecordingClock() {
    this.unlock();
    if (!this.ctx || !this.recDest || this._carrier) return;
    // Continuous ultra-quiet carrier into recDest ONLY (never speakers) so MP4 audio timestamps never drift!
    const osc = this.ctx.createOscillator();
    const g = this.ctx.createGain();
    osc.frequency.value = 20;
    g.gain.value = 0.00001;
    osc.connect(g);
    g.connect(this.recDest);
    osc.start();
    this._carrier = osc;
  }

  stopRecordingClock() {
    if (this._carrier) {
      try { this._carrier.stop(); } catch {}
      this._carrier = null;
    }
  }

  out() { return this.master || this.ctx.destination; }

  setMuted(m) { this.muted = !!m; }

  speakSyllable(mood = 'happy') {
    if (this.muted || !this.ctx) return;
    const now = this.ctx.currentTime;
    if (now - this.lastSyllableAt < 0.055) return;
    this.lastSyllableAt = now;

    const osc = this.ctx.createOscillator();
    const osc2 = this.ctx.createOscillator();
    const filter = this.ctx.createBiquadFilter();
    const gain = this.ctx.createGain();

    const palettes = {
      happy:   [523, 587, 659, 784, 880],
      worried: [380, 415, 440, 466],
      proud:   [659, 784, 987, 1046],
      amazed:  [587, 740, 880, 1174]
    };
    const pool = palettes[mood] || palettes.happy;
    const base = pool[Math.floor(Math.random() * pool.length)] * (0.97 + Math.random() * 0.06);

    osc.type = 'triangle';
    osc2.type = 'sine';
    osc.frequency.setValueAtTime(base, now);
    osc2.frequency.setValueAtTime(base * 1.5, now);

    const endFreq = mood === 'worried' ? base * 0.87 : base * 1.12;
    osc.frequency.exponentialRampToValueAtTime(endFreq, now + 0.055);
    osc2.frequency.exponentialRampToValueAtTime(endFreq * 1.5, now + 0.055);

    filter.type = 'lowpass';
    filter.frequency.setValueAtTime(2100, now);

    gain.gain.setValueAtTime(0.0001, now);
    gain.gain.linearRampToValueAtTime(0.07, now + 0.012);
    gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.068);

    osc.connect(filter); osc2.connect(filter);
    filter.connect(gain); gain.connect(this.out());
    osc.start(now); osc2.start(now);
    osc.stop(now + 0.072); osc2.stop(now + 0.072);
  }

  snore() {
    if (this.muted || !this.ctx) return;
    const now = this.ctx.currentTime;
    const osc = this.ctx.createOscillator();
    const gain = this.ctx.createGain();
    osc.type = 'sine';
    osc.frequency.setValueAtTime(175, now);
    osc.frequency.exponentialRampToValueAtTime(235, now + 0.32);
    osc.frequency.exponentialRampToValueAtTime(150, now + 0.65);
    gain.gain.setValueAtTime(0.0001, now);
    gain.gain.linearRampToValueAtTime(0.04, now + 0.22);
    gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.68);
    osc.connect(gain); gain.connect(this.out());
    osc.start(now); osc.stop(now + 0.7);
  }

  gasp() {
    if (this.muted || !this.ctx) return;
    const now = this.ctx.currentTime;
    const osc = this.ctx.createOscillator();
    const gain = this.ctx.createGain();
    osc.type = 'triangle';
    osc.frequency.setValueAtTime(340, now);
    osc.frequency.exponentialRampToValueAtTime(960, now + 0.14);
    osc.frequency.exponentialRampToValueAtTime(620, now + 0.26);
    gain.gain.setValueAtTime(0.001, now);
    gain.gain.linearRampToValueAtTime(0.1, now + 0.03);
    gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.28);
    osc.connect(gain); gain.connect(this.out());
    osc.start(now); osc.stop(now + 0.3);
  }

  notifyChime(urgent = false) {
    if (this.muted || !this.ctx) return;
    const now = this.ctx.currentTime;
    const notes = urgent ? [880, 659, 880] : [659.25, 880, 1174.66];
    notes.forEach((freq, i) => {
      const t = now + i * 0.075;
      const osc = this.ctx.createOscillator();
      const gain = this.ctx.createGain();
      osc.type = 'sine';
      osc.frequency.setValueAtTime(freq, t);
      gain.gain.setValueAtTime(0.0001, t);
      gain.gain.linearRampToValueAtTime(0.06, t + 0.01);
      gain.gain.exponentialRampToValueAtTime(0.0001, t + 0.22);
      osc.connect(gain); gain.connect(this.out());
      osc.start(t); osc.stop(t + 0.24);
    });
  }

  keyTick() {
    if (this.muted || !this.ctx) return;
    const now = this.ctx.currentTime;
    // Throttle to max ~18 taps/sec so fast code typing sounds like a soft mechanical keyboard, never a harsh buzz!
    if (this._lastKeyAt && now - this._lastKeyAt < 0.055) return;
    this._lastKeyAt = now;

    const osc = this.ctx.createOscillator();
    const filter = this.ctx.createBiquadFilter();
    const gain = this.ctx.createGain();
    osc.type = 'triangle';
    osc.frequency.setValueAtTime(260 + Math.random() * 85, now);
    osc.frequency.exponentialRampToValueAtTime(110, now + 0.022);
    filter.type = 'lowpass';
    filter.frequency.setValueAtTime(950, now);
    gain.gain.setValueAtTime(0.0001, now);
    gain.gain.linearRampToValueAtTime(0.026, now + 0.004);
    gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.026);
    osc.connect(filter); filter.connect(gain); gain.connect(this.out());
    osc.start(now); osc.stop(now + 0.028);
  }

  pulsePing() {
    if (this.muted || !this.ctx) return;
    const now = this.ctx.currentTime;
    const osc = this.ctx.createOscillator();
    const gain = this.ctx.createGain();
    osc.type = 'sine';
    osc.frequency.setValueAtTime(440, now);
    osc.frequency.exponentialRampToValueAtTime(880, now + 0.14);
    gain.gain.setValueAtTime(0.0001, now);
    gain.gain.linearRampToValueAtTime(0.055, now + 0.02);
    gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.22);
    osc.connect(gain); gain.connect(this.out());
    osc.start(now); osc.stop(now + 0.24);
  }

  impactBoom() {
    if (this.muted || !this.ctx) return;
    const now = this.ctx.currentTime;
    const osc = this.ctx.createOscillator();
    const gain = this.ctx.createGain();
    osc.type = 'sine';
    osc.frequency.setValueAtTime(145, now);
    osc.frequency.exponentialRampToValueAtTime(36, now + 0.34);
    gain.gain.setValueAtTime(0.001, now);
    gain.gain.linearRampToValueAtTime(0.24, now + 0.015);
    gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.38);
    osc.connect(gain); gain.connect(this.out());
    osc.start(now); osc.stop(now + 0.4);
  }

  waveWhoosh() {
    if (this.muted || !this.ctx) return;
    const now = this.ctx.currentTime;
    // 1. Sub-bass swell
    const sub = this.ctx.createOscillator();
    const subGain = this.ctx.createGain();
    sub.type = 'sine';
    sub.frequency.setValueAtTime(110, now);
    sub.frequency.exponentialRampToValueAtTime(48, now + 0.36);
    subGain.gain.setValueAtTime(0.001, now);
    subGain.gain.linearRampToValueAtTime(0.16, now + 0.04);
    subGain.gain.exponentialRampToValueAtTime(0.0001, now + 0.42);
    sub.connect(subGain); subGain.connect(this.out());
    sub.start(now); sub.stop(now + 0.44);

    // 2. Bandpass-filtered air/glass sweep
    const bufLen = Math.floor(this.ctx.sampleRate * 0.42);
    const buf = this.ctx.createBuffer(1, bufLen, this.ctx.sampleRate);
    const data = buf.getChannelData(0);
    for (let i = 0; i < bufLen; i++) data[i] = (Math.random() * 2 - 1) * (1 - i / bufLen);
    const noise = this.ctx.createBufferSource();
    noise.buffer = buf;
    const bp = this.ctx.createBiquadFilter();
    bp.type = 'bandpass';
    bp.Q.setValueAtTime(2.6, now);
    bp.frequency.setValueAtTime(380, now);
    bp.frequency.exponentialRampToValueAtTime(2800, now + 0.24);
    bp.frequency.exponentialRampToValueAtTime(900, now + 0.4);
    const nGain = this.ctx.createGain();
    nGain.gain.setValueAtTime(0.001, now);
    nGain.gain.linearRampToValueAtTime(0.14, now + 0.08);
    nGain.gain.exponentialRampToValueAtTime(0.0001, now + 0.42);
    noise.connect(bp); bp.connect(nGain); nGain.connect(this.out());
    noise.start(now); noise.stop(now + 0.42);
  }

  wow() {
    if (this.muted || !this.ctx) return;
    const now = this.ctx.currentTime;
    [523, 659, 784, 1046].forEach((f, i) => {
      const t = now + i * 0.065;
      const osc = this.ctx.createOscillator();
      const gain = this.ctx.createGain();
      osc.type = 'triangle';
      osc.frequency.setValueAtTime(f, t);
      gain.gain.setValueAtTime(0.0001, t);
      gain.gain.linearRampToValueAtTime(0.06, t + 0.015);
      gain.gain.exponentialRampToValueAtTime(0.0001, t + 0.24);
      osc.connect(gain); gain.connect(this.out());
      osc.start(t); osc.stop(t + 0.26);
    });
  }
}

/* ----------------------------------------------------------------------------
   Glossy 3D Studio-Lit Bot Avatar (Sentinel Drop, Pulse Star, Ghost, Mint Hex)
   ---------------------------------------------------------------------------- */
export class KernusStoryBot {
  constructor(canvas, botKey = 'sentinel', size = 118) {
    this.canvas = canvas;
    this.ctx = canvas.getContext('2d');
    this.key = KERNUS_BOTS[botKey] ? botKey : 'sentinel';
    this.mood = 'sleeping';
    this.size = size;
    this.dpr = Math.min(window.devicePixelRatio || 1, 2);
    this.hopUntil = 0;
    this.lookTarget = { x: 0, y: 0 };
    this.accessory = null; // null | 'detective'
    canvas.style.width = size + 'px';
    canvas.style.height = size + 'px';
    canvas.width = Math.round(size * this.dpr);
    canvas.height = Math.round(size * this.dpr);
    this.ctx.scale(this.dpr, this.dpr);
  }

  setKey(k) { if (KERNUS_BOTS[k]) this.key = k; }
  setMood(m) { this.mood = m; }
  setAccessory(a) { this.accessory = a; }
  hop() { this.hopUntil = performance.now() + 520; }
  setLook(nx, ny) { this.lookTarget = { x: nx, y: ny }; }

  drawShape(ctx, shape, r) {
    ctx.beginPath();
    if (shape === 'drop') {
      ctx.moveTo(0, -r * 0.96);
      ctx.bezierCurveTo(r * 0.55, -r * 0.92, r * 1.05, r * 0.25, r * 0.92, r * 0.72);
      ctx.bezierCurveTo(r * 0.78, r * 1.04, -r * 0.78, r * 1.04, -r * 0.92, r * 0.72);
      ctx.bezierCurveTo(-r * 1.05, r * 0.25, -r * 0.55, -r * 0.92, 0, -r * 0.96);
    } else if (shape === 'star') {
      for (let i = 0; i < 10; i++) {
        const ang = (i * Math.PI) / 5 - Math.PI / 2;
        const rad = i % 2 === 0 ? r * 0.96 : r * 0.68;
        const x = Math.cos(ang) * rad, y = Math.sin(ang) * rad;
        if (i === 0) ctx.moveTo(x, y); else ctx.lineTo(x, y);
      }
    } else if (shape === 'ghost') {
      ctx.arc(0, -r * 0.12, r * 0.84, Math.PI, 0, false);
      ctx.bezierCurveTo(r * 0.84, r * 0.95, r * 0.42, r * 0.95, 0, r * 0.86);
      ctx.bezierCurveTo(-r * 0.42, r * 0.95, -r * 0.84, r * 0.95, -r * 0.84, -r * 0.12);
    } else {
      for (let i = 0; i < 6; i++) {
        const ang = (i * Math.PI) / 3 - Math.PI / 6;
        const x = Math.cos(ang) * r * 0.92, y = Math.sin(ang) * r * 0.92;
        if (i === 0) ctx.moveTo(x, y); else ctx.lineTo(x, y);
      }
    }
    ctx.closePath();
  }

  draw(now) {
    const ctx = this.ctx;
    const s = this.size;
    const spec = KERNUS_BOTS[this.key] || KERNUS_BOTS.sentinel;
    ctx.clearRect(0, 0, s, s);

    const t = now * 0.001;
    let dx = 0, dy = 0, sx = 1, sy = 1;

    if (this.mood === 'sleeping') {
      const breath = Math.sin(t * 1.9);
      sx = 1 + breath * 0.045; sy = 1 - breath * 0.045; dy = s * 0.04;
    } else if (this.mood === 'worried') {
      dx = Math.sin(t * 34) * 1.4; dy = Math.sin(t * 5) * s * 0.02;
    } else if (this.mood === 'working' || this.mood === 'proud' || this.mood === 'amazed') {
      dy = Math.sin(t * 6.2) * s * 0.05;
    } else if (this.mood === 'typing') {
      dy = Math.sin(t * 9) * s * 0.02;
    }

    if (now < this.hopUntil) {
      const p = 1 - (this.hopUntil - now) / 520;
      dy -= Math.sin(p * Math.PI) * s * 0.16;
      sx *= 1 + Math.sin(p * Math.PI * 2) * 0.1;
      sy *= 1 - Math.sin(p * Math.PI * 2) * 0.1;
    }

    const cx = s / 2 + dx;
    const cy = s * 0.54 + dy;
    const r = s * 0.36;

    // Ground shadow
    ctx.fillStyle = 'rgba(0,0,0,0.42)';
    ctx.beginPath();
    ctx.ellipse(s / 2, s * 0.91, r * 0.72, r * 0.14, 0, 0, Math.PI * 2);
    ctx.fill();

    // Glossy 3D body
    ctx.save();
    ctx.translate(cx, cy);
    ctx.scale(sx, sy);

    const grad = ctx.createRadialGradient(-r * 0.28, -r * 0.38, r * 0.08, 0, r * 0.12, r * 1.15);
    grad.addColorStop(0, spec.cTop);
    grad.addColorStop(0.58, spec.cMid);
    grad.addColorStop(1, spec.cDark);

    ctx.shadowColor = spec.cMid;
    ctx.shadowBlur = s * 0.16;
    this.drawShape(ctx, spec.shape, r);
    ctx.fillStyle = grad;
    ctx.fill();

    // Studio rim highlight
    ctx.shadowBlur = 0;
    ctx.lineWidth = Math.max(1.2, s * 0.022);
    ctx.strokeStyle = spec.rim + '88';
    ctx.stroke();

    // Eyes
    const eyeSep = r * 0.34;
    const eyeY = r * 0.1 + this.lookTarget.y * r * 0.08;
    const lookX = this.lookTarget.x * r * 0.12;
    const eyeR = Math.max(2.6, r * 0.155);

    if (this.mood === 'sleeping') {
      ctx.strokeStyle = '#0e0e14';
      ctx.lineWidth = Math.max(2.2, r * 0.085);
      ctx.lineCap = 'round';
      [-eyeSep, eyeSep].forEach(ex => {
        ctx.beginPath();
        ctx.arc(ex, eyeY + 2, eyeR * 1.05, 0.15 * Math.PI, 0.85 * Math.PI);
        ctx.stroke();
      });
    } else {
      const blink = (t * 0.65) % 4.4;
      const scaleY = blink > 4.24 ? 0.12 : 1;
      const amazeBoost = this.mood === 'amazed' ? 1.18 : 1;

      [-eyeSep, eyeSep].forEach((ex, idx) => {
        ctx.save();
        ctx.translate(ex + lookX, eyeY);
        ctx.scale(1, scaleY);
        ctx.fillStyle = '#0e0e14';
        ctx.beginPath();
        ctx.arc(0, 0, eyeR * amazeBoost, 0, Math.PI * 2);
        ctx.fill();
        ctx.fillStyle = 'rgba(255,255,255,0.88)';
        ctx.beginPath();
        ctx.arc(-eyeR * 0.32, -eyeR * 0.34, eyeR * 0.34, 0, Math.PI * 2);
        ctx.fill();
        ctx.restore();

        if (this.mood === 'worried') {
          ctx.strokeStyle = '#0e0e14';
          ctx.lineWidth = Math.max(1.8, r * 0.075);
          ctx.lineCap = 'round';
          ctx.beginPath();
          const dir = idx === 0 ? -1 : 1;
          ctx.moveTo(ex + lookX - dir * eyeR * 1.15, eyeY - eyeR * 1.15);
          ctx.lineTo(ex + lookX + dir * eyeR * 0.85, eyeY - eyeR * 1.55);
          ctx.stroke();
        }
      });

      if (this.mood === 'amazed') {
        ctx.fillStyle = '#0e0e14';
        ctx.beginPath();
        ctx.ellipse(lookX, eyeY + r * 0.32, r * 0.09, r * 0.115, 0, 0, Math.PI * 2);
        ctx.fill();
      } else if (this.mood === 'proud') {
        ctx.strokeStyle = '#0e0e14';
        ctx.lineWidth = Math.max(1.8, r * 0.075);
        ctx.lineCap = 'round';
        ctx.beginPath();
        ctx.arc(lookX, eyeY + r * 0.24, r * 0.15, 0.15 * Math.PI, 0.85 * Math.PI);
        ctx.stroke();
      }
    }

    // Detective Skin: cute tweed deerstalker hat + golden magnifying glass!
    if (this.accessory === 'detective') {
      // Hat crown
      ctx.save();
      ctx.translate(0, -r * 0.86);
      ctx.rotate(-0.08);
      ctx.fillStyle = '#8b5e3c';
      ctx.strokeStyle = '#4a2e19';
      ctx.lineWidth = 1.6;
      ctx.beginPath();
      ctx.ellipse(0, 2, r * 0.72, r * 0.18, 0, 0, Math.PI * 2);
      ctx.fill(); ctx.stroke();
      ctx.fillStyle = '#a47148';
      ctx.beginPath();
      ctx.arc(0, 0, r * 0.44, Math.PI, 0, false);
      ctx.closePath();
      ctx.fill(); ctx.stroke();
      // Hat band
      ctx.strokeStyle = '#1e1b18';
      ctx.lineWidth = 3;
      ctx.beginPath();
      ctx.moveTo(-r * 0.42, -1); ctx.lineTo(r * 0.42, -1);
      ctx.stroke();
      ctx.restore();

      // Magnifying glass held on the left inspecting the scene
      ctx.save();
      const wob = Math.sin(t * 3.4) * 0.12;
      ctx.translate(-r * 0.88, r * 0.05);
      ctx.rotate(-0.25 + wob);
      // Handle
      ctx.strokeStyle = '#78350f';
      ctx.lineWidth = 4.2;
      ctx.lineCap = 'round';
      ctx.beginPath();
      ctx.moveTo(0, r * 0.28); ctx.lineTo(0, r * 0.72);
      ctx.stroke();
      // Glass lens
      ctx.fillStyle = 'rgba(186, 230, 253, 0.34)';
      ctx.strokeStyle = '#f59e0b';
      ctx.lineWidth = 2.8;
      ctx.beginPath();
      ctx.arc(0, 0, r * 0.3, 0, Math.PI * 2);
      ctx.fill(); ctx.stroke();
      // Lens specular glint
      ctx.strokeStyle = 'rgba(255,255,255,0.85)';
      ctx.lineWidth = 1.8;
      ctx.beginPath();
      ctx.arc(0, 0, r * 0.19, -Math.PI * 0.8, -Math.PI * 0.35);
      ctx.stroke();
      ctx.restore();
    }
    ctx.restore();

    if (this.mood === 'sleeping') {
      ctx.font = `700 ${Math.round(s * 0.13)}px "JetBrains Mono", monospace`;
      for (let i = 0; i < 3; i++) {
        const phase = (t * 0.55 + i * 0.33) % 1;
        ctx.fillStyle = `rgba(244,244,240,${(Math.sin(phase * Math.PI) * 0.85).toFixed(2)})`;
        ctx.fillText(i % 2 === 0 ? 'Z' : 'z', s * 0.72 + phase * s * 0.16, s * 0.32 - phase * s * 0.24);
      }
    }
    if (this.mood === 'worried') {
      const p = (t * 1.35) % 1;
      const sx2 = s * 0.78, sy2 = s * 0.28 + p * s * 0.15;
      ctx.fillStyle = `rgba(56,189,248,${(1 - p * 0.5).toFixed(2)})`;
      ctx.beginPath();
      ctx.moveTo(sx2, sy2 - 6);
      ctx.quadraticCurveTo(sx2 + 5, sy2 + 2, sx2, sy2 + 5);
      ctx.quadraticCurveTo(sx2 - 5, sy2 + 2, sx2, sy2 - 6);
      ctx.fill();
    }
    if (this.mood === 'proud' || this.mood === 'amazed') {
      [[0.16, 0.22], [0.84, 0.2], [0.84, 0.7]].forEach(([px, py], i) => {
        const pulse = 0.4 + 0.6 * Math.abs(Math.sin(t * 3.8 + i * 1.4));
        ctx.fillStyle = `rgba(253,224,71,${pulse.toFixed(2)})`;
        ctx.beginPath(); ctx.arc(s * px, s * py, 2.8 * pulse, 0, Math.PI * 2); ctx.fill();
      });
    }
  }
}

/* ----------------------------------------------------------------------------
   Libraries.dev-inspired Dotted 3D ThinkingOrb (for Kernus Rules Engine Node)
   States: 'listening' | 'connecting' | 'working' | 'solving' | 'searching'
   ---------------------------------------------------------------------------- */
export class KernusThinkingOrb {
  constructor(canvas, size = 76) {
    this.canvas = canvas;
    this.ctx = canvas.getContext('2d');
    this.size = size;
    this.state = 'listening';
    this.dpr = Math.min(window.devicePixelRatio || 1, 2);
    canvas.style.width = size + 'px';
    canvas.style.height = size + 'px';
    canvas.width = Math.round(size * this.dpr);
    canvas.height = Math.round(size * this.dpr);
    this.ctx.scale(this.dpr, this.dpr);

    // Precompute Fibonacci-sphere points
    this.points = [];
    const n = 92;
    const golden = Math.PI * (3 - Math.sqrt(5));
    for (let i = 0; i < n; i++) {
      const y = 1 - (i / (n - 1)) * 2;
      const radius = Math.sqrt(1 - y * y);
      const theta = golden * i;
      this.points.push({
        x: Math.cos(theta) * radius,
        y,
        z: Math.sin(theta) * radius,
        band: Math.floor(((y + 1) / 2) * 4)
      });
    }
  }

  setState(s) { this.state = s; }

  draw(now) {
    const ctx = this.ctx;
    const s = this.size;
    const cx = s / 2, cy = s / 2;
    const R = s * 0.37;
    const t = now * 0.001;

    ctx.clearRect(0, 0, s, s);

    // Subtle dark-glass core aura
    const accent = this.state === 'solving'
      ? 'rgba(16, 185, 129, 0.24)'
      : this.state === 'working'
        ? 'rgba(56, 189, 248, 0.24)'
        : 'rgba(244, 244, 240, 0.14)';
    const bg = ctx.createRadialGradient(cx, cy, R * 0.1, cx, cy, R * 1.25);
    bg.addColorStop(0, accent);
    bg.addColorStop(1, 'rgba(0,0,0,0)');
    ctx.fillStyle = bg;
    ctx.beginPath();
    ctx.arc(cx, cy, R * 1.25, 0, Math.PI * 2);
    ctx.fill();

    const speed = this.state === 'solving' ? 2.1 : this.state === 'working' ? 1.4 : 0.7;
    const rotY = t * speed;
    const rotX = Math.sin(t * 0.7) * 0.38;
    const breath = 1 + Math.sin(t * (this.state === 'listening' ? 2.4 : 4.2)) * 0.045;

    const projected = [];
    for (const p of this.points) {
      let x = p.x, y = p.y, z = p.z;
      // Band scramble twist in 'solving' state
      const bandOffset = this.state === 'solving'
        ? Math.sin(t * 3.2 + p.band * 1.4) * 0.55
        : 0;
      const ay = rotY + bandOffset;

      const x1 = x * Math.cos(ay) - z * Math.sin(ay);
      const z1 = x * Math.sin(ay) + z * Math.cos(ay);
      const y2 = y * Math.cos(rotX) - z1 * Math.sin(rotX);
      const z2 = y * Math.sin(rotX) + z1 * Math.cos(rotX);

      projected.push({ x: x1, y: y2, z: z2 });
    }

    projected.sort((a, b) => a.z - b.z);

    for (const pt of projected) {
      const depth = (pt.z + 1) * 0.5; // 0..1
      const px = cx + pt.x * R * breath;
      const py = cy + pt.y * R * breath;
      const dotR = (0.75 + depth * 1.35) * (s / 76);

      // Scan meridian highlight in 'searching' / 'working'
      const scanBoost = (this.state === 'working' || this.state === 'searching')
        ? Math.max(0, 1 - Math.abs(pt.x - Math.sin(t * 2.8)) * 3.2)
        : 0;

      if (this.state === 'solving') {
        ctx.fillStyle = `rgba(52, 211, 153, ${(0.22 + depth * 0.75).toFixed(2)})`;
      } else if (scanBoost > 0.35) {
        ctx.fillStyle = `rgba(56, 189, 248, ${(0.45 + scanBoost * 0.55).toFixed(2)})`;
      } else {
        ctx.fillStyle = `rgba(244, 244, 240, ${(0.14 + depth * 0.82).toFixed(2)})`;
      }
      ctx.beginPath();
      ctx.arc(px, py, dotR, 0, Math.PI * 2);
      ctx.fill();
    }
  }
}

/* ----------------------------------------------------------------------------
   Libraries.dev-inspired WebGL 2 DistortionWave (vertical, horizontal, center)
   Real fragment-shader glass swell, chromatic aberration dispersion,
   specular glass hairline, and lingering edge colour tint — scoped to a card!
   ---------------------------------------------------------------------------- */
const DW_PALETTES = {
  colorful: [[0.22, 0.74, 0.97], [0.95, 0.32, 0.65], [0.98, 0.75, 0.14]],
  green:    [[0.06, 0.73, 0.51], [0.20, 0.83, 0.60], [0.43, 0.91, 0.72]],
  ocean:    [[0.22, 0.74, 0.97], [0.38, 0.52, 0.98], [0.18, 0.83, 0.75]],
  sunset:   [[0.96, 0.62, 0.04], [0.94, 0.27, 0.27], [0.95, 0.36, 0.62]]
};

const DW_VERT = `#version 300 es
in vec2 a_pos;
out vec2 v_uv;
void main() {
  v_uv = a_pos * 0.5 + 0.5;
  gl_Position = vec4(a_pos, 0.0, 1.0);
}`;

const DW_FRAG = `#version 300 es
precision highp float;
in vec2 v_uv;
out vec4 fragColor;

uniform float u_progress;   // 0..1
uniform int   u_type;       // 0=vertical (bottom->top), 1=horizontal (left->right), 2=center
uniform vec2  u_origin;     // normalized origin (0..1)
uniform vec2  u_res;
uniform vec3  u_c1;
uniform vec3  u_c2;
uniform vec3  u_c3;

float hash(vec2 p) {
  return fract(sin(dot(p, vec2(127.1, 311.7))) * 43758.5453123);
}
float noise(vec2 p) {
  vec2 i = floor(p);
  vec2 f = fract(p);
  f = f * f * (3.0 - 2.0 * f);
  return mix(
    mix(hash(i), hash(i + vec2(1.0, 0.0)), f.x),
    mix(hash(i + vec2(0.0, 1.0)), hash(i + vec2(1.0, 1.0)), f.x),
    f.y
  );
}

void main() {
  vec2 uv = v_uv;
  float aspect = u_res.x / max(1.0, u_res.y);

  // Subtle organic liquid undulation along the wave front
  float n = (noise(uv * 5.0 + vec2(u_progress * 2.2, -u_progress * 1.6)) - 0.5) * 0.055;

  float dist = 0.0;
  float front = 0.0;
  if (u_type == 0) {
    // Vertical: rises from bottom (y=0) to top (y=1)
    dist = uv.y + n;
    front = mix(-0.12, 1.28, u_progress);
  } else if (u_type == 1) {
    // Horizontal: sweeps from left (x=0) to right (x=1)
    dist = uv.x + n;
    front = mix(-0.12, 1.28, u_progress);
  } else {
    // Center: expands radially from origin
    vec2 d = (uv - u_origin) * vec2(aspect, 1.0);
    dist = length(d) + n * 0.65;
    front = mix(-0.04, 0.92 * max(aspect, 1.0), u_progress);
  }

  float delta = dist - front;

  // 1. Chromatic aberration RGB-separated swell bands (R leads, G mid, B trails)
  float bandW = 0.095 + 0.04 * sin(u_progress * 3.14159);
  float swellR = exp(-pow((delta - 0.022) / bandW, 2.0));
  float swellG = exp(-pow((delta)         / bandW, 2.0));
  float swellB = exp(-pow((delta + 0.024) / bandW, 2.0));

  // 2. Razor-thin specular hairline on the glass crest
  float hairline = exp(-pow(delta / 0.0085, 2.0));

  // 3. Soft colour that stays on the card edges after the middle has cleared
  float edgeX = min(uv.x, 1.0 - uv.x);
  float edgeY = min(uv.y, 1.0 - uv.y);
  float edgeDist = min(edgeX * aspect, edgeY);
  float edgeMask = smoothstep(0.14, 0.0, edgeDist);
  float passed = smoothstep(0.06, -0.14, delta);
  float fadeOut = 1.0 - smoothstep(0.68, 1.0, u_progress);
  float edgeGlow = edgeMask * passed * fadeOut * 0.68;

  // Spectral palette blend along perpendicular axis
  float tCol = clamp(uv.x * 0.7 + uv.y * 0.3, 0.0, 1.0);
  vec3 specCol = mix(u_c1, u_c2, smoothstep(0.0, 0.55, tCol));
  specCol = mix(specCol, u_c3, smoothstep(0.45, 1.0, tCol));

  // Combine chromatic swell + glass hairline + lingering edge tint
  vec3 chrom = u_c1 * swellR * 0.62 + u_c2 * swellG * 0.58 + u_c3 * swellB * 0.62;
  vec3 glassWhite = vec3(0.96, 0.98, 1.0) * hairline * 0.78;
  vec3 col = chrom + glassWhite + specCol * edgeGlow;

  float swellFade = sin(clamp(u_progress, 0.0, 1.0) * 3.14159);
  float alpha = clamp((max(max(swellR, swellG), swellB) * 0.55 + hairline * 0.75) * swellFade + edgeGlow * 0.75, 0.0, 0.92);

  fragColor = vec4(col, alpha);
}`;

export function playDistortionWave(targetEl, {
  type = 'vertical',
  palette = 'colorful',
  duration = 820,
  origin = { x: 0.5, y: 0.5 },
  onMidpoint = null
} = {}) {
  if (!targetEl) {
    if (onMidpoint) onMidpoint();
    return Promise.resolve();
  }
  const rect = targetEl.getBoundingClientRect();
  const w = Math.max(10, Math.round(rect.width));
  const h = Math.max(10, Math.round(rect.height));

  const canvas = document.createElement('canvas');
  const dpr = Math.min(window.devicePixelRatio || 1, 2);
  canvas.width = Math.round(w * dpr);
  canvas.height = Math.round(h * dpr);
  Object.assign(canvas.style, {
    position: 'absolute',
    inset: '0',
    width: '100%',
    height: '100%',
    pointerEvents: 'none',
    zIndex: '40',
    borderRadius: 'inherit'
  });

  const prevPos = getComputedStyle(targetEl).position;
  if (prevPos === 'static') targetEl.style.position = 'relative';
  targetEl.appendChild(canvas);

  const gl = canvas.getContext('webgl2', { alpha: true, premultipliedAlpha: false, antialias: true });
  if (!gl) {
    if (onMidpoint) onMidpoint();
    canvas.remove();
    return Promise.resolve();
  }

  function compile(typeEnum, src) {
    const sh = gl.createShader(typeEnum);
    gl.shaderSource(sh, src);
    gl.compileShader(sh);
    return sh;
  }
  const vs = compile(gl.VERTEX_SHADER, DW_VERT);
  const fs = compile(gl.FRAGMENT_SHADER, DW_FRAG);
  const prog = gl.createProgram();
  gl.attachShader(prog, vs);
  gl.attachShader(prog, fs);
  gl.linkProgram(prog);
  gl.useProgram(prog);

  const buf = gl.createBuffer();
  gl.bindBuffer(gl.ARRAY_BUFFER, buf);
  gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
  const loc = gl.getAttribLocation(prog, 'a_pos');
  gl.enableVertexAttribArray(loc);
  gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);

  gl.enable(gl.BLEND);
  gl.blendFunc(gl.SRC_ALPHA, gl.ONE_MINUS_SRC_ALPHA);
  gl.viewport(0, 0, canvas.width, canvas.height);

  const pal = DW_PALETTES[palette] || DW_PALETTES.colorful;
  const typeInt = type === 'horizontal' ? 1 : (type === 'center' ? 2 : 0);

  const uProg = gl.getUniformLocation(prog, 'u_progress');
  gl.uniform1i(gl.getUniformLocation(prog, 'u_type'), typeInt);
  gl.uniform2f(gl.getUniformLocation(prog, 'u_origin'), origin.x, 1.0 - origin.y);
  gl.uniform2f(gl.getUniformLocation(prog, 'u_res'), canvas.width, canvas.height);
  gl.uniform3fv(gl.getUniformLocation(prog, 'u_c1'), pal[0]);
  gl.uniform3fv(gl.getUniformLocation(prog, 'u_c2'), pal[1]);
  gl.uniform3fv(gl.getUniformLocation(prog, 'u_c3'), pal[2]);

  // Subtle physical swell on the card itself
  const prevTrans = targetEl.style.transition;
  const start = performance.now();
  let midFired = false;

  return new Promise((resolve) => {
    function frame(now) {
      const raw = Math.min(1, (now - start) / duration);
      // Expo-out ease for snappy Libraries.dev pull & glass glide
      const p = 1 - Math.pow(1 - raw, 2.4);

      if (!midFired && raw >= 0.36) {
        midFired = true;
        if (onMidpoint) onMidpoint();
      }

      gl.clearColor(0, 0, 0, 0);
      gl.clear(gl.COLOR_BUFFER_BIT);
      gl.uniform1f(uProg, p);
      gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);

      if (raw < 1) {
        requestAnimationFrame(frame);
      } else {
        targetEl.style.transition = prevTrans;
        canvas.remove();
        gl.deleteProgram(prog);
        gl.deleteShader(vs);
        gl.deleteShader(fs);
        gl.deleteBuffer(buf);
        resolve();
      }
    }
    requestAnimationFrame(frame);
  });
}

/* ----------------------------------------------------------------------------
   Active WebGL 2 Shader Gradient Background (smoothly interpolates per scene!)
   Moods: 'midnight' | 'alarm' | 'bullettime' | 'lowlevel' | 'battle' | 'xray' | 'finale'
   ---------------------------------------------------------------------------- */
const BG_MOODS = {
  midnight:   { c1: [0.03, 0.03, 0.06], c2: [0.07, 0.06, 0.16], c3: [0.02, 0.04, 0.09], grid: 0.05 },
  alarm:      { c1: [0.06, 0.02, 0.03], c2: [0.24, 0.04, 0.06], c3: [0.05, 0.02, 0.04], grid: 0.06 },
  bullettime: { c1: [0.02, 0.05, 0.09], c2: [0.04, 0.17, 0.24], c3: [0.02, 0.08, 0.14], grid: 0.08 },
  lowlevel:   { c1: [0.02, 0.06, 0.05], c2: [0.04, 0.18, 0.13], c3: [0.03, 0.10, 0.16], grid: 0.14 },
  battle:     { c1: [0.05, 0.03, 0.08], c2: [0.16, 0.07, 0.22], c3: [0.14, 0.08, 0.04], grid: 0.06 },
  xray:       { c1: [0.01, 0.06, 0.06], c2: [0.03, 0.20, 0.16], c3: [0.02, 0.12, 0.18], grid: 0.12 },
  finale:     { c1: [0.03, 0.03, 0.05], c2: [0.08, 0.09, 0.13], c3: [0.04, 0.06, 0.08], grid: 0.05 }
};

const BG_VERT = `#version 300 es
in vec2 a_pos;
out vec2 v_uv;
void main() {
  v_uv = a_pos * 0.5 + 0.5;
  gl_Position = vec4(a_pos, 0.0, 1.0);
}`;

const BG_FRAG = `#version 300 es
precision highp float;
in vec2 v_uv;
out vec4 fragColor;
uniform float u_time;
uniform vec3 u_c1;
uniform vec3 u_c2;
uniform vec3 u_c3;
uniform float u_grid;

void main() {
  vec2 uv = v_uv;
  float w1 = sin(uv.x * 3.1 + u_time * 0.45) * cos(uv.y * 2.6 - u_time * 0.35);
  float w2 = sin((uv.x + uv.y) * 2.4 - u_time * 0.55);
  vec3 col = mix(u_c1, u_c2, smoothstep(-0.6, 0.9, w1 * 0.65 + (1.0 - uv.y) * 0.45));
  col = mix(col, u_c3, smoothstep(-0.4, 0.9, w2 * 0.5 + uv.x * 0.35));

  // Subtle radial vignette
  float dist = length((uv - 0.5) * vec2(1.4, 1.0));
  col *= (1.0 - smoothstep(0.35, 1.1, dist) * 0.55);

  // Subtle low-level circuit dot grid when diving under the hood
  vec2 g = fract(uv * vec2(36.0, 20.0)) - 0.5;
  float dotMask = smoothstep(0.08, 0.02, length(g));
  col += vec3(0.35, 0.95, 0.78) * dotMask * u_grid * (1.0 - dist * 0.7);

  fragColor = vec4(col, 1.0);
}`;

export class KernusBgShader {
  constructor(canvas) {
    this.canvas = canvas;
    this.gl = canvas.getContext('webgl2', { antialias: false, alpha: false });
    this.cur = { c1: [...BG_MOODS.midnight.c1], c2: [...BG_MOODS.midnight.c2], c3: [...BG_MOODS.midnight.c3], grid: 0.05 };
    this.target = BG_MOODS.midnight;
    if (!this.gl) return;
    const gl = this.gl;
    const compile = (t, s) => { const sh = gl.createShader(t); gl.shaderSource(sh, s); gl.compileShader(sh); return sh; };
    this.prog = gl.createProgram();
    gl.attachShader(this.prog, compile(gl.VERTEX_SHADER, BG_VERT));
    gl.attachShader(this.prog, compile(gl.FRAGMENT_SHADER, BG_FRAG));
    gl.linkProgram(this.prog);
    gl.useProgram(this.prog);
    const buf = gl.createBuffer();
    gl.bindBuffer(gl.ARRAY_BUFFER, buf);
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1,-1, 1,-1, -1,1, 1,1]), gl.STATIC_DRAW);
    const loc = gl.getAttribLocation(this.prog, 'a_pos');
    gl.enableVertexAttribArray(loc);
    gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);
    this.uTime = gl.getUniformLocation(this.prog, 'u_time');
    this.uC1 = gl.getUniformLocation(this.prog, 'u_c1');
    this.uC2 = gl.getUniformLocation(this.prog, 'u_c2');
    this.uC3 = gl.getUniformLocation(this.prog, 'u_c3');
    this.uGrid = gl.getUniformLocation(this.prog, 'u_grid');
    this.resize();
  }

  resize() {
    if (!this.gl) return;
    const r = this.canvas.getBoundingClientRect();
    this.canvas.width = Math.max(320, Math.round(r.width * 0.5));
    this.canvas.height = Math.max(180, Math.round(r.height * 0.5));
    this.gl.viewport(0, 0, this.canvas.width, this.canvas.height);
  }

  setMood(name) {
    if (BG_MOODS[name]) this.target = BG_MOODS[name];
  }

  draw(now) {
    if (!this.gl) return;
    const lerp = (a, b, f) => a + (b - a) * f;
    for (let i = 0; i < 3; i++) {
      this.cur.c1[i] = lerp(this.cur.c1[i], this.target.c1[i], 0.045);
      this.cur.c2[i] = lerp(this.cur.c2[i], this.target.c2[i], 0.045);
      this.cur.c3[i] = lerp(this.cur.c3[i], this.target.c3[i], 0.045);
    }
    this.cur.grid = lerp(this.cur.grid, this.target.grid, 0.05);
    const gl = this.gl;
    gl.useProgram(this.prog);
    gl.uniform1f(this.uTime, now * 0.001);
    gl.uniform3fv(this.uC1, this.cur.c1);
    gl.uniform3fv(this.uC2, this.cur.c2);
    gl.uniform3fv(this.uC3, this.cur.c3);
    gl.uniform1f(this.uGrid, this.cur.grid);
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
  }
}

export async function typeSpeech(el, text, synth, mood, isCancelled) {
  el.textContent = '';
  for (let i = 0; i < text.length; i++) {
    if (isCancelled()) throw new Error('cancelled');
    const ch = text[i];
    el.textContent += ch;
    if (/[a-zA-Z0-9]/.test(ch)) synth.speakSyllable(mood);
    const pause = ch === '.' || ch === '!' || ch === '?' ? 145 : (ch === ',' ? 80 : 28);
    await new Promise(r => setTimeout(r, pause));
  }
}
