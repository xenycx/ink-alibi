import "../styles/tokens.css";
import "./admin.css";

import { api, ApiError, errorMessage, setUnauthorizedHandler } from "./api";
import { brand, clear, h, icon, toast, type IconName, type View } from "./dom";
import { setThemePref, themePref, type ThemePref } from "../ui/theme";
import { setAvatarStyle } from "../avatars";
import { overviewView } from "./views/overview";
import { roomsView } from "./views/rooms";
import { roomView } from "./views/room";
import { bansView } from "./views/bans";
import { historyView } from "./views/history";
import { serverView } from "./views/server";
import { lookView } from "./views/look";
import { economyView } from "./views/economy";
import { packsView } from "./views/packs";
import type { SetupStatus } from "./server-api";

// ---- theme: the game's shared Auto / Light / Dark preference ("inkalibi.theme"), applied before
// first paint by /theme.js and kept live (OS changes, other tabs' choices on reload) by ui/theme.
const THEMES: [ThemePref, string][] = [["auto", "Auto"], ["light", "Light"], ["dark", "Dark"]];
function themeSwitch(): HTMLElement {
  const seg = h("div", { class: "seg seg--block", role: "radiogroup", "aria-label": "Theme" });
  for (const [v, label] of THEMES) {
    const id = `theme-${v}`;
    const input = h("input", { type: "radio", name: "admin-theme", id, value: v, checked: themePref() === v });
    input.addEventListener("change", () => {
      if (input.checked) setThemePref(v);
    });
    seg.append(input, h("label", { for: id }, label));
  }
  return h("div", { class: "rail__theme" }, h("span", { class: "rail__label", "aria-hidden": "true" }, "Theme"), seg);
}

// Avatars in the console follow the style players see (GET /look; live views also listen for "look").
function syncAvatarStyle(): void {
  void api<{ look?: { avatarStyle?: string } }>("GET", "/look").then((l) => {
    if (l?.look?.avatarStyle) setAvatarStyle(l.look.avatarStyle);
  }).catch(() => { /* default style */ });
}

const root = document.getElementById("app") ?? document.body.appendChild(h("div", { id: "app" }));

let current: View | null = null;
let shell: { main: HTMLElement; nav: Map<string, HTMLAnchorElement> } | null = null;

function route(): { name: string; arg?: string } {
  const parts = location.hash.replace(/^#\/?/, "").split("/").filter(Boolean);
  const name = parts[0] ?? "overview";
  if (name === "rooms" && parts[1]) return { name: "room", arg: parts[1].toUpperCase() };
  return { name };
}

function render(): void {
  if (!shell) return;
  current?.destroy();
  current = null;
  clear(shell.main);
  const r = route();
  const section = r.name === "room" ? "rooms" : r.name;
  for (const [k, a] of shell.nav) {
    if (k === section) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  }
  switch (r.name) {
    case "rooms": current = roomsView(); break;
    case "room": current = roomView(r.arg ?? ""); break;
    case "bans": current = bansView(); break;
    case "history": current = historyView(); break;
    case "server": current = serverView(); break;
    case "look": current = lookView(); break;
    case "economy": current = economyView(); break;
    case "packs": current = packsView(); break;
    default: current = overviewView(); break;
  }
  shell.main.appendChild(current.el);
  shell.main.focus({ preventScroll: true });
  window.scrollTo(0, 0);
}

function showShell(): void {
  clear(root);
  const nav = new Map<string, HTMLAnchorElement>();
  const link = (key: IconName, label: string): HTMLAnchorElement => {
    const a = h("a", { href: key === "overview" ? "#/" : `#/${key}`, class: "rail__link" }, icon(key), h("span", null, label));
    nav.set(key, a);
    return a;
  };
  const logout = h(
    "button",
    {
      type: "button",
      class: "btn btn--quiet btn--sm rail__logout",
      on: {
        click: async () => {
          try {
            await api("POST", "/logout");
          } catch {
            /* cookie may already be gone */
          }
          stopAll();
          showLogin();
        },
      },
    },
    icon("out"),
    h("span", { class: "rail__logout-t" }, "Sign out"),
  );
  const rail = h(
    "nav",
    { class: "rail", "aria-label": "Admin sections" },
    brand("Control"),
    h("div", { class: "rail__links" }, link("overview", "Overview"), link("rooms", "Rooms"), link("bans", "Bans"), link("history", "History"), link("look", "Look & sound"), link("packs", "Prompt packs"), link("economy", "Economy"), link("server", "Server")),
    h("div", { class: "rail__foot" }, themeSwitch(), logout),
  );
  const main = h("main", { class: "main", id: "main", tabindex: -1 });
  root.appendChild(h("div", { class: "layout" }, h("a", { class: "skip", href: "#main" }, "Skip to content"), rail, main));
  shell = { main, nav };
  syncAvatarStyle();
  render();
}

function stopAll(): void {
  current?.destroy();
  current = null;
  shell = null;
}

function showLogin(message?: string): void {
  clear(root);
  const input = h("input", {
    id: "password", name: "password", type: "password", autocomplete: "current-password", required: true,
    spellcheck: "false", maxlength: 800, "aria-describedby": "login-hint login-msg",
  });
  const user = h("input", { type: "text", name: "username", autocomplete: "username", value: "admin", hidden: true, readonly: true, tabindex: -1 });
  const label = h("label", { for: "password" }, "Admin password");
  const hint = h("small", { class: "field__hint", id: "login-hint" }, "The password chosen during setup, or ADMIN_TOKEN if the panel sets it.");
  const setupNote = h("p", { class: "note", hidden: true });
  const msg = h("p", { class: "login__msg", id: "login-msg", role: "alert" }, message ?? "");
  const submit = h("button", { type: "submit", class: "btn btn--primary btn--block" }, "Sign in");
  const form = h(
    "form",
    { class: "login__form" },
    user,
    h("div", { class: "field" }, label, input, hint),
    setupNote,
    msg,
    submit,
  );
  // Before first-run setup, the one-time setup code is the login: point to /setup.
  void api<SetupStatus>("GET", "/setup/status").then((st) => {
    if (st.configured) return;
    label.textContent = "Setup code";
    hint.textContent = "Find admin-token.txt in the server's data folder (DATA_DIR) and paste the whole line here. You can also find the code in the server log.";
    setupNote.replaceChildren("Choose a real admin password first: ", h("a", { class: "link", href: "/setup" }, "finish setup"), ".");
    setupNote.hidden = false;
  }).catch(() => { /* status is optional here */ });
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const secret = input.value;
    if (!secret.trim()) {
      msg.textContent = "Enter the admin password.";
      input.focus();
      return;
    }
    submit.disabled = true;
    submit.textContent = "Checking…";
    msg.textContent = "";
    try {
      // "token" is accepted for the password, ADMIN_TOKEN and the setup code alike.
      await api("POST", "/login", { token: secret.trim(), password: secret });
      input.value = "";
      showShell();
    } catch (err) {
      if (err instanceof ApiError && (err.status === 401 || err.status === 403)) msg.textContent = "That password wasn't accepted.";
      else if (err instanceof ApiError && err.status === 429) msg.textContent = "Too many attempts. Wait a minute, then try again.";
      else msg.textContent = errorMessage(err);
      input.select();
    } finally {
      submit.disabled = false;
      submit.textContent = "Sign in";
    }
  });
  root.appendChild(
    h("div", { class: "login" },
      h("div", { class: "login__card" },
        brand("Control"),
        h("h1", { class: "login__title" }, "Sign in to run the room"),
        form)),
  );
  input.focus();
}

setUnauthorizedHandler(() => {
  if (!shell) return;
  stopAll();
  showLogin("Your admin session has expired. Sign in again.");
});

window.addEventListener("hashchange", render);

async function boot(): Promise<void> {
  // Housekeeping: an older console kept a "signed in" hint here; /me replaces it.
  try {
    localStorage.removeItem("inkalibi.admin.session");
  } catch {
    /* storage unavailable */
  }
  try {
    // GET /me answers 200 {admin:false} when signed out, so booting never logs a 401.
    const me = await api<{ admin?: boolean }>("GET", "/me");
    if (me?.admin === true) showShell();
    else showLogin();
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) showLogin();
    else {
      showLogin(errorMessage(err));
      if (!(err instanceof ApiError)) toast(errorMessage(err), "error");
    }
  }
}

void boot();
