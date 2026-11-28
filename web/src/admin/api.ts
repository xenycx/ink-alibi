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

/** Sends a raw binary body (sound uploads: the server checks the file's magic bytes). */
export async function apiUpload<T>(method: "POST" | "PUT", path: string, body: Blob, contentType = "application/octet-stream"): Promise<T> {
  return request<T>(method, path, body, contentType);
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
    let code = `http_${res.status}`;
    try {
      const j = (await res.json()) as { error?: unknown };
      if (typeof j.error === "string") code = j.error;
    } catch {
      /* not json */
    }
    if (res.status === 401 && path !== "/login" && path !== "/me" && onUnauthorized) onUnauthorized();
    throw new ApiError(res.status, code);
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
  ai_from_env: "The DeepSeek key is set by the DEEPSEEK_API_KEY environment variable. Change it in the panel.",
  model_from_env: "The model is set by the DEEPSEEK_MODEL environment variable. Change it in the panel.",
  ai_unsupported: "This server build has no AI generator.",
  // look & sound
  bad_avatar_style: "That avatar style isn't available on this server.",
  bad_animation: "Pick off, subtle or lively.",
  bad_sound_pack: "That sound pack no longer exists. Refresh and pick another.",
  bad_event: "Unknown sound event.",
  bad_audio: "That file isn't an MP3, OGG or WAV (checked by its contents, not its name).",
  too_large: "Too large: sound files up to 512 KiB, zip archives up to 8 MiB.",
  pack_full: "This pack is full (10 MiB). Remove a sound first.",
  too_many_packs: "There are already 20 sound packs. Delete one first.",
  bad_zip: "That zip archive can't be read.",
  no_sounds: "No usable sounds in the zip. Name files like join.mp3, tick.ogg or win.wav at the top level.",
  duplicate_event: "The zip has two files for the same event (e.g. join.mp3 and join.ogg).",
  unsupported_type: "Upload an audio file (MP3, OGG, WAV) or a .zip archive.",
  sounds_unavailable: "Sound pack storage isn't available on this server.",
};

export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    return MESSAGES[err.code] ?? (err.status ? `Request failed (${err.code}).` : MESSAGES["network"] ?? "Request failed.");
  }
  return "Something went wrong. Try again.";
}
