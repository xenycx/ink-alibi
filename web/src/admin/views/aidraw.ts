// "Draw with AI" (room page tab): a Cloudflare Workers AI model sketches a subject on the
// admin's own board. The admin plays in the room from another tab of this browser (the admin
// cookie marks that socket); the server paces the strokes like a person drawing and sends them
// as that player, so everyone else sees ordinary live drawing.
import { api, ApiError, errorMessage } from "../api";
import { h, icon, setText, toast } from "../dom";

interface AIModel { id: string; name: string; note: string }
interface AIDrawInfo {
  model: string; systemPrompt: string; defaultModel: string; defaultPrompt: string;
  models: AIModel[]; ready: boolean; stub: boolean;
}
interface Candidate { id: string; name: string; slot: number; prompt: string; impostor: boolean; canDraw: boolean }
interface AIDrawView {
  status: "idle" | "thinking" | "drawing" | "done" | "stopped" | "error";
  player?: string; subject?: string; model?: string; error?: string; progress: number;
  phase: string; candidates: Candidate[];
}

const ERRORS: Record<string, string> = {
  aidraw_unavailable: "Add a Cloudflare account id and Workers AI token first (Economy → Custom items → Cloudflare).",
  not_admin: "Join this room as a player from this browser (signed in to the console) to draw with AI.",
  bad_phase: "Only during the drawing phase, while it's your turn to draw.",
  bad_target: "That player isn't in the current game.",
  too_late: "Not enough time left in this turn.",
  bad_model: "Model ids look like @cf/vendor/model-name.",
};
const msg = (err: unknown): string => (err instanceof ApiError && ERRORS[err.code]) || errorMessage(err);

const STATUS: Record<AIDrawView["status"], [string, string]> = {
  idle: ["Idle", "tag--muted"],
  thinking: ["Thinking…", "tag--accent"],
  drawing: ["Drawing", "tag--online"],
  done: ["Done", "tag--ok"],
  stopped: ["Stopped", "tag--muted"],
  error: ["Failed", "tag--warn"],
};

export function aiDrawPanel(code: string): { el: HTMLElement; refresh(): Promise<void> } {
  const base = `/rooms/${encodeURIComponent(code)}/aidraw`;
  let info: AIDrawInfo | null = null;
  let view: AIDrawView | null = null;
  let busy = false;

  // ---------- draw ----------
  const statusTag = h("span", { class: "tag tag--muted" }, "Idle");
  const statusText = h("span", { class: "field__hint", role: "status" });
  const bar = h("progress", { max: 1, value: 0, class: "aid-progress", "aria-label": "Drawing progress" });
  const player = h("select", { id: "aid-player" });
  const playerHint = h("p", { class: "field__hint" });
  const subject = h("input", { id: "aid-subject", type: "text", maxlength: 80, autocomplete: "off" });
  const subjectHint = h("p", { class: "field__hint" }, "Leave empty to draw your own word. Never written as text.");
  const model = h("select", { id: "aid-model" });
  const start = h("button", { type: "submit", class: "btn btn--primary" }, icon("play"), "Draw with AI");
  const stop = h("button", { type: "button", class: "btn", on: { click: () => void doStop() } }, icon("pause"), "Stop");
  const form = h("form", { class: "pane" },
    h("div", { class: "row row--wrap" }, statusTag, statusText, bar),
    h("div", { class: "grid-fields" },
      h("div", { class: "field" }, h("label", { for: player.id }, "Draw as"), player, playerHint),
      h("div", { class: "field" }, h("label", { for: subject.id }, "Subject"), subject, subjectHint),
      h("div", { class: "field" }, h("label", { for: model.id }, "Model"), model)),
    h("div", { class: "row row--wrap" }, start, stop));
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    void doStart();
  });
  player.addEventListener("change", () => paintPlayerHint());

  // ---------- prompt settings ----------
  const sysPrompt = h("textarea", { id: "aid-system", rows: 14, maxlength: 8000, spellcheck: false });
  const defModel = h("select", { id: "aid-defmodel" });
  const save = h("button", { type: "submit", class: "btn btn--primary btn--sm" }, "Save");
  const reset = h("button", { type: "button", class: "btn btn--sm", on: { click: () => { if (info) sysPrompt.value = info.defaultPrompt; } } }, "Restore default prompt");
  const settingsForm = h("form", { class: "pane" },
    h("p", { class: "field__hint" },
      "The style guide the model follows. The code adds wobble, human speed, pauses and the odd correction stroke, " +
      "and keeps the drawing inside the time left; the subject and a JSON format reminder are sent separately."),
    h("div", { class: "field" }, h("label", { for: sysPrompt.id }, "System prompt"), sysPrompt),
    h("div", { class: "field field--inline" }, h("label", { for: defModel.id }, "Default model"), defModel),
    h("div", { class: "row" }, save, reset));
  settingsForm.addEventListener("submit", (e) => {
    e.preventDefault();
    void saveSettings();
  });
  const details = h("details", { class: "aid-settings" }, h("summary", null, "Prompt & model settings"), settingsForm);

  const notReady = h("p", { class: "callout", hidden: true }, ERRORS["aidraw_unavailable"] ?? "");
  const el = h("div", { class: "pane" }, notReady, form, details);

  function modelOptions(sel: HTMLSelectElement, current: string, withSaved: boolean): void {
    if (!info) return;
    const opts = info.models.map((m) => h("option", { value: m.id, title: m.note }, `${m.name} — ${m.note}`));
    const saved = info.model || info.defaultModel;
    if (current && !info.models.some((m) => m.id === current)) opts.unshift(h("option", { value: current }, current));
    if (withSaved) opts.unshift(h("option", { value: "" }, `Saved default (${info.models.find((m) => m.id === saved)?.name ?? saved})`));
    sel.replaceChildren(...opts);
    sel.value = current;
  }

  function paintInfo(): void {
    if (!info) return;
    notReady.hidden = info.ready;
    modelOptions(model, model.value, true);
    modelOptions(defModel, info.model || info.defaultModel, false);
    if (document.activeElement !== sysPrompt) sysPrompt.value = info.systemPrompt || info.defaultPrompt;
  }

  function paintPlayerHint(): void {
    const c = view?.candidates.find((x) => x.id === player.value);
    if (!c) {
      setText(playerHint, "Open the game in another tab of this browser and join this room; your player shows up here.");
      subject.placeholder = "Subject";
      return;
    }
    setText(playerHint, c.canDraw ? "Can draw now." : "Can't draw right now (not the drawing phase or not your turn).");
    subject.placeholder = c.prompt ? `My word: ${c.prompt}` : "Subject";
    if (c.impostor) setText(subjectHint, "You're the impostor: empty draws something vague from the category.");
    else setText(subjectHint, "Leave empty to draw your own word. Never written as text.");
  }

  function paintView(): void {
    const v = view;
    if (!v) return;
    const [label, cls] = STATUS[v.status] ?? STATUS.idle;
    statusTag.className = `tag ${cls}`;
    setText(statusTag, label);
    const who = v.candidates.find((c) => c.id === v.player)?.name;
    let text = "";
    if (v.status === "error" || v.status === "stopped" || v.status === "done") text = v.error ?? "";
    if ((v.status === "thinking" || v.status === "drawing") && v.subject) text = `${who ? who + ": " : ""}${v.subject}`;
    setText(statusText, text);
    bar.value = v.progress;
    bar.hidden = v.status !== "drawing";

    const prev = player.value;
    if (v.candidates.length === 0) {
      player.replaceChildren(h("option", { value: "" }, "No admin player in this room"));
    } else {
      player.replaceChildren(...v.candidates.map((c) => h("option", { value: c.id }, c.name)));
      if (v.candidates.some((c) => c.id === prev)) player.value = prev;
    }
    player.disabled = v.candidates.length <= 1;
    paintPlayerHint();
    const running = v.status === "thinking" || v.status === "drawing";
    const c = v.candidates.find((x) => x.id === player.value);
    start.disabled = busy || !info?.ready || !c?.canDraw;
    stop.disabled = busy || !running;
  }

  async function doStart(): Promise<void> {
    busy = true;
    paintView();
    try {
      view = await api<AIDrawView>("POST", base, { player: player.value, subject: subject.value.trim(), model: model.value });
      subject.value = "";
    } catch (err) {
      toast(msg(err), "error");
    } finally {
      busy = false;
      paintView();
    }
  }

  async function doStop(): Promise<void> {
    busy = true;
    paintView();
    try {
      view = await api<AIDrawView>("POST", `${base}/stop`, {});
    } catch (err) {
      toast(msg(err), "error");
    } finally {
      busy = false;
      paintView();
    }
  }

  async function saveSettings(): Promise<void> {
    try {
      const prompt = sysPrompt.value.trim();
      info = await api<AIDrawInfo>("POST", "/aidraw", {
        model: defModel.value,
        systemPrompt: info && prompt === info.defaultPrompt.trim() ? "" : prompt,
      });
      paintInfo();
      toast("AI drawing settings saved.", "ok");
    } catch (err) {
      toast(msg(err), "error");
    }
  }

  async function refresh(): Promise<void> {
    try {
      if (!info) {
        info = await api<AIDrawInfo>("GET", "/aidraw");
        paintInfo();
      }
      view = await api<AIDrawView>("GET", base);
      paintView();
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return; // the room page reports it
      setText(statusText, msg(err));
    }
  }

  return { el, refresh };
}
