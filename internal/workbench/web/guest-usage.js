// Loaded only by the public demo. Never derive an identity from the login session.
(() => {
  if (document.documentElement.dataset.guest !== "true") return;
  const storageKey = "huikan.guest.visit", idle = 30 * 60000;
  const day = ms => Math.floor((ms + 8 * 3600000) / 86400000);
  const randomID = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2,"0")).join("");
  const visitorKey = "huikan.guest.visitor";
  function readVisitor(today) {
    const raw = localStorage.getItem(visitorKey);
    if (!raw) return;
    let saved;
    try { saved = JSON.parse(raw); } catch { return; }
    if (Number.isInteger(saved?.start) && today >= saved.start && today < saved.start + 30 &&
        typeof saved.id === "string" && /^[a-f0-9]{32}$/.test(saved.id)) return saved.id;
  }
  async function browserID() {
    try {
      const existing = readVisitor(day(Date.now()));
      if (existing) return existing;
      // Two new tabs may both see an empty store. Recheck under the origin lock.
      const create = () => {
        const start = day(Date.now());
        const shared = readVisitor(start);
        if (shared) return shared;
        const id = randomID();
        localStorage.setItem(visitorKey, JSON.stringify({id,start}));
        return readVisitor(start);
      };
      return navigator.locks ? await navigator.locks.request(visitorKey, create) : create();
    } catch {
      // Storage may be blocked. Keep the visit and omit the optional field.
      return undefined;
    }
  }
  function source() {
    try {
      const url = new URL(document.referrer);
      if (url.origin === location.origin && ["/login","/register"].includes(url.pathname)) return url.pathname.slice(1);
    } catch {}
    return "direct";
  }
  let visit, view, entered, visible = !document.hidden, clock = Date.now(), activeAt = clock;
  let busy = false, failures = 0, retry = 0, lastPulse = clock, visitor;
  const valid = now => visit && day(visit.last) === day(now) && now >= visit.last && now - visit.last < idle;
  function save() {
    try { sessionStorage.setItem(storageKey,JSON.stringify(visit)); } catch {}
  }
  // An opener can copy sessionStorage. Only reloads can inherit an existing visit.
  try {
    if (performance.getEntriesByType("navigation")[0]?.type === "reload") {
      const old = JSON.parse(sessionStorage.getItem(storageKey));
      if (old && /^[a-f0-9]{32}$/.test(old.id) && Array.isArray(old.queue) && Number.isInteger(old.seq)) visit = old;
    }
  } catch {}
  function start(now) {
    visitor = undefined;
    visit = {id:randomID(),source:source(),device:matchMedia("(pointer:coarse)").matches || innerWidth<700 ? "mobile" : "desktop",
      seq:0,active:0,last:now,queue:[]};
    busy = false; retry = failures = 0; entered = null;
    lastPulse = activeAt = clock = now;
  }
  function advance(now) {
    if (visible && valid(now)) visit.active += Math.max(0,Math.min(now, activeAt+60000)-clock);
    clock = now;
  }
  function add(code,now) {
    const v = visit;
    if (v.queue.length >= 50) v.queue.shift();
    v.queue.push({seq:++v.seq, at:now, active:v.active, code});
    save();
  }
  async function send(urgent = false) {
    const v = visit, now = Date.now();
    if (!v?.queue.length || !valid(now) || !urgent && (busy || now<retry)) return;
    // On navigation allow one final overlapping send. The server deduplicates by sequence.
    const events = urgent ? v.queue.slice(-10) : v.queue.slice(0,10);
    const {id,source,device} = v;
    if (!urgent) busy = true;
    let remove = false;
    try {
      // Keep the browser value out of the tab's persisted retry queue.
      visitor ??= browserID();
      const browser = await visitor;
      if (visit !== v || !valid(Date.now())) return;
      const res = await fetch("/telemetry/guest", {method:"POST",credentials:"omit",referrerPolicy:"no-referrer",
        keepalive:true,headers:{"Content-Type":"application/json"},body:JSON.stringify({id,source,device,events,visitor:browser})});
      remove = res.status===204 || res.status===400;
    } catch {}
    if (v!==visit) return;
    if (!urgent) busy = false;
    if (!remove && ++failures < 4) { retry=Date.now()+failures*5000; return; }
    failures=retry=0;
    const sent = new Set(events.map(e=>e.seq));
    v.queue=v.queue.filter(e=>!sent.has(e.seq));
    save();
  }
  function touch() {
    if (!visible || !view) return;
    const now = Date.now();
    if (!valid(now)) start(now);
    advance(now);
    visit.last = activeAt = now;
    if (view !== entered) {
      entered = view;
      add(view,now);
      send();
    }
  }
  function action(code) {
    if (!visible || !view) return;
    touch();
    add(code,visit.last);
    if (code==="login" || visit.queue.length>=10) send(code==="login");
  }
  function pulse(urgent) {
    const now=Date.now();
    if (!valid(now)) return;
    advance(now);
    if (visible && (urgent || now-lastPulse>=15000) && activeAt+60000>lastPulse) {
      lastPulse=now;
      add("tick",now);
    }
    send(urgent);
  }
  function hide() {
    if (visible) pulse(true);
    visible=false;
  }
  function show() {
    if (document.hidden || visible) return;
    visible=true; clock=Date.now(); touch();
  }
  setInterval(()=>{ if(visible) pulse(false); },5000);
  addEventListener("pagehide",hide);
  addEventListener("pageshow",show);
  document.addEventListener("visibilitychange",()=>document.hidden ? hide() : show());
  for(const name of ["pointerdown","keydown","scroll"]) addEventListener(name,touch,{capture:true,passive:true});
  document.addEventListener("click",e=>{
    const t=e.target;
    if (t.closest(".guest-login")) action("login");
    else if(t.closest("[data-nav-period]")) action("period");
    else if(t.closest('#position-open[aria-pressed="false"]')) action("positions");
    else if(t.closest('#position-closed[aria-pressed="false"]')) action("closed");
    else if(t.closest("#calendar-prev,#calendar-next,#calendar-today")) action("month");
    else if(t.closest(".calendar-day.has-trades")) action("day");
    else if(t.closest("#spy-symbol-tabs button")) action("symbol");
    else if(t.closest("#risk-grid [data-cell]")) action("scenario");
  },true);
  document.addEventListener("change",e=>{
    const t=e.target;
    if(t.matches("#side-filter,#result-filter,#tag-filter")) action("filter");
    else if(t.matches("#spy-range,#spy-position,#spy-from,#spy-to")) action("range");
    else if(t.matches("#spy-symbol-options input")) action("symbol");
    else if(t.matches("#risk-symbol,#risk-span,#risk-days,#risk-path,#risk-display")) action("params");
    else if(t.matches("#leaps-view select,#leaps-chart-end")) action("signal");
  });
  window.guestUsage = {action,view(name) {view=name;touch();}};
})();
