// vite.js: the Vite plugin that makes island files work with no setup.
//
//   // vite.config.js
//   import live from "laravel-go-liveview/vite";
//   export default { plugins: [laravel(…), live()] };
//
// Every .jsx, .tsx and .vue file under dir (resources/views/live) is an
// island named after its file: stars.jsx is <island:stars>, registered as
// "Stars". Each one is its own chunk, fetched only when a page shows it,
// and mounted with the adapter its extension calls for. The registrations
// are added to the app's entry (resources/js/app.*), which the layout
// already loads with {{vite "resources/js/app.js"}}.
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
    const [c, { createElement }, { createRoot }, { reactIsland }] = await Promise.all([
      import(${JSON.stringify(file)}), import("react"), import("react-dom/client"), import("laravel-go-liveview/react")]);
    return reactIsland({ createElement, createRoot }, c.default);
  }`,
  vue: (file) => `async () => {
    const [c, { createApp, h, reactive }, { vueIsland }] = await Promise.all([
      import(${JSON.stringify(file)}), import("vue"), import("laravel-go-liveview/vue")]);
    return vueIsland({ createApp, h, reactive }, c.default);
  }`,
};

// islandsModule is the virtual module that registers every island.
export function islandsModule(files) {
  const lines = [
    "const register = (name, load) => window.Live && window.Live.lazyIsland",
    "  ? window.Live.lazyIsland(name, load)",
    "  : (window.__lvIslands = window.__lvIslands || []).push([name, load]);",
  ];
  const seen = new Map();
  for (const file of files) {
    const name = islandName(file);
    if (seen.has(name)) throw new Error(`live: ${seen.get(name)} and ${file} are both the island ${name}; rename one`);
    seen.set(name, file);
    lines.push(`register(${JSON.stringify(name)}, ${adapters[kinds[path.extname(file)]](file.split(path.sep).join("/"))});`);
  }
  return lines.join("\n") + "\n";
}

export default function live(options = {}) {
  const entry = options.entry || /resources[\\/]js[\\/]app\.(js|ts|jsx|tsx)$/;
  let dir;
  return {
    name: "laravel-go-liveview",
    configResolved(config) {
      dir = path.resolve(config.root, options.dir || "resources/views/live");
    },
    resolveId(id) {
      if (id === VIRTUAL) return "\0" + VIRTUAL;
    },
    load(id) {
      if (id === "\0" + VIRTUAL) return islandsModule(findIslands(dir));
    },
    transform(code, id) {
      if (entry.test(id.split("?")[0])) return { code: `import ${JSON.stringify(VIRTUAL)};\n` + code, map: null };
    },
    configureServer(server) {
      // A new or deleted island changes the registrations.
      server.watcher.add(dir);
      const changed = (file) => {
        if (!kinds[path.extname(file)] || !path.resolve(file).startsWith(dir)) return;
        const mod = server.moduleGraph.getModuleById("\0" + VIRTUAL);
        if (mod) server.moduleGraph.invalidateModule(mod);
        server.ws.send({ type: "full-reload" });
      };
      server.watcher.on("add", changed);
      server.watcher.on("unlink", changed);
    },
  };
}
