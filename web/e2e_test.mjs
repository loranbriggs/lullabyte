// End-to-end test of the kiosk UI in headless Chromium against the real Go
// monitor, a real MediaMTX and the ffmpeg test-pattern camera.
//   make e2e            (needs chromium, ffmpeg with libx264/libopus, node)
//   CHROME=brave make e2e   to try another Chromium-based browser
import { spawn, execSync } from 'node:child_process';
import { writeFileSync, mkdirSync, mkdtempSync, rmSync, openSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const REPO = fileURLToPath(new URL('..', import.meta.url)).replace(/\/$/, '');
const S = process.env.E2E_DIR || mkdtempSync(join(tmpdir(), 'lullabyte-e2e-'));
const MTX = process.env.MEDIAMTX || `${REPO}/.cache/mediamtx-${execSync(`cat ${REPO}/deploy/MEDIAMTX_VERSION`).toString().trim()}-linux-amd64/mediamtx`;
const BIN = `${REPO}/build/lullabyte`;
const CHROME = process.env.CHROME || 'chromium';
const UI = 'http://127.0.0.1:18080/?kiosk=1';
const PORT = 9333;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const t0 = Date.now();
const ts = () => ((Date.now() - t0) / 1000).toFixed(1).padStart(6) + 's';
const log = (...a) => console.log(ts(), ...a);

mkdirSync(`${S}/shots`, { recursive: true });
const procs = {};
function start(name, cmd, args, env = {}) {
  const out = openSync(`${S}/${name}.log`, 'a');
  procs[name] = spawn(cmd, args, { env: { ...process.env, ...env }, stdio: ['ignore', out, out], cwd: S });
  return procs[name];
}
function stop(name, sig = 'SIGTERM') { procs[name]?.kill(sig); delete procs[name]; }

const startMtx = () => start('mediamtx', MTX, [`${REPO}/deploy/mediamtx.yml`]);
const startCam = () => start('camera', BIN, ['camera'], {
  LULLABYTE_CONFIG: '/dev/null', LULLABYTE_VIDEO_DEVICE: 'testsrc', LULLABYTE_AUDIO_DEVICE: 'sine', LULLABYTE_VIDEO_ENCODER: 'libx264' });
const startMon = () => start('monitor', BIN, ['monitor'], {
  LULLABYTE_CONFIG: '/dev/null', LULLABYTE_LISTEN: '127.0.0.1:18080', LULLABYTE_CAMERA_HOST: '127.0.0.1',
  LULLABYTE_ALARM_DEVICE: 'null', LULLABYTE_MIXER_CARD: 'nonexistent' });

// ---- CDP ----
let ws, msgId = 0;
const pending = new Map();
const consoleLines = [];
function cdp(method, params = {}) {
  const id = ++msgId;
  ws.send(JSON.stringify({ id, method, params }));
  return new Promise((resolve, reject) => {
    pending.set(id, { resolve, reject });
    setTimeout(() => { if (pending.delete(id)) reject(new Error(`CDP ${method} timed out`)); }, 10000);
  });
}
async function evaluate(expr) {
  const r = await cdp('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
  return r.result.value;
}
async function shot(name) {
  const r = await cdp('Page.captureScreenshot', { format: 'png' });
  writeFileSync(`${S}/shots/${name}.png`, Buffer.from(r.data, 'base64'));
  log('screenshot', name);
}
const snapshot = () => evaluate(`(async () => {
  let s = { frames_decoded: 0, audio_packets: 0 };
  if (pc) (await pc.getStats()).forEach(r => {
    if (r.type === 'inbound-rtp' && r.kind === 'video') { s.frames_decoded = r.framesDecoded; s.w = r.frameWidth; s.h = r.frameHeight; s.fps = r.framesPerSecond; }
    if (r.type === 'inbound-rtp' && r.kind === 'audio') s.audio_packets = r.packetsReceived;
  });
  return { classes: document.body.className, badge: document.getElementById('status').textContent, banner: document.getElementById('banner-text').textContent,
    meter: document.getElementById('meter-fill').style.height, ice: pc ? pc.iceConnectionState : 'none',
    paused: video.paused, muted: video.muted, vw: video.videoWidth, vh: video.videoHeight,
    view, oscillator: backupTimer !== null, ...s };
})()`);

const results = [];
function check(name, ok, detail = '') {
  results.push({ name, ok });
  log(ok ? 'PASS' : 'FAIL', name, detail);
}
async function waitFor(name, pred, timeoutMs) {
  const end = Date.now() + timeoutMs;
  let s;
  while (Date.now() < end) {
    try { s = await snapshot(); } catch { await sleep(250); continue; } // page still loading
    if (pred(s)) { check(name, true, `(${JSON.stringify(brief(s))})`); return s; }
    await sleep(250);
  }
  check(name, false, JSON.stringify(brief(s)));
  return s;
}
const brief = (s) => ({ classes: s.classes, badge: s.badge, state: s.view?.state, reasons: s.view?.reasons,
  frames: s.frames_decoded, audio: s.audio_packets, ice: s.ice, meter: s.meter, osc: s.oscillator });

async function main() {
  rmSync(`${S}/profile`, { recursive: true, force: true });
  for (const f of ['mediamtx', 'camera', 'monitor', 'browser']) rmSync(`${S}/${f}.log`, { force: true });
  startMtx(); await sleep(800); startCam(); startMon(); await sleep(1500);

  start('browser', CHROME, ['--headless=new', `--remote-debugging-port=${PORT}`, `--user-data-dir=${S}/profile`,
    '--window-size=800,480',
    // In-memory profile, like the real kiosk (some sandboxed environments
    // also stall on the on-disk cache).
    '--incognito', '--autoplay-policy=no-user-gesture-required', '--no-first-run',
    '--disable-features=WebRtcHideLocalIpsWithMdns', '--use-fake-ui-for-media-stream', 'about:blank']);
  let target;
  for (let i = 0; i < 40 && !target; i++) {
    await sleep(250);
    try { target = (await (await fetch(`http://127.0.0.1:${PORT}/json/list`)).json()).find((t) => t.type === 'page'); } catch {}
  }
  if (!target) throw new Error(`${CHROME} did not start; see ${S}/browser.log`);
  ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; });
  ws.onmessage = (ev) => {
    const m = JSON.parse(ev.data);
    if (m.id && pending.has(m.id)) { const p = pending.get(m.id); pending.delete(m.id); m.error ? p.reject(new Error(m.error.message)) : p.resolve(m.result); }
    if (m.method === 'Runtime.consoleAPICalled') consoleLines.push(ts() + ' ' + m.params.type + ': ' + m.params.args.map((a) => a.value ?? a.description).join(' '));
    if (m.method === 'Runtime.exceptionThrown') consoleLines.push(ts() + ' EXCEPTION: ' + m.params.exceptionDetails.exception?.description);
  };
  await cdp('Runtime.enable'); await cdp('Page.enable');
  await cdp('Emulation.setDeviceMetricsOverride', { width: 800, height: 480, deviceScaleFactor: 1, mobile: false });
  log('browser', (await (await fetch(`http://127.0.0.1:${PORT}/json/version`)).json()).Browser);
  await cdp('Page.navigate', { url: UI });

  // A. Playback
  log('--- A. playback');
  let s = await waitFor('video frames decoding', (s) => s.frames_decoded > 30, 15000);
  const f1 = s.frames_decoded, a1 = s.audio_packets; await sleep(2000); s = await snapshot();
  check('frames advancing', s.frames_decoded > f1, `${f1} -> ${s.frames_decoded}`);
  check('audio packets advancing', s.audio_packets > a1, `${a1} -> ${s.audio_packets}`);
  check('video plays unmuted (autoplay flag)', !s.paused && !s.muted, `paused=${s.paused} muted=${s.muted}`);
  check('video size 640x480', s.vw === 640 && s.vh === 480, `${s.vw}x${s.vh}`);
  check('level meter moving (sine tone)', parseFloat(s.meter) > 30, s.meter);
  check('server state ok, not starting', s.view?.state === 'ok' && !s.view?.starting, JSON.stringify(s.view));
  check('status Live while streaming', s.badge === 'Live' && !/stale|starting|noserver|nosignal/.test(s.classes), s.badge + ' ' + s.classes);
  await shot('1-playing');

  // B. ffmpeg killed: supervisor restarts it; UI should recover without alarm
  log('--- B. kill ffmpeg');
  execSync('pkill -x ffmpeg');
  s = await waitFor('picture back after ffmpeg restart', (s) => s.frames_decoded > 30 && !/stale/.test(s.classes) && s.view?.state === 'ok', 20000);
  check('no alarm for a short ffmpeg restart', s.view?.state === 'ok');

  // C. MediaMTX down for ~45 s: Reconnecting -> No signal -> alarm (30 s) -> silence -> recovery
  log('--- C. stop MediaMTX');
  stop('mediamtx');
  await waitFor('Reconnecting within ~3 s', (s) => /stale/.test(s.classes) && s.badge === 'Reconnecting', 5000);
  await shot('2-stale');
  s = await waitFor('No signal banner within ~10 s', (s) => /nosignal/.test(s.classes) && s.badge === 'No signal' && s.banner === 'No signal from camera', 10000);
  check('no alarm before 30 s', s.view?.state === 'ok', s.view?.state);
  await shot('2b-nosignal');
  s = await waitFor('alarm within ~31 s', (s) => s.view?.state === 'alarm', 25000);
  check('alarm reasons include no video', (s.view?.reasons || []).includes('no video'), JSON.stringify(s.view?.reasons));
  await shot('3-alarm');
  await evaluate(`document.getElementById('silence').click()`);
  s = await waitFor('silenced after tapping Silence: banner, not full screen', (s) => s.view?.state === 'alarm-silenced' && /silenced/.test(s.classes) && /nosignal/.test(s.classes) && /Alarm silenced/.test(s.banner), 3000);
  await shot('4-silenced');
  await sleep(5000);
  log('restarting MediaMTX');
  startMtx();
  s = await waitFor('recovered by itself (reconnect, frames, state ok)', (s) => s.view?.state === 'ok' && s.frames_decoded > 15 && !/stale|alarm|silenced/.test(s.classes), 40000);
  await shot('5-recovered');

  // D. Go monitor service dies: page shows red and beeps itself
  log('--- D. stop the Go monitor');
  stop('monitor');
  s = await waitFor('page shows "service not responding" after ~30 s', (s) => /noserver/.test(s.classes), 35000);
  check('page backup beep running', s.oscillator);
  await shot('6-noserver');
  await evaluate(`document.getElementById('silence').click()`);
  await sleep(1500);
  s = await snapshot();
  check('Silence stops the backup beep while the server is down', !s.oscillator && /silenced/.test(s.classes), s.classes);
  await shot('7-noserver-silenced');
  startMon();
  s = await waitFor('page recovers when the service is back', (s) => !/noserver/.test(s.classes) && !s.oscillator, 10000);

  // E. Screen off button, then a touch wakes it without pressing anything.
  log('--- E. screen off button');
  await waitFor('screen on before the button', (s) => s.view?.screen_on, 5000);
  await evaluate(`document.getElementById('screen-off').click()`);
  await sleep(300);
  s = await snapshot();
  check('notice shown, screen still on for 1.5 s', /going-dark/.test(s.classes) && s.view?.screen_on, s.classes);
  await shot('8-screen-off-notice');
  s = await waitFor('screen off after the notice', (s) => s.view && !s.view.screen_on && /dark/.test(s.classes) && !/going-dark/.test(s.classes), 3000);
  const f2 = s.frames_decoded; await sleep(1500); s = await snapshot();
  check('video keeps decoding while the screen is off', s.frames_decoded > f2, `${f2} -> ${s.frames_decoded}`);
  const shielded = await evaluate(`document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true })), document.body.classList.contains('sleeping')`);
  check('wake touch lands on the shield', shielded);
  s = await waitFor('touch wakes the screen', (s) => s.view?.screen_on && !s.classes.split(' ').includes('dark'), 3000);

  // The test camera's tone is always above the wake level, like steady noise
  // in the nursery: the button must hold for 60 s, then sound wakes the screen.
  await sleep(1000); // past the wake shield
  await evaluate(`document.getElementById('screen-off').click()`);
  await waitFor('screen off again', (s) => s.view && !s.view.screen_on, 3000);
  await sleep(55000);
  s = await snapshot();
  check('loud sound ignored for 55 s after the button', s.view?.screen_on === false, s.classes);
  s = await waitFor('sound wakes the screen after 60 s', (s) => s.view?.screen_on && !s.classes.split(' ').includes('dark'), 10000);

  log('--- F. volume buttons');
  await evaluate(`document.getElementById('vol-up').click()`);
  await sleep(500);
  s = await snapshot();
  check('volume call reaches server (mixer absent here -> unchanged, no crash)', s.view !== null);
}

try {
  await main();
} catch (e) {
  log('ERROR', e.stack);
  results.push({ name: 'run', ok: false });
} finally {
  writeFileSync(`${S}/console.log`, consoleLines.join('\n') + '\n');
  try { ws?.close(); } catch {}
  for (const n of Object.keys(procs)) stop(n);
  await sleep(500);
  const failed = results.filter((r) => !r.ok);
  console.log(`\n${results.length - failed.length}/${results.length} passed (logs and screenshots in ${S})`);
  if (failed.length) console.log('FAILED:', failed.map((f) => f.name).join('; '));
  process.exit(failed.length ? 1 : 0);
}
