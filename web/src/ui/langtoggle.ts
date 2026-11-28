import { h } from "./dom";
import { lang, setLang, t, type UILang } from "../i18n";

/** EN / ქა switch. App re-renders on change (see App.onLang). */
export function langToggle(): HTMLElement {
  const mk = (l: UILang) => {
    const b = h("button", {
      class: "lang-btn",
      type: "button",
      lang: l,
      "aria-pressed": String(lang() === l),
      "aria-label": t(l === "en" ? "lang.en.full" : "lang.ka.full"),
      text: t(l === "en" ? "lang.en" : "lang.ka"),
    });
    b.addEventListener("click", () => setLang(l));
    return b;
  };
  return h("div", { class: "lang", role: "group", "aria-label": t("lang.switch") }, mk("en"), mk("ka"));
}
