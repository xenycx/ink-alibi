// Header controls: the menu (theme, language, sound, leave) and the sound button + popover.
// Both use the native popover API: light dismiss, Esc and focus return come for free.
import { confirmTwice, h, setText } from "./dom";
import { icon, type IconName } from "./icons";
import { t, formatNum } from "../i18n";
import { langToggle } from "./langtoggle";
import { onThemeChange, setThemePref, themePref, type ThemePref } from "./theme";
import { sound } from "../audio";
import { chatMode, onChatMode, setChatMode } from "./chatpref";

/** Chat on/off (off: no chat button or badge; minimising is the ✕ on the chat itself). */
function chatSwitch(): HTMLElement {
  const input = h("input", { class: "switch-input", type: "checkbox", role: "switch" });
  input.addEventListener("change", () => setChatMode(input.checked ? "open" : "off"));
  const paint = () => (input.checked = chatMode() !== "off");
  paint();
  const off = onChatMode(() => (input.isConnected ? paint() : off()));
  return h("label", { class: "switch" }, input, h("span", { class: "switch-track", "aria-hidden": "true" }), h("span", { class: "switch-label", text: t("chat.show") }));
}

let uid = 0;

function themeSwitch(): HTMLElement {
  const opts: { v: ThemePref; ic: IconName; key: "theme.auto" | "theme.light" | "theme.dark" }[] = [
    { v: "auto", ic: "auto", key: "theme.auto" },
    { v: "light", ic: "sun", key: "theme.light" },
    { v: "dark", ic: "moon", key: "theme.dark" },
  ];
  const btns = opts.map((o) => {
    const b = h("button", { class: "pill-opt", type: "button", "aria-pressed": "false" }, icon(o.ic), h("span", { text: t(o.key) }));
    b.addEventListener("click", () => setThemePref(o.v));
    return { b, v: o.v };
  });
  const el = h("div", { class: "pill-group", role: "group", "aria-label": t("theme.label") }, btns.map((x) => x.b));
  const paint = () => btns.forEach(({ b, v }) => b.setAttribute("aria-pressed", String(themePref() === v)));
  paint();
  const off = onThemeChange(() => (el.isConnected ? paint() : off()));
  return el;
}

/** Mute switch + volume slider, kept in step with the sound engine. */
function soundControls(): HTMLElement {
  const id = `vol-${++uid}`;
  const mute = h("input", { class: "switch-input", type: "checkbox", role: "switch" });
  mute.addEventListener("change", () => {
    sound.unlock();
    sound.setMuted(!mute.checked);
  });
  const vol = h("input", { class: "range", id, type: "range", min: 0, max: 100, step: 5 });
  const out = h("output", { class: "range-out", for: id });
  vol.addEventListener("input", () => {
    sound.unlock();
    sound.setVolume(Number(vol.value) / 100);
    if (sound.muted && Number(vol.value) > 0) sound.setMuted(false);
  });
  vol.addEventListener("change", () => sound.play("click"));
  const paint = () => {
    mute.checked = !sound.muted;
    vol.value = String(Math.round(sound.volume * 100));
    setText(out, `${formatNum(Math.round(sound.volume * 100))}%`);
    vol.disabled = false;
  };
  paint();
  const off = sound.onChange(() => (mute.isConnected ? paint() : off()));
  return h(
    "div",
    { class: "sound-ctl" },
    h("label", { class: "switch" }, mute, h("span", { class: "switch-track", "aria-hidden": "true" }), h("span", { class: "switch-label", text: t("sound.label") })),
    h("div", { class: "range-row" }, h("label", { class: "range-label", for: id, text: t("sound.volume") }), out, vol),
  );
}

function popover(cls: string, label: string, ...children: (Node | null)[]): HTMLElement {
  const pop = h("div", { class: `pop ${cls}`, id: `pop-${++uid}`, popover: "auto", role: "dialog", "aria-label": label }, ...children);
  return pop;
}

function wire(btn: HTMLButtonElement, pop: HTMLElement): void {
  btn.setAttribute("popovertarget", pop.id);
  btn.setAttribute("aria-haspopup", "dialog");
  pop.addEventListener("toggle", (e) => {
    const open = (e as ToggleEvent).newState === "open";
    btn.setAttribute("aria-expanded", String(open));
    if (open) (pop.querySelector("button, input") as HTMLElement | null)?.focus();
  });
}

/** Sound button for the header: icon reflects mute; opens mute + volume. */
export function soundButton(): { el: HTMLElement } {
  const btn = h("button", { class: "btn btn--icon btn--soft hdr-sound", type: "button", "aria-expanded": "false" });
  const paint = () => {
    btn.replaceChildren(icon(sound.muted ? "mute" : "sound"));
    btn.setAttribute("aria-label", `${t("sound.label")}: ${t(sound.muted ? "sound.off" : "sound.on")}`);
  };
  paint();
  const off = sound.onChange(() => (btn.isConnected ? paint() : off()));
  const pop = popover("pop--sound", t("sound.label"), h("h2", { class: "pop-h", text: t("sound.label") }), soundControls());
  wire(btn, pop);
  return { el: h("div", { class: "pop-anchor" }, btn, pop) };
}

/** The ••• menu: theme, language, sound, and (in a room) leave. */
export function menuButton(opts: { leave?: () => void } = {}): { el: HTMLElement } {
  const btn = h("button", { class: "btn btn--icon btn--soft hdr-menu", type: "button", "aria-label": t("menu.label"), "aria-expanded": "false" }, icon("menu"));
  let leaveBtn: HTMLButtonElement | null = null;
  if (opts.leave) {
    const leave = opts.leave;
    leaveBtn = h("button", { class: "btn btn--danger-soft pop-leave", type: "button" }, icon("door"), h("span", { text: t("hdr.leave") }));
    confirmTwice(leaveBtn, () => t("hdr.leaveConfirm"), () => leave());
  }
  const pop = popover(
    "pop--menu",
    t("menu.label"),
    h("section", { class: "pop-sec" }, h("h2", { class: "pop-h", text: t("theme.label") }), themeSwitch()),
    h("section", { class: "pop-sec" }, h("h2", { class: "pop-h", text: t("lang.switch") }), langToggle()),
    h("section", { class: "pop-sec pop-sec--sound" }, h("h2", { class: "pop-h", text: t("sound.label") }), soundControls()),
    opts.leave ? h("section", { class: "pop-sec" }, h("h2", { class: "pop-h", text: t("chat.title") }), chatSwitch()) : null,
    leaveBtn ? h("section", { class: "pop-sec" }, leaveBtn) : null,
  );
  wire(btn, pop);
  return { el: h("div", { class: "pop-anchor" }, btn, pop) };
}
