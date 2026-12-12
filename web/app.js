'use strict';
// Lullabyte kiosk UI. Plays the camera over WHEP, reports playback stats to
// the local Go server every second, and renders the state it returns.
// The Go server owns the alarm; this page only reports what it sees.

const $ = (id) => document.getElementById(id);
const video = $('video');
const body = document.body;

const STALE_BADGE_MS = 2000;   // dim the picture and say so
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
let shieldUntil = 0;         // see setupControls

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

function render(staleMs) {
  const serverDown = serverDownSince !== null && performance.now() - serverDownSince > cfg.stall_seconds * 1000;
  const state = view ? view.state : 'ok';
  const flowing = everFlowed && staleMs < STALE_BADGE_MS;
  // Once a picture has been shown, anything but fresh frames is stale: the
  // <video> keeps showing the last frame, even during a reconnect.

  setClass('noserver', serverDown);
  setClass('alarm', state === 'alarm');
  setClass('silenced', state === 'alarm-silenced' || (serverDown && backupSilenced));
  setClass('starting', view && view.starting && !flowing);
  setClass('stale', everFlowed && !flowing);
  // Keep the shield up briefly after a waking touch, until the finger lifts.
  setClass('sleeping', (view && !view.screen_on) || performance.now() < shieldUntil);

  let badge = '';
  if (serverDown) badge = 'Monitor service not responding';
  else if (everFlowed && !flowing) badge = 'No new picture for ' + Math.round(staleMs / 1000) + ' s';
  else if (!flowing) badge = 'Connecting…';
  $('status').textContent = badge;

  $('silenced-note').textContent = serverDown
    ? 'Silenced. The alarm re-arms when the monitor service comes back.'
    : 'Silenced. The alarm re-arms when the signal returns.';
  $('alarm-reasons').textContent = serverDown
    ? 'The monitor service has stopped. Check the monitor.'
    : (view && view.reasons && view.reasons.length ? capitalize(view.reasons.join(', ')) : '');

  const dot = $('dot');
  dot.className = 'dot ' + (flowing ? 'ok' : pc ? 'wait' : 'bad');
  if (view && view.volume >= 0) $('vol').textContent = view.volume + '%';

  backupAlarm(serverDown);
}

function capitalize(s) { return s.charAt(0).toUpperCase() + s.slice(1); }

// If the Go server itself is gone, nothing plays the ALSA tone. Beep from the
// page as a backup.
let backupOsc = null;
let backupSilenced = false;  // Silence pressed while the server was down
function backupAlarm(on) {
  if (!on) backupSilenced = false; // next outage beeps again
  on = on && !backupSilenced;
  if (on && !backupOsc && audioCtx) {
    backupOsc = audioCtx.createOscillator();
    const gain = audioCtx.createGain();
    backupOsc.frequency.value = 880;
    gain.gain.value = 0;
    const t = audioCtx.currentTime;
    for (let i = 0; i < 3600; i++) { // an hour of beeps; re-created if needed
      gain.gain.setValueAtTime(0.6, t + i);
      gain.gain.setValueAtTime(0, t + i + 0.3);
    }
    backupOsc.connect(gain).connect(audioCtx.destination);
    backupOsc.start();
  } else if (!on && backupOsc) {
    backupOsc.stop();
    backupOsc = null;
  }
}

// ---- Controls ----
async function call(path, payload) {
  try {
    const res = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload || {}) });
    if (res.ok) { view = await res.json(); render(performance.now() - lastProgressAt); }
  } catch (e) { console.warn(path, e); }
}

function setupControls() {
  // Any touch counts as activity. While the screen is dark, the shield
  // swallows the touch so it only wakes the screen.
  document.addEventListener('pointerdown', (e) => {
    if (body.classList.contains('sleeping')) {
      e.preventDefault();
      e.stopPropagation();
      shieldUntil = performance.now() + 600;
      setTimeout(() => render(performance.now() - lastProgressAt), 650);
    }
    // Outside the kiosk, browsers need a touch before sound can play.
    if (audioCtx) audioCtx.resume();
    if (video.muted) video.muted = false;
    call('/api/wake');
  }, true);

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
  while (!cfg) {
    try {
      cfg = await (await fetch('/api/config')).json();
    } catch (e) {
      $('status').textContent = 'Waiting for the monitor service…';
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
