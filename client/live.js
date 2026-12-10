// live.js: the browser half of a live page. It joins the page's session
// over a websocket, sends lv-* events and morphs the page with replies.
(() => {
  "use strict";
  const PREFIX = "__LIVE_PREFIX__";
  const EVENTS = ["click", "submit", "change", "input"];

  // Islands: client components mounted where a template calls island.
  // Live.island(name, mount) registers one; mount(el, props, live)
  // returns {update(props), destroy()} (or nothing).
  const registry = new Map();
  const roots = [];
  const Live = (window.Live = window.Live || {});
  Live.island = (name, mount) => {
    registry.set(name, mount);
    roots.forEach((r) => mountIslands(r));
  };

  function start(root) {
    const sid = root.getAttribute("data-lv-session");
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(proto + "//" + location.host + PREFIX + "/ws");
    let ref = 0;
    const queue = [];
    let joined = false;

    const send = (msg) => {
      msg.ref = ++ref;
      if (joined) ws.send(JSON.stringify(msg));
      else queue.push(msg);
    };
    root.lvSend = send;
    root.lvIslands = new Map();
    roots.push(root);
    mountIslands(root);

    ws.onopen = () => ws.send(JSON.stringify({ t: "join", s: sid, ref: 0 }));
    ws.onmessage = (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.t === "reload") return location.reload();
      if (!joined) {
        joined = true;
        root.classList.add("lv-connected");
        queue.splice(0).forEach((m) => ws.send(JSON.stringify(m)));
        return;
      }
      if (!apply(root, msg)) send({ t: "resync" });
      mountIslands(root);
    };
    ws.onclose = () => root.classList.remove("lv-connected");

    for (const type of EVENTS) {
      root.addEventListener(type, (ev) => {
        const el = ev.target.closest("[lv-" + type + "]");
        if (!el || !root.contains(el)) return;
        if (type === "submit" || type === "click") ev.preventDefault();
        const args = values(el);
        if (type === "submit") Object.assign(args, formArgs(el));
        else if ((type === "change" || type === "input") && "value" in el) {
          args[el.name || "value"] = el.type === "checkbox" ? el.checked : el.value;
        }
        send({ t: "event", name: el.getAttribute("lv-" + type), args });
      });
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

  // apply applies a reply; false means the DOM drifted from the
  // server's copy and the page needs a resync.
  function apply(root, msg) {
    let ok = true;
    if (msg.html != null && msg.html !== "") {
      const next = document.createElement("div");
      next.innerHTML = msg.html;
      morphChildren(root, next);
    }
    if (msg.ops) {
      try {
        for (const op of msg.ops) patch(root, op);
      } catch (e) {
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
        root.lvSend({ t: "event", name, args });
      };
    }
    return props;
  }

  function mountIslands(root) {
    for (const [el, inst] of root.lvIslands) {
      if (!root.contains(el)) {
        if (inst && inst.destroy) inst.destroy();
        root.lvIslands.delete(el);
      }
    }
    for (const el of root.querySelectorAll("[data-lv-island]")) {
      if (root.lvIslands.has(el)) continue;
      const mount = registry.get(el.getAttribute("data-lv-island"));
      if (!mount) continue;
      const live = {
        set(prop, value) {
          const field = parse(el, "data-lv-bind")[prop];
          if (!field) throw new Error("live: island prop " + prop + " is not bound; use bind in the template");
          root.lvSend({ t: "event", name: "$set", args: { field, value } });
        },
        push(name, args) {
          root.lvSend({ t: "event", name, args: args || {} });
        },
      };
      let inst = mount(el, islandProps(root, el), live);
      if (typeof inst === "function") inst = { destroy: inst };
      root.lvIslands.set(el, inst || {});
    }
  }

  function at(root, path) {
    let n = root;
    for (const i of path) {
      n = n.childNodes[i];
      if (!n) throw new Error("live: path");
    }
    return n;
  }

  function frag(html) {
    const t = document.createElement("template");
    t.innerHTML = html;
    return t.content;
  }

  function patch(root, op) {
    const n = at(root, op[1]);
    switch (op[0]) {
      case "t": n.nodeValue = op[2]; break;
      case "a": {
        for (const [k, v] of Object.entries(op[2] || {})) {
          n.setAttribute(k, v);
          if (k === "data-lv-props" && root.lvIslands.has(n)) {
            const inst = root.lvIslands.get(n);
            if (inst && inst.update) inst.update(islandProps(root, n));
          }
          if (n !== document.activeElement) {
            if (k === "value" && "value" in n) n.value = v;
            if (k === "checked") n.checked = true;
          }
        }
        for (const k of op[3] || []) {
          n.removeAttribute(k);
          if (k === "checked" && n !== document.activeElement) n.checked = false;
        }
        break;
      }
      case "r": n.replaceWith(frag(op[2])); break;
      case "h": n.replaceChildren(frag(op[2])); break;
      case "+": n.append(frag(op[2])); break;
      case "-": for (let i = 0; i < op[2]; i++) n.lastChild.remove(); break;
    }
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
  function morphChildren(from, to) {
    const keyed = new Map();
    for (const c of from.children) if (c.id) keyed.set(c.id, c);
    let cur = from.firstChild;
    for (const want of Array.from(to.childNodes)) {
      let match = null;
      if (want.nodeType === 1 && want.id && keyed.has(want.id)) match = keyed.get(want.id);
      else if (cur && same(cur, want)) match = cur;
      if (match) {
        if (match !== cur) from.insertBefore(match, cur);
        morph(match, want);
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

  function morph(from, to) {
    if (from.nodeType !== 1) {
      if (from.nodeValue !== to.nodeValue) from.nodeValue = to.nodeValue;
      return;
    }
    if (from.hasAttribute("lv-ignore")) return;
    for (const a of Array.from(from.attributes)) if (!to.hasAttribute(a.name)) from.removeAttribute(a.name);
    for (const a of to.attributes) if (from.getAttribute(a.name) !== a.value) from.setAttribute(a.name, a.value);
    const focused = from === document.activeElement;
    if ((from.tagName === "INPUT" || from.tagName === "TEXTAREA" || from.tagName === "SELECT") && !focused) {
      if (from.type === "checkbox" || from.type === "radio") from.checked = to.hasAttribute("checked");
      else from.value = to.getAttribute("value") ?? to.value ?? "";
    }
    morphChildren(from, to);
  }

  const boot = () => document.querySelectorAll("[data-lv-root]").forEach(start);
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", boot);
  else boot();
})();
