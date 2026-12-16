'use strict';
// Lullabyte kiosk UI. Plays the camera over WHEP, reports playback stats to
// the local Go server every second, and renders the state it returns.
// The Go server owns the alarm; this page only reports what it sees.

const $ = (id) => document.getElementById(id);
const video = $('video');
const body = document.body;

// Status comes from the time of the last new frame, not the connection
// state: a frozen picture looks the same as a live one.
const RECONNECTING_MS = 3000;  // "Reconnecting", picture greyed out
const NO_SIGNAL_MS = 10000;    // "No signal" and the banner; the server wakes the screen too
const STALE_RECONNECT_MS = 5000; // tear down and reconnect
const MAX_RETRY_MS = 10000;
const METER_FLOOR_DB = -60;

let cfg = null;
let pc = null;
let session = null;          // WHEP resource URL, for DELETE
let retryMs = 1000;
let reconnectTimer = null;
let lastFrames = 0;           // framesDecoded at the last post
let lastProgressAt = performance.now(); // when framesDecoded last went up
let everFlowed = false;      // a picture has been shown at least once
let connectStartedAt = 0;
let view = null;             // last state from the server
let serverDownSince = null;
let posting = false;
let shieldUntil = 0;         // swallow touches until then; see setupControls
const SCREEN_OFF_NOTICE_MS = 1500;
const WAKE_SWALLOW_MS = 500;  // after waking, touches still don't press anything
let goingDark = false;       // the "Screen off" notice is showing
let wasDark = false;

// ---- Audio level (WebAudio) ----
let audioCtx = null, analyser = null, source = null, buf = null;
let peakDb = -Infinity;      // max since the last stats post
let shownDb = METER_FLOOR_DB;

function attachAnalyser(stream) {
  try {
    audioCtx = audioCtx || new AudioContext();
    if (source) source.disconnect();
    source = audioCtx.createMediaStreamSource(stream);
    analyser = audioCtx.createAnalyser();
    analyser.fftSize = 1024;
    buf = new Float32Array(analyser.fftSize);
    source.connect(analyser); // not to destination: the <video> plays the sound
    audioCtx.resume();
  } catch (e) {
    console.warn('analyser', e);
  }
}

function sampleLevel() {
  let db = -Infinity;
  if (analyser) {
    analyser.getFloatTimeDomainData(buf);
    let m = 0;
    for (let i = 0; i < buf.length; i++) m = Math.max(m, Math.abs(buf[i]));
    db = m > 0 ? 20 * Math.log10(m) : -Infinity;
  }
  peakDb = Math.max(peakDb, db);
  shownDb = Math.max(Number.isFinite(db) ? db : METER_FLOOR_DB, shownDb - 1.5); // fall slowly
  const pct = Math.max(0, Math.min(100, (shownDb - METER_FLOOR_DB) / -METER_FLOOR_DB * 100));
  $('meter-fill').style.height = pct + '%';
}

// ---- WebRTC / WHEP ----
function waitIce(conn, ms) {
  if (conn.iceGatheringState === 'complete') return Promise.resolve();
  return new Promise((resolve) => {
    const done = () => { clearTimeout(t); conn.removeEventListener('icegatheringstatechange', check); resolve(); };
    const check = () => { if (conn.iceGatheringState === 'complete') done(); };
    const t = setTimeout(done, ms); // LAN host candidates arrive fast; don't wait forever
    conn.addEventListener('icegatheringstatechange', check);
  });
}

function teardown() {
  if (pc) { pc.ontrack = null; pc.onconnectionstatechange = null; pc.close(); pc = null; }
  if (session) { fetch(session, { method: 'DELETE' }).catch(() => {}); session = null; }
}

function scheduleReconnect(why) {
  if (reconnectTimer) return;
  console.warn('reconnecting in', retryMs, 'ms:', why);
  teardown();
  reconnectTimer = setTimeout(() => { reconnectTimer = null; connect(); }, retryMs);
  retryMs = Math.min(retryMs * 2, MAX_RETRY_MS);
}

async function connect() {
  teardown();
  connectStartedAt = performance.now();
  const conn = new RTCPeerConnection({ iceServers: [] });
  pc = conn;
  conn.addTransceiver('video', { direction: 'recvonly' });
  conn.addTransceiver('audio', { direction: 'recvonly' });
  const stream = new MediaStream();
  conn.ontrack = (e) => {
    stream.addTrack(e.track);
    // Set the source once: re-setting it for the second track would abort
    // the first play().
    if (video.srcObject !== stream) video.srcObject = stream;
    if (e.track.kind === 'audio') attachAnalyser(stream);
    video.play().catch((err) => {
      if (err.name !== 'NotAllowedError') return; // e.g. superseded by a newer play()
      // Only outside the kiosk (no autoplay flag): play muted until a touch.
      video.muted = true;
      video.play().catch((e2) => console.warn('play', e2));
    });
  };
  conn.onconnectionstatechange = () => {
    if (pc !== conn) return;
    if (['failed', 'closed', 'disconnected'].includes(conn.connectionState)) {
      scheduleReconnect('connection ' + conn.connectionState);
    }
  };
  try {
    await conn.setLocalDescription(await conn.createOffer());
    await waitIce(conn, 2000);
    const res = await fetch(cfg.whep_url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/sdp' },
      body: conn.localDescription.sdp,
    });
    if (res.status !== 201) throw new Error('WHEP answered ' + res.status);
    const loc = res.headers.get('Location');
    if (pc !== conn) return;
    session = loc ? new URL(loc, cfg.whep_url).href : null;
    await conn.setRemoteDescription({ type: 'answer', sdp: await res.text() });
  } catch (e) {
    if (pc === conn) scheduleReconnect(String(e));
  }
}

// ---- Stats loop ----
async function readStats() {
  const s = { frames_decoded: 0, video_packets: 0, audio_packets: 0, ice_state: pc ? pc.iceConnectionState : 'none' };
  if (!pc) return s;
  try {
    (await pc.getStats()).forEach((r) => {
      if (r.type !== 'inbound-rtp') return;
      // Packet counts, not totalSamplesReceived: Chrome keeps counting
      // concealment samples after audio packets stop.
      if (r.kind === 'video') { s.frames_decoded = r.framesDecoded || 0; s.video_packets = r.packetsReceived || 0; }
      if (r.kind === 'audio') s.audio_packets = r.packetsReceived || 0;
    });
  } catch (e) { /* pc closed mid-read */ }
  return s;
}

async function tick() {
  if (posting) return;
  posting = true;
  try {
    const s = await readStats();
    const now = performance.now();
    // Only an increase is progress: a reconnect resets the counter to zero.
    if (s.frames_decoded > lastFrames) {
      lastProgressAt = now;
      everFlowed = true;
      retryMs = 1000;
    }
    lastFrames = s.frames_decoded;
    const staleMs = now - lastProgressAt;
    // Give each new connection time to start before judging it.
    if (pc && staleMs > STALE_RECONNECT_MS && now - connectStartedAt > STALE_RECONNECT_MS) {
      scheduleReconnect('no frames for ' + Math.round(staleMs / 1000) + 's');
    }

    s.level_dbfs = Number.isFinite(peakDb) ? Math.round(peakDb * 10) / 10 : null;
    peakDb = -Infinity;
    try {
      const res = await fetch('/api/stats', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(s) });
      if (!res.ok) throw new Error(res.status);
      view = await res.json();
      serverDownSince = null;
    } catch (e) {
      serverDownSince = serverDownSince || now;
    }
    render(staleMs);
  } finally {
    posting = false;
  }
}

// ---- Rendering ----
function setClass(name, on) { body.classList.toggle(name, !!on); }

const REASON_TEXT = {
  'no video': 'No signal from camera',
  'no sound': 'No sound from camera',
  'display not responding': 'Display not responding',
};

function render(staleMs) {
  const now = performance.now();
  const serverDown = serverDownSince !== null && now - serverDownSince > cfg.stall_seconds * 1000;
  const state = view ? view.state : 'ok';
  const flowing = everFlowed && staleMs < RECONNECTING_MS;
  const noSignal = staleMs > NO_SIGNAL_MS;
  const silenced = state === 'alarm-silenced' || (serverDown && backupSilenced);
  const muted = !!view && view.volume === 0;
  // Once a picture has been shown, anything but fresh frames is stale: the
  // <video> keeps showing the last frame, even during a reconnect.

  setClass('noserver', serverDown);
  setClass('alarm', state === 'alarm');
  setClass('silenced', silenced);
  setClass('starting', view && view.starting && !flowing);
  setClass('stale', everFlowed && !flowing);
  setClass('muted', muted);

  // Status: Live / Reconnecting / No signal.
  let status = 'Live', dot = 'ok';
  if (!flowing) {
    if (noSignal) { status = 'No signal'; dot = 'bad'; }
    else { status = everFlowed ? 'Reconnecting' : 'Connecting'; dot = 'wait'; }
  }
  $('status').textContent = status;
  $('dot').className = 'dot ' + dot;

  // The banner replaces the full-screen alarm once it's silenced.
  const reasons = view && view.reasons ? view.reasons : [];
  let banner = serverDown ? 'Monitor service not responding'
    : silenced && reasons.length ? reasons.map((r) => REASON_TEXT[r] || capitalize(r)).join(' · ')
    : 'No signal from camera';
  if (silenced) banner += ' · Alarm silenced';
  $('banner-text').textContent = banner;
  setClass('nosignal', noSignal || silenced);

  $('alarm-reasons').textContent = serverDown
    ? 'The monitor service has stopped. Check the monitor.'
    : (reasons.length ? capitalize(reasons.join(', ')) : '');

  if (view) $('vol').textContent = view.volume > 0 ? view.volume + '%' : view.volume < 0 ? '?' : '';

  // Screen. The server owns the backlight; dark only shows its state.
  const dark = !!view && !view.screen_on;
  if (wasDark && !dark) swallowFor(WAKE_SWALLOW_MS); // woken by a touch, a sound or signal loss
  wasDark = dark;
  setClass('dark', dark);
  setClass('sleeping', dark || now < shieldUntil);

  backupAlarm(serverDown);
}

// Keep the shield up for ms more, then take it down.
function swallowFor(ms) {
  const until = performance.now() + ms;
  if (until <= shieldUntil) return;
  shieldUntil = until;
  setTimeout(() => render(performance.now() - lastProgressAt), ms + 20);
}

function renderClock() {
  const d = new Date();
  $('clock').textContent = (d.getHours() % 12 || 12) + ':' + String(d.getMinutes()).padStart(2, '0');
}

function capitalize(s) { return s.charAt(0).toUpperCase() + s.slice(1); }

// The alarm chime: a G5 bell with five decaying partials. The Go server plays
// the same sound (chimeSample in internal/monitor/tone.go); keep them in step.
const CHIME_BASE = 784;
const CHIME_PERIOD_MS = 3600;
// [frequency ratio, peak gain, decay seconds]
const CHIME_PARTIALS = [[1, 0.55, 2.6], [2, 0.22, 1.8], [2.76, 0.16, 1.3], [5.4, 0.07, 0.7], [8.93, 0.035, 0.35]];

function ring(ctx, dest, t = ctx.currentTime) {
  const bus = ctx.createGain();
  bus.gain.value = 0.5;
  bus.connect(dest);
  for (const [ratio, amp, decay] of CHIME_PARTIALS) {
    const o = ctx.createOscillator();
    const g = ctx.createGain();
    o.type = 'sine';
    o.frequency.value = CHIME_BASE * ratio;
    g.gain.setValueAtTime(0.0001, t);
    g.gain.exponentialRampToValueAtTime(amp, t + 0.006);
    g.gain.exponentialRampToValueAtTime(0.0001, t + decay);
    o.connect(g).connect(bus);
    o.start(t);
    o.stop(t + decay + 0.05);
  }
}

// If the Go server itself is gone, nothing plays the ALSA tone. Chime from the
// page as a backup.
let backupTimer = null;
let backupSilenced = false;  // Silence pressed while the server was down
function backupAlarm(on) {
  if (!on) backupSilenced = false; // next outage chimes again
  // Volume 0 (last known) means no alarm sound, like the server's tone.
  on = on && !backupSilenced && !(view && view.volume === 0);
  if (on && backupTimer === null && audioCtx) {
    ring(audioCtx, audioCtx.destination);
    backupTimer = setInterval(() => ring(audioCtx, audioCtx.destination), CHIME_PERIOD_MS);
  } else if (!on && backupTimer !== null) {
    clearInterval(backupTimer); // a ring already started finishes on its own
    backupTimer = null;
  }
}

// ---- Controls ----
async function call(path, payload) {
  try {
    const res = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload || {}) });
    if (res.ok) { view = await res.json(); render(performance.now() - lastProgressAt); }
  } catch (e) { console.warn(path, e); }
}

function screenOff() {
  if (goingDark || body.classList.contains('dark')) return; // no double toggle
  goingDark = true;
  setClass('going-dark', true);
  setTimeout(async () => {
    await call('/api/screen-off'); // the server turns the backlight off, as the timer does
    goingDark = false;
    setClass('going-dark', false);
  }, SCREEN_OFF_NOTICE_MS);
}

function setupControls() {
  // Any touch counts as activity. While the screen is dark, and for a moment
  // after it wakes, the shield swallows touches so they only wake it.
  document.addEventListener('pointerdown', (e) => {
    if (goingDark) { // the notice covers the screen; it's about to go dark
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    if (body.classList.contains('sleeping')) {
      e.preventDefault();
      e.stopPropagation();
      swallowFor(WAKE_SWALLOW_MS);
    }
    // Outside the kiosk, browsers need a touch before sound can play.
    if (audioCtx) audioCtx.resume();
    if (video.muted) video.muted = false;
    call('/api/wake');
  }, true);

  $('screen-off').addEventListener('click', screenOff);

  $('silence').addEventListener('click', () => {
    if (body.classList.contains('noserver')) {
      // The server can't hear us; silence the page's own backup beep.
      backupSilenced = true;
      backupAlarm(true);
      setClass('silenced', true);
      return;
    }
    call('/api/silence');
  });
  const step = (d) => () => {
    const cur = view && view.volume >= 0 ? view.volume : 50;
    call('/api/volume', { volume: Math.max(0, Math.min(100, cur + d)) });
  };
  $('vol-down').addEventListener('click', step(-10));
  $('vol-up').addEventListener('click', step(10));
}

async function main() {
  if (new URLSearchParams(location.search).has('kiosk')) body.classList.add('kiosk');
  renderClock();
  setInterval(renderClock, 1000);
  while (!cfg) {
    try {
      cfg = await (await fetch('/api/config')).json();
    } catch (e) {
      $('status').textContent = 'Waiting';
      await new Promise((r) => setTimeout(r, 1000));
    }
  }
  const wakePct = (cfg.wake_dbfs - METER_FLOOR_DB) / -METER_FLOOR_DB * 100;
  $('meter-wake').style.bottom = Math.max(0, Math.min(100, wakePct)) + '%';
  // Rotating the page rotates touch targets with it.
  if (cfg.screen_rotate === 180) body.classList.add('rotate180');
  setupControls();
  connect();
  setInterval(sampleLevel, 50);
  setInterval(tick, 1000);
}

main();
