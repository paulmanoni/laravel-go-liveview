// node client/vite.test.mjs
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import live, { islandName, findIslands, islandsModule } from "./vite.js";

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
const plugin = live({ dir: "views" });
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

fs.rmSync(root, { recursive: true });
console.log(failed ? `${failed} failed` : "ok");
process.exit(failed ? 1 : 0);
