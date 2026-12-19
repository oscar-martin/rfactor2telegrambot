'use strict';

(() => {
  const SVG_NS = 'http://www.w3.org/2000/svg';

  // ---------- i18n ----------
  const I18N = {
    es: {
      remaining: 'Restante', phase: 'Fase', weather: 'Pista / Aire', driver: 'Piloto', gap: 'Líder',
      interval: 'Int.', last: 'Última', best: 'Mejor', waiting: 'Esperando a que empiece una sesión…',
      noTrack: 'El mapa del circuito aún no está disponible', connecting: 'Conectando…',
      reconnecting: 'Conexión perdida. Reconectando…', leader: 'Líder', lap: 'V', laps: 'V',
      phases: ['Antes de la sesión', 'Vuelta de reconocimiento', 'Parrilla', 'Vuelta de formación',
        'Semáforo', 'Bandera verde', 'Safety car', 'Sesión detenida', 'Sesión terminada', 'Pausa'],
    },
    en: {
      remaining: 'Remaining', phase: 'Phase', weather: 'Track / Air', driver: 'Driver', gap: 'Leader',
      interval: 'Int.', last: 'Last', best: 'Best', waiting: 'Waiting for a session to start…',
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
    } catch (err) {
      console.error('track map:', err);
      trackUrl = null; // retry on the next frame
    }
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
      + '<td class="c-gap"></td><td class="c-int"></td><td class="c-last"></td><td class="c-best"></td><td class="c-st"></td>';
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

  // Markers keep the same size on screen (11-16 px radius) whatever the
  // track size or the screen width, so they stay readable on a phone.
  function updateRadius() {
    const rect = mapEl.getBoundingClientRect();
    const scale = Math.min(rect.width / trackSize.width, rect.height / trackSize.height);
    if (!(scale > 0)) return;
    const px = Math.max(11, Math.min(16, rect.width / 60));
    carRadius = px / scale;
    cars.forEach((c) => sizeMarker(c));
  }
  window.addEventListener('resize', updateRadius);

  function sizeMarker(c) {
    c.circle.setAttribute('r', carRadius);
    c.circle.setAttribute('stroke-width', Math.max(2, carRadius * 0.12));
    c.label.setAttribute('font-size', carRadius * 0.72);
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
      session = null;
      updateSession();
      loadTrack(null);
      cars.forEach(removeCar);
      showOverlay(t.waiting);
      return;
    }

    session = f.session;
    sessionReceivedAt = now;
    updateSession();
    loadTrack(f.track);
    showOverlay(f.track ? '' : t.noTrack);

    const bestOverall = f.cars.reduce((b, c) => (c.best > 0 && (b <= 0 || c.best < b) ? c.best : b), 0);
    const alive = new Set();

    f.cars.forEach((d, idx) => {
      alive.add(d.id);
      let c = cars.get(d.id);
      if (!c) {
        c = createCar(d.id);
        cars.set(d.id, c);
      }
      updateMarker(c, d, idx === 0, now);
      updateRow(c, d, idx === 0, bestOverall);
    });

    cars.forEach((c) => { if (!alive.has(c.id)) removeCar(c); });

    // tower order = position order; leader drawn on top of the map
    f.cars.forEach((d) => towerBody.appendChild(cars.get(d.id).row));
    for (let i = f.cars.length - 1; i >= 0; i--) carsLayer.appendChild(cars.get(f.cars[i].id).g);
    const sc = cars.get(selectedId);
    if (sc) carsLayer.appendChild(sc.g);
  }

  function updateMarker(c, d, isLeader, now) {
    const color = isLeader ? 'var(--leader)' : classColor(d.cls);
    c.circle.setAttribute('fill', color);
    setText(c.label, d.code || String(d.pos));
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

  function updateRow(c, d, isLeader, bestOverall) {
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
      text = fmtClock(session.endEt - session.et - elapsed);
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
