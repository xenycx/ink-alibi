// Admin REST client. Same-origin, cookie auth, X-Admin: 1 on non-GET.

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string) {
    super(code);
    this.status = status;
    this.code = code;
  }
}

let onUnauthorized: (() => void) | null = null;
export function setUnauthorizedHandler(fn: () => void): void {
  onUnauthorized = fn;
}

export async function api<T>(method: "GET" | "POST" | "PUT" | "DELETE", path: string, body?: unknown): Promise<T> {
  return request<T>(method, path, body !== undefined ? JSON.stringify(body) : null, body !== undefined ? "application/json" : null);
}

/** Upload progress callback: bytes sent so far and the total. */
export type UploadProgress = (sent: number, total: number) => void;

/**
 * Sends a raw binary body (sound uploads: the server checks the file's magic bytes).
 * With onProgress the upload goes through XMLHttpRequest, whose upload events
 * report progress (fetch has none for request bodies).
 */
export async function apiUpload<T>(
  method: "POST" | "PUT", path: string, body: Blob, contentType = "application/octet-stream", onProgress?: UploadProgress,
): Promise<T> {
  if (!onProgress || typeof XMLHttpRequest === "undefined") return request<T>(method, path, body, contentType);
  return new Promise<T>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open(method, `/admin/api${path}`);
    xhr.setRequestHeader("Accept", "application/json");
    xhr.setRequestHeader("X-Admin", "1");
    xhr.setRequestHeader("Content-Type", contentType);
    xhr.upload.addEventListener("progress", (e) => onProgress(e.loaded, e.lengthComputable ? e.total : body.size));
    const network = (): void => reject(new ApiError(0, "network"));
    xhr.addEventListener("error", network);
    xhr.addEventListener("abort", network);
    xhr.addEventListener("timeout", network);
    xhr.addEventListener("load", () => {
      if (xhr.status < 200 || xhr.status >= 300) {
        reject(failure(xhr.status, xhr.responseText, path));
        return;
      }
      try {
        resolve((xhr.status !== 204 && xhr.responseText ? JSON.parse(xhr.responseText) : undefined) as T);
      } catch {
        reject(new ApiError(xhr.status, "bad_response"));
      }
    });
    xhr.send(body);
  });
}

/** The ApiError for a failed response (JSON {error} code, else http_<status>). */
function failure(status: number, text: string, path: string): ApiError {
  let code = `http_${status}`;
  try {
    const j = JSON.parse(text) as { error?: unknown };
    if (typeof j.error === "string") code = j.error;
  } catch {
    /* not json (e.g. a proxy's error page) */
  }
  if (status === 401 && path !== "/login" && path !== "/me" && onUnauthorized) onUnauthorized();
  return new ApiError(status, code);
}

async function request<T>(method: string, path: string, body: BodyInit | null, contentType: string | null): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (method !== "GET") headers["X-Admin"] = "1";
  if (contentType) headers["Content-Type"] = contentType;
  let res: Response;
  try {
    res = await fetch(`/admin/api${path}`, {
      method,
      headers,
      credentials: "same-origin",
      cache: "no-store",
      body,
    });
  } catch {
    throw new ApiError(0, "network");
  }
  if (!res.ok) {
    let text = "";
    try {
      text = await res.text();
    } catch {
      /* body unreadable */
    }
    throw failure(res.status, text, path);
  }
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

const MESSAGES: Record<string, string> = {
  network: "Server unreachable. Check the connection and try again.",
  unauthorized: "Your admin session has expired. Sign in again.",
  not_admin: "Your admin session has expired. Sign in again.",
  rate_limited: "Too many attempts. Wait a minute, then try again.",
  room_not_found: "That room no longer exists.",
  not_found: "Not found. It may have been removed already.",
  bad_phase: "Not possible in the current phase.",
  bad_request: "The server rejected the request. Check the values and try again.",
  bad_action: "The server rejected that action in the room's current state.",
  not_enough_players: "Needs at least 3 connected players to start.",
  not_enough_prompts: "Not enough prompts: add at least 5 custom prompts or pick more categories.",
  bad_name: "That name isn't valid (1–20 visible characters).",
  name_taken: "Another player in this room already uses that name.",
  bad_target: "That player can't be targeted right now.",
  ai_unavailable: "AI prompts are unavailable on this server.",
  forbidden: "Request refused by the server (origin check).",
  internal: "The server hit an error. Check the server logs, then try again.",
  // setup & server settings
  bad_code: "That setup code is wrong. Copy the whole line from admin-token.txt in the server's data folder, or from the server log.",
  weak_password: "Use at least 12 characters for the admin password.",
  password_too_long: "Use at most 200 characters for the admin password.",
  bad_password: "The current password isn't right.",
  already_configured: "This server is already set up. Sign in to the admin console instead.",
  not_configured: "Finish first-run setup before changing the password.",
  password_from_env: "The admin password is set by the ADMIN_TOKEN environment variable. Change it in the panel.",
  bad_key: "That doesn't look like an API key (no spaces, at most 256 characters).",
  bad_model: "Model names use letters, digits and . _ : / - only (max 64).",
  bad_client_id: "The Discord client ID is a number (Discord Developer Portal → your app → OAuth2).",
  bad_client_secret: "Paste the Discord client secret too (no spaces).",
  discord_from_env: "Discord is set by environment (DISCORD_CLIENT_ID / DISCORD_CLIENT_SECRET).",
  bad_multiplier: "The multiplier must be between 0.5 and 5.",
  bad_cap: "The daily cap must be between 50 and 100,000 Ink.",
  economy_unavailable: "The player economy is not available on this server.",
  ai_from_env: "The DeepSeek key is set by the DEEPSEEK_API_KEY environment variable. Change it in the panel.",
  model_from_env: "The model is set by the DEEPSEEK_MODEL environment variable. Change it in the panel.",
  ai_unsupported: "This server build has no AI generator.",
  // look & sound
  bad_avatar_style: "That avatar style isn't available on this server.",
  bad_animation: "Pick off, subtle or lively.",
  bad_sound_pack: "That sound pack no longer exists. Refresh and pick another.",
  bad_event: "Unknown sound event.",
  bad_audio: "That file isn't an MP3, OGG or WAV (checked by its contents, not its name).",
  too_large: "Too large: sounds up to 10 MB each, zip archives up to 100 MB.",
  http_413: "Too large for the server or its proxy: sounds up to 10 MB each, zip archives up to 100 MB.",
  pack_full: "This pack is full (160 MiB). Remove a sound first.",
  storage_full: "Sound storage is full (1 GiB for all packs together). Delete sounds or a pack first.",
  too_many_packs: "There are already 20 sound packs. Delete one first.",
  bad_zip: "That zip archive can't be read.",
  no_sounds: "No usable sounds in the zip. Name files like join.mp3, tick.ogg or win.wav at the top level.",
  duplicate_event: "The zip has two files for the same event (e.g. join.mp3 and join.ogg).",
  unsupported_type: "Upload an audio file (MP3, OGG, WAV) or a .zip archive.",
  sounds_unavailable: "Sound pack storage isn't available on this server.",
  // prompt packs
  bad_theme: "Enter a theme of at most 60 characters.",
  bad_words: "Some words aren't valid: English words without Georgian letters, Georgian words in Georgian letters, each 1–40 characters (200 words and 50 pairs per language at most).",
  no_words: "Add at least one word in English or Georgian.",
  too_many_prompt_packs: "There are already 50 prompt packs. Delete one first.",
  ai_failed: "DeepSeek didn't return usable words. Try again or change the theme.",
  // custom shop items
  imagegen_unavailable: "Add a Cloudflare account id and Workers AI token first.",
  imagegen_from_env: "Cloudflare is set by environment (CF_ACCOUNT_ID / CF_API_TOKEN).",
  imagegen_failed: "Workers AI didn't return a picture. Try again, change the wording or pick another model.",
  bad_account: "The Cloudflare account id is 32 hex characters (dashboard → Workers AI → Use REST API).",
  bad_prompt: "Describe it in 3–400 characters.",
  bad_slot: "Pick paper or badge.",
  bad_image: "Upload a PNG, JPEG or WebP picture (up to 4 MB).",
  draft_expired: "That picture expired. Generate or upload it again.",
  bad_item: "Check the name and price (Ink 10–100,000, Nibs 1–1,000).",
  too_many_items: "There are already 200 custom items. Delete one first.",
  item_owned: "Players own this item, so it can't be deleted. Retire it instead.",
};

export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    return MESSAGES[err.code] ?? (err.status ? `Request failed (${err.code}).` : MESSAGES["network"] ?? "Request failed.");
  }
  return "Something went wrong. Try again.";
}
