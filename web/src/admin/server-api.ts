// Types and small shared widgets for first-run setup (/setup) and the Server
// section of the console.

import { h } from "./dom";

export interface SetupStatus {
  configured: boolean;
  byEnv: boolean;
  aiFromEnv: boolean;
  aiModelFromEnv: boolean;
  aiSupported: boolean;
  economy?: boolean;          // the player economy is built in
  discordFromEnv?: boolean;   // DISCORD_CLIENT_ID / DISCORD_CLIENT_SECRET are set
}

export interface AIState {
  available: boolean;
  source: "env" | "file" | "none";
  masked: string;
  model: string;
  modelFromEnv: boolean;
  supported: boolean;
}

export interface ServerInfo {
  configured: boolean;
  byEnv: boolean;
  setupDoneAt: number;
  ai: AIState;
  aiFeatures: AIFeatureSwitches;
}

/** Admin switches for the AI features (all on by default; the AI master switch is on the overview). */
export interface AIFeatureSwitches {
  clues: boolean; scenes: boolean; judge: boolean; recap: boolean; helpers: boolean; translate: boolean;
}

export interface AITestResult { ok: boolean; count: number; error?: string }

export const MIN_PASSWORD = 12;
export const MAX_PASSWORD = 200;
export const DEFAULT_MODEL = "deepseek-chat";

const AI_TEST_MESSAGES: Record<string, string> = {
  no_key: "No API key is set.",
  timeout: "DeepSeek didn't answer within 25 seconds.",
  key_rejected: "DeepSeek rejected the key. Check that it's correct and active.",
  insufficient_balance: "DeepSeek says the account has no balance left.",
  upstream_rate_limited: "DeepSeek is rate limiting this key. Try again later.",
  network: "Couldn't reach DeepSeek from the server.",
  bad_response: "DeepSeek answered, but not with usable prompts. Check the model name.",
};

export function aiTestMessage(r: AITestResult): string {
  if (r.ok) return `Working: DeepSeek returned ${r.count} prompt${r.count === 1 ? "" : "s"}.`;
  const code = r.error ?? "failed";
  if (AI_TEST_MESSAGES[code]) return AI_TEST_MESSAGES[code];
  if (code.startsWith("upstream_")) return `DeepSeek returned an error (HTTP ${code.slice(9)}).`;
  return "The test failed. Check the server logs.";
}

export function aiSourceLabel(a: AIState): string {
  if (a.source === "env") return "Set by environment (DEEPSEEK_API_KEY)";
  if (a.source === "file") return "Saved on the server";
  return "Not set";
}

// ---- password strength (a hint only; the server enforces 12–200 characters) ----

export interface Strength { score: 0 | 1 | 2 | 3 | 4; label: string }

export function passwordStrength(pw: string): Strength {
  const n = [...pw].length;
  if (n === 0) return { score: 0, label: `At least ${MIN_PASSWORD} characters.` };
  if (n < MIN_PASSWORD) return { score: 0, label: `Too short: ${n} of ${MIN_PASSWORD} characters.` };
  if (n > MAX_PASSWORD) return { score: 0, label: `Too long: ${n} of at most ${MAX_PASSWORD} characters.` };
  let s = 1;
  if (n >= 16) s++;
  if (n >= 24) s++;
  const classes = [/[a-z]/, /[A-Z]/, /[0-9]/, /[^A-Za-z0-9]/].filter((r) => r.test(pw)).length;
  if (classes >= 3 || (n >= 16 && /\s/.test(pw))) s++;
  if (/^(.)\1+$/.test(pw) || new Set(pw).size < 5 || /^(?:password|qwerty|letmein|admin)/i.test(pw)) s = 1;
  const score = Math.min(4, s) as Strength["score"];
  const label = ["", "Weak: long enough, but easy to guess.", "Fair: longer or more varied is better.",
    "Good.", "Strong."][score] ?? "";
  return { score, label };
}

/** A strength bar + live text for `input`; returns the element to place under the field. */
export function strengthMeter(input: HTMLInputElement, id: string): HTMLElement {
  const bar = h("span", { class: "pwmeter__bar", "aria-hidden": "true" }, h("span", { class: "pwmeter__fill" }));
  const text = h("small", { class: "field__hint pwmeter__text", id, "aria-live": "polite" });
  const el = h("div", { class: "pwmeter", "data-score": "0" }, bar, text);
  const update = (): void => {
    const s = passwordStrength(input.value);
    el.dataset["score"] = String(s.score);
    text.textContent = s.label;
  };
  input.addEventListener("input", update);
  update();
  return el;
}

/** A "Show"/"Hide" toggle for password inputs (all given inputs switch together). */
export function revealToggle(...inputs: HTMLInputElement[]): HTMLButtonElement {
  const btn = h("button", { type: "button", class: "btn btn--sm btn--ghost", "aria-pressed": "false" }, "Show");
  btn.addEventListener("click", () => {
    const show = btn.getAttribute("aria-pressed") !== "true";
    for (const i of inputs) i.type = show ? "text" : "password";
    btn.setAttribute("aria-pressed", String(show));
    btn.textContent = show ? "Hide" : "Show";
  });
  return btn;
}

/** Marks a field invalid (or valid when msg is empty) and writes msg into its error node. */
export function fieldError(input: HTMLElement, errEl: HTMLElement, msg: string): void {
  errEl.textContent = msg;
  if (msg) input.setAttribute("aria-invalid", "true");
  else input.removeAttribute("aria-invalid");
}
