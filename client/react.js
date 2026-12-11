// react.js: mount a React component as a live island.
//
//   import { createElement } from "react";
//   import { createRoot } from "react-dom/client";
//   import { reactIsland } from "laravel-go-liveview/client/react.js";
//   import Stars from "./stars.jsx";
//   Live.island("Stars", reactIsland({ createElement, createRoot }, Stars));
//
// A bound prop works like a controlled input: bind:stars gives the
// component stars and onStarsChange(value), which writes the live field.
// Event props arrive as functions (@submit is onSubmit).
export function reactIsland({ createElement, createRoot }, component) {
  return (el, props, live) => {
    const bound = JSON.parse(el.getAttribute("data-lv-bind") || "{}");
    const root = createRoot(el);
    let current = props;
    const render = () => {
      const p = { ...current };
      for (const prop of Object.keys(bound)) {
        p["on" + prop[0].toUpperCase() + prop.slice(1) + "Change"] = (v) => {
          current = { ...current, [prop]: v };
          render();
          live.set(prop, v);
        };
      }
      root.render(createElement(component, p));
    };
    render();
    return {
      update(next) {
        current = next;
        render();
      },
      destroy() {
        root.unmount();
      },
    };
  };
}
