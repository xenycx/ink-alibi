import { api, ApiError, errorMessage } from "../api";
import { discordPanel } from "./discordpanel";
import type { AdminStats } from "../../net/types";
import { confirmDialog, fmtDateTime, fmtDuration, h, icon, poll, setText, toast, type View } from "../dom";
import {
  DEFAULT_MODEL, MAX_PASSWORD, MIN_PASSWORD, aiSourceLabel, aiTestMessage, fieldError, revealToggle, strengthMeter,
  type AIFeatureSwitches, type AIState, type AITestResult, type ServerInfo,
} from "../server-api";

/** The AI feature switches: label and what turning one off does. */
const FEATURES: { key: keyof AIFeatureSwitches; label: string; hint: string }[] = [
  { key: "clues", label: "Clue hints", hint: "The \u201cAI clue\u201d hint level. Off: impostors get the first-letters hint." },
  { key: "scenes", label: "Scene prompts", hint: "Short scenes like \u201ccat wearing a crown\u201d. Off: AI makes single words." },
  { key: "judge", label: "Guess judge", hint: "Accepts a last guess with another form or a synonym of the word. Off: exact match only." },
  { key: "recap", label: "Match recap", hint: "A few sentences at game over, if the host turns it on. Sends player names to DeepSeek." },
  { key: "helpers", label: "Word helpers", hint: "Lets hosts ask for more words like their own and translate their word list. Uses at most a quarter of the hourly AI budget." },
  { key: "translate", label: "Chat translation", hint: "A \u201cTranslate\u201d link on chat messages (English \u2194 Georgian). Sends the message text to DeepSeek. Uses at most a quarter of the hourly AI budget." },
];

/** Server section: admin password and the DeepSeek key. */
export function serverView(): View {
  const status = h("span", { class: "muted small" }, "Loading…");
  const pwPanel = h("section", { class: "panel", "aria-labelledby": "srv-pw" });
  const aiPanel = h("section", { class: "panel", "aria-labelledby": "srv-ai" });
  const featPanel = h("section", { class: "panel", "aria-labelledby": "srv-feat" });
  let alive = true;

  // ---- server health (process numbers; the overview keeps the game numbers) ----
  const healthDefs: { key: string; label: string; get: (s: AdminStats) => string }[] = [
    { key: "heap", label: "Heap, MiB", get: (s) => s.heapMiB.toFixed(0) },
    { key: "rss", label: "RSS, MiB", get: (s) => s.rssMiB.toFixed(0) },
    { key: "gor", label: "Goroutines", get: (s) => String(s.goroutines) },
    { key: "conn", label: "Connections", get: (s) => String(s.connections) },
    { key: "ai", label: "AI calls / hour", get: (s) => String(s.aiCallsHour) },
    { key: "up", label: "Uptime", get: (s) => fmtDuration(s.uptimeSec) },
  ];
  const healthEls = new Map<string, HTMLElement>();
  const healthNote = h("span", { class: "muted small" }, "Loading…");
  const healthPanel = h("section", { class: "panel", "aria-labelledby": "srv-health" },
    h("div", { class: "panel__head" }, h("h2", { id: "srv-health" }, "Server health"), healthNote),
    h("dl", { class: "stats stats--compact" },
      healthDefs.map((d) => {
        const v = h("dd", { class: "stats__v" }, "–");
        healthEls.set(d.key, v);
        return h("div", { class: "stats__item" }, h("dt", { class: "stats__k" }, d.label), v);
      })));
  let healthOk = false;
  async function loadHealth(): Promise<void> {
    try {
      const s = await api<AdminStats>("GET", "/stats");
      for (const d of healthDefs) {
        const el = healthEls.get(d.key);
        if (el) setText(el, d.get(s));
      }
      healthOk = true;
      setText(healthNote, `Updated ${new Date().toLocaleTimeString()}`);
      healthNote.classList.remove("is-error");
    } catch (err) {
      setText(healthNote, healthOk ? `Stale — ${errorMessage(err)}` : errorMessage(err));
      healthNote.classList.add("is-error");
    }
  }

  async function load(): Promise<void> {
    try {
      const info = await api<ServerInfo>("GET", "/server");
      if (!alive) return;
      renderPassword(info);
      renderAI(info.ai);
      renderFeatures(info.aiFeatures);
      setText(status, info.setupDoneAt > 0 ? `Set up ${fmtDateTime(info.setupDoneAt)}` : info.byEnv ? "Configured by environment" : "");
    } catch (err) {
      setText(status, errorMessage(err));
    }
  }

  // ---- password ----
  function renderPassword(info: ServerInfo): void {
    const head = h("div", { class: "panel__head" }, h("h2", { id: "srv-pw" }, "Admin password"));
    // nothing to edit here: a one-line strip across the page instead of a half-empty card
    pwPanel.classList.toggle("panel--strip", info.byEnv || !info.configured);
    if (info.byEnv) {
      pwPanel.replaceChildren(head,
        h("p", { class: "note" }, "Set by the ADMIN_TOKEN environment variable, so it can't be changed here. Change the variable in the hosting panel and restart the app."),
        h("span", { class: "tag tag--accent" }, "Set by environment"));
      return;
    }
    if (!info.configured) {
      pwPanel.replaceChildren(head,
        h("p", { class: "note" }, "You're signed in with the one-time setup code. Finish first-run setup to choose a password."),
        h("a", { class: "btn btn--primary", href: "/setup" }, "Open setup"));
      return;
    }
    const cur = h("input", { id: "pw-cur", type: "password", autocomplete: "current-password", required: true, maxlength: MAX_PASSWORD, "aria-describedby": "pw-cur-err" });
    const next = h("input", { id: "pw-new", type: "password", autocomplete: "new-password", required: true, minlength: MIN_PASSWORD, maxlength: MAX_PASSWORD, "aria-describedby": "pw-new-strength pw-new-err" });
    const next2 = h("input", { id: "pw-new2", type: "password", autocomplete: "new-password", required: true, maxlength: MAX_PASSWORD, "aria-describedby": "pw-new2-err" });
    const curErr = h("p", { class: "field__error", id: "pw-cur-err" });
    const nextErr = h("p", { class: "field__error", id: "pw-new-err" });
    const next2Err = h("p", { class: "field__error", id: "pw-new2-err" });
    const user = h("input", { type: "text", name: "username", autocomplete: "username", value: "admin", hidden: true, readonly: true, tabindex: -1 });
    const save = h("button", { type: "submit", class: "btn btn--primary" }, "Change password");
    const form = h("form", { class: "form-stack", novalidate: true },
      user,
      h("div", { class: "field" }, h("label", { for: "pw-cur" }, "Current password"), cur, curErr),
      h("div", { class: "field" },
        h("div", { class: "labelrow" }, h("label", { for: "pw-new" }, "New password"), revealToggle(cur, next, next2)),
        next, strengthMeter(next, "pw-new-strength"), nextErr),
      h("div", { class: "field" }, h("label", { for: "pw-new2" }, "Repeat new password"), next2, next2Err),
      h("p", { class: "note" }, "Changing the password signs out every other admin session. This browser stays signed in."),
      h("div", { class: "form-actions" }, save));
    form.addEventListener("submit", async (e) => {
      e.preventDefault();
      let ok = true;
      fieldError(cur, curErr, cur.value ? "" : "Enter your current password.");
      if (!cur.value) ok = false;
      const n = [...next.value].length;
      const nMsg = n < MIN_PASSWORD ? `Use at least ${MIN_PASSWORD} characters.` : n > MAX_PASSWORD ? `Use at most ${MAX_PASSWORD} characters.` : "";
      fieldError(next, nextErr, nMsg);
      if (nMsg) ok = false;
      const mMsg = next2.value !== next.value ? "The passwords don't match." : "";
      fieldError(next2, next2Err, mMsg);
      if (mMsg) ok = false;
      if (!ok) {
        form.querySelector<HTMLElement>("[aria-invalid=true]")?.focus();
        return;
      }
      save.disabled = true;
      try {
        await api("POST", "/server/password", { current: cur.value, next: next.value });
        cur.value = next.value = next2.value = "";
        next.dispatchEvent(new Event("input"));
        toast("Password changed. Every other admin session was signed out.", "ok");
      } catch (err) {
        if (err instanceof ApiError && err.code === "bad_password") {
          fieldError(cur, curErr, errorMessage(err));
          cur.select();
        } else if (err instanceof ApiError && (err.code === "weak_password" || err.code === "password_too_long")) {
          fieldError(next, nextErr, errorMessage(err));
          next.focus();
        } else toast(errorMessage(err), "error");
      } finally {
        save.disabled = false;
      }
    });
    pwPanel.replaceChildren(head, form);
  }

  // ---- AI key ----
  function renderAI(a: AIState): void {
    const head = h("div", { class: "panel__head" }, h("h2", { id: "srv-ai" }, "AI prompts (DeepSeek)"));
    if (!a.supported) {
      aiPanel.replaceChildren(head, h("p", { class: "note" }, "This server build has no AI prompt generator."));
      return;
    }
    const summary = h("div", { class: "secret" },
      h("div", { class: "secret__meta" },
        h("span", { class: "field__label" }, "API key"),
        a.masked ? h("span", { class: "secret__value", "aria-label": "Key, masked" }, a.masked) : h("span", { class: "muted" }, "No key"),
        h("small", { class: "field__hint" }, `${aiSourceLabel(a)} · Model ${a.model || DEFAULT_MODEL}${a.modelFromEnv ? " (set by environment)" : ""}`)),
      h("span", { class: a.available ? "tag tag--ok" : "tag tag--muted" }, a.available ? "Available" : "Off"));

    // test
    const result = h("p", { class: "result", role: "status", "aria-live": "polite" });
    const testBtn = h("button", { type: "button", class: "btn", disabled: !a.available }, "Test the key");
    testBtn.addEventListener("click", async () => {
      testBtn.disabled = true;
      result.dataset["kind"] = "";
      setText(result, "Asking DeepSeek for 5 test prompts…");
      try {
        const r = await api<AITestResult>("POST", "/server/ai/test");
        result.dataset["kind"] = r.ok ? "ok" : "error";
        setText(result, aiTestMessage(r));
      } catch (err) {
        result.dataset["kind"] = "error";
        setText(result, err instanceof ApiError && err.status === 429 ? "Up to 3 tests a minute. Wait a moment, then try again." : errorMessage(err));
      } finally {
        testBtn.disabled = !a.available;
      }
    });

    const parts: Node[] = [head, summary];
    const forms: Node[] = [];
    if (a.source === "env") {
      parts.push(h("p", { class: "note" }, "The key is set by the DEEPSEEK_API_KEY environment variable, so it can't be changed here. Change it in the hosting panel and restart the app."));
    } else {
      // replace / clear
      const key = h("input", { id: "ai-key", type: "password", autocomplete: "off", spellcheck: "false", maxlength: 256, placeholder: "sk-…", "aria-describedby": "ai-key-hint ai-key-err" });
      const keyErr = h("p", { class: "field__error", id: "ai-key-err" });
      const saveKey = h("button", { type: "submit", class: "btn btn--primary" }, a.masked ? "Replace key" : "Save key");
      const clearKey = h("button", { type: "button", class: "btn btn--danger-ghost", hidden: !a.masked }, "Remove key");
      const keyForm = h("form", { class: "form-stack", novalidate: true },
        h("div", { class: "field" },
          h("div", { class: "labelrow" }, h("label", { for: "ai-key" }, a.masked ? "New API key" : "API key"), revealToggle(key)),
          key,
          h("small", { class: "field__hint", id: "ai-key-hint" }, "Stored only on the server (secrets.json). It's never shown again, only its last 4 characters."),
          keyErr),
        h("div", { class: "form-actions" }, saveKey, clearKey));
      keyForm.addEventListener("submit", async (e) => {
        e.preventDefault();
        const k = key.value.trim();
        if (!k || /\s/.test(k)) {
          fieldError(key, keyErr, k ? "API keys have no spaces." : "Paste the new key first.");
          key.focus();
          return;
        }
        fieldError(key, keyErr, "");
        saveKey.disabled = true;
        try {
          const r = await api<{ ok: boolean; ai: AIState }>("POST", "/server/ai", { deepseekKey: k });
          key.value = "";
          toast("API key saved. AI prompts use it right away.", "ok");
          renderAI(r.ai);
        } catch (err) {
          if (err instanceof ApiError && err.code === "bad_key") fieldError(key, keyErr, errorMessage(err));
          else toast(errorMessage(err), "error");
          saveKey.disabled = false;
        }
      });
      clearKey.addEventListener("click", async () => {
        if (!(await confirmDialog({ title: "Remove the DeepSeek key?", body: "AI prompts stop working until you add a key again. Rooms fall back to the prompt packs.", confirm: "Remove key", danger: true }))) return;
        clearKey.disabled = true;
        try {
          const r = await api<{ ok: boolean; ai: AIState }>("POST", "/server/ai", { deepseekKey: "" });
          toast("API key removed.", "ok");
          renderAI(r.ai);
        } catch (err) {
          toast(errorMessage(err), "error");
          clearKey.disabled = false;
        }
      });
      forms.push(keyForm);
    }

    if (!a.modelFromEnv) {
      const model = h("input", { id: "ai-model", type: "text", autocomplete: "off", spellcheck: "false", maxlength: 64, placeholder: DEFAULT_MODEL, "aria-describedby": "ai-model-err" });
      model.value = a.model && a.model !== DEFAULT_MODEL ? a.model : "";
      const modelErr = h("p", { class: "field__error", id: "ai-model-err" });
      const saveModel = h("button", { type: "submit", class: "btn" }, "Save model");
      const modelForm = h("form", { class: "form-stack", novalidate: true },
        h("div", { class: "field" }, h("label", { for: "ai-model" }, "Model"), model,
          h("small", { class: "field__hint" }, `Leave empty for ${DEFAULT_MODEL}.`), modelErr),
        h("div", { class: "form-actions" }, saveModel));
      modelForm.addEventListener("submit", async (e) => {
        e.preventDefault();
        const m = model.value.trim();
        if (m && !/^[A-Za-z0-9][A-Za-z0-9._:/-]{0,63}$/.test(m)) {
          fieldError(model, modelErr, errorMessage(new ApiError(400, "bad_model")));
          model.focus();
          return;
        }
        fieldError(model, modelErr, "");
        saveModel.disabled = true;
        try {
          const r = await api<{ ok: boolean; ai: AIState }>("POST", "/server/ai", { deepseekModel: m });
          toast(`Model set to ${r.ai.model}.`, "ok");
          renderAI(r.ai);
        } catch (err) {
          if (err instanceof ApiError && (err.code === "bad_model" || err.code === "model_from_env" || err.code === "ai_from_env")) fieldError(model, modelErr, errorMessage(err));
          else toast(errorMessage(err), "error");
          saveModel.disabled = false;
        }
      });
      forms.push(modelForm);
    }
    if (forms.length) parts.push(h("div", { class: "ai-forms" }, forms));
    parts.push(h("div", { class: "form-actions" }, testBtn), result);
    aiPanel.replaceChildren(...parts);
  }

  // ---- AI feature switches ----
  function renderFeatures(f: AIFeatureSwitches | undefined): void {
    if (!f) {
      featPanel.hidden = true;
      return;
    }
    const rows = FEATURES.map((d) => {
      const id = `feat-${d.key}`;
      const input = h("input", { id, type: "checkbox", role: "switch", class: "tgl switch__input", "aria-describedby": `${id}-hint` });
      input.checked = f[d.key];
      const state = h("span", { class: "switch__state" }, input.checked ? "On" : "Off");
      input.addEventListener("change", async () => {
        const want = input.checked;
        input.disabled = true;
        try {
          const r = await api<{ ok: boolean; aiFeatures: AIFeatureSwitches }>("POST", "/server/ai/features", { [d.key]: want });
          input.checked = r.aiFeatures[d.key];
          toast(`${d.label} ${input.checked ? "on" : "off"}.`, "ok");
        } catch (err) {
          input.checked = !want;
          toast(errorMessage(err), "error");
        } finally {
          input.disabled = false;
          setText(state, input.checked ? "On" : "Off");
        }
      });
      return h("div", { class: "switch" },
        h("label", { for: id, class: "switch__label" }, d.label), input, state,
        h("small", { class: "field__hint", id: `${id}-hint` }, d.hint));
    });
    featPanel.replaceChildren(
      h("div", { class: "panel__head" }, h("h2", { id: "srv-feat" }, "AI features")),
      h("p", { class: "note" }, "Each works only with an API key and AI prompts switched on. When one is off or DeepSeek fails, the game quietly uses the plain rule."),
      ...rows);
  }

  const discord = discordPanel();
  const el = h("div", { class: "page" },
    h("header", { class: "page__head" }, h("h1", null, "Server"),
      h("div", { class: "row" }, status,
        h("button", { type: "button", class: "btn btn--ghost", on: { click: () => { void load(); void discord.load(); } } }, icon("refresh"), "Refresh"))),
    healthPanel,
    h("div", { class: "server-cols server-cols--split" }, pwPanel, aiPanel),
    featPanel,
    discord.el);
  void load();
  void discord.load();
  const stopHealth = poll(loadHealth, 5000);
  return { el, destroy() { alive = false; stopHealth(); } };
}
