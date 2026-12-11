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
    let ws;
    let ref = 0;
    const queue = [];
    let joined = false;
    let retry = 0;
    let dropped = false;

    const send = (msg) => {
      msg.ref = ++ref;
      if (joined) ws.send(JSON.stringify(msg));
      else queue.push(msg);
    };
    root.lvSend = send;
    root.lvIslands = new Map();
    root.lvSetups = new Map();
    // Records what a patch changes, for the onUpdate of the instances
    // around it; read synchronously, so the callback has nothing to do.
    root.lvObs = new MutationObserver(() => {});
    root.lvObs.observe(root, { subtree: true, childList: true, attributes: true, characterData: true });
    root.lvTrees = { statics: {}, strs: {}, trees: {}, streams: {} };
    roots.push(root);
    mountIslands(root);
    mountSetups(root);

    // connect joins the page's session; after a dropped connection it
    // joins again (the server keeps the session for a while) and asks for
    // the page as the server now has it.
    const connect = () => {
      ws = new WebSocket(proto + "//" + location.host + PREFIX + "/ws");
      ws.onopen = () => ws.send(JSON.stringify({ t: "join", s: sid, ref: 0 }));
      ws.onmessage = (ev) => {
        const msg = JSON.parse(ev.data);
        if (msg.t === "reload") return location.reload();
        // The join's reply is every tree, as the server now has it.
        if (!joined) {
          joined = true;
          retry = 0;
          root.classList.add("lv-connected");
          queue.splice(0).forEach((m) => ws.send(JSON.stringify(m)));
          if (dropped) setupCalls(root, "reconnect");
          dropped = false;
        }
        root.lvObs.takeRecords(); // the scripts' own changes: not a patch
        // A failed render is not retried: that would loop.
        if (!apply(root, msg) && msg.t !== "render") send({ t: "resync" });
        const changed = root.lvObs.takeRecords();
        syncBinds(root);
        settle(root, msg.ref);
        mountIslands(root);
        updateSetups(root, changed);
        mountSetups(root);
      };
      ws.onclose = () => {
        root.classList.remove("lv-connected");
        if (joined) {
          dropped = true;
          setupCalls(root, "disconnect");
        }
        // Replies in flight are lost: clear their busy state.
        for (const r of [...root.lvBusy.keys()]) settle(root, r);
        joined = false;
        setTimeout(connect, Math.min(10000, 250 * 2 ** retry++));
      };
    };
    connect();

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
      else if (e.full || full) st.trees[e.id] = decode(st, e.tree);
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

  function mountIslands(root) {
    for (const [el, inst] of root.lvIslands) {
      if (!root.contains(el)) {
        if (inst.destroy) inst.destroy();
        inst.gone = true;
        root.lvIslands.delete(el);
      }
    }
    for (const el of root.querySelectorAll("[data-lv-island]")) {
      if (root.lvIslands.has(el)) continue;
      const entry = registry.get(el.getAttribute("data-lv-island"));
      if (!entry) continue;
      // Held until mounted, so a morph still updates its props, and
      // leaves the attributes its framework adds (Vue's data-v-app).
      el.lvServerAttrs = new Map([...el.attributes].map((a) => [a.name, a.value]));
      const pending = {};
      root.lvIslands.set(el, pending);
      when(el, async () => {
        let mount = entry.mount;
        if (!mount) mount = entry.mount = await entry.load();
        if (mount && typeof mount === "object" && mount.default) mount = mount.default;
        if (pending.gone || root.lvIslands.get(el) !== pending) return;
        el.replaceChildren();
        let inst = mount(el, islandProps(root, el), islandLive(root, el));
        if (typeof inst === "function") inst = { destroy: inst };
        root.lvIslands.set(el, inst || {});
      });
    }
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

  function islandLive(root, el) {
    return {
      set(prop, value) {
        const field = parse(el, "data-lv-bind")[prop];
        if (!field) throw new Error("live: island prop " + prop + " is not bound; use bind in the template");
        root.lvSend({ t: "event", c: scope(root, el), name: "$set", args: { field, value } });
      },
      push(name, args) {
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
      }
    }
  }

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
      from.removeChild(cur);
      cur = next;
    }
  }

  function same(a, b) {
    return a.nodeType === b.nodeType && a.nodeName === b.nodeName && (a.nodeType !== 1 || !b.id || a.id === b.id);
  }

  function morph(from, to, root) {
    if (from.nodeType !== 1) {
      if (from.nodeValue !== to.nodeValue) from.nodeValue = to.nodeValue;
      return;
    }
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
    if ((from.tagName === "INPUT" || from.tagName === "TEXTAREA" || from.tagName === "SELECT") && !focused) {
      if (from.type === "checkbox" || from.type === "radio") from.checked = to.hasAttribute("checked");
      else from.value = to.getAttribute("value") ?? to.value ?? "";
    }
    morphChildren(from, to, root);
  }

  const boot = () => document.querySelectorAll("[data-lv-root]").forEach(start);
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", boot);
  else boot();
})();
