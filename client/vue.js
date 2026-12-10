// vue.js: mount a Vue 3 component as a live island.
//
//   import { createApp, h, reactive } from "vue";
//   import { vueIsland } from "laravel-go-liveview/client/vue.js";
//   import Week from "./Week.vue";
//   Live.island("Week", vueIsland({ createApp, h, reactive }, Week));
//
// A bound prop works with v-model: the component's update:<prop> event
// writes the live field. Event props arrive as functions (onBook).
export function vueIsland({ createApp, h, reactive }, component) {
  return (el, props, live) => {
    const state = reactive({ ...props });
    const bound = JSON.parse(el.getAttribute("data-lv-bind") || "{}");
    const app = createApp({
      render() {
        const p = { ...state };
        for (const prop of Object.keys(bound)) {
          p["onUpdate:" + prop] = (v) => {
            state[prop] = v;
            live.set(prop, v);
          };
        }
        return h(component, p);
      },
    });
    app.mount(el);
    return {
      update(next) {
        for (const k of Object.keys(state)) if (!(k in next)) delete state[k];
        Object.assign(state, next);
      },
      destroy() {
        app.unmount();
      },
    };
  };
}
