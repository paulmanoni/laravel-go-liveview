// node client/vite.test.mjs
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import live, { islandName, islandMap, findIslands, islandsModule, findComponents, componentModule } from "./vite.js";

let failed = 0;
const check = (ok, what) => {
  if (!ok) {
    console.log("FAIL", what);
    failed++;
  }
};

check(islandName("date_picker.vue") === "DatePicker", "snake case");
check(islandName("DatePicker.vue") === "DatePicker", "pascal case");
check(islandName("stars.jsx") === "Stars", "lower case");
check(islandName("HTMLView.tsx") === "HtmlView", "acronym, as the server spells it");

const root = fs.mkdtempSync(path.join(os.tmpdir(), "live-vite-"));
fs.mkdirSync(path.join(root, "views/sub"), { recursive: true });
fs.writeFileSync(path.join(root, "views/stars.jsx"), "export default function Stars() {}");
fs.writeFileSync(path.join(root, "views/sub/DatePicker.vue"), "<script setup></script>");
fs.writeFileSync(path.join(root, "views/page.html"), "<p>page</p>");

check(findIslands(path.join(root, "views")).length === 2, "finds .jsx and .vue, not .html");
const plugin = live({ dir: "views", views: "templates" });
plugin.configResolved({ root });
check(plugin.resolveId("virtual:live-islands") === "\0virtual:live-islands", "resolves the virtual module");
const mod = plugin.load("\0virtual:live-islands");
check(mod.includes('register("Stars"') && mod.includes('import("react-dom/client")'), "a React island");
check(mod.includes('register("DatePicker"') && mod.includes('import("vue")'), "a Vue island");
check(plugin.transform("x", "/app/resources/js/app.ts").code.startsWith('import "virtual:live-islands";'), "the app entry imports it");
check(plugin.transform("x", "/app/resources/js/other.js") === undefined, "other modules are left alone");

let dup = "";
try {
  islandsModule(["/a/stars.jsx", "/b/Stars.vue"]);
} catch (e) {
  dup = e.message;
}
check(/both the island Stars/.test(dup), "two files, one island");

// Before live.js runs, registrations queue on window.__lvIslands.
globalThis.window = {};
new Function(mod.replace(/import\(/g, "Promise.resolve("))();
check(window.__lvIslands.length === 2, "registrations queue until live.js");

// Component scripts.
fs.mkdirSync(path.join(root, "templates/components"), { recursive: true });
fs.mkdirSync(path.join(root, "templates/islands"), { recursive: true });
fs.writeFileSync(path.join(root, "templates/islands/star-rating.vue"), "<script setup></script>");
fs.writeFileSync(path.join(root, "templates/components/product_card.html"), `<div><StarRating :value=".Rating" /></div>
<script setup lang="ts">
  import StarRating from "../islands/star-rating.vue";
  import { Chart } from "chart.js/auto";
  const c: number = 1;
  onDestroy(() => Chart);
</script>
<script>const shared = 1;</script>
<script inline>no()</script>
<script type="application/json">{}</script>`);
fs.writeFileSync(path.join(root, "templates/components/only_islands.html"), `<div><StarRating /></div>
<script setup>import StarRating from "../islands/star-rating.vue";</script>`);
fs.writeFileSync(path.join(root, "templates/page.html"), `<script setup>
  import ProductCard from "./components/product_card"; import OnlyIslands from "./components/only_islands"
</script>
<ProductCard /><OnlyIslands />`);
fs.writeFileSync(path.join(root, "templates/components/with_util.html"), `<i></i>
<script setup>import Util from "./util"; import ProductCard from "./product_card.html"; import Card from "@/components/only_islands"; import Lib from "@/lib/x"; Util(el); Lib()</script>`);
const comps = findComponents(path.join(root, "templates"));
check(comps.length === 3, "a page of component imports has no script");
const util = componentModule(fs.readFileSync(path.join(root, "templates/components/with_util.html"), "utf8"), path.join(root, "templates/components/with_util.html"), path.join(root, "templates")).code;
check(util.includes('import Util from "./util"') && !util.includes("product_card"), "drops component imports, keeps a script's");
check(!util.includes("only_islands") && util.includes('import Lib from "@/lib/x"'), "@/ is a component's from the root, else Vite's alias");
const card = comps.find((c) => c.tag === "product-card");
check(card && card.script && card.lang === "ts" && card.islands[0] === path.join(root, "templates/islands/star-rating.vue"), "reads a component");
const only = comps.find((c) => c.tag === "only-islands");
check(only && !only.script && only.islands.length === 1, "island imports alone are no script");

const cm = componentModule(fs.readFileSync(card.file, "utf8")).code;
check(cm.startsWith('import { Chart } from "chart.js/auto";\nconst shared = 1;\nexport default ({ el, props'), "hoists imports, then the plain script");
check(!cm.includes("star-rating") && !cm.includes("no()") && !cm.includes("application/json"), "leaves island imports, inline and data scripts out");

const idx = islandsModule([], comps);
check((idx.match(/register\("StarRating"/g) || []).length === 1, "an island two components import registers once");
check(idx.includes('"product-card": () => import(') && idx.includes('product_card.html?live-script&lang.ts'), "registers the component's script");
check(!idx.includes('"only-islands"'), "no loader for a template without code");

const id = card.file + "?live-script&lang.js";
check(plugin.resolveId(id) === id, "resolves a script id");
const loaded = plugin.load.call({ addWatchFile() {} }, path.join(root, "templates/components/only_islands.html") + "?live-script&lang.js");
check(loaded.code === "export default null;\n", "loads a script module");

const fromFile = componentModule(`<canvas></canvas>\n<script setup src="./chart.ts"></script>\n<script>const a = 1;</script>`).code;
check(fromFile === 'const a = 1;\nexport { default } from "./chart.ts";\n', "setup src re-exports the file");

// Co-located: a template beside Go files, anywhere in the app.
fs.mkdirSync(path.join(root, "handlers/pages"), { recursive: true });
fs.mkdirSync(path.join(root, "notes"), { recursive: true });
fs.writeFileSync(path.join(root, "handlers/pages/dashboard.go"), "package pages\n");
fs.writeFileSync(path.join(root, "handlers/pages/dashboard.html"), "<div><script setup>import Chart from \"../../islands/chart.vue\"\nconsole.log(1)</script></div>");
fs.writeFileSync(path.join(root, "notes/readme.html"), "<div><script setup>console.log(2)</script></div>");
const colo = findComponents(root, path.join(root, "templates"), true);
check(colo.length === 1 && colo[0].tag === "dashboard" && colo[0].script, "finds a template beside Go files");
check(colo[0].islands[0] === path.join(root, "islands/chart.vue"), "resolves its islands from its folder");

fs.rmSync(root, { recursive: true });
{
  const root = "/app";
  const map = islandMap(["/app/resources/js/islands/Crud.vue"], [{ islands: ["/app/handlers/pages/x/star_rating.jsx"] }], root);
  check(map.Crud === "/resources/js/islands/Crud.vue" && map.StarRating === "/handlers/pages/x/star_rating.jsx", "the dev island map: " + JSON.stringify(map));
}

console.log(failed ? `${failed} failed` : "ok");
process.exit(failed ? 1 : 0);
