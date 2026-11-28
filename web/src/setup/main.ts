// First-run setup (/setup).
// Step 1 checks the one-time setup code, step 2 sets the admin password and the
// optional DeepSeek key, then POST /admin/api/setup signs this browser in and we
// continue to /admin. All text goes through text nodes (no innerHTML).

import "../styles/tokens.css";
import "../admin/admin.css";
import "./setup.css";
// Theme: the game's shared preference ("inkalibi.theme"), applied before first paint by /theme.js;
// ui/theme keeps it live when the OS switches while on Auto.
import "../ui/theme";

import { api, ApiError, errorMessage } from "../admin/api";
import { brand as brandMark, clear, h } from "../admin/dom";
import {
  DEFAULT_MODEL, MAX_PASSWORD, MIN_PASSWORD, fieldError, revealToggle, strengthMeter,
  type SetupStatus,
} from "../admin/server-api";

const root = document.getElementById("app") ?? document.body.appendChild(h("div", { id: "app" }));

function brand(): HTMLElement {
  return brandMark("Setup");
}

function card(...children: (Node | null)[]): HTMLElement {
  const c = h("main", { class: "login__card setup__card", id: "main", tabindex: -1 }, brand(), ...children);
  clear(root);
  root.appendChild(h("div", { class: "login" }, c));
  return c;
}

function focusHeading(c: HTMLElement): void {
  const head = c.querySelector<HTMLElement>("h1");
  if (head) {
    head.tabIndex = -1;
    head.focus();
  }
}

function steps(current: 1 | 2): HTMLElement {
  const item = (n: 1 | 2, label: string): HTMLElement =>
    h("li", { class: "setup__step", "aria-current": n === current ? "step" : false, "data-done": n < current ? "true" : false },
      h("span", { class: "setup__num", "aria-hidden": "true" }, String(n)), label);
  return h("ol", { class: "setup__steps", "aria-label": `Step ${current} of 2` }, item(1, "Setup code"), item(2, "Admin account"));
}

// ---- states ----

function showLoading(): void {
  card(h("p", { class: "muted", role: "status" }, "Checking the server…"));
}

function showError(message: string): void {
  const retry = h("button", { type: "button", class: "btn btn--primary" }, "Try again");
  retry.addEventListener("click", () => void boot());
  const c = card(h("h1", { class: "login__title" }, "Can't reach the server"), h("p", { class: "login__msg", role: "alert" }, message), retry);
  focusHeading(c);
}

function showConfigured(st: SetupStatus): void {
  const body = st.byEnv
    ? "This server is configured by environment: the ADMIN_TOKEN variable is the admin password. Change it in the hosting panel."
    : "The admin password is already set. Sign in to the admin console to manage the server.";
  const c = card(
    h("h1", { class: "login__title" }, "Already set up"),
    h("p", { class: "setup__lead" }, body),
    st.byEnv ? h("p", { class: "tag tag--accent setup__badge" }, "Configured by environment") : null,
    h("a", { class: "btn btn--primary btn--block", href: "/admin" }, "Open the admin console"),
  );
  focusHeading(c);
}

// ---- step 1: setup code ----

function showCode(st: SetupStatus, message = "", prefill = ""): void {
  const input = h("input", {
    id: "code", name: "code", type: "password", autocomplete: "off", spellcheck: "false", required: true,
    autocapitalize: "off", "aria-describedby": "code-help code-err", maxlength: 256,
  });
  input.value = prefill;
  const err = h("p", { class: "login__msg", id: "code-err", role: "alert" });
  const submit = h("button", { type: "submit", class: "btn btn--primary btn--block" }, "Continue");
  const mono = (text: string): HTMLElement => h("span", { class: "mono" }, text);
  const help = h("div", { class: "setup__help", id: "code-help" },
    h("p", null, "Find ", h("strong", null, "admin-token.txt"), " in the server's data folder ", mono("DATA_DIR"),
      " and paste the whole line here. You can also find the code in the server log."),
    h("details", { class: "setup__where" },
      h("summary", null, "Where is that?"),
      h("ul", { class: "setup__list" },
        h("li", null, h("strong", null, "Docker / Docker Compose: "), mono("/data/admin-token.txt"),
          " inside the container, or your mounted data volume on the host."),
        h("li", null, h("strong", null, "RivetPanel: "), "your app → ", h("strong", null, "Files"), " → ",
          mono("volumes/data/admin-token.txt"), ". The volume exists once the app is created with a volume named ",
          mono("data"), " mounted at ", mono("/data"), "."),
        h("li", null, h("strong", null, "Running locally: "), mono("server/data/admin-token.txt"), "."))),
    h("p", { class: "muted small" }, "The code stops working once setup is finished, and the file is deleted."));
  const form = h("form", { class: "login__form", novalidate: true },
    h("div", { class: "field" },
      h("div", { class: "setup__labelrow" }, h("label", { for: "code" }, "Setup code"), revealToggle(input)),
      input),
    err, submit);

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const code = input.value.trim();
    if (!code) {
      fieldError(input, err, "Paste the setup code from admin-token.txt.");
      input.focus();
      return;
    }
    submit.disabled = true;
    submit.textContent = "Checking…";
    fieldError(input, err, "");
    try {
      // While the server is unconfigured, the setup code is also the admin login:
      // this checks the code early (rate limited) without changing anything.
      await api("POST", "/login", { token: code });
      showAccount(st, code);
    } catch (ex) {
      if (ex instanceof ApiError && ex.status === 401) fieldError(input, err, errorMessage(new ApiError(401, "bad_code")));
      else fieldError(input, err, errorMessage(ex));
      input.select();
      submit.disabled = false;
      submit.textContent = "Continue";
    }
  });

  const c = card(steps(1), h("h1", { class: "login__title" }, "Set up this server"), help, form);
  if (message) fieldError(input, err, message);
  focusHeading(c);
  input.focus();
}

// ---- step 2: admin account, AI, rooms ----

function showAccount(st: SetupStatus, code: string): void {
  // password
  const pw = h("input", {
    id: "pw", name: "new-password", type: "password", autocomplete: "new-password", required: true,
    minlength: MIN_PASSWORD, maxlength: MAX_PASSWORD, "aria-describedby": "pw-strength pw-err",
  });
  const pw2 = h("input", {
    id: "pw2", name: "confirm-password", type: "password", autocomplete: "new-password", required: true,
    maxlength: MAX_PASSWORD, "aria-describedby": "pw2-err",
  });
  const pwErr = h("p", { class: "field__error", id: "pw-err" });
  const pw2Err = h("p", { class: "field__error", id: "pw2-err" });
  // hidden username so password managers file the new password under a stable name
  const user = h("input", { type: "text", name: "username", autocomplete: "username", value: "admin", hidden: true, readonly: true, tabindex: -1, "aria-hidden": "true" });

  // AI
  const key = h("input", {
    id: "ds-key", name: "deepseek-key", type: "password", autocomplete: "off", spellcheck: "false",
    maxlength: 256, placeholder: "sk-…", "aria-describedby": "ds-key-hint ds-key-err",
  });
  const keyErr = h("p", { class: "field__error", id: "ds-key-err" });
  const model = h("input", {
    id: "ds-model", name: "deepseek-model", type: "text", autocomplete: "off", spellcheck: "false",
    maxlength: 64, placeholder: DEFAULT_MODEL, "aria-describedby": "ds-model-hint ds-model-err",
  });
  const modelErr = h("p", { class: "field__error", id: "ds-model-err" });

  let aiBlock: HTMLElement;
  if (!st.aiSupported) {
    aiBlock = h("p", { class: "note" }, "This server build has no AI prompt generator.");
  } else {
    aiBlock = h("div", { class: "setup__group" },
      st.aiFromEnv
        ? h("div", { class: "field" }, h("span", { class: "field__label" }, "DeepSeek API key"),
          h("p", { class: "setup__ro" }, "Set by environment (DEEPSEEK_API_KEY)"))
        : h("div", { class: "field" },
          h("div", { class: "setup__labelrow" }, h("label", { for: "ds-key" }, "DeepSeek API key (optional)"), revealToggle(key)),
          key,
          h("small", { class: "field__hint", id: "ds-key-hint" },
            "Lets hosts generate themed prompts. You can add or change it later in the console under Server."),
          keyErr),
      st.aiModelFromEnv
        ? h("div", { class: "field" }, h("span", { class: "field__label" }, "Model"),
          h("p", { class: "setup__ro" }, "Set by environment (DEEPSEEK_MODEL)"))
        : h("div", { class: "field" }, h("label", { for: "ds-model" }, "Model (optional)"), model,
          h("small", { class: "field__hint", id: "ds-model-hint" }, `Leave empty for ${DEFAULT_MODEL}.`), modelErr));
  }

  // room creation
  const creation = h("input", { id: "creation", type: "checkbox", role: "switch", class: "switch__input", checked: true, "aria-describedby": "creation-hint" });
  const creationState = h("span", { class: "switch__state" }, "On");
  creation.addEventListener("change", () => { creationState.textContent = creation.checked ? "On" : "Off"; });
  const creationBlock = h("div", { class: "switch" },
    h("label", { for: "creation", class: "switch__label" }, "Players can create rooms"), creation, creationState,
    h("small", { class: "field__hint", id: "creation-hint" }, "Turn off to allow only rooms you create from the console. Changeable any time."));

  // player economy + Discord sign-in
  const econ = h("input", { id: "econ", type: "checkbox", role: "switch", class: "switch__input", checked: true, "aria-describedby": "econ-hint" });
  const econState = h("span", { class: "switch__state" }, "On");
  econ.addEventListener("change", () => { econState.textContent = econ.checked ? "On" : "Off"; });
  const dId = h("input", {
    id: "dc-id", name: "discord-client-id", type: "text", inputmode: "numeric", autocomplete: "off", spellcheck: "false",
    maxlength: 32, placeholder: "123456789012345678", "aria-describedby": "dc-hint dc-id-err",
  });
  const dIdErr = h("p", { class: "field__error", id: "dc-id-err" });
  const dSecret = h("input", {
    id: "dc-secret", name: "discord-client-secret", type: "password", autocomplete: "off", spellcheck: "false",
    maxlength: 128, "aria-describedby": "dc-secret-err",
  });
  const dSecretErr = h("p", { class: "field__error", id: "dc-secret-err" });
  const callback = `${location.origin}/api/auth/discord/callback`;
  const mono = (text: string): HTMLElement => h("span", { class: "mono" }, text);
  let econBlock: HTMLElement | null = null;
  if (st.economy !== false) {
    econBlock = h("div", { class: "setup__group" },
      h("div", { class: "switch" },
        h("label", { for: "econ", class: "switch__label" }, "Rewards and shop"), econ, econState,
        h("small", { class: "field__hint", id: "econ-hint" },
          "Ink Drops, levels, daily bounties and a cosmetics shop. Players earn by playing; nothing is for sale for money. Changeable any time under Economy.")),
      st.discordFromEnv
        ? h("div", { class: "field" }, h("span", { class: "field__label" }, "Discord sign-in"),
          h("p", { class: "setup__ro" }, "Set by environment (DISCORD_CLIENT_ID / DISCORD_CLIENT_SECRET)"))
        : h("div", { class: "setup__group" },
          h("div", { class: "setup__help", id: "dc-hint" },
            h("p", null, "Optional. Lets players link Discord so their inventory follows them to other devices (otherwise they use a recovery code). Only the Discord user id is stored."),
            h("details", { class: "setup__where" },
              h("summary", null, "How do I get these?"),
              h("ol", { class: "setup__list" },
                h("li", null, "Open ", h("strong", null, "discord.com/developers/applications"), " and create an application."),
                h("li", null, "Under ", h("strong", null, "OAuth2"), ", copy the ", h("strong", null, "Client ID"), " and reset/copy the ", h("strong", null, "Client Secret"), "."),
                h("li", null, "Under ", h("strong", null, "OAuth2 → Redirects"), ", add exactly ", mono(callback), "."),
                h("li", null, "Behind a proxy with a different public address, set ", mono("PUBLIC_URL"), " so the redirect matches.")))),
          h("div", { class: "field" }, h("label", { for: "dc-id" }, "Discord client ID (optional)"), dId, dIdErr),
          h("div", { class: "field" },
            h("div", { class: "setup__labelrow" }, h("label", { for: "dc-secret" }, "Discord client secret"), revealToggle(dSecret)),
            dSecret, dSecretErr)));
  }

  const err = h("p", { class: "login__msg", role: "alert" });
  const back = h("button", { type: "button", class: "btn btn--ghost" }, "Back");
  const submit = h("button", { type: "submit", class: "btn btn--primary" }, "Finish setup");
  back.addEventListener("click", () => showCode(st, "", code));

  const form = h("form", { class: "login__form", novalidate: true },
    user,
    h("fieldset", { class: "setup__fs" }, h("legend", null, "Admin password"),
      h("div", { class: "field" },
        h("div", { class: "setup__labelrow" }, h("label", { for: "pw" }, "New password"), revealToggle(pw, pw2)),
        pw, strengthMeter(pw, "pw-strength"), pwErr),
      h("div", { class: "field" }, h("label", { for: "pw2" }, "Repeat password"), pw2, pw2Err)),
    h("fieldset", { class: "setup__fs" }, h("legend", null, "AI prompts"), aiBlock),
    h("fieldset", { class: "setup__fs" }, h("legend", null, "Rooms"), creationBlock),
    econBlock ? h("fieldset", { class: "setup__fs" }, h("legend", null, "Player economy"), econBlock) : null,
    err,
    h("div", { class: "setup__actions" }, back, submit));

  const validate = (): boolean => {
    let ok = true;
    let first: HTMLElement | null = null;
    const n = [...pw.value].length;
    if (n < MIN_PASSWORD) {
      fieldError(pw, pwErr, `Use at least ${MIN_PASSWORD} characters.`);
      ok = false;
      first ??= pw;
    } else if (n > MAX_PASSWORD) {
      fieldError(pw, pwErr, `Use at most ${MAX_PASSWORD} characters.`);
      ok = false;
      first ??= pw;
    } else fieldError(pw, pwErr, "");
    if (pw2.value !== pw.value) {
      fieldError(pw2, pw2Err, "The passwords don't match.");
      ok = false;
      first ??= pw2;
    } else fieldError(pw2, pw2Err, "");
    if (st.aiSupported && !st.aiFromEnv) {
      const k = key.value.trim();
      if (k && (/\s/.test(k) || k.length > 256)) {
        fieldError(key, keyErr, "API keys have no spaces and at most 256 characters.");
        ok = false;
        first ??= key;
      } else fieldError(key, keyErr, "");
    }
    if (st.aiSupported && !st.aiModelFromEnv) {
      const m = model.value.trim();
      if (m && !/^[A-Za-z0-9][A-Za-z0-9._:/-]{0,63}$/.test(m)) {
        fieldError(model, modelErr, "Use letters, digits and . _ : / - only.");
        ok = false;
        first ??= model;
      } else fieldError(model, modelErr, "");
    }
    if (econBlock && !st.discordFromEnv) {
      const id = dId.value.trim();
      const sec = dSecret.value.trim();
      if (id && !/^\d{1,32}$/.test(id)) {
        fieldError(dId, dIdErr, "The client ID is a number.");
        ok = false;
        first ??= dId;
      } else if (!id && sec) {
        fieldError(dId, dIdErr, "Add the client ID too, or clear the secret.");
        ok = false;
        first ??= dId;
      } else fieldError(dId, dIdErr, "");
      if (id && (!sec || /\s/.test(sec))) {
        fieldError(dSecret, dSecretErr, "Paste the client secret too (no spaces).");
        ok = false;
        first ??= dSecret;
      } else fieldError(dSecret, dSecretErr, "");
    }
    first?.focus();
    return ok;
  };
  pw2.addEventListener("blur", () => {
    if (pw2.value && pw2.value !== pw.value) fieldError(pw2, pw2Err, "The passwords don't match.");
    else fieldError(pw2, pw2Err, "");
  });

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    err.textContent = "";
    if (!validate()) return;
    const body: Record<string, unknown> = { code, password: pw.value, creationOpen: creation.checked };
    if (st.aiSupported && !st.aiFromEnv && key.value.trim()) body["deepseekKey"] = key.value.trim();
    if (st.aiSupported && !st.aiModelFromEnv && model.value.trim()) body["deepseekModel"] = model.value.trim();
    if (econBlock) {
      body["economyEnabled"] = econ.checked;
      if (!st.discordFromEnv && dId.value.trim()) {
        body["discordClientId"] = dId.value.trim();
        body["discordClientSecret"] = dSecret.value.trim();
      }
    }
    submit.disabled = back.disabled = true;
    submit.textContent = "Saving…";
    try {
      await api("POST", "/setup", body);
      pw.value = pw2.value = key.value = dSecret.value = "";
      showDone();
    } catch (ex) {
      submit.disabled = back.disabled = false;
      submit.textContent = "Finish setup";
      if (ex instanceof ApiError) {
        switch (ex.code) {
          case "bad_code": showCode(st, errorMessage(ex)); return;
          case "already_configured": void boot(); return;
          case "weak_password": case "password_too_long": fieldError(pw, pwErr, errorMessage(ex)); pw.focus(); return;
          case "bad_key": case "ai_from_env": fieldError(key, keyErr, errorMessage(ex)); key.focus(); return;
          case "bad_model": case "model_from_env": fieldError(model, modelErr, errorMessage(ex)); model.focus(); return;
          case "bad_client_id": case "discord_from_env": fieldError(dId, dIdErr, errorMessage(ex)); dId.focus(); return;
          case "bad_client_secret": fieldError(dSecret, dSecretErr, errorMessage(ex)); dSecret.focus(); return;
        }
      }
      err.textContent = errorMessage(ex);
    }
  });

  const c = card(steps(2), h("h1", { class: "login__title" }, "Create the admin account"),
    h("p", { class: "setup__lead" }, "You'll sign in to the admin console with this password. Store it in a password manager."),
    form);
  focusHeading(c);
  pw.focus();
}

function showDone(): void {
  const go = h("a", { class: "btn btn--primary btn--block", href: "/admin" }, "Open the admin console");
  const c = card(h("h1", { class: "login__title" }, "Setup complete"),
    h("p", { class: "setup__lead", role: "status" }, "Your admin password is saved and this browser is signed in. Taking you to the console…"),
    go);
  focusHeading(c);
  setTimeout(() => location.assign("/admin"), 1200);
}

async function boot(): Promise<void> {
  showLoading();
  try {
    const st = await api<SetupStatus>("GET", "/setup/status");
    if (st.configured) showConfigured(st);
    else showCode(st);
  } catch (err) {
    showError(errorMessage(err));
  }
}

void boot();
