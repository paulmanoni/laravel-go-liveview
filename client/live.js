// live.js: the browser half of a live page. It joins the page's session
// over a websocket, sends lv-* events and morphs the page with replies.
(() => {
  "use strict";
  const PREFIX = "__LIVE_PREFIX__";
  // DOM event listened for -> the lv-* name templates use.
  const EVENTS = {
    click: "click", dblclick: "dblclick", submit: "submit", change: "change", input: "input",
    keydown: "keydown", keyup: "keyup", focusin: "focus", focusout: "blur",
    mouseover: "mouseenter", mouseout: "mouseleave",
  };
  const KEYS = { enter: "Enter", escape: "Escape", esc: "Escape", space: " ", tab: "Tab",
    up: "ArrowUp", down: "ArrowDown", left: "ArrowLeft", right: "ArrowRight",
    delete: "Delete", backspace: "Backspace" };
  const timers = new WeakMap();

  // Islands: client components mounted where a template calls island.
  // Live.island(name, mount) registers one; mount(el, props, live)
  // returns {update(props), destroy()} (or nothing). Live.lazyIsland(name,
  // load) registers one whose mount load() resolves to, fetched only when
  // a page shows it. data-lv-load says when: eager (default), visible or
  // idle. The element's server-rendered children show until it mounts.
  const registry = new Map();
  // bodyServer is <body>'s children as the server sent them, so a visit
  // keeps what scripts appended there since.
  let bodyServer = null;
  const roots = [];
  const Live = (window.Live = window.Live || {});
  Live.island = (name, mount) => {
    registry.set(name, { mount });
    roots.forEach((r) => mountIslands(r));
  };
  Live.lazyIsland = (name, load) => {
    registry.set(name, { load });
    roots.forEach((r) => mountIslands(r));
  };
  // Component scripts: Live.components({tag: () => import(module)})
  // registers the loaders /_live/components.js lists. A module's default
  // export is its <script setup>, run for each element marked
  // data-lv-setup when it appears; importing it runs its plain script.
  const loaders = new Map();
  const modules = new Map(); // tag -> promise of the setup function
  Live.components = (map) => {
    for (const [tag, load] of Object.entries(map)) loaders.set(tag, load);
    roots.forEach((r) => mountSetups(r));
  };
  for (const [tag, load] of Object.entries(window.__lvComponents || {})) loaders.set(tag, load);
  window.__lvComponents = {};

  // Islands registered before this script ran (the Vite plugin's).
  for (const [name, load] of window.__lvIslands || []) registry.set(name, { load });
  window.__lvIslands = [];

  function start(root) {
    const sid = root.getAttribute("data-lv-session");
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    // The page's transport: the server picks it by use (Config.Transport).
    // The messages and diffs are the same on each.
    let transport = root.getAttribute("data-lv-transport") || "websocket";
    let ws, es, conn = null;
    let ref = 0;
    const queue = [];
    let joined = false;
    let retry = 0;
    let dropped = false;
    let stopped = false;
    let failures = 0; // websockets that closed before the join's reply
    root.lvV = 0; // the version of the trees this page holds

    const send = (msg) => {
      msg.ref = ++ref;
      if (joined && conn) conn(msg);
      else queue.push(msg);
      return msg.ref;
    };
    root.lvSend = send;
    root.lvJoined = () => joined;
    root.lvIslands = new Map();
    root.lvSetups = new Map();
    root.lvPatches = new Map(); // ref -> how the address changes once its reply is applied
    // Records what a patch changes, for the onUpdate of the instances
    // around it; read synchronously, so the callback has nothing to do.
    root.lvObs = new MutationObserver(() => {});
    root.lvObs.observe(root, { subtree: true, childList: true, attributes: true, characterData: true });
    root.lvTrees = { statics: {}, strs: {}, trees: {}, streams: {} };
    roots.push(root);
    mountIslands(root);
    mountSetups(root);

    const receive = (root.lvReceive = (msg) => {
      if (stopped) return;
      if (msg.t === "reload") return location.reload();
      // The join's reply is every tree, as the server now has it.
      if (!joined) {
        if (msg.t !== "render") return;
        joined = true;
        retry = 0;
        failures = 0;
        root.classList.add("lv-connected");
        if (dropped) setupCalls(root, "reconnect");
        dropped = false;
        queue.splice(0).forEach((m) => conn(m));
      }
      const how = root.lvPatches.get(msg.ref);
      root.lvPatches.delete(msg.ref);
      // A reply made from trees this page doesn't hold: one before it went
      // missing. Ask for every tree again.
      if (msg.base && msg.base !== root.lvV) {
        settle(root, msg.ref);
        send({ t: "resync" });
        return;
      }
      root.lvObs.takeRecords(); // the scripts' own changes: not a patch
      // A failed render is not retried: that would loop.
      const ok = apply(root, msg);
      if (msg.v) root.lvV = msg.v;
      if (!ok && msg.t !== "render") send({ t: "resync" });
      if (msg.url && how) addressed(msg.url, how);
      const changed = root.lvObs.takeRecords();
      syncBinds(root);
      settle(root, msg.ref);
      mountIslands(root);
      releaseParked();
      updateSetups(root, changed);
      mountSetups(root);
    });

    const lost = () => {
      root.classList.remove("lv-connected");
      if (joined) {
        dropped = true;
        setupCalls(root, "disconnect");
      }
      // Replies in flight are lost: clear their busy state.
      for (const r of [...root.lvBusy.keys()]) settle(root, r);
      joined = false;
    };

    // post sends one message over HTTP; the reply is the messages a
    // socket would have sent back. Messages go one at a time, in order,
    // and a failed one is sent again with its ref, which the server
    // answers from its last reply instead of running it twice.
    let chain = Promise.resolve();
    const post = (msg) => {
      chain = chain.then(async () => {
        for (let attempt = 0; !stopped; attempt++) {
          try {
            const res = await fetch(PREFIX + "/s/" + encodeURIComponent(sid), {
              method: "POST",
              headers: csrfHeaders({ "Content-Type": "application/json" }),
              body: JSON.stringify(msg),
              credentials: "same-origin",
            });
            if (!res.ok) throw new Error("live: " + res.status);
            const msgs = await res.json();
            if (joined) root.classList.add("lv-connected");
            if (conn === post) msgs.forEach(receive); // not once a socket took over
            return;
          } catch (e) {
            root.classList.remove("lv-connected");
            if (attempt >= 5) return location.reload();
            await sleep(Math.min(10000, 250 * 2 ** attempt));
          }
        }
      });
    };

    // events carries what the server sends outside a reply: server-sent
    // events, else long polling when a proxy holds them back.
    const events = () => {
      let opened = false;
      es = new EventSource(PREFIX + "/s/" + encodeURIComponent(sid) + "/events");
      es.onopen = () => (opened = true);
      es.onmessage = (ev) => { if (conn === post) receive(JSON.parse(ev.data)); };
      setTimeout(() => {
        if (!opened && !stopped && es) {
          es.close();
          es = null;
          poll();
        }
      }, 10000);
    };
    const poll = async () => {
      while (!stopped && conn === post && transport === "sse") {
        try {
          const res = await fetch(PREFIX + "/s/" + encodeURIComponent(sid) + "/poll", { credentials: "same-origin" });
          const msgs = await res.json();
          if (conn === post) msgs.forEach(receive);
        } catch (e) {
          await sleep(2000);
        }
      }
    };

    const useHTTP = (kind) => {
      transport = kind;
      conn = post;
      post({ t: "join", s: sid, ref: 0 });
      if (kind === "sse") events();
    };

    // socket joins the page's session over a websocket; after a dropped
    // connection it joins again (the server keeps the session for a
    // while) and asks for the page as the server now has it. One that
    // can't open falls back to SSE, and tries again in the background.
    const socket = (upgrade) => {
      const w = new WebSocket(proto + "//" + location.host + PREFIX + "/ws");
      let open = false;
      const timer = setTimeout(() => { if (!open) w.close(); }, 3000);
      w.onopen = () => {
        open = true;
        clearTimeout(timer);
        w.send(JSON.stringify({ t: "join", s: sid, ref: 0 }));
      };
      w.onmessage = (ev) => {
        const msg = JSON.parse(ev.data);
        if (upgrade && conn !== wsSend) {
          // The socket took the session over from SSE.
          if (es) es.close();
          es = null;
          transport = "websocket";
          joined = false;
        }
        ws = w;
        conn = wsSend;
        receive(msg);
      };
      w.onclose = () => {
        clearTimeout(timer);
        if (stopped) return;
        if (upgrade && conn !== wsSend) return setTimeout(() => socket(true), Math.min(60000, 5000 * 3 ** retry++));
        lost();
        if (!open && ++failures >= 2) {
          useHTTP("sse");
          return setTimeout(() => socket(true), 5000);
        }
        setTimeout(() => socket(false), Math.min(10000, 250 * 2 ** retry++));
      };
    };
    const wsSend = (msg) => ws.send(JSON.stringify(msg));

    root.lvStop = () => {
      stopped = true;
      for (const inst of root.lvIslands.values()) {
        try { if (inst && inst.destroy) inst.destroy(); } catch (e) { console.error("live:", e); }
      }
      if (ws) ws.close();
      if (es) es.close();
      const i = roots.indexOf(root);
      if (i >= 0) roots.splice(i, 1);
    };

    if (transport === "websocket" && "WebSocket" in window) socket(false);
    else useHTTP(transport === "http" ? "http" : "sse");

    // bind:value / bind:checked: write the field back as the user types.
    for (const domType of ["input", "change"]) {
      root.addEventListener(domType, (ev) => {
        const el = ev.target.closest("[lv-bind]");
        if (!el || !root.contains(el)) return;
        const mods = (el.getAttribute("lv-bind-mods") || "").split(" ").filter(Boolean);
        const onChange = mods.includes("lazy") || el.type === "checkbox" || el.type === "radio" || el.tagName === "SELECT";
        if ((domType === "change") !== onChange) return;
        if (el.type === "radio" && !el.checked) return;
        const fire = () => {
          let value = el.value;
          if (el.type === "checkbox") value = el.checked;
          else if (el.tagName === "SELECT" && el.multiple) value = [...el.selectedOptions].map((o) => o.value);
          send({ t: "event", c: scope(root, el), name: "$set", args: { field: el.getAttribute("lv-bind"), value } });
        };
        const timed = mods.find((m) => m.startsWith("debounce:") || m.startsWith("throttle:"));
        if (!timed) return fire();
        const [kind, ms] = timed.split(":");
        const t = timers.get(el) || {};
        timers.set(el, t);
        if (kind === "debounce") {
          clearTimeout(t.bind);
          t.bind = setTimeout(fire, +ms);
        } else if (!t.bind || Date.now() - t.bind >= +ms) {
          t.bind = Date.now();
          fire();
        }
      });
    }
    syncBinds(root);

    const busy = new Map(); // ref -> element
    root.lvBusy = busy;
    for (const [domType, type] of Object.entries(EVENTS)) {
      root.addEventListener(domType, (ev) => {
        const el = ev.target.closest("[lv-" + type + "]");
        if (!el || !root.contains(el)) return;
        // mouseover/out fire for children too; act on entering and leaving el only
        if ((domType === "mouseover" || domType === "mouseout") && el.contains(ev.relatedTarget)) return;
        const mods = (el.getAttribute("lv-" + type + "-mods") || "").split(" ").filter(Boolean);
        if (mods.includes("self") && ev.target !== el) return;
        if (ev.key !== undefined) {
          const keys = mods.filter((m) => KEYS[m] || m.length === 1).map((m) => KEYS[m] || m);
          if (keys.length && !keys.some((k) => k.toLowerCase() === ev.key.toLowerCase())) return;
        }
        if (type === "submit" || type === "click" || mods.includes("prevent")) ev.preventDefault();
        if (mods.includes("stop")) ev.stopPropagation();
        if (mods.includes("once")) {
          if (el.lvOnce && el.lvOnce[type]) return;
          (el.lvOnce = el.lvOnce || {})[type] = true;
        }
        const fire = () => {
          const js = el.getAttribute("lv-" + type + "-js");
          if (js) JSON.parse(js).forEach((cmd) => run(root, cmd));
          const name = el.getAttribute("lv-" + type);
          if (!name) return;
          let args;
          const pos = el.getAttribute("lv-" + type + "-args");
          if (pos !== null) args = { $args: JSON.parse(pos) };
          else {
            args = values(el);
            if (type === "submit") Object.assign(args, formArgs(el));
            else if (type !== "click" && type !== "dblclick" && type !== "mouseenter" && type !== "mouseleave" && "value" in el && el.tagName !== "BUTTON") {
              args[el.name || "value"] = el.type === "checkbox" ? el.checked : el.value;
            }
          }
          const msg = { t: "event", c: scope(root, el), name, args };
          send(msg);
          busy.set(msg.ref, el);
          el.setAttribute("aria-busy", "true");
          el.classList.add("lv-busy");
        };
        const timed = mods.find((m) => m.startsWith("debounce:") || m.startsWith("throttle:"));
        if (!timed) return fire();
        const [kind, ms] = timed.split(":");
        const t = timers.get(el) || {};
        timers.set(el, t);
        if (kind === "debounce") {
          clearTimeout(t[type]);
          t[type] = setTimeout(fire, +ms);
        } else if (!t[type] || Date.now() - t[type] >= +ms) {
          t[type] = Date.now();
          fire();
        }
      });
    }
  }

  // syncBinds sets bound fields to the server's value, except the one
  // the user is typing in.
  function syncBinds(root) {
    for (const el of root.querySelectorAll("[lv-bind]")) {
      if (el === document.activeElement && el.type !== "checkbox" && el.type !== "radio") continue;
      const v = el.getAttribute("lv-bind-value");
      if (el.type === "checkbox") el.checked = v === "true";
      else if (el.type === "radio") el.checked = el.value === v;
      else if (el.tagName === "SELECT" && el.multiple) {
        let vals = [];
        try { vals = JSON.parse(v); } catch (e) { vals = v.replace(/^\[|\]$/g, "").split(" "); }
        for (const o of el.options) o.selected = vals.includes(o.value);
      } else if (el.value !== v) el.value = v;
    }
  }

  function settle(root, ref) {
    const el = root.lvBusy && root.lvBusy.get(ref);
    if (!el) return;
    root.lvBusy.delete(ref);
    if (![...root.lvBusy.values()].includes(el)) {
      el.removeAttribute("aria-busy");
      el.classList.remove("lv-busy");
    }
  }

  function values(el) {
    const args = {};
    for (const a of el.attributes) {
      if (a.name.startsWith("lv-value-")) args[a.name.slice(9)] = a.value;
    }
    return args;
  }

  function formArgs(form) {
    const args = {};
    for (const [k, v] of new FormData(form)) {
      if (k in args) args[k] = [].concat(args[k], v);
      else args[k] = v;
    }
    return args;
  }

  // apply applies a reply's trees; false means the browser's copy drifted
  // from the server's and the page needs a resync.
  function apply(root, msg) {
    let ok = true;
    if (msg.trees) {
      try {
        ok = applyTrees(root, msg.t === "render", msg.trees);
      } catch (e) {
        console.error("live:", e);
        ok = false;
      }
    }
    if (msg.error) {
      root.dispatchEvent(new CustomEvent("lv:error", { detail: msg.error, bubbles: true }));
      console.error("live:", msg.error);
    }
    for (const cmd of msg.js || []) run(root, cmd);
    return ok;
  }

  // Render trees. The browser keeps each live instance's tree (the page
  // is "c0"), the statics and the long strings it was sent, applies the
  // server's changes to them, and morphs the instances that changed.
  //
  //   frame   {t, s?, d}   statics id (s the first time), dynamics
  //   block   {c: [frame]} a loop's items
  //   ref     {id}         a live instance, rendered from its own tree
  //   string  "…" or {r, v?} (a long string kept by id)
  //   change  {u: {i: x}}  dynamics i changed
  //           {k: steps}   a loop: n keep, -n skip, frame new,
  //                        {u} changed, {m: i, u?} the old item i moved
  //           {p: steps}   a long string by tokens: n keep, -n skip, "…"
  //   stream  {st, it?: [[at, key, frame]], dx?: [key], rs?, lm?}
  //           a list the browser keeps (across rejoins too): reset,
  //           deletes, then items added at 0 or the end (-1), or in
  //           place of the item with their key
  function applyTrees(root, full, entries) {
    const st = root.lvTrees;
    if (full) {
      st.statics = {};
      st.strs = {};
      st.trees = {};
    }
    const changed = [];
    for (const e of entries) {
      if (e.html != null) st.trees[e.id] = { html: e.html };
      else if (e.full || full || !e.tree.u) st.trees[e.id] = decode(st, e.tree); // a whole frame: another template
      else {
        const old = st.trees[e.id];
        if (!old || !old.d) return false;
        st.trees[e.id] = change(st, old, e.tree);
      }
      changed.push(e.id);
    }
    if (full || changed.includes("c0")) {
      morphChildren(root, frag(treeHTML(st, "c0")), root);
      return true;
    }
    // Parents come first; a parent's morph already brought its children.
    const done = new Set();
    for (const id of changed) {
      const el = root.querySelector('[data-lv-c="' + id + '"]');
      if (!el || done.has(el)) continue;
      const next = frag(treeHTML(st, id)).firstElementChild;
      if (!next) return false;
      morph(el, next, root);
      for (const c of el.querySelectorAll("[data-lv-c]")) done.add(c);
    }
    return true;
  }

  function decode(st, v) {
    if (typeof v === "string") return v;
    if (v.st != null) return stream(st, v);
    if (v.id != null) return { ref: v.id };
    if (v.r != null) {
      if (v.v != null) st.strs[v.r] = v.v;
      if (!(v.r in st.strs)) throw new Error("live: unknown string " + v.r);
      return st.strs[v.r];
    }
    if (v.c) return { c: v.c.map((x) => decode(st, x)) };
    if (v.s) st.statics[v.t] = v.s;
    const s = st.statics[v.t];
    if (!s || s.length !== v.d.length + 1) throw new Error("live: unknown statics " + v.t);
    return { t: v.t, s, d: v.d.map((x) => decode(st, x)) };
  }

  function stream(st, v) {
    let s = st.streams[v.st];
    if (!s || v.rs) s = st.streams[v.st] = { keys: [], items: [], limit: s ? s.limit : 0 };
    if (v.lm) s.limit = v.lm;
    for (const k of v.dx || []) {
      const i = s.keys.indexOf(k);
      if (i >= 0) {
        s.keys.splice(i, 1);
        s.items.splice(i, 1);
      }
    }
    let front = false;
    for (const [at, key, f] of v.it || []) {
      const item = decode(st, f);
      const i = key ? s.keys.indexOf(key) : -1;
      if (i >= 0) s.items[i] = item;
      else if (at === 0) {
        s.keys.unshift(key);
        s.items.unshift(item);
        front = true;
      } else {
        s.keys.push(key);
        s.items.push(item);
        front = false;
      }
    }
    while (s.limit > 0 && s.items.length > s.limit) {
      if (front) {
        s.keys.pop();
        s.items.pop();
      } else {
        s.keys.shift();
        s.items.shift();
      }
    }
    return { st: v.st };
  }

  function change(st, f, v) {
    const d = f.d.slice();
    for (const [i, x] of Object.entries(v.u)) d[i] = changeDyn(st, d[i], x);
    return { t: f.t, s: f.s, d };
  }

  function changeDyn(st, old, x) {
    if (typeof x === "string") return x;
    if (x.u) return change(st, old, x);
    if (x.k) return loop(st, old, x.k);
    if (x.p) return applyTokens(old, x.p);
    return decode(st, x);
  }

  function loop(st, old, steps) {
    const items = [];
    let cur = 0;
    for (const step of steps) {
      if (typeof step === "number") {
        if (step > 0) items.push(...old.c.slice(cur, cur + step));
        cur += Math.abs(step);
      } else if (step.m != null) {
        const it = old.c[step.m];
        items.push(step.u ? change(st, it, step) : it);
      } else if (step.u) {
        items.push(change(st, old.c[cur++], step));
      } else {
        items.push(decode(st, step));
      }
    }
    return { c: items };
  }

  // tokens splits markup after each > and " (or &#34;) and before each <;
  // the server splits the same way.
  function tokens(s) {
    const out = [];
    let start = 0;
    for (let i = 0; i < s.length; i++) {
      const ch = s[i];
      if (ch === "<" && i > start) {
        out.push(s.slice(start, i));
        start = i;
      } else if (ch === ">" || ch === '"') {
        out.push(s.slice(start, i + 1));
        start = i + 1;
      } else if (s.startsWith("&#34;", i)) {
        out.push(s.slice(start, i + 5));
        start = i + 5;
        i += 4;
      }
    }
    if (start < s.length) out.push(s.slice(start));
    return out;
  }

  function applyTokens(old, steps) {
    if (typeof old !== "string") throw new Error("live: token patch on a non-string");
    const toks = tokens(old);
    let out = "";
    let cur = 0;
    for (const step of steps) {
      if (typeof step === "string") out += step;
      else {
        if (step > 0) out += toks.slice(cur, cur + step).join("");
        cur += Math.abs(step);
      }
    }
    return out;
  }

  function treeHTML(st, id) {
    const parts = [];
    const write = (n) => {
      if (typeof n === "string") parts.push(n);
      else if (n.html != null) parts.push(n.html);
      else if (n.ref != null) {
        const t = st.trees[n.ref];
        if (!t) throw new Error("live: unknown instance " + n.ref);
        write(t);
      } else if (n.c) n.c.forEach(write);
      else if (n.st != null) (st.streams[n.st] || { items: [] }).items.forEach(write);
      else {
        for (let i = 0; i < n.d.length; i++) {
          parts.push(n.s[i]);
          write(n.d[i]);
        }
        parts.push(n.s[n.d.length]);
      }
    };
    const t = st.trees[id];
    if (!t) throw new Error("live: unknown instance " + id);
    write(t);
    return parts.join("");
  }

  function parse(el, attr) {
    try {
      return JSON.parse(el.getAttribute(attr) || "{}");
    } catch (e) {
      return {};
    }
  }

  // islandProps is an island's props, with each event prop a function
  // that sends its event.
  function islandProps(root, el) {
    const props = parse(el, "data-lv-props");
    for (const [prop, name] of Object.entries(parse(el, "data-lv-events"))) {
      props[prop] = (args) => {
        if (args === undefined) args = {};
        else if (typeof args !== "object" || args === null || Array.isArray(args)) args = { value: args };
        root.lvSend({ t: "event", c: scope(root, el), name, args });
      };
    }
    return props;
  }

  // Mounted islands a navigation took off the page, by name, for the
  // next page to keep where it shows the same island (see adopt).
  let parked = [];

  // park takes root's mounted islands, before the root stops.
  function park(root) {
    for (const [el, inst] of root.lvIslands) {
      if (inst.pending) continue;
      parked.push({ name: el.getAttribute("data-lv-island"), el, inst });
      root.lvIslands.delete(el);
    }
  }

  function destroyIsland(inst) {
    // A component that fails to unmount must not stop the new ones.
    try { if (inst.destroy) inst.destroy(); } catch (e) { console.error("live: island", e); }
    inst.gone = true;
  }

  // A navigation holds removed islands for a while: the new page may show
  // the same island once its <Suspense> content arrives.
  const holdFor = 10000;
  let holdUntil = 0;

  // unpark destroys the parked islands no page took.
  function unpark() {
    holdUntil = 0;
    for (const p of parked.splice(0)) destroyIsland(p.inst);
  }

  // releaseParked unparks once the page shows no <Suspense> fallback, or the hold
  // is over.
  function releaseParked() {
    if (parked.length && (Date.now() >= holdUntil || !document.querySelector("lv-fallback"))) unpark();
  }

  // adopt puts a mounted island of the same name in el's place: the
  // island keeps its state and its DOM, and hears el's props.
  function adopt(root, el, pool) {
    const name = el.getAttribute("data-lv-island");
    const i = pool.findIndex((p) => p.name === name);
    if (i < 0) return false;
    const [{ el: kept, inst }] = pool.splice(i, 1);
    const server = kept.lvServerAttrs || new Map();
    for (const [a] of server) if (!el.hasAttribute(a)) kept.removeAttribute(a);
    for (const a of el.attributes) if (server.get(a.name) !== a.value) kept.setAttribute(a.name, a.value);
    kept.lvServerAttrs = new Map([...el.attributes].map((a) => [a.name, a.value]));
    el.replaceWith(kept);
    root.lvIslands.set(kept, inst);
    if (inst.update) {
      try { inst.update(islandProps(root, kept)); } catch (e) { console.error("live: island", e); }
    }
    return true;
  }

  // The height an island last had, per page and place, kept for the
  // session: an island without a fallback holds it until it mounts, so
  // the page doesn't jump.
  const heightKey = (el, n) => "lv-island:" + location.pathname + ":" + el.getAttribute("data-lv-island") + ":" + n;
  function rememberHeights() {
    const count = {};
    for (const el of document.querySelectorAll("[data-lv-island]")) {
      const name = el.getAttribute("data-lv-island");
      count[name] = (count[name] || 0) + 1;
      const h = el.offsetHeight;
      try { if (h > 0) sessionStorage.setItem(heightKey(el, count[name]), String(h)); } catch (e) {}
    }
  }
  addEventListener("pagehide", rememberHeights);

  function mountIslands(root) {
    const gone = [];
    for (const [el, inst] of root.lvIslands) {
      if (!root.contains(el)) {
        root.lvIslands.delete(el);
        if (inst.pending) inst.gone = true;
        else gone.push({ name: el.getAttribute("data-lv-island"), el, inst });
      }
    }
    const count = {};
    for (const el of root.querySelectorAll("[data-lv-island]")) {
      const name = el.getAttribute("data-lv-island");
      count[name] = (count[name] || 0) + 1;
      if (root.lvIslands.has(el)) continue;
      // The same island moved, or came with a navigation: keep it.
      if (adopt(root, el, gone) || adopt(root, el, parked)) continue;
      const entry = registry.get(name);
      if (!entry) continue;
      // Held until mounted, so a morph still updates its props, and
      // leaves the attributes its framework adds (Vue's data-v-app).
      el.lvServerAttrs = new Map([...el.attributes].map((a) => [a.name, a.value]));
      const pending = { pending: true };
      root.lvIslands.set(el, pending);
      let held = false;
      if (!entry.mount && !el.firstChild) {
        let h = null;
        try { h = sessionStorage.getItem(heightKey(el, count[name])); } catch (e) {}
        if (h) {
          el.style.minHeight = h + "px";
          held = true;
        }
      }
      when(el, async () => {
        let mount = entry.mount;
        if (!mount) mount = entry.mount = await entry.load();
        if (mount && typeof mount === "object" && mount.default) mount = mount.default;
        if (pending.gone || root.lvIslands.get(el) !== pending) return;
        el.replaceChildren();
        let inst = mount(el, islandProps(root, el), islandLive(root, el));
        if (typeof inst === "function") inst = { destroy: inst };
        root.lvIslands.set(el, inst || {});
        if (held) requestAnimationFrame(() => el.style.removeProperty("min-height"));
      });
    }
    // During a navigation, the next page may show them yet.
    if (Date.now() < holdUntil) parked.push(...gone);
    else for (const g of gone) destroyIsland(g.inst);
  }

  // mountSetups runs <script setup> for each new data-lv-setup element,
  // and onDestroy for each one a patch removed.
  function mountSetups(root) {
    if (!root.lvSetups) return;
    for (const [el, inst] of root.lvSetups) {
      if (root.contains(el)) continue;
      inst.gone = true;
      root.lvSetups.delete(el);
      call(inst, "destroy");
    }
    for (const el of root.querySelectorAll("[data-lv-setup]")) {
      if (root.lvSetups.has(el)) continue;
      const tag = el.getAttribute("data-lv-setup");
      const load = loaders.get(tag);
      if (!load) continue;
      const inst = { props: {}, mount: [], update: [], destroy: [], disconnect: [], reconnect: [], ready: false };
      root.lvSetups.set(el, inst);
      // What the server rendered, so a patch leaves what the script set.
      el.lvServerAttrs = new Map([...el.attributes].map((a) => [a.name, a.value]));
      if (!modules.has(tag)) modules.set(tag, load().then((m) => m.default));
      modules.get(tag).then((setup) => {
        if (inst.gone || !setup) return;
        Object.assign(inst.props, parse(el, "data-lv-props"));
        const on = (kind) => (fn) => {
          if (typeof fn !== "function") throw new Error("live: " + tag + ": on" + kind[0].toUpperCase() + kind.slice(1) + " takes a function");
          inst[kind].push(fn);
        };
        setup({
          el,
          props: inst.props,
          onMount: on("mount"),
          onUpdate: on("update"),
          onDestroy: on("destroy"),
          onDisconnect: on("disconnect"),
          onReconnect: on("reconnect"),
          push: (name, args) => root.lvSend({ t: "event", c: scope(root, el), name, args: args || {} }),
        });
        inst.ready = true;
        // onMount runs once setup is done; a function it returns runs
        // on destroy.
        for (const fn of inst.mount) {
          try {
            const undo = fn();
            if (typeof undo === "function") inst.destroy.push(undo);
          } catch (e) {
            console.error("live: onMount:", e);
          }
        }
      }).catch((e) => console.error("live: the script of component " + tag + ":", e));
    }
  }

  // updateSetups runs onUpdate for each instance a patch changed: its
  // props or anything inside it.
  function updateSetups(root, records) {
    if (!root.lvSetups || !root.lvSetups.size || !records.length) return;
    const hit = new Set();
    for (const r of records) {
      let n = r.target.nodeType === 1 ? r.target : r.target.parentElement;
      for (; n && n !== root.parentElement; n = n.parentElement) {
        if (n.hasAttribute && n.hasAttribute("data-lv-setup")) hit.add(n);
      }
    }
    for (const el of hit) {
      const inst = root.lvSetups.get(el);
      if (!inst || !inst.ready || !root.contains(el)) continue;
      const props = parse(el, "data-lv-props");
      for (const k of Object.keys(inst.props)) if (!(k in props)) delete inst.props[k];
      Object.assign(inst.props, props);
      call(inst, "update");
    }
  }

  function setupCalls(root, kind) {
    if (root.lvSetups) for (const inst of root.lvSetups.values()) if (inst.ready) call(inst, kind);
  }

  function call(inst, kind) {
    for (const fn of inst[kind]) {
      try {
        fn();
      } catch (e) {
        console.error("live: on" + kind[0].toUpperCase() + kind.slice(1) + ":", e);
      }
    }
  }

  // when runs mount as the element's data-lv-load asks.
  function when(el, mount) {
    const run = () => mount().catch((e) => console.error("live: island", el.getAttribute("data-lv-island"), e));
    const load = el.getAttribute("data-lv-load");
    if (load === "visible" && "IntersectionObserver" in window) {
      const io = new IntersectionObserver((entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          io.disconnect();
          run();
        }
      });
      io.observe(el);
    } else if (load === "idle") {
      (window.requestIdleCallback || ((f) => setTimeout(f, 200)))(run);
    } else run();
  }

  function islandLive(first, el) {
    // The root the island is in now: a navigation may move it to another.
    const at = () => {
      const r = el.closest("[data-lv-root]");
      return r && r.lvSend ? r : first;
    };
    return {
      set(prop, value) {
        const field = parse(el, "data-lv-bind")[prop];
        if (!field) throw new Error("live: island prop " + prop + " is not bound; use bind in the template");
        const root = at();
        root.lvSend({ t: "event", c: scope(root, el), name: "$set", args: { field, value } });
      },
      push(name, args) {
        const root = at();
        root.lvSend({ t: "event", c: scope(root, el), name, args: args || {} });
      },
    };
  }

  function frag(html) {
    const t = document.createElement("template");
    t.innerHTML = html;
    return t.content;
  }

  // scope is the live component an element's events go to: the nearest
  // data-lv-c, or the caller's scope on slot contents; "" is the page.
  function scope(root, el) {
    const s = el.closest("[lv-scope],[data-lv-c]");
    if (!s || !root.contains(s)) return "";
    return s.hasAttribute("lv-scope") ? s.getAttribute("lv-scope") : s.getAttribute("data-lv-c");
  }

  function run(root, cmd) {
    const targets = cmd.target ? root.querySelectorAll(cmd.target) : [root];
    for (const el of targets) {
      switch (cmd.op) {
        case "show": el.hidden = false; break;
        case "hide": el.hidden = true; break;
        case "toggle": el.hidden = !el.hidden; break;
        case "focus": el.focus(); break;
        case "add_class": el.classList.add(cmd.arg); break;
        case "remove_class": el.classList.remove(cmd.arg); break;
        case "dispatch": el.dispatchEvent(new CustomEvent(cmd.arg, { bubbles: true })); break;
        case "navigate": location.assign(cmd.arg); return;
        case "patch": go(cmd.arg, {}); return;
        case "visit": go(cmd.arg, { visit: true }); return;
      }
    }
  }


  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  // csrfHeaders adds the XSRF-TOKEN cookie's value, as Axios does, for
  // apps whose middleware checks POSTs for it.
  function csrfHeaders(h) {
    const m = document.cookie.match(/(?:^|;\s*)XSRF-TOKEN=([^;]*)/);
    if (m) h["X-XSRF-TOKEN"] = decodeURIComponent(m[1]);
    return h;
  }

  // Navigation. A link or a GET form inside lv-navigate moves without a
  // page load: to the same path it is a patch (the page stays and hears
  // the new address in HandleParams), to another live page with the same
  // scripts and styles a visit (the body is swapped), anywhere else a
  // full load. lv-navigate="replace" replaces the history entry instead
  // of adding one; lv-navigate="off" opts a subtree out.
  function navigable(el) {
    const n = el.closest("[lv-navigate]");
    if (!n) return null;
    const v = n.getAttribute("lv-navigate");
    return v === "off" ? null : { replace: v === "replace" };
  }

  document.addEventListener("click", (ev) => {
    if (ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    const a = ev.target.closest && ev.target.closest("a[href]");
    if (!a || a.hasAttribute("download") || (a.target && a.target !== "_self")) return;
    const how = navigable(a);
    if (!how) return;
    const u = new URL(a.href, location.href);
    if (u.origin !== location.origin) return;
    if (u.pathname === location.pathname && u.search === location.search && u.hash) return; // the browser scrolls
    ev.preventDefault();
    go(u.href, how);
  });

  document.addEventListener("submit", (ev) => {
    const f = ev.target;
    if (ev.defaultPrevented || !(f instanceof HTMLFormElement) || (f.getAttribute("method") || "get").toLowerCase() !== "get") return;
    const how = navigable(f);
    if (!how) return;
    const u = new URL(f.action || location.href, location.href);
    if (u.origin !== location.origin) return;
    u.search = new URLSearchParams(new FormData(f, ev.submitter)).toString();
    ev.preventDefault();
    go(u.href, how);
  });

  window.addEventListener("popstate", (ev) => {
    if (!ev.state || !ev.state.lv) return; // a hash change, or not ours
    go(location.href, { pop: true, scroll: ev.state.scroll });
  });
  let here = location.href;
  history.replaceState(Object.assign({}, history.state, { lv: true }), "");

  // go moves to url: a patch when the first live root's page has its
  // path, else a visit.
  function go(url, how) {
    const u = new URL(url, location.href);
    if (u.origin !== location.origin) return location.assign(u.href);
    const root = roots.find((r) => r.isConnected);
    const from = new URL(here);
    if (!how.visit && root && u.pathname === from.pathname) {
      remember();
      const r = root.lvSend({ t: "patch", url: u.pathname + u.search });
      root.lvPatches.set(r, Object.assign({ hash: u.hash }, how));
      return;
    }
    visit(u, how);
  }

  // remember keeps the scroll position in the current history entry,
  // for back and forward.
  function remember() {
    history.replaceState(Object.assign({}, history.state, { lv: true, scroll: scrollY }), "");
  }

  // addressed updates the address once a patch's reply is applied.
  function addressed(url, how) {
    const u = new URL(url, location.href);
    u.hash = how.hash || "";
    here = u.href;
    if (how.pop) {
      if (how.scroll != null) scrollTo(0, how.scroll);
      return;
    }
    if (how.replace) history.replaceState({ lv: true }, "", u.href);
    else history.pushState({ lv: true }, "", u.href);
  }

  let busyBar;
  function progress(on) {
    clearTimeout(progress.t);
    if (!on) {
      document.documentElement.classList.remove("lv-navigating");
      if (busyBar) busyBar.remove();
      return;
    }
    progress.t = setTimeout(() => {
      document.documentElement.classList.add("lv-navigating");
      busyBar = busyBar || Object.assign(document.createElement("div"), { className: "lv-progress" });
      busyBar.style.cssText = "position:fixed;top:0;left:0;height:2px;width:100%;z-index:2147483647;background:currentColor;opacity:.6";
      document.body.appendChild(busyBar);
    }, 150);
  }

  // assets are the scripts and styles a document loads.
  function assets(doc) {
    const out = new Set();
    for (const el of doc.querySelectorAll("script[src]")) out.add(new URL(el.getAttribute("src"), location.href).href);
    for (const el of doc.querySelectorAll('link[rel="stylesheet"][href]')) out.add(new URL(el.getAttribute("href"), location.href).href);
    return out;
  }

  // The layout the browser holds: the document around the page's root,
  // as the server cut it out, so a navigate's reply can be its changes.
  let layout = { key: "", text: null };

  // fetchPage asks for u as a navigate and returns the parsed document,
  // or null when it is not a live page. A page whose one root is joined
  // names its session: the server may render the new page into it, and
  // the reply is then the change to the trees this root holds (patch),
  // the document having a bare copy of the root in its place.
  async function fetchPage(u, held) {
    const headers = { Accept: "application/vnd.live+json, text/html", "X-Live-Navigate": "1" };
    if (layout.text != null) headers["X-Live-Layout"] = layout.key;
    if (held) headers["X-Live-Session"] = held.getAttribute("data-lv-session");
    const res = await fetch(u.href, { headers, credentials: "same-origin" });
    const type = res.headers.get("Content-Type") || "";
    if (!res.ok) return null;
    let html, next = null, patch = null;
    if (type.includes("application/vnd.live+json")) {
      const r = await res.json();
      const text = r.text != null ? r.text : r.ops ? applyTokens(layout.text, r.ops) : layout.text;
      if (text == null || !text.includes("\0")) return null;
      patch = r.patch || null;
      if (patch && !held) return null;
      html = text.replace("\0", () => (patch ? held.cloneNode(false).outerHTML : r.root));
      next = { key: r.layout, text };
    } else if (type.includes("text/html")) html = await res.text();
    else return null;
    const doc = new DOMParser().parseFromString(html, "text/html");
    return { res, doc, next, patch };
  }

  // visit fetches another page and morphs the body into it when it is a
  // live page loading nothing this one doesn't; else it loads it in full.
  // The layout's nodes stay (a sidebar keeps its scroll, an input its
  // text); the live roots are swapped whole.
  // Page transitions, as Vue's <Transition> spells them: a navigation's
  // leave runs on the live roots while the next page loads, its enter on
  // the roots it brings. The name is the nearest lv-transition attribute
  // (on the page's top element, or around its root, in the layout):
  // NAME-leave-from/active/to and NAME-enter-from/active/to classes, or
  // Live.transition(NAME, {leave(el, done), enter(el, done)}) hooks.
  // The default, lv-page, fades; lv-transition="none" turns it off.
  const transitions = new Map();
  Live.transition = (name, hooks) => transitions.set(name, hooks);
  if (!document.getElementById("lv-transitions")) {
    const style = document.createElement("style");
    style.id = "lv-transitions";
    style.textContent =
      ".lv-page-enter-active,.lv-page-leave-active{transition:opacity .15s ease}" +
      ".lv-page-enter-from,.lv-page-leave-to{opacity:0}";
    (document.head || document.documentElement).appendChild(style);
  }

  function transitionName(el) {
    const top = el.firstElementChild;
    if (top && top.hasAttribute("lv-transition")) return top.getAttribute("lv-transition");
    const around = el.closest("[lv-transition]");
    return around ? around.getAttribute("lv-transition") : "lv-page";
  }

  // transitionMs is how long el's CSS transitions and animations run.
  function transitionMs(el) {
    const cs = getComputedStyle(el);
    const ms = (v) => v.split(",").map((s) => parseFloat(s) * (s.trim().endsWith("ms") ? 1 : 1000) || 0);
    const longest = (durations, delays) => Math.max(0, ...ms(durations).map((d, i) => d + (ms(delays)[i] || 0)));
    return Math.max(longest(cs.transitionDuration, cs.transitionDelay), longest(cs.animationDuration, cs.animationDelay));
  }

  // transition runs el's leave or enter; it resolves when it is over. A
  // leave stays at its -to classes until the enter that follows.
  function transition(el, dir) {
    const name = transitionName(el);
    for (const c of el.lvTransition || []) el.classList.remove(c);
    el.lvTransition = [];
    if (!name || name === "none") return Promise.resolve();
    if (name === "lv-page" && matchMedia("(prefers-reduced-motion: reduce)").matches) return Promise.resolve();
    const hooks = transitions.get(name);
    if (hooks) {
      const fn = hooks[dir];
      if (!fn) return Promise.resolve();
      const run = fn.length >= 2 ? new Promise((done) => fn(el, done)) : Promise.resolve(fn(el));
      return run.catch((e) => console.error("live: transition " + name, e));
    }
    const [from, active, to] = ["from", "active", "to"].map((s) => name + "-" + dir + "-" + s);
    el.classList.add(from, active);
    el.lvTransition = [from, active];
    void el.offsetWidth; // the -from state applies before the change
    return new Promise((done) => {
      requestAnimationFrame(() => {
        el.classList.remove(from);
        el.classList.add(to);
        el.lvTransition = [active, to];
        setTimeout(() => {
          el.classList.remove(active);
          el.lvTransition = [to];
          if (dir === "enter") {
            el.classList.remove(to);
            el.lvTransition = [];
          }
          done();
        }, transitionMs(el));
      });
    });
  }

  async function visit(u, how) {
    progress(true);
    const live = roots.filter((r) => r.isConnected);
    const held = live.length === 1 && live[0].lvJoined() ? live[0] : null;
    const leaving = Promise.all(live.map((r) => transition(r, "leave")));
    let got;
    try {
      got = await fetchPage(u, held);
    } catch (e) {
      got = null;
    }
    if (!got) {
      progress(false);
      return location.assign(u.href);
    }
    const { res, doc, next, patch } = got;
    const final = new URL(res.url || u.href);
    final.hash = u.hash;
    const have = assets(document);
    const fresh = patch ? [] : [...doc.querySelectorAll("[data-lv-root]")];
    const fits = (patch ? held.isConnected : fresh.length) && [...assets(doc)].every((a) => have.has(a));
    if (!fits || final.origin !== location.origin) {
      progress(false);
      return location.assign(final.href);
    }
    await leaving;
    if (!how.pop) remember();
    rememberHeights();
    holdUntil = Date.now() + holdFor;
    setTimeout(releaseParked, holdFor);
    for (const r of [...roots]) {
      if (patch && r === held) continue;
      setupCalls(r, "destroy");
      park(r);
      r.lvStop();
    }
    document.title = doc.title;
    const kept = new Set(document.body.querySelectorAll("script"));
    const added = new Set(bodyServer ? [...document.body.childNodes].filter((n) => !bodyServer.has(n)) : []);
    if (patch) {
      // The root stays where the layout keeps it; its page changes below.
      morph(document.body, document.adoptNode(doc.body), { lvIslands: new Map(), lvKeepValues: true, lvKeep: held, lvBody: bodyServer });
      if (!held.isConnected) {
        const copy = document.querySelector('[data-lv-session="' + held.getAttribute("data-lv-session") + '"]');
        if (copy) copy.replaceWith(held);
        else document.body.appendChild(held);
      }
    } else {
      // Roots swap whole: each becomes a slot while the layout morphs.
      for (const r of document.querySelectorAll("[data-lv-root]")) r.replaceWith(document.createElement("lv-slot"));
      for (const r of fresh) r.replaceWith(doc.createElement("lv-slot"));
      morph(document.body, document.adoptNode(doc.body), { lvIslands: new Map(), lvKeepValues: true, lvBody: bodyServer });
      const slots = [...document.querySelectorAll("lv-slot")];
      slots.forEach((s, i) => (fresh[i] ? s.replaceWith(document.adoptNode(fresh[i])) : s.remove()));
      for (const r of fresh.slice(slots.length)) document.body.appendChild(document.adoptNode(r));
    }
    // Parsed scripts don't run: run the new ones, but not twice a file.
    for (const old of document.body.querySelectorAll("script")) {
      if (kept.has(old) || (held && held.contains(old))) continue;
      if (old.src && have.has(new URL(old.getAttribute("src"), location.href).href)) continue;
      const el = document.createElement("script");
      for (const a of old.attributes) el.setAttribute(a.name, a.value);
      el.textContent = old.textContent;
      old.replaceWith(el);
    }
    bodyServer = new WeakSet([...document.body.childNodes].filter((n) => !added.has(n)));
    layout = next || { key: "", text: null };
    here = final.href;
    if (!how.pop) {
      if (how.replace) history.replaceState({ lv: true }, "", final.href);
      else history.pushState({ lv: true }, "", final.href);
    }
    if (patch) held.lvReceive(patch);
    progress(false);
    boot();
    releaseParked();
    for (const r of roots) if (r.isConnected) transition(r, "enter");
    const target = final.hash && document.getElementById(decodeURIComponent(final.hash.slice(1)));
    if (how.pop && how.scroll != null) scrollTo(0, how.scroll);
    else if (target) target.scrollIntoView();
    else scrollTo(0, 0);
    const root = document.querySelector("[data-lv-root]");
    if (root && !how.pop) {
      if (!root.hasAttribute("tabindex")) root.setAttribute("tabindex", "-1");
      root.focus({ preventScroll: true });
    }
  }
  Live.navigate = (url, opts) => go(url, opts || {});

  // morphChildren makes from's children match to's, keeping nodes in
  // place where it can so focus, selection and listeners survive.
  function morphChildren(from, to, root) {
    const keyed = new Map();
    for (const c of from.children) if (c.id) keyed.set(c.id, c);
    let cur = from.firstChild;
    for (const want of Array.from(to.childNodes)) {
      let match = null;
      if (want.nodeType === 1 && want.id && keyed.has(want.id)) match = keyed.get(want.id);
      else if (cur && same(cur, want)) match = cur;
      if (match) {
        if (match !== cur) from.insertBefore(match, cur);
        morph(match, want, root);
        cur = match.nextSibling;
      } else {
        from.insertBefore(want, cur);
      }
    }
    while (cur) {
      const next = cur.nextSibling;
      // What scripts added to <body> (a dialog an island teleported there)
      // stays: its owner removes it when it unmounts.
      if (!(from === document.body && root.lvBody && !root.lvBody.has(cur))) from.removeChild(cur);
      cur = next;
    }
  }

  function same(a, b) {
    if (a.nodeType !== b.nodeType || a.nodeName !== b.nodeName) return false;
    if (a.nodeType !== 1) return true;
    if (b.id && a.id !== b.id) return false;
    // An island or a script's root pairs only with the same one: another
    // element in its place is a new mount, not new props.
    if (a.getAttribute("data-lv-island") !== b.getAttribute("data-lv-island")) return false;
    if (a.getAttribute("data-lv-setup") !== b.getAttribute("data-lv-setup")) return false;
    // A live root pairs only with its own session's.
    return !(a.hasAttribute("data-lv-root") || b.hasAttribute("data-lv-root")) || a.getAttribute("data-lv-session") === b.getAttribute("data-lv-session");
  }

  function morph(from, to, root) {
    if (from.nodeType !== 1) {
      if (from.nodeValue !== to.nodeValue) from.nodeValue = to.nodeValue;
      return;
    }
    if (from === root.lvKeep) return; // a live root the layout keeps
    const island = root.lvIslands.get(from);
    const server = from.lvServerAttrs; // a script's or island's root: what the server last sent
    if (from.hasAttribute("lv-ignore") && !island && !server) return;
    const props = from.getAttribute("data-lv-props");
    if (server) {
      // Only what the server changes: a script's own attributes stay.
      for (const [name] of server) if (!to.hasAttribute(name)) from.removeAttribute(name);
      for (const a of to.attributes) if (server.get(a.name) !== a.value) from.setAttribute(a.name, a.value);
      from.lvServerAttrs = new Map([...to.attributes].map((a) => [a.name, a.value]));
    } else {
      for (const a of Array.from(from.attributes)) if (!to.hasAttribute(a.name)) from.removeAttribute(a.name);
      for (const a of to.attributes) if (from.getAttribute(a.name) !== a.value) from.setAttribute(a.name, a.value);
    }
    // An island owns its children: it hears new props, nothing more. So
    // does a script's root marked lv-ignore.
    if (from.hasAttribute("lv-ignore")) {
      if (island && island.update && from.getAttribute("data-lv-props") !== props) island.update(islandProps(root, from));
      return;
    }
    const focused = from === document.activeElement;
    if ((from.tagName === "INPUT" || from.tagName === "TEXTAREA" || from.tagName === "SELECT") && !focused && !root.lvKeepValues) {
      if (from.type === "checkbox" || from.type === "radio") from.checked = to.hasAttribute("checked");
      else from.value = to.getAttribute("value") ?? to.value ?? "";
    }
    morphChildren(from, to, root);
  }

  const boot = () => {
    if (!bodyServer && document.body) bodyServer = new WeakSet(document.body.childNodes);
    document.querySelectorAll("[data-lv-root]").forEach((r) => { if (!roots.includes(r)) start(r); });
  };
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", boot);
  else boot();
})();
