// Smoke test for app.js without a browser: fake DOM, fetch, WebRTC and timers.
// Run: node web/app_test.mjs
import { readFileSync } from 'node:fs';
import vm from 'node:vm';
import assert from 'node:assert/strict';

const src = readFileSync(new URL('./app.js', import.meta.url), 'utf8');

// ---- fake clock and timers ----
let now = 0;
let timers = [];
let nextId = 1;
const addTimer = (fn, ms, repeat) => { const id = nextId++; timers.push({ id, at: now + ms, ms, fn, repeat }); return id; };
const clearTimer = (id) => { timers = timers.filter((t) => t.id !== id); };
const flush = async () => { for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r)); };
async function advance(ms) {
  const end = now + ms;
  for (;;) {
    timers.sort((a, b) => a.at - b.at);
    const t = timers[0];
    if (!t || t.at > end) break;
    now = t.at;
    if (t.repeat) t.at += t.ms; else clearTimer(t.id);
    t.fn();
    await flush();
  }
  now = end;
  await flush();
}

// ---- fake DOM ----
const classes = new Set();
const body = {
  classList: {
    add: (c) => classes.add(c), remove: (c) => classes.delete(c), contains: (c) => classes.has(c),
    toggle: (c, on) => (on ? classes.add(c) : classes.delete(c)),
  },
};
const els = {};
const el = (id) => (els[id] ||= { id, style: {}, textContent: '', className: '', listeners: {},
  addEventListener(type, fn) { this.listeners[type] = fn; } });
const docListeners = {};
const video = Object.assign(el('video'), { muted: false, srcObject: null, play: () => Promise.resolve() });

// ---- fake WebRTC ----
let frames = 0, audioPkts = 0;
const pcs = [];
class FakePC {
  constructor() { this.closed = false; this.iceGatheringState = 'complete'; this.iceConnectionState = 'connected'; this.connectionState = 'connected'; pcs.push(this); }
  addTransceiver() {}
  async createOffer() { return { type: 'offer', sdp: 'offer-sdp' }; }
  async setLocalDescription(d) { this.localDescription = d; }
  async setRemoteDescription(d) { this.remote = d; }
  addEventListener() {} removeEventListener() {}
  async getStats() {
    return new Map([
      ['v', { type: 'inbound-rtp', kind: 'video', framesDecoded: frames, packetsReceived: frames * 2 }],
      ['a', { type: 'inbound-rtp', kind: 'audio', packetsReceived: audioPkts }],
    ]);
  }
  close() { this.closed = true; }
}

// ---- fake server ----
const posts = [];
let view = { state: 'ok', reasons: [], starting: false, screen_on: true, volume: 40 };
let serverUp = true;
const whepPosts = [];
async function fakeFetch(url, opts = {}) {
  if (!serverUp && url.startsWith('/')) throw new TypeError('connection refused');
  const json = (v) => ({ ok: true, status: 200, json: async () => v });
  if (url === '/api/config') return json({ whep_url: 'http://cam:8889/nursery/whep', stall_seconds: 10, wake_dbfs: -35 });
  if (url === '/api/screen-off') view = { ...view, screen_on: false };
  if (url.startsWith('/api/')) { posts.push({ url, body: JSON.parse(opts.body || '{}') }); return json(view); }
  if (url.endsWith('/whep') && opts.method === 'POST') {
    whepPosts.push(opts.body);
    return { status: 201, headers: { get: () => '/nursery/whep/abc' }, text: async () => 'answer-sdp' };
  }
  return { ok: true, status: 200 };
}

const ctx = vm.createContext({
  partials: 0,
  document: { body, getElementById: el, addEventListener: (t, fn) => { docListeners[t] = fn; } },
  location: { search: '' },
  performance: { now: () => now },
  setTimeout: (fn, ms) => addTimer(fn, ms, false), clearTimeout: clearTimer,
  setInterval: (fn, ms) => addTimer(fn, ms, true), clearInterval: clearTimer,
  fetch: fakeFetch, URL, URLSearchParams, Math, Number, JSON, console: { warn() {}, log() {} },
  RTCPeerConnection: FakePC,
  MediaStream: class { constructor() { this.tracks = []; } addTrack(t) { this.tracks.push(t); } },
  Float32Array,
  AudioContext: class {
    constructor() { this.currentTime = 0; this.destination = {}; }
    resume() {}
    createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
    createAnalyser() { return { fftSize: 0, connect() {}, getFloatTimeDomainData: (b) => b.fill(0.5) }; }
    // Each oscillator is one partial of a chime; ctx.partials counts them.
    createOscillator() { return { frequency: {}, connect: (g) => g, start() { ctx.partials++; }, stop() {} }; }
    createGain() { return { gain: { setValueAtTime() {}, exponentialRampToValueAtTime() {} }, connect: (d) => d }; }
  },
});

let failures = 0;
async function step(name, fn) {
  try { await fn(); console.log('ok  ', name); } catch (e) { failures++; console.log('FAIL', name, '\n', e.message); }
}

vm.runInContext(src, ctx);
await flush();

await step('connects over WHEP on start', async () => {
  assert.equal(whepPosts.length, 1);
  assert.equal(whepPosts[0], 'offer-sdp');
  assert.equal(pcs[0].remote.sdp, 'answer-sdp');
});

const pc = pcs[0];
// Real Chromium aborts the first play() when the second track arrives; that
// must not be mistaken for an autoplay refusal (which mutes the video).
let plays = 0;
video.play = () => (++plays === 1
  ? Promise.reject(Object.assign(new Error('interrupted'), { name: 'AbortError' }))
  : Promise.resolve());
pc.ontrack({ track: { kind: 'video' } });
const firstSrc = video.srcObject;
pc.ontrack({ track: { kind: 'audio' } });
await flush();
await step('tracks share one source and an aborted play() does not mute', async () => {
  assert.equal(video.srcObject, firstSrc, 'srcObject set once');
  assert.equal(video.muted, false);
});

await step('posts stats every second while streaming', async () => {
  for (let i = 0; i < 3; i++) { frames += 15; audioPkts += 50; await advance(1000); }
  const stats = posts.filter((p) => p.url === '/api/stats');
  assert.equal(stats.length, 3);
  const last = stats.at(-1).body;
  assert.equal(last.frames_decoded, 45);
  assert.equal(last.audio_packets, 150);
  assert.equal(last.ice_state, 'connected');
  assert.ok(Math.abs(last.level_dbfs - -6) < 0.2, 'level ~ -6 dBFS, got ' + last.level_dbfs);
  assert.ok(!classes.has('stale') && !classes.has('alarm'));
  assert.equal(els.vol.textContent, '40%');
  assert.equal(els.dot.className, 'dot ok');
  assert.equal(els.status.textContent, 'Live');
  assert.match(els.clock.textContent, /^\d{1,2}:\d\d$/);
});

await step('status says Reconnecting after 3 s without frames', async () => {
  await advance(2000);
  assert.ok(!classes.has('stale'), 'not stale at 2 s');
  await advance(1000);
  assert.ok(classes.has('stale'));
  assert.equal(els.status.textContent, 'Reconnecting');
  assert.equal(els.dot.className, 'dot wait');
  assert.ok(!classes.has('nosignal'), 'no banner yet');
});

await step('reconnects after 5 s without frames', async () => {
  await advance(3000);
  assert.ok(pc.closed, 'old connection closed');
  frames = 0; audioPkts = 0; // a new connection's counters start from zero
  await advance(1100);
  assert.equal(whepPosts.length, 2, 'new WHEP offer sent');
});

await step('renders alarm and silenced states from the server', async () => {
  await advance(4000); // last frame at 3 s; now past 13 s
  assert.equal(els.status.textContent, 'No signal', 'after 10 s without frames');
  assert.equal(els.dot.className, 'dot bad');
  assert.ok(classes.has('nosignal'), 'banner shown');
  assert.equal(els['banner-text'].textContent, 'No signal from camera');
  view = { ...view, state: 'alarm', reasons: ['no video'] };
  await advance(1000);
  assert.ok(classes.has('alarm'));
  assert.equal(els['alarm-reasons'].textContent, 'No video');
  view = { ...view, state: 'alarm-silenced' };
  await advance(1000);
  assert.ok(classes.has('silenced') && !classes.has('alarm'));
  assert.ok(classes.has('nosignal'), 'silenced shows the banner, not the full screen');
  assert.equal(els['banner-text'].textContent, 'No signal from camera · Alarm silenced');
  view = { ...view, state: 'ok', reasons: [] };
  await advance(1000);
  assert.ok(!classes.has('silenced') && !classes.has('alarm'));
});

await step('wake touch is swallowed while the screen is dark', async () => {
  view = { ...view, screen_on: false };
  await advance(1000);
  assert.ok(classes.has('sleeping'));
  let stopped = false;
  view = { ...view, screen_on: true };
  docListeners.pointerdown({ preventDefault() {}, stopPropagation() { stopped = true; } });
  await flush();
  assert.ok(stopped, 'touch stopped');
  assert.ok(posts.at(-1).url === '/api/wake');
  assert.ok(classes.has('sleeping'), 'shield stays up while the finger is down');
  await advance(400);
  assert.ok(classes.has('sleeping'), 'touches within 500 ms are still swallowed');
  await advance(300);
  assert.ok(!classes.has('sleeping'), 'shield gone after 500 ms');
});

await step('Screen off button: notice, then dark; no double toggle', async () => {
  const before = posts.filter((p) => p.url === '/api/screen-off').length;
  els['screen-off'].listeners.click();
  assert.ok(classes.has('going-dark'), 'notice shown');
  els['screen-off'].listeners.click(); // ignored
  let stopped = false;
  docListeners.pointerdown({ preventDefault() {}, stopPropagation() { stopped = true; } });
  assert.ok(stopped, 'touches during the notice are swallowed');
  await advance(1400);
  assert.equal(posts.filter((p) => p.url === '/api/screen-off').length, before, 'not before 1.5 s');
  await advance(200);
  assert.equal(posts.filter((p) => p.url === '/api/screen-off').length, before + 1, 'exactly one call');
  assert.ok(!classes.has('going-dark') && classes.has('dark') && classes.has('sleeping'));
  els['screen-off'].listeners.click(); // already dark: ignored
  assert.ok(!classes.has('going-dark'));
  view = { ...view, screen_on: true }; // e.g. a loud sound woke it
  await advance(1000);
  assert.ok(!classes.has('dark'));
  assert.ok(classes.has('sleeping'), 'touches swallowed just after an automatic wake');
  await advance(600);
  assert.ok(!classes.has('sleeping'));
});

await step('volume 0 shows the mute icon and no backup beep', async () => {
  view = { ...view, volume: 0 };
  await advance(1000);
  assert.ok(classes.has('muted'));
  assert.equal(els.vol.textContent, '');
  view = { ...view, volume: 40 };
  await advance(1000);
  assert.ok(!classes.has('muted'));
  assert.equal(els.vol.textContent, '40%');
});

await step('volume buttons post the new volume', async () => {
  els['vol-up'].listeners.click();
  await flush();
  const p = posts.filter((x) => x.url === '/api/volume').at(-1);
  assert.equal(p.body.volume, 50);
});

await step('backup alarm when the Go server is gone', async () => {
  serverUp = false;
  await advance(9000);
  assert.ok(!classes.has('noserver'), 'not before the stall time');
  await advance(3000);
  assert.ok(classes.has('noserver'));
  assert.equal(ctx.partials, 5, 'page chimes itself at once: one bell, five partials');
  await advance(3600);
  assert.equal(ctx.partials, 10, 'and again every 3.6 s');
  els.silence.listeners.click();
  await advance(4000);
  assert.equal(ctx.partials, 10, 'Silence stops the backup chime');
  assert.ok(classes.has('silenced'));
  await advance(1000);
  assert.match(els['banner-text'].textContent, /Monitor service not responding · Alarm silenced/);
  assert.equal(ctx.partials, 10, 'stays silent while the server is still down');
  serverUp = true;
  await advance(1000);
  assert.ok(!classes.has('noserver'));
  await advance(4000);
  assert.equal(ctx.partials, 10, 'chiming stopped');
});

if (failures) { console.log(failures + ' failed'); process.exit(1); }
console.log('all app.js tests passed');
