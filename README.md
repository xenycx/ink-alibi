# Ink Alibi

A real-time social-deduction drawing party game. Everyone draws the same secret word, live, on their own canvas, except 1–3 impostors who only get a hint. Vote them out before they take over. Modes: Classic, One Canvas, Twins, Infection. 3–30 players per room, phones and desktops, English + Georgian, admin console for events.

- **Try it locally:** `make run`, then open http://localhost:8080

## Stack

- `server/`: Go 1.27, one static binary (~15 MB) with the web client embedded; dependencies `gorilla/websocket` and the pure-Go SQLite driver `modernc.org/sqlite` (so `CGO_ENABLED=0` still works). Live rooms live in memory; `/data` holds admin secrets, bans, settings, match history, custom sound packs and `economy.db` (player profiles, items, the Ink ledger).
- `web/`: Vite + strict TypeScript, no framework, HTML5 canvas. About 31 KB gzipped JS for the game.

| Command | Does |
|---|---|
| `make run` | Build and run locally on :8080 |
| `make dev` | Dev mode with hot reload (Vite on :5173, server on :8080) |
| `make test` | `go vet` + all Go tests with the race detector + TypeScript check |
| `make build` | Production binary `server/bin/inkalibi` |
| `scripts/deploy.sh` | Test, build, image, load it onto the panel host |

## Deploying on RivetPanel

The game runs as a **container app** with a **web address**, the same setup as Bluntly. The image is loaded straight into the VPS's Docker; nothing goes to a registry.

**First time**
1. `scripts/deploy.sh` prints a tag such as `inkalibi:1.0.0-20261128-1500`.
2. Create the container app (`POST /api/v1/containers`):
   - image `docker.io/library/<tag>`
   - 256 MiB memory, 1 CPU
   - volume `data` mounted at `/data`
   - user `65532:65532`
   - `start: true`
3. Add the web address (`POST /api/v1/bots/<id>/web-addresses`) with slug `inkalibi`, port `8080`, health path `/healthz`, plus the `xenyc.ge` user domain. This gives you `inkalibi.snappages.click` and `inkalibi.xenyc.ge`.
4. Open `https://inkalibi.xenyc.ge/setup`. Paste the setup code from Files → `volumes/data/admin-token.txt` (or copy it from the app's log), then set your admin password and (optionally) the DeepSeek key.

**Updates**
1. Run `scripts/deploy.sh`.
2. Call `PUT /api/v1/bots/<id>/container {"image":"docker.io/library/<new tag>"}`. Always use a new tag, and never use the panel's "pull" button.
3. A restart ends live rooms, so deploy between events.

**Environment** (all optional; the image sets sensible defaults)

| Variable | Default | Meaning |
|---|---|---|
| `CLIENT_IP_HEADER` | `X-Real-IP` (in image) | The only header trusted for the visitor IP. RivetPanel sets it. |
| `ADMIN_TOKEN` | – | If set, this is the admin password and `/setup` is skipped |
| `DEEPSEEK_API_KEY`, `DEEPSEEK_MODEL` | – / `deepseek-chat` | If set, they override the key saved in the admin console |
| `AIDRAW_STUB` | – | `1` makes the admin's "Draw with AI" use a canned sketch instead of Workers AI (local development without Cloudflare credentials) |
| `AI_MAX_PER_HOUR` | 200 | AI calls per hour, server-wide: prompt batches, clue hints, guess judge, match recaps, word helpers, chat translation and event packs share it (cached results are free). Word helpers and chat translation may use at most a quarter each |
| `MAX_CONNS_PER_IP` | 40 | Sockets per client IP. A 30-player party on one network fits; raise it for bigger crowds behind one IP |
| `MAX_ROOMS_PER_IP` | 5 | Live rooms one IP can create |
| `MAX_ROOMS`, `MAX_CONNS` | 500, 1500 | Global caps |
| `GOMEMLIMIT`, `GOGC` | 180MiB, 50 (in image) | Go memory tuning for the 256 MiB container |
| `DISCORD_CLIENT_ID`, `DISCORD_CLIENT_SECRET` | – | Discord app for "Link Discord". If unset, the values saved in `/setup` or the console's Economy page are used |
| `PUBLIC_URL` | `https://<request host>` | Public origin for the Discord redirect (`<PUBLIC_URL>/api/auth/discord/callback`). Set it if the proxy changes the host |

**Sound pack limits** (fixed in `server/internal/look/packs.go`)

| Limit | Value |
|---|---|
| One sound (single upload or zip entry) | 10 MiB |
| Zip upload body | 100 MB (100,000,000 bytes; Cloudflare's free plan refuses bodies over 100 MB anyway) |
| Unpacked bytes taken from one zip | 150 MiB (zip-bomb guard) |
| One pack | 160 MiB |
| All packs together | 1 GiB (`storage_full` when exceeded) |
| Packs | 20 |

Uploads never sit in memory or in `/tmp` (RAM-backed in the container): a zip is streamed to `sounds/.upload-*.zip` on the data volume, each entry is unpacked one at a time into `sounds/.staging-*/`, and the files are renamed into place only when every entry passed. Leftovers from an interrupted upload are removed on the next start. The 30 s server read timeout is lifted to 20 minutes for signed-in admin uploads only.

Behind RivetPanel, raise the web address's request body cap to about 110 MB so a full 100 MB zip (plus headers) gets through. The panel's default is 100 MiB (`RIVET_SITES_MAX_BODY_BYTES`); set it per site with `PATCH /api/v1/sites/<site id> {"max_body_bytes": 115343360}` (the site created for the web address). The panel's proxy allows 10 minutes to read an upload.

## AI features (DeepSeek)

With a DeepSeek key, hosts can let the AI make themed prompts (single words, or short scenes like "cat wearing a crown"), give impostors an **AI clue** instead of letters, and turn on an **AI match recap**. A voted-out impostor's last guess is checked by an **AI judge** when it is not an exact match ("კატას" counts for "კატა"). In the lobby the host's own-words list gets **word helpers**: "Suggest more like these" adds up to 20 similar words, and "Translate to English / Georgian" replaces the list with its translation. In the chat, a message in the other language gets a small **Translate** link (players only see translations of messages they could already read). The console's Server page switches each feature on or off; anything off, failing or over the hourly budget falls back quietly (letters hint, exact-match guess, no recap; the helper buttons and Translate links disappear).

**Event packs.** The console's **Prompt packs** page makes extra word sets for an event: enter a name and a theme ("spooky Halloween night"), let the AI suggest about 40 English and 40 Georgian words (plus a few twin pairs), remove or add words, and save. Each pack appears in every room's category picker with an "Event" tag (English words in English rooms, Georgian words in Georgian rooms) until you delete it. Packs are stored in `packs.json` in the data folder; you can also start a pack empty and type the words yourself.

**Privacy:** the match recap sends the players' names (with the words, roles and votes of the match) to DeepSeek. It is off by default and only the host can turn it on per room. Chat translation sends the text of the message being translated (only when a player taps Translate). The other features send only words, themes and guesses.

## Player economy

Players earn **Ink Drops** (and rare **Golden Nibs**) by playing: finishing, winning, catching impostors, end-of-game awards and Best Sketch / Best Bluff stamps from other players. They spend them in **Shop & Locker** on purely cosmetic items: canvas papers, pen tips, palettes, frames, elimination effects, reaction stickers, room themes and saved word-list slots. Nothing is sold for money and nothing affects the game.

- Profiles are anonymous (a key in the browser). Players keep their items on another device with a **recovery code**, or by linking **Discord** if you set up a Discord app.
- Everything is server-checked; a match pays only with 3+ players who have a profile and who drew at least 5 strokes. There is a daily cap.
- The console's **Economy** page switches it on/off, sets a multiplier (double-Ink events) and the daily cap, finds a profile to grant or freeze, grants Nibs to a whole room, and downloads a backup of `economy.db`.

**Discord sign-in (optional).** Create an app at discord.com/developers/applications, copy the Client ID and Client Secret into `/setup` (or Economy later, or the env vars), and add the redirect `https://<your domain>/api/auth/discord/callback` under OAuth2 → Redirects. The setup page shows the exact URL.

## First-run setup (any host)

Until setup is done, the server writes a one-time setup code to `admin-token.txt` in its data folder (`DATA_DIR`) and prints it once per start in the log:

```
{"level":"WARN","msg":"first-run setup pending: open /setup","file":"/data/admin-token.txt","code":"…","generated":true}
```

Open `/setup` and paste the code. Step 2 sets the admin password and, optionally, the DeepSeek key, whether players can create rooms, whether the player economy is on, and the Discord app. Where the file is:

- **Docker / Docker Compose:** `/data/admin-token.txt` inside the container, or your mounted data volume on the host.
- **RivetPanel:** the app → Files → `volumes/data/admin-token.txt` (the volume exists once the app is created with a volume named `data` mounted at `/data`).
- **Running locally:** `server/data/admin-token.txt`.

The code stops working (and the file is deleted) once setup is finished, and it is never logged again after that. With `ADMIN_TOKEN` set there is no setup code at all.

**Lost admin password:** stop the server, delete `secrets.json` from the data folder (`volumes/data/secrets.json` on RivetPanel, `/data/secrets.json` in Docker, `server/data/secrets.json` locally) and start it again. A new setup code is written and logged. This also removes a DeepSeek key that was saved in the console.
