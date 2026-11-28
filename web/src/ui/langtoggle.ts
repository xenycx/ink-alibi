import { h } from "./dom";
import { lang, setLang, t, type UILang } from "../i18n";

/**
 * Language switch. App re-renders on change (see App.onLang).
 *   langToggle()                    EN / ქა segmented pill (menu, home card, end screens)
 *   langToggle({ compact: true })   one 44 px pill showing the other language: tap to switch
 *                                   (room header, where space is tight)
 */
export function langToggle(opts: { compact?: boolean; class?: string } = {}): HTMLElement {
  const label = (l: UILang) => t(l === "en" ? "lang.en" : "lang.ka");
  const full = (l: UILang) => t(l === "en" ? "lang.en.full" : "lang.ka.full");
  if (opts.compact) {
    const other: UILang = lang() === "en" ? "ka" : "en";
    const b = h("button", {
      class: `lang-flip${opts.class ? ` ${opts.class}` : ""}`,
      type: "button",
      lang: other,
      "aria-label": `${t("lang.switch")}: ${full(other)}`,
      title: full(other),
      text: label(other),
    });
    b.addEventListener("click", () => setLang(other));
    return b;
  }
  const mk = (l: UILang) => {
    const b = h("button", {
      class: "lang-btn",
      type: "button",
      lang: l,
      "aria-pressed": String(lang() === l),
      "aria-label": full(l),
      text: label(l),
    });
    b.addEventListener("click", () => setLang(l));
    return b;
  };
  return h("div", { class: `lang${opts.class ? ` ${opts.class}` : ""}`, role: "group", "aria-label": t("lang.switch") }, mk("en"), mk("ka"));
}
