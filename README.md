# net-irc-client

Concurrent RFC 1459 / RFC 2812 and IRCv3 terminal IRC client in Go 1.27 featuring TLS (`6697`) transport, IRCv3 message-tag parsing, automatic `PING`/`PONG` heartbeat replies, `433 ERR_NICKNAMEINUSE` collision recovery, CTCP (`ACTION` / `VERSION`) framing, channel roster tracking, and a Go WebAssembly session playground.

## System Intention & Functional Specification

`net-irc-client` implements a wire-accurate Internet Relay Chat client over TCP and TLS sockets without external protocol libraries:

- **RFC 1459 / 2812 & IRCv3 Wire Codec:** Parses optional `@key=value` IRCv3 tags (with `\s`, `\:`, `\\` unescaping), `:nick!user@host` prefixes, commands, middle tokens, and `:` trailing payloads while enforcing the 512-byte CRLF wire ceiling and stripping injected CR/LF bytes on outbound serialization.
- **Registration & Keepalive Automation:** Drives `PASS`, `NICK`, and `USER` registration, automatically negotiates fallback nicknames (`nick_1`, `nick_2`, ...) upon `433` collisions prior to `001 RPL_WELCOME`, auto-joins configured channels, and responds immediately to server `PING` challenges with matching `PONG` tokens.
- **Channel State & CTCP Framing:** Tracks active channels, topics (`TOPIC`, `332`), and member rosters (`353 RPL_NAMREPLY`, `JOIN`, `PART`, `NICK`, `QUIT`) while encoding `/me` as `\x01ACTION ...\x01` and replying to inbound `\x01VERSION\x01` probes.
- **Interactive Slash-Command Translator:** Maps `/join`, `/part`, `/msg`, `/me`, `/nick`, `/topic`, `/names`, `/whois`, `/switch`, `/raw`, and `/quit` cleanly onto wire frames.

## Architecture & Data Flow

```text
  Terminal Stdin (/join, /me, text)             TCP / TLS IRCd (:6697)
                 |                                        ^
                 v                                        |
 +--------------------------------------------------------+--+
 |                      net-irc-client                       |
 |                                                           |
 |  +-----------------------+    +------------------------+  |
 |  | Client.HandleInput    |--->| Message.Serialize      |  |
 |  | Slash-Command Mapper  |    | - CRLF Injection Strip |  |
 |  | & CTCP \x01 Formatter |    | - 512B Frame Cap       |  |
 |  +-----------------------+    +------------------------+  |
 |                                                           |
 |  +-----------------------+    +------------------------+  |
 |  | Channel & Roster Map  |<---| Client.ReadLoop        |  |
 |  | - 001 / 433 Nick Retry|    | - ParseLine (IRCv3)    |  |
 |  | - 332 Topic / 353 List|    | - Auto PING -> PONG    |  |
 |  +-----------------------+    +------------------------+  |
 +-----------------------------------------------------------+
```

## Module Responsibilities

| Module / File | Responsibility |
| :--- | :--- |
| `cmd/net-irc-client/main.go` | CLI flags (`-server`, `-tls`, `-nick`, `-channels`, `-pass`, `-demo`), TLS dialer, interactive `stdin` loop, and graceful `/quit` on `SIGINT`. |
| `internal/irc/message.go` | Zero-dependency RFC 1459 / 2812 + IRCv3 tag parser, CRLF-safe 512-byte serializer, and CTCP `\x01` framer. |
| `internal/irc/client.go` | Thread-safe connection writer, `ReadLoop` state machine, `433` nick fallback, `PING`/`PONG` handler, roster tracking, and slash-command parser. |
| `internal/demo/demo.go` | Embedded `net.Pipe()` RFC 2812 test IRCd and scripted session driver for `make demo` and the Go WASM playground. |
| `cmd/wasm-demo/main.go` | `GOOS=js GOARCH=wasm` bridge exporting interactive IRC slash-command sessions to `web/`. |
| `internal/irc/client_test.go` | IRCv3 tag unescaping tests, CRLF smuggling neutralization tests, and full `net.Pipe()` handshake, `433` collision, `PING`/`PONG`, and CTCP tests. |

## Design Decisions & Trade-offs

- **Outbound CRLF Sanitization:** Because IRC is a line-delimited text protocol, allowing untrusted chat strings containing `\r` or `\n` into `PRIVMSG` parameters would let callers smuggle arbitrary commands (such as `QUIT` or `MODE`). `Message.Serialize` strips `\r`, `\n`, and `\x00` across all fields before framing.
- **Mutex-Serialized Buffered Writer + Independent Read Goroutine:** Decoupling inbound socket reads (`ReadLoop`) from user `stdin` writes prevents server `PING` timeouts when the operator leaves the terminal prompt idle, while `wMu` serializes concurrent `PONG` and `PRIVMSG` flushes safely.
- **Pre-Welcome `433` Retry Scope:** Automatic `_1`/`_2` nickname suffix retries only trigger while `!registered` so a manual mid-session `/nick` collision simply surfaces the server's `433` notice rather than unexpectedly renaming an established user.

## Time & Space Complexity

*Note: Complexity reflects an IRC line of byte length $L \le 512$, $C$ joined channels, and $M$ members per channel.*

| Operation | Time Complexity | Space Complexity |
| :--- | :--- | :--- |
| Wire Line `ParseLine` / `Serialize` | $O(L)$ bounded by 512 bytes | $O(L + T)$ for $T$ IRCv3 tags |
| `JOIN` / `PART` / `353` Roster Update | $O(1)$ per member hash update | $O(C \cdot M)$ tracked channel state |
| `NICK` Rename Across Channels | $O(C)$ channel map checks | $O(1)$ |
| `ChannelsSnapshot` Export | $O(C \log C + C \cdot M \log M)$ | $O(C \cdot M)$ snapshot copy |

## Edge Cases Handled

- **Trailing Payloads Containing Colons or Leading Spaces:** Automatically prefixes the final parameter with `:` whenever it is empty, contains spaces, or begins with `:`.
- **Prefixed Operator/Voice Symbols in `353 RPL_NAMREPLY`:** Strips mode sigils (`@`, `+`, `%`, `~`, `&`) before inserting member nicknames into the channel roster set so subsequent `PART`/`NICK`/`QUIT` events match accurately.
- **IRCv3 Escaped Tag Values:** Decodes `\s` (space), `\:` (semicolon), and `\\` (backslash) inside `@tag=val` metadata headers without splitting middle parameters prematurely.

## Usage & Verification Commands

```bash
# Run formatting check, static analysis, and race-detector test suite
make lint
make test

# Run self-contained local CLI RFC 2812 session walkthrough
make demo

# Build standalone binary and static GitHub Pages WASM playground (./dist)
make build
make build-pages

# Connect over TLS to Libera.Chat and auto-join a channel
./bin/net-irc-client -server irc.libera.chat:6697 -tls -nick jmjguest -channels "#go-nuts"
```

## Key Engineering Learnings

- **RFC 1459 510-Byte Payload Truncation:** Standard IRC servers silently drop or disconnect clients exceeding 512 bytes per line; truncating the body at `510` bytes prior to appending `\r\n` prevents protocol-violation disconnects on long paste inputs.
- **CTCP Over `NOTICE` Loop Prevention:** Per CTCP specification, automated replies (such as `VERSION`) are sent via `NOTICE` and triggered only by inbound `PRIVMSG` frames (rather than inbound `NOTICE` frames) to prevent infinite bot-to-bot reply loops.
