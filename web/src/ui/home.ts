// Home: sign your name, start a room or join one. Deep link /?room=CODE prefills the code.
import { h, setText } from "./dom";
import { icon } from "./icons";
import { t } from "../i18n";
import { menuButton } from "./menu";
import { langToggle } from "./langtoggle";
import { shopButton } from "./shop/shop";
import { avatarEl, setAvatarSeed } from "../avatars";
import { randomSeed, saveAvatar, savedAvatar } from "./myavatar";
import { economy } from "../net/profile";
import { toast } from "./toast";

const NAME_KEY = "inkalibi.name";
const CODE_RE = /^[ABCDEFGHJKLMNPQRSTUVWXYZ]{4}$/;

export interface HomeHandlers {
  create(name: string): void;
  join(code: string, name: string): void;
  cancel(): void;
}

export function savedName(): string {
  try {
    return localStorage.getItem(NAME_KEY) ?? "";
  } catch {
    return "";
  }
}

export function rememberName(name: string): void {
  try {
    localStorage.setItem(NAME_KEY, name);
  } catch {
    /* ignore */
  }
}

export function normaliseCode(raw: string): string {
  return raw
    .toUpperCase()
    .replace(/[^A-Z]/g, "")
    .slice(0, 4);
}

export class Home {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private nameIn: HTMLInputElement;
  private codeIn: HTMLInputElement;
  private nameErr: HTMLElement;
  private codeErr: HTMLElement;
  private createBtn: HTMLButtonElement;
  private joinBtn: HTMLButtonElement;
  private busyEl: HTMLElement;
  private busyText: HTMLElement;
  private offEconomy: () => void = () => undefined;

  constructor(private hd: HomeHandlers, init: { name: string; code: string }) {
    this.nameIn = h("input", {
      class: "field field--name",
      id: "home-name",
      type: "text",
      maxlength: 16,
      autocomplete: "nickname",
      autocapitalize: "words",
      spellcheck: "false",
      enterkeyhint: "go",
      placeholder: t("home.name.placeholder"),
      "aria-describedby": "home-name-err",
      props: { value: init.name },
    });
    this.nameErr = h("p", { class: "field-err", id: "home-name-err", hidden: true, text: t("home.name.invalid") });
    this.codeIn = h("input", {
      class: "field field--code",
      id: "home-code",
      type: "text",
      inputmode: "text",
      maxlength: 4,
      autocomplete: "off",
      autocapitalize: "characters",
      spellcheck: "false",
      enterkeyhint: "go",
      placeholder: t("home.code.placeholder"),
      "aria-describedby": "home-code-err",
      props: { value: normaliseCode(init.code) },
    });
    this.codeErr = h("p", { class: "field-err", id: "home-code-err", hidden: true, text: t("home.code.invalid") });
    this.codeIn.addEventListener("input", () => {
      const v = normaliseCode(this.codeIn.value);
      if (v !== this.codeIn.value) this.codeIn.value = v;
      this.codeErr.hidden = true;
      this.codeIn.removeAttribute("aria-invalid");
    });
    this.nameIn.addEventListener("input", () => {
      this.nameErr.hidden = true;
      this.nameIn.removeAttribute("aria-invalid");
    });

    this.createBtn = h("button", { class: "btn btn--accent btn--big", type: "button" }, h("span", { text: t("home.create") }));
    this.createBtn.addEventListener("click", () => {
      const n = this.validName();
      if (n) this.hd.create(n);
    });
    this.joinBtn = h("button", { class: "btn btn--dark", type: "submit" }, h("span", { text: t("home.join") }));
    const joinForm = h(
      "form",
      { class: "join", "aria-labelledby": "home-join-h" },
      h("h2", { class: "join-h", id: "home-join-h", text: t("home.joinTitle") }),
      h(
        "div",
        { class: "join-row" },
        h("label", { class: "sr-only", for: "home-code", text: t("home.code.label") }),
        this.codeIn,
        this.joinBtn,
      ),
      this.codeErr,
    );
    joinForm.addEventListener("submit", (e) => {
      e.preventDefault();
      const n = this.validName();
      if (!n) return;
      const code = normaliseCode(this.codeIn.value);
      if (!CODE_RE.test(code)) {
        this.codeErr.hidden = false;
        this.codeIn.setAttribute("aria-invalid", "true");
        this.codeIn.focus();
        return;
      }
      this.hd.join(code, n);
    });
    this.nameIn.addEventListener("keydown", (e) => {
      if (e.key !== "Enter") return;
      e.preventDefault();
      if (CODE_RE.test(normaliseCode(this.codeIn.value))) joinForm.requestSubmit();
      else this.createBtn.click();
    });

    this.busyText = h("p", { class: "busy-text" });
    const cancel = h("button", { class: "btn btn--ghost", type: "button", text: t("home.cancel") });
    cancel.addEventListener("click", () => this.hd.cancel());
    this.busyEl = h(
      "div",
      { class: "busy", hidden: true, role: "status", "aria-live": "polite" },
      h("span", { class: "spinner", "aria-hidden": "true" }),
      this.busyText,
      cancel,
    );

    const stepIcons = ["eye", "brush", "target", "moon"] as const;
    const steps = (["home.how.1", "home.how.2", "home.how.3", "home.how.4"] as const).map((k, i) =>
      h("li", { class: "how-step" }, h("span", { class: "how-ic", "aria-hidden": "true" }, icon(stepIcons[i] ?? "dot")), h("p", { text: t(k) })),
    );

    const title = h(
      "h1",
      { class: "wordmark", tabindex: -1 },
      h("span", { class: "wm-mark", "aria-hidden": "true" }, icon("drop", "wm-drop")),
      h("span", { class: "wm-words" }, h("span", { class: "wm-ink", text: "Ink" }), h("span", { class: "wm-alibi", text: "Alibi" })),
    );
    this.focusEl = title;

    // my avatar: shown before I join, shuffled locally, sent with create/join
    let seed = savedAvatar();
    if (!seed) {
      seed = randomSeed();
      saveAvatar(seed);
    }
    const av = avatarEl(seed, "l");
    const shuffle = h("button", { class: "btn btn--soft btn--small av-shuffle", type: "button" }, icon("shuffle"), h("span", { text: t("avatar.shuffle") }));
    shuffle.addEventListener("click", () => {
      const next = randomSeed();
      saveAvatar(next);
      setAvatarSeed(av, next);
    });
    // Discord: a full-width row in the card, offered before joining (works without a profile
    // yet: the shop view says whether the server has Discord sign-in); stays once linked
    const discordBtn = h("button", { class: "btn discord-btn btn--small", type: "button" }, icon("link"), h("span", { text: t("home.discord.link") }));
    const discordOn = h("span", { class: "discord-linked" }, icon("check"), h("span", { text: t("home.discord.linked") }));
    const discordTitle = h("strong", { class: "home-discord-t" });
    const discordSub = h("span", { class: "home-discord-s" });
    const discordRow = h("div", { class: "home-discord", hidden: true },
      h("span", { class: "home-discord-ic", "aria-hidden": "true" }, icon("users")),
      h("span", { class: "home-discord-txt" }, discordTitle, discordSub),
      discordBtn, discordOn);
    discordBtn.addEventListener("click", async () => {
      discordBtn.disabled = true;
      try {
        await economy.discordStart();
      } catch {
        toast(t("profile.discord.failed"), "error");
        discordBtn.disabled = false;
      }
    });
    const syncDiscord = () => {
      const m = economy.me;
      const linked = !!m?.discord;
      const pic = linked && m?.usePic !== false ? m?.pic : undefined;
      setAvatarSeed(av, pic ?? savedAvatar() ?? seed!);
      shuffle.hidden = !!pic;
      const ready = !!(m?.discordReady ?? economy.shop?.discordReady);
      discordRow.hidden = !linked && !ready;
      discordRow.classList.toggle("is-linked", linked);
      discordBtn.hidden = linked;
      discordOn.hidden = !linked;
      setText(discordTitle, t(linked ? "home.discord.linkedTitle" : "home.discord.title"));
      setText(discordSub, t(linked ? "home.discord.linkedSub" : "home.discord.sub"));
    };
    this.offEconomy = economy.on(syncDiscord);
    syncDiscord();
    const me = h("div", { class: "home-me", role: "group", "aria-label": t("avatar.yours") }, av, shuffle);

    this.el = h(
      "main",
      { class: "home", id: "main" },
      h("div", { class: "home-top" }, shopButton("home-shop"), menuButton().el),
      h(
        "div",
        { class: "home-grid" },
        h("div", { class: "home-mast" }, title, h("p", { class: "tagline", text: t("app.tagline") })),
        h(
          "section",
          { class: "home-sheet sheet", "aria-labelledby": "home-name-l" },
          h("div", { class: "home-card-top" }, me, langToggle({ class: "card-lang" })),
          h(
            "div",
            { class: "sign" },
            h("label", { class: "field-label", id: "home-name-l", for: "home-name", text: t("home.name.label") }),
            this.nameIn,
            this.nameErr,
          ),
          h("div", { class: "home-actions" }, this.createBtn, joinForm),
          discordRow,
          this.busyEl,
        ),
        h(
          "section",
          { class: "how", "aria-labelledby": "how-h" },
          h("h2", { class: "how-h", id: "how-h", text: t("home.how.title") }),
          h("ol", { class: "how-list" }, steps),
          h("p", { class: "how-foot" }, icon("users"), h("span", { text: t("home.players") })),
        ),
      ),
    );
  }

  private validName(): string | null {
    const n = this.nameIn.value.trim();
    if (n.length < 1 || [...n].length > 16) {
      this.nameErr.hidden = false;
      this.nameIn.setAttribute("aria-invalid", "true");
      this.nameIn.focus();
      return null;
    }
    rememberName(n);
    return n;
  }

  values(): { name: string; code: string } {
    return { name: this.nameIn.value, code: this.codeIn.value };
  }

  setBusy(text: string | null): void {
    this.busyEl.hidden = text === null;
    if (text) setText(this.busyText, text);
    this.createBtn.disabled = text !== null;
    this.joinBtn.disabled = text !== null;
    this.el.classList.toggle("is-busy", text !== null);
  }

  focusFirst(): void {
    if (!this.nameIn.value) this.nameIn.focus();
    else if (this.codeIn.value) this.joinBtn.focus();
    else this.focusEl.focus();
  }

  destroy(): void {
    this.offEconomy();
    this.el.remove();
  }
}
