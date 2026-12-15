# meshirc

Serverless, IRC-style peer-to-peer chat. One binary is the network node, the storage and the
terminal UI. Private channels are protected by a shared generated secret, channel history is a
signed append-only log stored in IPFS, and shared files are encrypted (age) before they leave
your machine.

## Install

- Release binaries for Linux, macOS and Windows are on the Releases page.
- With Go 1.26 or newer:

  ```bash
  go install github.com/thegriglat/meshirc/cmd/meshirc@latest
  ```

- From a checkout: `make build` (produces `./meshirc`); `make release` cross-compiles into `dist/`.

## Run

```bash
meshirc --nick alice
```

The nick is saved and reused on the next start. Data lives in `~/.local/share/meshirc`
(`$XDG_DATA_HOME/meshirc`): `identity.key` (node key), `age.key` (invite key), `ipfs/` (blocks),
`meshirc.db` (SQLite cache) and `meshirc.log`. Downloads go to `~/Downloads/meshirc`.

| Flag | Default | Meaning |
|---|---|---|
| `--nick name` | saved nick, else `$USER` | your display name |
| `--data dir` | `~/.local/share/meshirc` | data directory (one per identity) |
| `--downloads dir` | `~/Downloads/meshirc` | where `/get` saves files (beats `/set downloads`) |
| `--port n` | `0` (random) | TCP/QUIC listen port; a fixed, forwarded port helps others reach you |
| `--connect addr` | — | multiaddr or peer ID to dial at startup (repeatable) |
| `--no-mdns` | off | disable LAN discovery |
| `--no-dht` | off | disable the public DHT (no internet discovery) |
| `--headless` | off | no UI: commands on stdin, events on stdout |
| `--art-dir dir` | `<config>/meshirc/art` | folder of your `/art` files (see below) |
| `--version` | — | print the version and exit |

Peers are found through the public IPFS DHT (usually 20–40 s) and mDNS on the LAN. The channel
header shows "searching for peers…" until someone is found, then "N online · M known".
A message sent to an empty channel is kept and marked "(no peers yet, will sync)".

## Inviting a friend

| Goal | How |
|---|---|
| Create a private channel | `/create #friends` prints a link `meshirc://join/friends?k=…` |
| Join by link | `/join meshirc://join/…` (or paste it and click) |
| Show the link again | `/link [#chan]` |
| Invite someone you already share a channel with | `/invite nick #friends` sends an addressed link by DM; they `/accept` or click it |
| Invite a stranger safely | they run `/id` and send you their ID card `meshirc://id/<peerID>?age=age1…` (public, safe to send anywhere); while they are online you run `/invite <card> #friends`, and the invite arrives in their meshirc DMs |

An addressed link (`e=` parameter) is encrypted to the recipient's key: only they can open it,
so it can travel over any messenger. A plain `k=` link works for anyone who has it.

## Commands

Type `/` to get a popup of commands with their syntax; Tab completes commands, channels, nicks
and paths. `/help` prints the same list.

| Command | What it does |
|---|---|
| **Channels** | |
| `/join #chan [secret]`, `/j` | join a public channel; a secret must be a generated one |
| `/join meshirc://...` | join by invite link |
| `/create #chan` | create a private channel, print its invite link |
| `/leave [#chan]` | leave a channel |
| `/topic [text \| -]` | show or set the channel topic; `-` removes it |
| `/who [#chan]`, `/names` | who is in a channel |
| `/link [#chan]` | show the channel invite link |
| `/invite nick\|meshirc://id/… [#chan]` | send an invite by DM (to an ID card: they must be online now) |
| `/invite age1… [#chan]` | make an addressed link to pass on yourself |
| `/accept [#chan]` | accept the newest invite (or the one to `#chan`) |
| `/rekey [#chan] [nick…]` | new channel key; the listed members are left out |
| **Messages** | |
| `/reply nick[~N] text`, `/re` | answer nick's last (or N-th last) message here; it is quoted above yours |
| `/me text` | action |
| `/msg nick text` | direct message (opens an `@` buffer) |
| `/query nick` | open a DM buffer without sending |
| `/close [buffer]` | close a DM buffer (channels: `/leave`) |
| `/delete [n]`, `/del` | delete your last (or n-th last) message here |
| **People** | |
| `/nick name` | change your nick |
| `/whois nick\|nick·abcd\|peerID`, `/wi` | fingerprint, connection, last seen, channels, earlier nicks |
| `/ignore [nick\|peerID]` | hide a peer's messages, drop their DMs; no argument: list |
| `/unignore nick\|peerID` | show an ignored peer again (history comes back) |
| `/away [text]`, `/back` | mark yourself away / back |
| `/ping [nick]` | round-trip time to a peer (in a DM: that peer) |
| `/id` | show your ID card (for others' `/invite`) |
| **Files** | |
| `/share path...` | share files to the current channel (or drop files on the terminal) |
| `/get [N\|cid] [dir]` | download file N of this buffer (default: the newest) |
| `/open [N\|path]` | open file N with its program (downloads it first), or a local file |
| `/files [all] [text]` | list files of this buffer (`all`: every buffer), filtered by name |
| **Fun** | |
| `/art name [args…]` | send an art (a text file) as a block; `{me}`, `{1}`… are filled in |
| `/art` | list the arts and where your own go |
| `/art --init` | copy the built-in arts into your art folder |
| **Settings and view** | |
| `/set [key [value]]` | show or change settings (see below) |
| `/notify [#chan\|buffer] [all\|mentions\|none]` | how loud a buffer is; no level: show it |
| `/members`, `/nicks` | show or hide the member list (also F2) |
| `/goto N\|name`, `/N` | go to a buffer by number or name; a popup lists the matching buffers as you type |
| `/clear` | clear this buffer's timeline |
| **Misc** | |
| `/peers` | meshirc peers and DHT state |
| `/retry [#chan]` | search the DHT for peers now (no channel: all) |
| `/help`, `/h`, `/?` | show help |
| `/quit`, `/exit`, `/q` | quit |

## Keys and mouse

| Key | Action |
|---|---|
| Ctrl+N / Ctrl+P, Alt+1..9 | switch buffers |
| Ctrl+X or Alt+A | next buffer with unread messages (mentions and DMs first) |
| Ctrl+G | type `/goto `: a popup lists buffers whose name contains the typed text (prefix matches first; Up/Down or Tab select, Enter goes, Esc closes) |
| PgUp / PgDn | scroll (PgUp at the top loads older history) |
| End or Ctrl+End | back to the bottom |
| Up / Down | input history |
| Tab | complete `/commands`, `#channels`, nicks, `/share` paths and `/art` names |
| `/` at line start, `:` at word start | command popup, emoticon picker (Up/Down, Tab/Enter, Esc) |
| path after `/share ` or `/open ` | popup of that folder's entries matching the typed name anywhere (Up/Down, Tab/Enter insert, a folder opens; Esc) |
| F2 | show or hide the member list |
| Ctrl+C | quit |

Mouse: click a buffer to switch, an invite to accept it, a `#channel` to go there, a file line
to download (click again to open), "new below" to jump down, a member to message them. The
wheel scrolls. Hold Shift while dragging to select text. Pasting or dropping file paths into an
empty input asks "share … to #chan? Enter - yes, Esc - no". Pasting several lines asks
"send 12 lines as a block? Enter - yes, Esc - no" (Esc pastes them as one line). Click a folded
block's "[+N lines — click to expand]" row to unfold it.

## Settings

`/set` lists, `/set key` shows, `/set key value` changes, `/set key -` resets. Settings persist.

| Key | Value | Default |
|---|---|---|
| `highlight` | comma-separated words highlighted like your nick | — |
| `bell` | `on`/`off`: terminal bell on mentions and DMs you are not looking at | `off` |
| `downloads` | default directory for `/get` (`--downloads` wins if given) | `~/Downloads/meshirc` |
| `autofetch` | fetch files shared in your channels up to this size, MB (`0` = off) | `50` |
| `art` | blocks: `on` (in full), `collapsed` (longer than 8 lines folded) or `off` (one line) | `collapsed` |

## Blocks and /art

A block is a multi-line message shown exactly as typed: no word wrap, no link or code markup,
one row per line under the nick column. Lines wider than the pane are cut with a dim `>`.
Limits: 40 lines of 120 columns; tabs become spaces (stops every 8 columns), control characters
are dropped. A block comes from a multi-line paste or from `/art`.

`/art name [args…]` sends a text file as a block. Your files live in the art folder, one art
per `name.txt` (names: `a-z`, `0-9`, `_`, `-`); a file replaces the built-in art of the same name.

| OS | Art folder (`--art-dir` overrides) |
|---|---|
| Linux | `$XDG_CONFIG_HOME/meshirc/art`, else `~/.config/meshirc/art` |
| macOS | `~/Library/Application Support/meshirc/art` |
| Windows | `%AppData%\meshirc\art` |

`/art` lists the arts and shows the folder; `/art --init` copies the built-in arts there without
overwriting anything. In a file, `{me}` is your nick, `{1}`, `{2}`… are the command arguments
(too few is an error that says how many are needed), `{{` and `}}` are literal braces.
Example, `slap.txt`:

```
{me} slaps {1} around a bit with a large trout
```

`/art slap bob` sends `alice slaps bob around a bit with a large trout`. Non-ASCII art works, but
you get a warning: some terminals (the Windows console) show boxes instead.

Ready-made art can be found, for example, at https://www.asciiart.eu — follow the authors' terms
and keep their signatures — and dropped into your art folder.

## Security notes

- **Identity** is a key, not a nick. Nicks show as `nick·abcd` (last 4 characters of the peer
  ID). `/whois` shows a fingerprint (`3f9a 0c12 77e1 b0d4 9e2a`) to compare in person. If a
  known nick appears with a different key you get a warning once.
- **Private channels** (`hid` in the sidebar) use a generated secret: `/join` refuses secrets
  that were not generated (at least 128 random bits, base64url). Message bodies are encrypted
  with XChaCha20-Poly1305, files with age; the log entries are signed by their authors.
- **Public channels** (`pub`) have keys derived from the name: anyone who knows the name can
  read them.
- **DMs** go over a direct encrypted libp2p stream (Noise) and work only while both are online.
  They are never saved: a DM buffer (headed `-- verba volant --`) lives only while meshirc
  runs and is empty after a restart.
- **`/rekey`** gives a channel a new key that the listed members do not get. They still see
  that traffic happens (who, when, sizes) but not its content. There is no forward secrecy:
  a leaked key opens its whole key epoch.
- **`/delete`** is best-effort: peers drop the message body, but whoever already fetched it
  keeps it.
- **On disk** the local database (`meshirc.db`) is not encrypted: channel secrets and the
  message cache are in plain text. Use full-disk encryption or put `--data` on an encrypted
  directory (e.g. gocryptfs).

## Headless mode and bots

`meshirc --headless` reads one command per line on stdin (the TUI syntax, plus `/goto #chan`
to pick the current buffer and `/history [n]`) and prints one event per line on stdout. Logs go
to stderr. The full line format is the comment at the top of
[`cmd/meshirc/headless.go`](cmd/meshirc/headless.go). Example output:

```
SELF 12D3KooW…
JOINED #friends
MSG #friends alice·a11c: hi there
QUOTE #friends alice·a11c: hi there
MSG #friends bob·9f2c: hello
FILE #friends report.pdf 2154321 bafy… bob·9f2c
BLOCK #friends bob·9f2c 2
| ( o.o )
|  > ^ <
```

Run a bot with its own data directory (`--data ~/.mybot --nick bot`) and invite it like a person.

## Limitations

- Peers must reach each other directly: same LAN, a public IP or forwarded `--port`, or
  successful NAT hole punching. A relayed-only connection is shown as "relayed" and does not
  carry chat.
- DMs work only while both sides are online and are not saved (no DM history after a restart).
- Messages cannot be edited; deletion is best-effort.
- Replies exist in channels only, and there are no threads: a reply is a message with one quoted
  line above it. Older versions show it as a plain message.
- A newcomer to a rekeyed channel reads epoch 0 and the current epoch, not the ones in between.
