'use strict';

(() => {
  const SVG_NS = 'http://www.w3.org/2000/svg';

  // ---------- i18n ----------
  const I18N = {
    es: {
      remaining: 'Restante', phase: 'Fase', weather: 'Pista / Aire', driver: 'Piloto', gap: 'Líder',
      interval: 'Int.', last: 'Última', best: 'Mejor', sectors: 'Sectores', top: 'Punta', waiting: 'Esperando a que empiece una sesión…',
      noTrack: 'El mapa del circuito aún no está disponible', connecting: 'Conectando…',
      reconnecting: 'Conexión perdida. Reconectando…', leader: 'Líder', lap: 'V', laps: 'V',
      phases: ['Antes de la sesión', 'Vuelta de reconocimiento', 'Parrilla', 'Vuelta de formación',
        'Semáforo', 'Bandera verde', 'Safety car', 'Sesión detenida', 'Sesión terminada', 'Pausa'],
    },
    en: {
      remaining: 'Remaining', phase: 'Phase', weather: 'Track / Air', driver: 'Driver', gap: 'Leader',
      interval: 'Int.', last: 'Last', best: 'Best', sectors: 'Sectors', top: 'Top', waiting: 'Waiting for a session to start…',
      noTrack: 'The track map is not available yet', connecting: 'Connecting…',
      reconnecting: 'Connection lost. Reconnecting…', leader: 'Leader', lap: 'L', laps: 'L',
      phases: ['Before session', 'Reconnaissance laps', 'Grid walk-through', 'Formation lap',
        'Countdown', 'Green flag', 'Full course yellow', 'Session stopped', 'Session over', 'Paused'],
    },
  };
  const lang = (navigator.language || 'es').toLowerCase().startsWith('es') ? 'es' : 'en';
  const t = I18N[lang];
  document.documentElement.lang = lang;
  document.querySelectorAll('[data-i18n]').forEach((el) => { el.textContent = t[el.dataset.i18n]; });

  // ---------- DOM ----------
  const $ = (id) => document.getElementById(id);
  const mapEl = $('map');
  const trackLayer = $('trackLayer');
  const carsLayer = $('carsLayer');
  const sectorsLayer = $('sectorsLayer');
  const towerBody = $('towerBody');
  const overlay = $('overlay');
  const overlayText = $('overlayText');
  const connEl = $('conn');

  // ---------- state ----------
  const cars = new Map(); // id -> car view (map marker + tower row + interpolation)
  let trackUrl = null;
  let trackSize = { width: 1000, height: 600 };
  let carRadius = 18;
  let selectedId = null;
  let lastFrameAt = 0;
  let frameInterval = 250; // ms, smoothed
  let session = null;
  let sessionReceivedAt = 0;
  let shownRemaining = null; // s, so the clock never jumps back up by a second
  // the timing tower is calm: it refreshes every TOWER_INTERVAL, and at once
  // when the order changes, a lap ends or a car enters or leaves the pits
  const TOWER_INTERVAL = 5000;
  let lastTowerAt = 0;
  let towerOrder = '';
  let towerEvents = '';

  // ---------- formatting ----------
  function fmtLap(s) {
    if (!(s > 0)) return '-';
    const m = Math.floor(s / 60);
    const sec = s - m * 60;
    return (m > 0 ? `${m}:${sec.toFixed(3).padStart(6, '0')}` : sec.toFixed(3));
  }

  function fmtGap(seconds, laps, isLeader) {
    if (isLeader) return t.leader;
    if (laps >= 1) return `+${Math.floor(laps)} ${t.laps}`;
    if (!(seconds > 0)) return '-';
    return `+${seconds.toFixed(3)}`;
  }

  function fmtClock(s) {
    if (!(s > 0)) return '00:00';
    s = Math.floor(s);
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const sec = s % 60;
    const mm = String(m).padStart(2, '0');
    const ss = String(sec).padStart(2, '0');
    return h > 0 ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
  }

  // stable colour per car class
  const classColors = new Map();
  const PALETTE = ['#4fc3f7', '#ff8a65', '#81c784', '#ba68c8', '#ffd54f', '#e57373', '#4db6ac', '#90a4ae'];
  function classColor(cls) {
    const key = cls || '-';
    if (!classColors.has(key)) classColors.set(key, PALETTE[classColors.size % PALETTE.length]);
    return classColors.get(key);
  }

  // ---------- overlay / connection ----------
  function showOverlay(text) {
    overlayText.textContent = text;
    overlay.hidden = !text;
  }

  function setConn(state) {
    connEl.className = `conn conn-${state}`;
    connEl.title = state;
  }

  // ---------- track ----------
  async function loadTrack(track) {
    const url = track ? track.url : null;
    if (url === trackUrl) return;
    trackUrl = url;
    trackLayer.replaceChildren();
    resetSectors();
    if (!track) return;

    trackSize = { width: track.width, height: track.height };
    mapEl.setAttribute('viewBox', `0 0 ${track.width} ${track.height}`);
    updateRadius();

    try {
      const res = await fetch(url, { cache: 'force-cache' });
      if (!res.ok) throw new Error(res.statusText);
      const text = await res.text();
      if (url !== trackUrl) return; // the track changed while downloading
      const doc = new DOMParser().parseFromString(text, 'image/svg+xml');
      const root = doc.documentElement;
      if (root.nodeName !== 'svg') throw new Error('invalid svg');
      const svg = document.importNode(root, true);
      svg.setAttribute('width', track.width);
      svg.setAttribute('height', track.height);
      svg.setAttribute('overflow', 'visible');
      trackLayer.replaceChildren(svg);
      sectors.pending = true;
    } catch (err) {
      console.error('track map:', err);
      trackUrl = null; // retry on the next frame
    }
  }

  // ---------- sectors ----------
  // The server learns where each sector starts from the cars. The lines are
  // drawn across the racing line, and each sector's stretch of track turns
  // yellow under a local yellow flag.
  const SECTOR_SAMPLES = 800;
  const sectors = { pending: false, path: null, local: [], map: [], width: 0, overlays: [], key: '' };

  function resetSectors() {
    sectorsLayer.replaceChildren();
    Object.assign(sectors, { pending: false, path: null, local: [], map: [], width: 0, overlays: [], key: '' });
  }

  // prepareTrackPath samples the racing line, in its own coordinates (for the
  // yellow overlays, drawn next to it) and in map coordinates (for the lines).
  function prepareTrackPath() {
    const paths = [...trackLayer.querySelectorAll('path')];
    const main = trackLayer.querySelector('[stroke="#000000"] path')
      || paths.sort((a, b) => b.getTotalLength() - a.getTotalLength())[0];
    if (!main) return false;
    const own = main.getScreenCTM();
    const map = mapEl.getScreenCTM();
    if (!own || !map) return false;
    const toMap = map.inverse().multiply(own);
    const total = main.getTotalLength();
    const local = [];
    const mapped = [];
    for (let i = 0; i < SECTOR_SAMPLES; i++) {
      const p = main.getPointAtLength((total * i) / SECTOR_SAMPLES);
      local.push({ x: p.x, y: p.y });
      mapped.push(new DOMPoint(p.x, p.y).matrixTransform(toMap));
    }
    const group = main.parentNode;
    const strokeWidth = parseFloat(group.getAttribute('stroke-width')) || 9;
    sectors.width = strokeWidth * Math.hypot(toMap.a, toMap.b);
    sectors.overlays = [1, 2, 3].map(() => {
      const o = document.createElementNS(SVG_NS, 'path');
      o.classList.add('sector-yellow');
      group.appendChild(o);
      return o;
    });
    Object.assign(sectors, { path: main, local, map: mapped, pending: false, key: '' });
    return true;
  }

  function nearestSample(x, y) {
    let best = 0;
    let bestD = Infinity;
    sectors.map.forEach((p, i) => {
      const d = (p.x - x) ** 2 + (p.y - y) ** 2;
      if (d < bestD) { bestD = d; best = i; }
    });
    return best;
  }

  function updateSectors(lines, flags) {
    if (sectors.pending && !prepareTrackPath()) return;
    if (!sectors.path) return;
    const key = JSON.stringify(lines) + carRadius.toFixed(2);
    if (key !== sectors.key) {
      sectors.key = key;
      drawSectorLines(lines);
    }
    sectors.overlays.forEach((o, k) => {
      const yellow = String(flags[k] || '').toUpperCase().includes('YELLOW');
      o.classList.toggle('on', yellow && o.hasAttribute('d'));
    });
  }

  function drawSectorLines(lines) {
    sectorsLayer.replaceChildren();
    const n = sectors.map.length;
    const idx = {};
    lines.forEach((l) => {
      const i = nearestSample(l.x, l.y);
      idx[l.s] = i;
      const a = sectors.map[(i - 3 + n) % n];
      const b = sectors.map[(i + 3) % n];
      const len = Math.hypot(b.x - a.x, b.y - a.y) || 1;
      const nx = -(b.y - a.y) / len;
      const ny = (b.x - a.x) / len;
      const p = sectors.map[i];
      const h = sectors.width * 0.85;
      const line = document.createElementNS(SVG_NS, 'line');
      line.setAttribute('x1', p.x - nx * h);
      line.setAttribute('y1', p.y - ny * h);
      line.setAttribute('x2', p.x + nx * h);
      line.setAttribute('y2', p.y + ny * h);
      line.setAttribute('stroke-width', Math.max(sectors.width * 0.18, carRadius * 0.16));
      line.classList.add('sector-line');
      if (l.s === 1) line.classList.add('finish');
      const label = document.createElementNS(SVG_NS, 'text');
      label.setAttribute('x', p.x + nx * (h + carRadius * 0.9));
      label.setAttribute('y', p.y + ny * (h + carRadius * 0.9));
      label.setAttribute('font-size', carRadius * 0.8);
      label.classList.add('sector-label');
      label.textContent = `S${l.s}`;
      sectorsLayer.append(line, label);
    });

    // the yellow stretches need the three lines
    if (idx[1] === undefined || idx[2] === undefined || idx[3] === undefined) {
      sectors.overlays.forEach((o) => o.removeAttribute('d'));
      return;
    }
    const ahead = (a, b) => (b - a + n) % n;
    // the path may run against the direction of the race
    const forward = ahead(idx[1], idx[2]) < ahead(idx[1], idx[3]);
    [1, 2, 3].forEach((s, k) => {
      const next = (s % 3) + 1;
      const from = forward ? idx[s] : idx[next];
      const to = forward ? idx[next] : idx[s];
      const pts = [];
      for (let steps = 0; steps <= ahead(from, to); steps++) pts.push(sectors.local[(from + steps) % n]);
      sectors.overlays[k].setAttribute('d', 'M ' + pts.map((p) => `${p.x.toFixed(2)},${p.y.toFixed(2)}`).join(' L '));
    });
  }

  // ---------- cars ----------
  function createCar(id) {
    const g = document.createElementNS(SVG_NS, 'g');
    g.classList.add('car');
    const circle = document.createElementNS(SVG_NS, 'circle');
    const label = document.createElementNS(SVG_NS, 'text');
    const title = document.createElementNS(SVG_NS, 'title');
    g.append(circle, label, title);
    g.addEventListener('click', () => select(id));
    carsLayer.appendChild(g);

    const row = document.createElement('tr');
    row.innerHTML = '<td class="c-pos"></td><td class="c-drv"><div class="drv"><span class="cls-bar"></span>'
      + '<span class="drv-code"></span><span class="drv-name"></span></div></td>'
      + '<td class="c-gap"></td><td class="c-int"></td><td class="c-last"></td><td class="c-best"></td>'
      + '<td class="c-sec"><span></span><span></span><span></span></td><td class="c-top"></td><td class="c-st"></td>';
    row.addEventListener('click', () => select(id));
    const cells = {
      pos: row.querySelector('.c-pos'),
      bar: row.querySelector('.cls-bar'),
      code: row.querySelector('.drv-code'),
      name: row.querySelector('.drv-name'),
      gap: row.querySelector('.c-gap'),
      int: row.querySelector('.c-int'),
      last: row.querySelector('.c-last'),
      best: row.querySelector('.c-best'),
      sec: [...row.querySelectorAll('.c-sec span')],
      top: row.querySelector('.c-top'),
      st: row.querySelector('.c-st'),
    };

    const c = {
      id, g, circle, label, title, row, cells,
      from: null, to: null, cur: null, t0: 0, dur: 0,
      pos: 0, last: {},
    };
    sizeMarker(c);
    return c;
  }

  // Markers keep the same size on screen (12-17 px radius) whatever the
  // track size or the screen width, so they stay readable on a phone.
  function updateRadius() {
    const rect = mapEl.getBoundingClientRect();
    const scale = Math.min(rect.width / trackSize.width, rect.height / trackSize.height);
    if (!(scale > 0)) return;
    const px = Math.max(12, Math.min(17, rect.width / 55));
    carRadius = px / scale;
    cars.forEach((c) => sizeMarker(c));
  }
  window.addEventListener('resize', () => { updateRadius(); sectors.key = ''; });

  function sizeMarker(c) {
    c.circle.setAttribute('r', carRadius);
    c.circle.setAttribute('stroke-width', carRadius * 0.12);
    c.label.setAttribute('font-size', carRadius * 0.66);
    fitLabel(c);
  }

  // a three letter code always fits inside the circle, whatever the font
  function fitLabel(c) {
    if ((c.label.textContent || '').length >= 3) {
      c.label.setAttribute('textLength', carRadius * 1.42);
      c.label.setAttribute('lengthAdjust', 'spacingAndGlyphs');
    } else {
      c.label.removeAttribute('textLength');
    }
  }

  function setText(el, value) {
    if (el.textContent !== value) el.textContent = value;
  }

  function removeCar(c) {
    c.g.remove();
    c.row.remove();
    cars.delete(c.id);
  }

  function select(id) {
    selectedId = selectedId === id ? null : id;
    cars.forEach((c) => {
      const sel = c.id === selectedId;
      c.g.classList.toggle('selected', sel);
      c.row.classList.toggle('selected', sel);
    });
    // keep the selected car above the others
    const sc = cars.get(selectedId);
    if (sc) carsLayer.appendChild(sc.g);
  }

  function flashRow(row, cls) {
    row.classList.remove('up', 'down');
    void row.offsetWidth; // restart the transition
    row.classList.add(cls);
    setTimeout(() => row.classList.remove(cls), 600);
  }

  // ---------- frame handling ----------
  function onFrame(f) {
    const now = performance.now();
    if (lastFrameAt) {
      const dt = Math.min(1000, Math.max(50, now - lastFrameAt));
      frameInterval = frameInterval * 0.8 + dt * 0.2;
    }
    lastFrameAt = now;

    if (!f.running) {
      towerOrder = '';
      session = null;
      updateSession();
      loadTrack(null);
      cars.forEach(removeCar);
      showOverlay(t.waiting);
      return;
    }

    // the session time only moves when the server sends new session info
    // (about once a second); car frames in between repeat the same time
    const prev = session;
    session = f.session;
    if (!prev || !session || session.et !== prev.et || session.session !== prev.session) sessionReceivedAt = now;
    if (!prev || !session || session.session !== prev.session) shownRemaining = null;
    updateSession();
    loadTrack(f.track);
    updateSectors(f.sectorLines || [], (f.session && f.session.sectorFlags) || []);
    showOverlay(f.track ? '' : t.noTrack);

    const bestOverall = f.cars.reduce((b, c) => (c.best > 0 && (b <= 0 || c.best < b) ? c.best : b), 0);
    const alive = new Set();
    const order = f.cars.map((d) => d.id).join(',');
    const events = f.cars.map((d) => `${d.laps}:${d.last}:${d.fin || ''}:${d.pit ? 1 : 0}:${d.garage ? 1 : 0}`).join(',');
    const towerDue = now - lastTowerAt >= TOWER_INTERVAL || order !== towerOrder || events !== towerEvents;

    f.cars.forEach((d, idx) => {
      alive.add(d.id);
      let c = cars.get(d.id);
      if (!c) {
        c = createCar(d.id);
        cars.set(d.id, c);
      }
      updateMarker(c, d, idx === 0, now);
      if (towerDue) updateRow(c, d, idx === 0, bestOverall, f.bests);
    });

    cars.forEach((c) => { if (!alive.has(c.id)) removeCar(c); });
    if (!towerDue) return;

    lastTowerAt = now;
    towerEvents = events;
    if (order === towerOrder) return;
    towerOrder = order;
    // tower order = position order; leader drawn on top of the map
    f.cars.forEach((d) => towerBody.appendChild(cars.get(d.id).row));
    for (let i = f.cars.length - 1; i >= 0; i--) carsLayer.appendChild(cars.get(f.cars[i].id).g);
    const sc = cars.get(selectedId);
    if (sc) carsLayer.appendChild(sc.g);
  }

  function updateMarker(c, d, isLeader, now) {
    const color = isLeader ? 'var(--leader)' : classColor(d.cls);
    c.circle.setAttribute('fill', color);
    const code = d.code || String(d.pos);
    if (c.label.textContent !== code) {
      c.label.textContent = code;
      fitLabel(c);
    }
    setText(c.title, `P${d.pos} ${d.name}${d.num ? ' #' + d.num : ''}`);
    c.g.classList.toggle('garage', d.garage);
    c.g.classList.toggle('pitting', d.pit);
    c.g.style.display = d.onMap ? '' : 'none';
    if (!d.onMap) return;

    const target = { x: d.x, y: d.y };
    if (!c.cur) {
      // first position: place the marker at once, nothing to interpolate
      c.cur = { ...target };
      c.from = { ...target };
      c.to = target;
      c.dur = 0;
      c.g.setAttribute('transform', `translate(${target.x.toFixed(1)} ${target.y.toFixed(1)})`);
      return;
    }
    // Start from where the car should be now, not from where it was last
    // drawn: when the browser pauses drawing (background tab) the drawn
    // position goes stale and the car would cut across the infield.
    const here = posAt(c, now);
    // jumps (back to the garage, teleports) are not interpolated
    const jump = Math.hypot(target.x - here.x, target.y - here.y) > Math.max(trackSize.width, trackSize.height) * 0.15;
    c.from = jump ? { ...target } : here;
    c.to = target;
    c.t0 = now;
    c.dur = jump ? 0 : frameInterval;
  }

  function updateRow(c, d, isLeader, bestOverall, bests) {
    const { cells } = c;
    if (c.pos && d.pos !== c.pos) flashRow(c.row, d.pos < c.pos ? 'up' : 'down');
    c.pos = d.pos;
    c.last.laps = d.laps;

    c.row.classList.toggle('leader', isLeader);
    c.row.classList.toggle('garage', d.garage);
    setText(cells.pos, String(d.pos));
    cells.bar.style.background = classColor(d.cls);
    cells.bar.title = d.cls || '';
    setText(cells.code, d.code);
    setText(cells.name, d.name);
    setText(cells.gap, fmtGap(d.gap, d.lapsGap, isLeader));
    setText(cells.int, isLeader ? '' : fmtGap(d.int, d.lapsInt, false));
    setText(cells.last, fmtLap(d.last));
    setText(cells.best, fmtLap(d.best));
    cells.best.classList.toggle('best-overall', d.best > 0 && d.best === bestOverall);

    // last lap sectors: purple = session best, green = personal best
    const sb = (bests && bests.s) || [];
    cells.sec.forEach((el, i) => {
      const v = (d.ls || [])[i];
      setText(el, v > 0 ? v.toFixed(3) : '-');
      el.classList.toggle('best-overall', v > 0 && v === sb[i]);
      el.classList.toggle('best-personal', v > 0 && v !== sb[i] && v === (d.bs || [])[i]);
    });
    setText(cells.top, d.top > 0 ? String(d.top) : '-');
    cells.top.classList.toggle('best-overall', d.top > 0 && bests && d.top === bests.top);

    let badge = '';
    let cls = '';
    const fin = (d.fin || '').toUpperCase();
    if (fin === 'FSTAT_FINISHED' || fin === 'FINISHED') { badge = 'FIN'; cls = 'fin'; }
    else if (fin === 'FSTAT_DNF' || fin === 'DNF' || fin === 'FSTAT_DQ' || fin === 'DQ') { badge = fin.replace('FSTAT_', ''); cls = 'out'; }
    else if (d.garage) { badge = 'GAR'; cls = 'gar'; }
    else if (d.pit) { badge = 'PIT'; cls = 'pit'; }
    const key = `${badge}|${cls}`;
    if (c.last.badge !== key) {
      c.last.badge = key;
      cells.st.innerHTML = badge ? `<span class="badge ${cls}"></span>` : '';
      if (badge) cells.st.firstChild.textContent = badge;
    }
  }

  // ---------- session header ----------
  function updateSession() {
    if (!session) {
      setText($('trackName'), 'LiveMap');
      setText($('sessionName'), '');
      setText($('remaining'), '--:--');
      setText($('phase'), '-');
      setText($('weather'), '-');
      document.querySelectorAll('#sectorFlags .flag').forEach((el) => el.classList.remove('yellow'));
      return;
    }
    setText($('trackName'), session.trackName || 'LiveMap');
    setText($('sessionName'), [session.serverName, session.session].filter(Boolean).join(' · '));
    setText($('phase'), t.phases[session.gamePhase] || String(session.gamePhase));
    setText($('weather'), `${Math.round(session.trackTemp)}° / ${Math.round(session.ambientTemp)}°${session.raining > 0.05 ? ' 🌧' : ''}`);
    const flags = session.sectorFlags || [];
    document.querySelectorAll('#sectorFlags .flag').forEach((el) => {
      const f = String(flags[Number(el.dataset.sector)] || '').toUpperCase();
      el.classList.toggle('yellow', f.includes('YELLOW'));
    });
    document.title = `${session.trackName} · ${session.session} — LiveMap`;
  }

  function tickClock(now) {
    if (!session) return;
    let text = '--:--';
    if (session.endEt > 0) {
      // keep counting between frames while the session runs (green flag)
      const elapsed = session.gamePhase === 5 ? (now - sessionReceivedAt) / 1000 : 0;
      let remaining = session.endEt - session.et - elapsed;
      // late session info would move the clock back up a little: hold it;
      // a real jump (a restart, a new session) is shown
      if (shownRemaining !== null && remaining > shownRemaining && remaining - shownRemaining < 2) remaining = shownRemaining;
      shownRemaining = remaining;
      text = fmtClock(remaining);
    } else if (session.maxLaps > 0 && session.maxLaps < 10000) {
      const leader = [...cars.values()].find((c) => c.pos === 1);
      const lap = leader ? Number(leader.last.laps || 0) : 0;
      text = `${lap} / ${session.maxLaps} ${t.lap}`;
    }
    setText($('remaining'), text);
  }

  // ---------- animation loop ----------
  // interpolated position of a car at time now
  function posAt(c, now) {
    const k = c.dur > 0 ? Math.min(1, Math.max(0, (now - c.t0) / c.dur)) : 1;
    return {
      x: c.from.x + (c.to.x - c.from.x) * k,
      y: c.from.y + (c.to.y - c.from.y) * k,
    };
  }

  function animate(now) {
    cars.forEach((c) => {
      if (!c.to) return;
      const { x, y } = posAt(c, now);
      if (!c.cur || c.cur.x !== x || c.cur.y !== y) {
        c.cur = { x, y };
        c.g.setAttribute('transform', `translate(${x.toFixed(1)} ${y.toFixed(1)})`);
      }
    });
    tickClock(now);
    requestAnimationFrame(animate);
  }
  requestAnimationFrame(animate);

  // ---------- websocket with reconnect ----------
  const wsUrl = (() => {
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const base = location.pathname.replace(/\/live\/?$/, '');
    return `${proto}//${location.host}${base}/livemap`;
  })();

  let retry = 0;
  let retryTimer = null;
  function connect() {
    retryTimer = null;
    setConn('connecting');
    if (!cars.size) showOverlay(retry ? t.reconnecting : t.connecting);
    const ws = new WebSocket(wsUrl);
    ws.addEventListener('open', () => {
      retry = 0;
      setConn('open');
    });
    ws.addEventListener('message', (ev) => {
      let f;
      try { f = JSON.parse(ev.data); } catch (e) { return; }
      if (f.type === 'state') onFrame(f);
    });
    ws.addEventListener('close', () => {
      setConn('closed');
      showOverlay(t.reconnecting);
      const delay = Math.min(15000, 1000 * 2 ** retry) + Math.random() * 500;
      retry++;
      retryTimer = setTimeout(connect, delay);
    });
  }

  // reconnect at once when the tab becomes visible again (mobile sleeps)
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible' && retryTimer) {
      clearTimeout(retryTimer);
      retry = 0;
      connect();
    }
  });

  connect();
})();
