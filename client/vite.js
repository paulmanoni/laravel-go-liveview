// vite.js: the Vite plugin that makes island files work with no setup.
//
//   // vite.config.js
//   import live from "laravel-go-liveview/vite";
//   export default { plugins: [laravel(…), live()] };
//
// Every .jsx, .tsx and .vue file under dir (resources/views) is an
// island named after its file: stars.jsx is <island:stars>, registered as
// "Stars". Each one is its own chunk, fetched only when a page shows it,
// and mounted with the adapter its extension calls for. The registrations
// are added to the app's entry (resources/js/app.*), which the layout
// already loads with {{vite "resources/js/app.js"}}.
//
// It also builds component scripts (set live.Config{Vite: true}): each
// .html template under views (resources/views), or beside Go files
// anywhere in the app (co-located components, live.Files), with a <script setup> or
// a plain <script> becomes a module of its own, fetched the first time a
// page shows that component, where imports resolve like in any Vite
// module and lang="ts" works. An island a setup script imports
// (import StarRating from "../islands/star-rating.vue") is registered
// here too, as its own chunk.
import fs from "node:fs";
import path from "node:path";

const VIRTUAL = "virtual:live-islands";
const kinds = { ".jsx": "react", ".tsx": "react", ".vue": "vue" };

// pascal turns date-picker, date_picker and DatePicker into DatePicker,
// the name the server gives <island:date-picker>.
export function islandName(file) {
  const base = path.basename(file, path.extname(file));
  const kebab = base
    .replace(/([a-z0-9])([A-Z])/g, "$1-$2")
    .replace(/([A-Z])([A-Z][a-z])/g, "$1-$2")
    .replace(/_/g, "-")
    .toLowerCase();
  return kebab
    .split("-")
    .filter(Boolean)
    .map((p) => p[0].toUpperCase() + p.slice(1))
    .join("");
}

export function findIslands(dir) {
  const out = [];
  const walk = (d) => {
    let entries = [];
    try {
      entries = fs.readdirSync(d, { withFileTypes: true });
    } catch {
      return;
    }
    for (const e of entries) {
      const p = path.join(d, e.name);
      if (e.isDirectory()) {
        if (e.name !== "node_modules") walk(p);
      } else if (kinds[path.extname(e.name)]) out.push(p);
    }
  };
  walk(dir);
  return out.sort();
}

const adapters = {
  react: (file) => `async () => {
    const [c, { createElement }, { createRoot }, { flushSync }, { reactIsland }] = await Promise.all([
      import(${JSON.stringify(file)}), import("react"), import("react-dom/client"), import("react-dom"), import("laravel-go-liveview/react")]);
    return reactIsland({ createElement, createRoot, flushSync }, c.default);
  }`,
  vue: (file) => `async () => {
    const [c, { createApp, h, reactive }, { vueIsland }] = await Promise.all([
      import(${JSON.stringify(file)}), import("vue"), import("laravel-go-liveview/vue")]);
    return vueIsland({ createApp, h, reactive }, c.default);
  }`,
};

// islandsModule is the virtual module that registers every island, and
// the loader of every component script.
export function islandsModule(files, components = []) {
  const lines = [
    "const register = (name, load) => window.Live && window.Live.lazyIsland",
    "  ? window.Live.lazyIsland(name, load)",
    "  : (window.__lvIslands = window.__lvIslands || []).push([name, load]);",
  ];
  const seen = new Map();
  const all = [...files];
  for (const c of components) all.push(...c.islands);
  for (const file of all) {
    const name = islandName(file);
    if (seen.get(name) === file) continue;
    if (seen.has(name)) throw new Error(`live: ${seen.get(name)} and ${file} are both the island ${name}; rename one`);
    seen.set(name, file);
    lines.push(`register(${JSON.stringify(name)}, ${adapters[kinds[path.extname(file)]](slash(file))});`);
  }
  const scripts = components.filter((c) => c.script);
  if (scripts.length) {
    lines.push("const components = {");
    for (const c of scripts) lines.push(`  ${JSON.stringify(c.tag)}: () => import(${JSON.stringify(scriptId(c.file, c.lang))}),`);
    lines.push("};");
    lines.push("if (window.Live && window.Live.components) window.Live.components(components);");
    lines.push("else window.__lvComponents = Object.assign(window.__lvComponents || {}, components);");
  }
  return lines.join("\n") + "\n";
}

const slash = (p) => p.split(path.sep).join("/");
const SCRIPT = "?live-script";
const scriptId = (file, lang) => slash(file) + SCRIPT + "&lang." + (lang === "ts" ? "ts" : "js");

const scriptTag = /<script\b([^>]*)>([\s\S]*?)<\/script\s*>/gi;
const islandImport = /^[ \t]*import\s+([A-Z][\w$]*)\s+from\s*["']([^"']+\.(?:vue|jsx|tsx))["']\s*;?/gm;
// A component import names a template: import CartItem from "./cart_item".
const componentImport = /(^|;)[ \t]*import\s+([A-Z][\w$]*)\s+from\s*["']((?:\.{1,2}|@)\/[^"']*)["']/gm;
const leadingImport = /^\s*import\s*(?:[\w$*{][^;'"]*?\bfrom\s*)?["']([^"']+)["']\s*;?/;
const jsTypes = new Set(["", "module", "text/javascript", "application/javascript"]);

// readComponent reads a template's scripts as the server takes them out:
// <script setup> and a plain <script>, not src, inline or data blocks.
// Component imports go, like island imports: the server compiles them.
// With file, an extensionless import is a component's only if its
// template exists; @/ is from root, the templates' folder.
export function readComponent(src, file, root) {
  const out = { setup: null, setupSrc: null, plain: null, lang: "js", islands: [] };
  for (const m of src.matchAll(scriptTag)) {
    const attrs = m[1];
    const setupSrc = /(^|\s)setup(\s|=|$)/i.test(attrs) && /\bsrc\s*=\s*["']([^"']+)["']/i.exec(attrs);
    if (setupSrc) {
      out.setupSrc = setupSrc[1];
      continue;
    }
    const type = (/\btype\s*=\s*["']([^"']*)["']/i.exec(attrs) || [])[1] || "";
    if (/\bsrc\s*=/i.test(attrs) || /(^|\s)inline(\s|=|$)/i.test(attrs) || !jsTypes.has(type.toLowerCase().trim())) continue;
    if (/(^|\s)setup(\s|=|$)/i.test(attrs)) {
      out.setup = m[2];
      if (/\blang\s*=\s*["']ts["']/i.test(attrs)) out.lang = "ts";
    } else out.plain = m[2];
  }
  if (out.setup != null) {
    out.setup = out.setup.replace(islandImport, (s, name, spec) => {
      out.islands.push(spec);
      return "\n".repeat(s.split("\n").length - 1);
    });
    out.setup = out.setup.replace(componentImport, (s, lead, name, spec) => {
      const ext = path.extname(spec);
      if (ext !== "" && ext !== ".html") return s;
      const rel = ext ? spec : spec + ".html";
      if (spec.startsWith("@/")) {
        if (!file || !root || !fs.existsSync(path.resolve(root, rel.slice(2)))) return s; // Vite's own @ alias
      } else if (file && !fs.existsSync(path.resolve(path.dirname(file), rel))) return s;
      return lead + "\n".repeat(s.split("\n").length - 1);
    });
    if (!out.setup.replace(/\/\/.*|\/\*[\s\S]*?\*\//g, "").replace(/;/g, "").trim()) out.setup = null;
  }
  return out;
}

// componentModule is a template's scripts as one module: setup's imports
// first, then the plain script, then setup as the default export.
export function componentModule(src, file, root) {
  const c = readComponent(src, file, root);
  let imports = "";
  let setup = c.setup || "";
  for (;;) {
    const m = leadingImport.exec(setup);
    if (!m) break;
    imports += m[0].trim() + "\n";
    setup = "\n".repeat(m[0].split("\n").length - 1) + setup.slice(m[0].length);
  }
  let code = imports + (c.plain != null ? c.plain + "\n" : "");
  if (c.setupSrc) return { code: code + `export { default } from ${JSON.stringify(c.setupSrc)};\n`, lang: c.lang };
  code += c.setup != null
    ? "export default ({ el, props, onMount, onUpdate, onDestroy, onDisconnect, onReconnect, push }) => {" + setup + "};\n"
    : "export default null;\n";
  return { code, lang: c.lang };
}

// besideGo reports whether a folder holds Go files: its templates are
// the components declared beside them (live.Files).
const besideGo = (entries) => entries.some((e) => e.isFile() && e.name.endsWith(".go") && !e.name.endsWith("_test.go"));
const skipDirs = new Set(["node_modules", "vendor", "testdata", "public", "storage"]);

// findComponents reads every template under dir for scripts and the
// islands they import. With colocated, it reads only the templates beside
// Go files, as the server registers them; @/ is still from root.
export function findComponents(dir, root = dir, colocated = false) {
  const out = [];
  const walk = (d) => {
    let entries = [];
    try {
      entries = fs.readdirSync(d, { withFileTypes: true });
    } catch {
      return;
    }
    const beside = !colocated || besideGo(entries);
    for (const e of entries) {
      const p = path.join(d, e.name);
      if (e.isDirectory()) {
        if (e.name === "node_modules" || colocated && (skipDirs.has(e.name) || /^[._]/.test(e.name))) continue;
        walk(p);
        continue;
      }
      if (!beside || path.extname(e.name) !== ".html") continue;
      const c = readComponent(fs.readFileSync(p, "utf8"), p, root);
      if (c.setup == null && c.setupSrc == null && c.plain == null && !c.islands.length) continue;
      out.push({
        file: p,
        tag: path.basename(e.name, ".html").replace(/_/g, "-"),
        script: c.setup != null || c.setupSrc != null || c.plain != null,
        lang: c.lang,
        islands: c.islands.map((spec) => path.resolve(path.dirname(p), spec)),
      });
    }
  };
  walk(dir);
  return out.sort((a, b) => (a.file < b.file ? -1 : 1));
}

// isColocated reports whether a template sits beside Go files.
function isColocated(file) {
  try {
    return besideGo(fs.readdirSync(path.dirname(file), { withFileTypes: true }));
  } catch {
    return false;
  }
}

// islandMap is every island's source as the dev server serves it, by
// name: {"Crud": "/resources/js/islands/Crud.vue"}. The server preloads
// them in dev from public/live-islands.json, which the plugin writes.
export function islandMap(files, components, root) {
  const out = {};
  const all = [...files];
  for (const c of components) all.push(...c.islands);
  for (const file of all) out[islandName(file)] = "/" + slash(path.relative(root, file));
  return out;
}

export default function live(options = {}) {
  const entry = options.entry || /resources[\\/]js[\\/]app\.(js|ts|jsx|tsx)$/;
  let dir, views, root;
  return {
    name: "laravel-go-liveview",
    configResolved(config) {
      dir = path.resolve(config.root, options.dir || "resources/views");
      views = path.resolve(config.root, options.views || "resources/views");
      root = path.resolve(config.root);
    },
    resolveId(id) {
      if (id === VIRTUAL) return "\0" + VIRTUAL;
      if (id.includes(SCRIPT)) return id;
    },
    load(id) {
      if (id === "\0" + VIRTUAL) return islandsModule(findIslands(dir), [...findComponents(views), ...findComponents(root, views, true)]);
      if (!id.includes(SCRIPT)) return;
      const file = id.slice(0, id.indexOf("?"));
      this.addWatchFile(file);
      // An id ending in lang.ts is TypeScript to Vite, which strips it.
      return { code: componentModule(fs.readFileSync(file, "utf8"), file, views).code, map: null };
    },
    transform(code, id) {
      if (entry.test(id.split("?")[0])) return { code: `import ${JSON.stringify(VIRTUAL)};\n` + code, map: null };
    },
    configureServer(server) {
      // A new or deleted island changes the registrations; so does any
      // template edit, which may add a script or an import.
      server.watcher.add(dir);
      server.watcher.add(views);
      // The islands' sources, for the server's preload links in dev.
      const mapFile = path.resolve(root, options.public || "public", "live-islands.json");
      const writeMap = () => {
        try {
          fs.mkdirSync(path.dirname(mapFile), { recursive: true });
          const map = islandMap(findIslands(dir), [...findComponents(views), ...findComponents(root, views, true)], root);
          fs.writeFileSync(mapFile, JSON.stringify(map, null, 2) + "\n");
        } catch (e) {
          server.config.logger.warn("live: " + mapFile + ": " + e.message);
        }
      };
      writeMap();
      const removeMap = () => {
        try {
          fs.rmSync(mapFile, { force: true });
        } catch {}
      };
      server.httpServer?.once("close", removeMap);
      process.once("exit", removeMap);
      const invalidate = () => {
        const mod = server.moduleGraph.getModuleById("\0" + VIRTUAL);
        if (mod) server.moduleGraph.invalidateModule(mod);
        writeMap();
      };
      const changed = (file) => {
        const abs = path.resolve(file);
        if (kinds[path.extname(file)] && abs.startsWith(dir)) {
          invalidate();
          server.ws.send({ type: "full-reload" });
        } else if (path.extname(file) === ".html" && (abs.startsWith(views) || isColocated(abs))) {
          invalidate();
          for (const m of server.moduleGraph.getModulesByFile(abs) || []) server.moduleGraph.invalidateModule(m);
          server.ws.send({ type: "full-reload" });
        }
      };
      server.watcher.on("add", changed);
      server.watcher.on("unlink", changed);
      server.watcher.on("change", (file) => path.extname(file) === ".html" && changed(file));
    },
  };
}
