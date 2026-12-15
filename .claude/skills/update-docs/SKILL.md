---
name: update-docs
description: Bring meshirc's user-facing docs in line with the code - README.md (English), /help and the command table, headless protocol comment, PLAN.md status, TODO.md. Use after merging features, when commands/flags/settings change, or when asked to "update the readme/docs".
---

# Update meshirc docs

The code is the source of truth. Read it, then make the docs say exactly what it does —
no more, no less. Do not invent features, do not describe plans as done.

## Sources to read first

- `internal/tui/cmdtable.go` — every TUI command, aliases, syntax and one-line description.
  `/help` and the `/` popup are generated from it.
- `cmd/meshirc/main.go` — CLI flags and defaults.
- `cmd/meshirc/headless.go` — the headless line protocol (comment at the top + `formatEvent`).
- `internal/chat/settings*.go` / `chat.SettingKeys` — `/set` keys, defaults, meaning.
- Keys: `handleKey` in `internal/tui/model.go`, `nav.go`, `picker.go`, `cmdpopup.go`, `members.go`.
- `git log --oneline` since the last docs commit (`git log -1 --format=%H -- README.md`) to see
  what changed.

## README.md — English, for users and testers

Keep it short and scannable; it is the first thing a tester reads. Sections, in order:

1. One-paragraph pitch: serverless IRC-style p2p chat, one binary = node + storage + terminal UI;
   channel secrets, signed log in IPFS, encrypted files.
2. **Install**: release binaries; `go install github.com/thegriglat/meshirc/cmd/meshirc@latest`
   (Go version from `go.mod`); `make build` from a checkout.
3. **Run**: `meshirc --nick name`; data dir, downloads dir, art dir; the useful flags (table).
4. **Inviting a friend**: `/create`, links, `/invite` (nick or peer ID from `/id`), `/accept`.
5. **Commands**: one compact table generated from `cmdtable.go` (command, syntax, what it does).
   Group: channels, messages, people, files, fun (`/art`), settings, misc.
6. **Keys and mouse**.
7. **Settings** (`/set`): table of keys, values, defaults.
8. **Security notes**: what is encrypted on the wire and at rest (the local DB is plaintext —
   suggest disk encryption / gocryptfs), public vs secret channels (`pub`/`hid`), generated-only
   secrets, DMs only while both online, `/rekey`, tombstones are best-effort, fingerprints via `/whois`.
9. **Headless / bots**: point to the protocol comment in `cmd/meshirc/headless.go`, show 3–4
   example lines.
10. **Limitations** (NAT/relay, DM online-only, …) — short list.

Style: plain English, present tense, no marketing, no emoji. Commands in backticks.
Prefer tables over prose for commands/flags/settings. Keep under ~200 lines.

## Other docs

- `/help`: nothing to edit by hand — check that every command in `ParseCommand` has a
  `cmdtable.go` entry (`TestCommandTable` enforces it) and the descriptions read well.
- `PLAN.md` (Russian, design doc): update the "Команды TUI" block and the status section;
  do not rewrite design sections unless the code contradicts them.
- `TODO.md` (Russian): remove items that are done; keep open ones.
- Headless comment in `cmd/meshirc/headless.go`: every line type that `formatEvent`/handlers
  print must be listed.

## Finish

- `go vet ./... && go test ./...` (doc tests and the command-table test must pass).
- Commit only the docs: `docs: …`. Do not push.
- Report what changed in a few lines.
