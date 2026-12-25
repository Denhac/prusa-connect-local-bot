# Design: prusa-connect-local-bot, a Slack module for prusa-connect local

Status: draft 5, 2026-11-25. Reviewed twice by an independent agent (draft 1 whole,
draft 2's accounts, rebuild and deploy). Each finding was checked against the source
before it was taken in. The user's decisions of the same day are worked in.

Sister project: prusaConnectCamera (the Pi camera bots). Server source:
`prusa3d/prusa-connect` (paths below prefixed `srv:`), at tag `v0.1.0-beta.2`; the
module now builds against beta.3 ([compat.md](compat.md)).
Repository: `git@github.com:Denhac/prusa-connect-local-bot.git`. The Go module path is
`github.com/denhac/prusa-connect-local-bot`, in lower case, because the server requires
each path element to be a DNS label. GitHub treats both spellings as one repository.
Licence: MIT (see "Licence").

## Summary

- A **service module** for the self-hosted prusa-connect server, written in **Go**
  against the server's published extension SDK. The server starts it, supervises it,
  and holds its settings and secrets.
- It talks to Slack over **Socket Mode**, an outbound WebSocket, so the server needs no
  public address.
- It **posts status to #bots**, the members-only channel: prints that start and end
  (with a camera still), printers waiting for a person, and printers that drop off
  mid-print.
- **It owns every non-admin account, on request only.**
  - A denhac member whose member page shows them ACTIVE with the "3D Printer User"
    authorization can create an **operator** account and reset its password with
    `/prusaconnect`. No admin is involved.
  - A daily sweep turns the accounts of former members to **viewer**, and deletes them
    after 90 days.
  - "Turning an account off" only changes its role to `viewer`. The person can still
    sign in and look, but cannot operate a printer.
  - Admins can **look up** who an account, a member code or a Slack user is.
  - Admins can **suspend** an account, and the suspension holds even while the person
    is still a member.
  - Admin accounts made by hand are managed by hand, and the bot never touches them.
    Since 0.5.0 an admin can make a member's own account an admin with `admin`, and
    only such an account can the bot take admin from (`unadmin`, a suspension, a
    lapse).
- **Some printers can need a further authorization,** such as "Multi Tool 3D Printer
  User", named in the `printer_authorizations` setting. The bot records which members
  hold it (0.14.0), and blocks every other account on those printers with the blocks a
  lock writes (0.15.0). See "Printers that need another authorization".
- Each outside system has exactly one package that knows it: prusa-connect, Slack,
  the Pi camera API and denhac.org.

## Requirements

From the user, 2026-11-22 to 2026-11-25:

1. Runs **inside prusa-connect local as an extension**, with the preferred extension
   library (Go), or in Rust if the extension system is language-agnostic.
2. Posts **status information to #bots**. Only members can see #bots, and non-members
   have #public.
3. **Accounts:**
   - Every account except admin accounts is created and managed by the bot.
   - Every such account is an **operator**.
   - The bot acts **on request only**: no account is created unasked, and nobody is
     sent a message unasked.
   - **Who qualifies:** the Slack profile shows "Member: Yes", and the page behind the
     profile's "Member Code URL" (`https://denhac.org/member/<code>`) shows
     `Membership Status: ACTIVE` and the authorization **"3D Printer User"**.
   - Members cannot change those Slack fields; denhac's own software sets them.
   - **Former members** are found by a slow poll (daily or monthly). Their account
     moves to `viewer`, and is **deleted after 90 days** of that. denhac takes away
     their badge access first, so a local-only account is not urgent.
   - **Admin lookup** (added by the user): an admin can find which member code, Slack
     user and account belong together, starting from any one of them.
   - **Admin suspension:** an admin may turn an account off for a safety issue before a
     ban is assessed. It moves the role to `viewer`, and it keeps holding while the
     member page still says ACTIVE. Suspensions are made on request, never
     automatically.
   - **Turning off changes only the role.** The person can still sign in as a viewer,
     and their password is left alone.
   - **No audit channel.**
   - **Printers that need a further authorization** (the user, 2026-12-20). Most
     printers need only "3D Printer User". Some, not yet on the server, need
     "Multi Tool 3D Printer User" as well. An account still needs "3D Printer User".
     See "Printers that need another authorization".
4. Camera pictures come from the Pi bots' pull API (sister project
   `docs/design/multi-target.md`, requirement 4).
5. **Maintainable** when either side changes: the server and SDK are `0.x` beta, and
   Slack and denhac.org change on their own schedules.
6. No product traffic over Tailscale addresses (sister project rule).
7. **Workflow:** the user reviews and makes every commit. Work stops at milestones for
   that.

## Facts the design rests on

Each was read in the source or checked live on 2026-11-25.

### The server and its modules

- **Versions.** The test server runs **0.1.0-beta.4** since 2026-12-14 (beta.3 from
  2026-12-13, beta.2 from 2026-11-25). Beta.2 added what this design uses:
  - the event type `device.state.changed`
  - `Device.Ready` and `Device.Accepts`
  - the manifest blocks `routes.public`, `routes.staged` and `routes.headers`
- **The SDK is published.** `proxy.golang.org` serves
  `github.com/prusa3d/prusa-connect/sdk@v0.1.0-beta.2`, which declares Go 1.26.11.
  The server's guide still says to build against a checkout. A normal `require` works.
- **The wire is language-neutral**, but Go is the only library (`srv:sdk/wire`,
  `sdk/wirerpc`). A Rust module would reimplement the wire and every host client, and
  follow their beta changes by hand.
- **Supervision.**
  - The host pings every 15 s. It restarts a module after three missed pings, or after
    2 minutes of timed-out calls.
  - Three failures in an hour switch the module off.
  - The start budget is 30 s. The default memory budget is 128 MiB, with `GOMEMLIMIT`
    at 85 %.
  - On stop, the host calls `plugin.shutdown`, closes the connection when it answers,
    and kills the process group 5 s after the call began
    (`srv:internal/extension/wirehost/launch.go`). systemd may also send SIGTERM.
  - A settings change restarts the module.
- **Settings.**
  - `options` in `module.yaml`. A `secret` is masked, and other settings are readable
    by anyone holding `view_resource`.
  - A required option left empty makes the install **fail with no retry**
    (`RESOURCE_PLUGIN_SETTINGS`). So every option here is optional, and the module idles
    until it is configured.
- **Who a module acts as.**
  - It acts as itself, `sink:slack-bot`, from the manifest's `kind` and `name`, within
    its approved `permissions`.
  - It acts for a person only while that person's request to the module's own routes
    is open.
  - It has no sandbox.
- **What a module can call.**
  - `device.*`, `bus.subscribe/emit`, `state.*`, `storage.*`, `access.check/people`,
    `camera.accept`, `routes.call` and `ui.hide`
  - There is **no account call and no camera read**.
- **`access.check`.** With `checks: [configure_resource]` and
  `check_absent_people: true`, the module can ask whether `user:X` holds
  `configure_resource` on `resource_kind`/`auth`. That is the server's own test for an
  account administrator.
- **Events are live, not a log.**
  - Resuming works only within an in-memory window of 32 events or 32 KiB per origin.
  - A server restart, or a reader past its 1 MiB queue, gives a window with
    `Resync: true`. Upstream's `extensions/simple-queue` keeps its cursor in memory and
    rebuilds after a Resync.
- **Module routes.** A GET needs `view_resource` on the instance, which every org viewer
  holds. Routes need an OpenAPI document.
- **`egress`** entries name a host, an IP with ports, or a `string`/`url` option. They
  are shown at install and **not enforced at run time**.
- **The data directory** comes with `needs.data: true` once the install is approved.
  The record store needs a `resources.db` backend, and wizard installs have none.
- **Installing.**
  - `prusa-connect module add` on a running server needs a **server restart**.
  - An install or update from the Extensions page or `POST /api/v1/modules` needs none.
  - An update keeps the previous release, and is **rolled back by the server** if the
    new one is not ready within a minute.
  - Anonymous readiness lists no instances.
- **Required manifest keys:** `kind`, `name`, `version`, `license`, `contract_major: 1`
  and `openapi`.

### Accounts on the server

- **The endpoints** take account **ids**: list, create, delete, set password and set
  role. **There is no suspend.** List rows carry `created_at`.
- **Roles.** `viewer`, `operator` and `admin`; create and set-role can both write
  `admin`. A `viewer` can observe printers and read storages. The server protects the
  last account and the last admin.
- **Create, delete, set role and reset need a sign-in.**
  - A sign-in is a password session, or a Prusa Account token paired to a person.
  - Any API credential is refused with `SESSION_REQUIRED`, including an `administer`
    token of up to 365 days and beta.2's page sessions. The check is on the credential
    kind (`srv:internal/app/credentials.go`, `SignedIn`).
- **A password reset** sets the password, then ends every session, API credential and
  pairing of the account.
  - If that second step fails, the call answers 500 and **the old sessions stay
    alive** (`srv:internal/app/accounts.go`, `ResetPassword`).
  - The authorization graph is read on every request, so a role change takes effect on
    live sessions at once.
- **Login.** `POST /api/v1/auth/login` answers `expires_at` and sets the session in the
  `pcl_session` cookie. A session lasts **7 days**. Too many attempts from one address
  answer 429.
- **A session sent as `Authorization: Bearer` works,** and it still counts as a sign-in.
  This was checked on the Pi on 2026-11-25 with `slackbot`: listing accounts answered
  200, and a role change answered 204, which a sign-in-gated call gives only to a
  sign-in. So the bot needs no cookie jar.
- **What the admin password is.** Whoever holds `configure_resource` on auth can write
  `admin`, and an admin can install modules. **The bot's password is full control of
  the server.**
- ADR-20260910-cqq rule 6: a module "never holds a token".
- Single-printer grants (`POST /api/v1/grants/device/{id}`) need no sign-in. That
  matters for per-printer access later.

### denhac.org member pages (fetched 2026-11-25)

- `GET https://denhac.org/member/<code>` is public: WordPress on WP Engine behind
  Cloudflare.
- A known code answers 200, with `<div class="page-content">` holding:
  - `<h2>User Information</h2>` and a list with "Display Name: …" and
    "Membership Status: **ACTIVE**"
  - `<h2>Active Authorizations</h2>` and a list with "3D Printer User" and
    "Multi Tool 3D Printer User"
- An unknown code answers **404**.
- `cache-control: max-age=600, stale-if-error=86400`. A change can take 10 minutes to
  show. During an outage at denhac, Cloudflare may serve a copy up to a day old.
- What a former member's page shows (404, or another status) is not yet known. Both
  mean "does not qualify".

### The Pi camera API (sister project `docs/api.md`)

- `GET http://<pi>:8555/v1/cameras/{id}/still?max_age=&wait=` returns a JPEG.
- It answers 503 while someone watches live.
- It has no password, and only private-network clients may call it.
- Its `rtsp` field showed a Tailscale address on one Pi. The bot never uses that field.

### Slack (from documentation; checked in phase 0)

- **Socket Mode.**
  - An app token (`xapp-…`, `connections:write`) opens the WebSocket.
  - Commands and interactions arrive on it, and each must be acknowledged within 3 s.
  - The client reconnects when Slack closes the socket.
- **Answering.**
  - `response_url` answers a command ephemerally, with no channel membership needed.
  - A modal needs a `trigger_id` within 3 s. It can be updated with `views.update`, and
    it is never part of a channel's history.
- **Profiles.** Custom profile fields come from `users.profile.get`
  (`users.profile:read`), and `team.profile.get` maps their ids to labels.
- **Sending.** Files go through `files.getUploadURLExternal` and
  `files.completeUploadExternal`. `chat.postMessage` allows about one message a second
  per channel.
- **Setting up.** An app can be created from a manifest file, so its scopes and
  command are written down in the repository.

## Decisions

| # | decision | why | rejected |
|---|---|---|---|
| D1 | A **service module** | The user asked for it. The host supervises it and keeps its secrets. It reads the fleet with no token to renew | A separate systemd service |
| D2 | **Go**, `require github.com/prusa3d/prusa-connect/sdk`, at the version the Pi runs (beta.3 since 0.12.1) | The published SDK and its tests. An upgrade is a version bump, and a wire change fails the build | Rust over a hand-written wire. A submodule and a `replace` line |
| D3 | **Slack Socket Mode** | Outbound only, which fits a LAN-only server | HTTP events, which need the server on the internet |
| D4 | **`slack-go/slack`**, pinned, only in `internal/slack` | The mature Go client, kept to one package | A hand-written client |
| D5 | Fleet and events through the **wire, as the module itself** (`observe`) | No token; the operator approves the permission | Server HTTP with a token |
| D6 | **The fleet is the truth and events are signals.** Rebuild from `device.*` on start and on Resync. Deduplicate on natural keys | Replay is small and does not survive a server restart | A saved cursor and event-id ring |
| D7 | Account changes through the **HTTP auth API, signed in as a dedicated bot admin**. The password is a `secret` option, and the session travels as `Bearer` | The only credential the server accepts for these calls on beta.2. The exception to rule 6 stays in one package | Admin API token (refused by kind). Page session (refused) |
| D8 | **denhac decides who qualifies**, behind `domain.Verifier`, in `internal/verify`. Checked at every signup and reset, and by the sweep | Site policy, which changes on its own schedule. One package knows the fields and the page | Checks spread through the command handlers |
| D9 | **Turning an account off = set its role to `viewer`, and nothing else.** It is used for an admin's suspension and for a former member. The person can still sign in and look, but cannot operate. On a member account, `viewer` marks the account as off, on the server itself | The user's choice. No suspend call exists. The graph is read on every request, so live sessions and tokens lose operator rights at once. It is one server call, so it cannot be left half done. The account id, and with it the print history, survives | Also scrambling the password. Deleting at once. Withdrawing every role |
| D10 | **Former members are found by a sweep**, by default daily. Two failed checks at least 20 h apart turn the account off. After 90 days off for that reason, it is deleted. At most `sweep_max_changes` changes of each kind in any 24 h | The user asked for a slow poll and the 90 days. Two observations ride out a denhac glitch. The limit, and the breaker for a pass in which nobody qualifies, keep a broken page from turning off everyone at once, with no audit channel needed to stop it | Real-time profile events. A cap that waits for an admin's confirmation |
| D11 | **One account writer.** Every change to an account goes through one goroutine, and is written to a journal before it starts and finished on restart | Commands, the sweep and admins can target the same account. A crash between writing a suspension and making the server call must not lose it | A lock per Slack user |
| D12 | **Admins are recognised by the server.** An admin links once, and every admin action asks `access.check` | One source of truth | A list of Slack ids |
| D13 | **Members only.** Printer status, jobs and stills answer only members and admins. They post into a channel only in #bots | #bots is the members' channel. #public is not | Anyone in the workspace |
| D14 | **No audit channel.** Every account action is a log line (`component=audit`) in the server's journal. The person concerned and the admin who acted see the result in their answers | The user decided against an audit channel | An audit channel |
| D15 | Camera stills from the **Pi camera API v1** | No camera read on the wire, and that API was built for this | Server periodic capture, which writes a file per interval with no retention |
| D16 | State in **one JSON file in the data directory**, written atomically | Always present, small and readable | The record store, or a database |
| D17 | **Admins can make a member's own account an admin** (0.5.0), confirmed with a button like `suspend`. The bot can take admin only from accounts it made admin, and turning such an account off ends the admin | The user asked for it (2026-11-25), and chose the member's own account, undo by the bot, and a button | A second admin account per person. A confirmation signed in on the server, which a hijacked Slack session cannot give |
| D18 | **Admins can lock a printer** (0.13.0): the bot writes the server's own block, `device:<id>#blocked@user:<id>`, for every account that could use it, and remembers which it wrote (per printer since 0.15.0, shared with D19) | The user asked for it (2026-12-17), from the admin menu, to keep printers for classes and maintenance. A block is the server's only deny on one printer, and it beats any role an org gives. The server has no lock, no group API and no device-group API | A role change for everyone (it would touch every printer). A guard that stops prints after they start (racy, and blind while the bot is down) |
| D19 | **Printers that need another authorization** (records 0.14.0, blocking 0.15.0): the `printer_authorizations` setting names them, each member's record keeps which of those authorizations their page lists, and every other account is blocked on them with D18's blocks, kept in one record per printer that locks share | The user asked for it (2026-12-20). A grant only adds, so a block is the only way to narrow an org operator on one printer, and beta.4 has no route for groups. The user chose blocks, an Extensions-page setting, a `refresh` command, and the sweep both ways | An operator grant per member per printer, with every member an org viewer (it rewrites D9). Waiting for group routes upstream |
| D20 | **A print started at the printer's screen names who sent the file** (0.17.0), as "Uploaded by", from a record kept 24 hours in memory | The user asked for it (2026-12-24): backing out to change the filament and starting from the screen lost the name. The server tells an admin account who began a transfer while it runs, so no new permission is needed | "Started by", which the bot cannot know. A record on disk, which the user did not need |

## Architecture

```
       Slack (wss + https)          denhac.org (https)       Pi camera bots (LAN :8555)
              ▲                            ▲                            ▲
┌─────────────┼───────────── module process (sink:slack-bot) ───────────┼────────────┐
│   internal/slack ── Directory (profile fields) ──► internal/verify    │            │
│   socket · web API · modals                         fields + page     │            │
│              ▲                                         ▲     internal/camera       │
│              │ Message / Command / Event               │ Verifier    ▲             │
│              ▼                                         ▼             │ StillSource │
│   internal/domain  pure: commands, policy, notification reducer, account lifecycle │
│      ▲ Fleet, Events, Access        ▲ Accounts           ▲ Store                   │
│      ▼                              ▼                    ▼                         │
│   internal/connect            internal/accounts     internal/store                 │
│   deviceapi · busapi ·        /api/v1/auth/*,       data-dir JSON + journal        │
│   accessapi · routesapi       bearer session                                       │
└──────▲──────────────────────────────┼──────────────────────────────────────────────┘
  wire (stdin/stdout)          server_url (https, or loopback)
       └────────── prusa-connect server ────┘
```

### What each package may know

| package | knows | must not know |
|---|---|---|
| `internal/domain` | commands, policy, notification rules, the account lifecycle, authorizations → access, the message model | Slack, the SDK, HTTP, denhac, files |
| `internal/slack` | Socket Mode, the Web API, Block Kit, modals, rate limits, file upload, profile lookups | the SDK, the server, denhac |
| `internal/verify` | denhac's Slack fields (by label), the member page and how to read it, what "qualifies" means | Slack's client (through `Directory`), Connect |
| `internal/connect` | the SDK's `deviceapi`, `busapi`, `accessapi`, `routesapi` and payloads | Slack, the auth API |
| `internal/serverhttp` | the server's HTTP API as `slackbot`: `/api/v1/auth/login` and `/logout`, the bearer session, `/api/v1/cameras…`, and in phase 2 `/accounts…`, problem documents | Slack, the SDK |
| `internal/camera` | the Pi camera API v1 | Slack, the server |
| `internal/store` | the state file, the journal, atomic writes, the schema number | everything else |
| `internal/settings` | option keys, types, validation | how they are used |
| `internal/app` | building and running the above | protocol details |

`internal/arch/imports_test.go` enforces the table with `go list -deps`.

### The ports `internal/domain` defines

```go
type Fleet interface {          // internal/connect
    Printers(ctx) ([]Printer, error)            // with Issues, Dialog, Ready
    Jobs(ctx, deviceID) (current, last *Job, err error)
    History(ctx, since time.Time) ([]Job, error)
}
type Events interface {         // internal/connect
    Run(ctx, handle func(ctx, batch []Event, resync bool) error) error
}
type Access interface {         // internal/connect
    IsServerAdmin(ctx, subject string) (bool, error)
}
type Accounts interface {       // internal/accounts. Ids only
    List(ctx) ([]Account, error)                // id, username, role, created_at
    Create(ctx, username, display string, pw Secret) (Account, error) // always operator
    SetPassword(ctx, id string, pw Secret) error // a 5xx is retried
    SetRole(ctx, id string, role Role) error     // operator or viewer only
    Delete(ctx, id string) error
    MakeAdmin(ctx, id string) error              // an operator account only (0.5.0)
    Unadmin(ctx, id string, role Role) error     // operator or viewer, on an admin the bot made
    // Only MakeAdmin writes admin. Each call re-reads the account; every call but
    // Unadmin refuses one that holds admin, and every call refuses the bot's own.
}
type Directory interface {      // internal/slack
    Profile(ctx, slackID string) (SlackProfile, error) // custom fields by label
}
type Verifier interface {       // internal/verify
    // Errors mean "cannot tell", never "no".
    Check(ctx, slackID string) (Membership, error)
    CheckCode(ctx, code string) (Membership, error) // the sweep, by stored code
}
// Membership{Code, DisplayName, Reason string; Qualifies bool; Authorizations []string}
type Chat interface {           // internal/slack
    Post / Reply / Update / Respond(responseURL) / OpenModal / UpdateModal
}
type StillSource interface {    // internal/camera
    Still(ctx, deviceID string, fresh bool) (JPEG, error)
}
type Blocks interface {         // internal/serverhttp, signed in as slackbot (0.13.0)
    Blocked(ctx, printer string) ([]string, error)          // account ids a block on it names
    Block(ctx, printer string, a Account) (wrote bool, err error) // 201 → true, 200 → false. Never an admin
    Unblock(ctx, printer, id string) error                  // 204 either way
}
type PrinterLister interface {  // internal/connect's fleet, for pinning rules (0.15.0)
    Printers(ctx) ([]Printer, error)
}
type Senders interface {        // internal/serverhttp, signed in as slackbot (0.11.0)
    Instruction(ctx, commandID string) (Instruction, error) // its account ("" when none sent it), when, and whether it was refused
}
type Transfers interface {      // internal/serverhttp, signed in as slackbot (0.17.0)
    Running(ctx) ([]Transfer, error)                        // the files on their way, and who began each
}
```

**Access policy.** An account needs one authorization, `verify.authorization`, and
`internal/verify` decides `Qualifies` from it. A printer that needs another is a domain
rule over `Membership.Authorizations`, from the `printer_authorizations` setting
(0.14.0, `internal/domain/printerauth.go`). Draft 5 planned an `access_rules` setting
with an operator grant per printer. That was dropped, because a grant only adds and
cannot narrow an org operator (see "Printers that need another authorization").

### What runs

One `errgroup`, cancelled by `plugin.shutdown`, SIGTERM or SIGINT.

| goroutine | does |
|---|---|
| wire | `conn.Serve`. Its handlers return quickly, never wait on the network, and never hold a lock across I/O |
| events | the subscription. It hands each batch to the reducer through a bounded channel. If the channel is full it drops the batch and asks for a resync |
| reducer | owns notification state and turns events and rebuilds into messages |
| slack socket | connects, reconnects, acknowledges at once, and dispatches commands |
| poster | the single outbound queue, at about one message a second per channel |
| commands | one goroutine per command, at most 8 at once, each with a timeout. Account work is handed to the writer |
| account writer | **the only code that changes accounts.** It works through the journal one entry at a time |
| blocks | a minute after a start and then once a day: pins each rule to its printer, and keeps every printer's blocks in step with its lock, its rule and the account list. Between, every 5 minutes while a printer is locked, the locked printers alone, which also finishes a lock or an unlock a crash cut short. Reads the account list only when a printer needs it, stops after 2 minutes, and holds the writer's lock (0.13.0; rules 0.15.0; cadence 0.16.0) |
| sweep | looks every hour: a full pass every `sweep_interval`, rechecks, deletions. It reads the member pages without the writer's lock, then takes it to apply |

**On shutdown:** flush the state file (its times are otherwise written every 10 minutes), close the
Slack connection within at most 2 s, and return. All of it fits in the host's 5 s.
There is no "stopping" message: a settings edit restarts the module, so it would post
on every edit. The start message after a gap says the same, and only when it matters.

## Slack

**The app** is owned by the user, and created from `slack/app-manifest.yaml` in this
repository:
- Socket Mode on, interactivity on, one slash command (`/prusaconnect`), and no event
  subscriptions.
- Bot scopes: `commands`, `chat:write`, `files:write`, `users:read`,
  `users.profile:read` and `im:write`.
- The bot token and the app token are each their own `secret` option.
- The bot is invited to #bots.

**Every payload is checked first.** One from another workspace is refused (the bot learns its own `team_id` from `auth.test`, so there is no setting for it),
and so is a guest, unless `allow_guests` is set.

**Who is a member, for reading.** One of these must hold, in this order:
1. the Slack user has a member account that is on
2. the Slack user is a linked admin
3. they qualify now (the answer is cached for 10 minutes, as long as denhac's own cache)

**Commands.** One table in `internal/domain/commands.go` holds each command's words,
who may run it, its help text and its heading. `help` and a completeness test come from it.
`help` groups the commands under headings, and lists the admin commands only for a
linked admin the server confirms (0.6.0).

| command | who | answer |
|---|---|---|
| `help` | anyone | ephemeral |
| `whoami` (also `refresh`) | anyone | ephemeral: the account, its state, whether you qualify (and why not), and each authorization a printer rule names. It reads the member page again, and records an authorization the page now lists (0.14.0) |
| `signup` | qualifies | a modal: "creating your account…", then the username and password, once. A person whose account lapsed gets it turned back on instead, with their old password |
| `password` | qualifies, has a member account, not suspended | a modal with the new password. It warns that every session and app pairing ended. It also turns back on an account that was off because membership had lapsed |
| `status` | members | a window with a box for each printer and its state (checkboxes up to 10, a menu that picks several past that). The ticked printers' status replaces the list in the window, or, with "Post the answer in #bots" ticked, is posted there (0.7.0). That box starts ticked (0.18.1). Each printer is a card since 0.17.2: a dot, its name and state, then a line for each detail. A print's says whose it is, as its start post does but by display name and never as a mention (0.17.3). A status posted in #bots is followed there by a fresh still from each ticked printer that has a camera, and the window says which could not be had (0.18.0). That replaced `snap`, which posted the pictures alone (0.8.0 to 0.17.3). Typed `status <printer>` and `--here` still answer at once |
| `jobs` | members | a window with a box for each printer, even one alone; the ticked printers' last 10 prints replace the list in the window (0.9.0). Typed `jobs <printer>` still answers at once |
| `link` / `link <code>` | anyone with a Connect account | proves which Connect account is yours (see "Linking") |
| `suspend <@user\|username> [reason]` | admins | confirm, then suspend. With no argument, it lists the suspensions |
| `unsuspend <@user\|username>` | admins | confirm, then lift |
| `lookup <@user\|username\|member code>` | admins | ephemeral: the member record behind any of the three (see "Lookup") |
| `lock [printer] [reason]` | admins | confirm, then lock: only admins can use the printer (see "Locking printers"). Alone, a window with a box for each printer, which is what the admin menu opens |
| `unlock [printer]` | admins | confirm, then unlock. Alone, a window with a box for each locked printer |
| `bot` | anyone | the module's health |

**The menu (0.12.0).** `/prusaconnect` alone opens a window, `internal/domain/menu.go`:
- **Its choices** are radio buttons, one for each command the person may run there,
  from the same table as help. The printer commands are listed only in #bots. An admin
  gets "Admin commands…", which opens the admin commands as a page of their own, since
  Slack draws at most 10 radio buttons. A test holds each page to 10.
- **A command that takes words** asks for them on a second page, from the command's
  `Asks`. A person is a Slack user picker (it arrives as a mention), or a username or
  member code typed. Then a reason, a code, or a choice (`backup`: make one, or list).
  The page builds the same text a person would type, and runs it through the same path,
  with the same checks.
- **The command answers in the menu's window.** A message becomes the window's
  content. A command's own window (the printer pickers, signup, password) replaces
  the menu. A button in that window answers in the window too: a click inside a window
  carries the window's id.
- **When the window cannot open** (no trigger), `/prusaconnect` alone answers help, as
  before. When it was closed meanwhile, the answer goes as a direct message, never with
  a password in it.

**Answers.**
- Command answers go through `response_url`; answers to the menu go into its window.
- **Passwords appear only in modals**, in a text box since 0.17.1: the Slack app on an
  iPhone lets nobody select a modal's plain text, but does let them copy from a box.
  - Slack asks for a submit on a modal with a box, so "Done" closes it. The submit
    carries what the boxes hold, the password with it. `Runner.dispatch` acknowledges it
    empty, which closes the modal, before anything reads or logs it.
  - The boxes' ids are used by no other modal. When one modal replaces another, Slack
    keeps what a box of the same id held.
- If the person closed the modal before the password arrived, the bot answers
  ephemerally, without the password: "run `password` to get a new one".
- `internal/slack/render.go` alone turns `domain.Message` into Block Kit, and golden
  files hold the JSON for every kind.

## Status to #bots

| signal | message | rules |
|---|---|---|
| a print starts | "▶ **MK4S-1** started `bracket.bgcode`, about 2 h 10 min", then "Started by @someone" | one top-level message per `job_id`. The byline is [who started it](#who-started-a-print-0110), or [who sent the file](#who-sent-a-file-0170), when the bot can tell |
| a print ends | "✅ finished / ❌ failed / ⏹ cancelled in 2 h 04 min, 31 g", with a still | a thread reply, and the parent is updated. If there is no parent, a new message |
| the printer needs a person (`awaiting_operator`, or an attention state in `device.state.changed`) | "⚠ **MK4S-1** needs a person: *Filament runout*", with the dialog text | only the reasons in `notify.issue_reasons`, after 30 s; cleared in the thread |
| the printer drops off **mid-print** | "MK4S-1 went offline during a print" / "is back" | only while a job is open, after 2 min |
| the module started | "Bot 0.1.0 started on prusa-connect 0.1.0-beta.2. Not running from 14:02 to 14:31" | only after a gap of more than 2 min or a version change. A settings edit restarts the module silently |

The rules live in `internal/domain/notify.go`, a reducer that does no I/O: events, fleet
snapshots and the clock go in, and posts, replies and updates come out. The setting
`issue_reasons` (default `["awaiting_operator"]`) says which issue reasons mean "needs a
person". A per-signal on/off switch is left out until someone asks for one.

### Who started a print (0.11.0)

The start post ends with "Started by @someone", and keeps it when the outcome replaces
the post.
- `device.job.started` carries the `command_id` of the instruction that started the
  print. A print started at the printer's own screen has none; see
  [who sent a file](#who-sent-a-file-0170).
- Who sent an instruction is audit (`device.command.authorized`), which takes
  `view_audit` on the printer: a device manager or an admin. The module itself holds
  only `observe`. So the bot reads the command record over HTTP as `slackbot`,
  `GET /api/v1/commands/{id}`, which answers `auth_type` `user` and the account's id.
- The account becomes a Slack user through the bot's records: the member it was made
  or claimed for, or the admin who linked it. Otherwise the post names the account's
  username. The name is kept in the print's thread in the state file.
- The lookup has 5 seconds. A slow or failing server posts the start without the line,
  and the log says why. A print that began while the bot was not running has no event,
  so it names nobody.
- The mention notifies the person, which is the point: they hear their print started.
- **The instruction must have started this print** (0.17.0). The server holds an
  accepted start until the printer's next print (`printStarts` in
  `srv:internal/app/devicejobevents.go`), so one that never opened a print can turn up
  on somebody else's. The bot follows `device.command.requested`, which carries the
  file, and does not believe an instruction that was for another file, whose file was
  replaced since, or that is over 10 minutes older than the print. One it cannot compare
  is believed: an 8.3 short name, or one from before the bot started.

### Which file a print is of (0.17.0)

A printer names a new print before it names its file. The server keeps the file of the
print before until then (`forgetThePreviousReadings` in
`srv:internal/connector/xbuddy/jobrefresh.go` clears the figures and not the path), and
publishes `device.job.started` at its next flush, up to 2 s later. So the event can name
the file that printed before, in the post and in the search for whose it is.

The loop therefore reads the print again with `device.jobs` as it starts. A print under
the same file as the one before is looked at every second for 8 seconds, and is a
reprint if that does not change, so the post of a reprint comes 8 seconds late. When the
file cannot be read, the post goes out and only the server's instruction can name
anybody.

### Who sent a file (0.17.0)

The case: a member sends a file and prints it, the printer asks about the filament, they
back out, change it, and start the file from the printer's screen. The firmware numbers
the job before it asks, so the server publishes a first print with a `command_id`, ended
as cancelled, and then a second one with none.

`internal/domain/trail.go` remembers, per printer, folder and file name:

| what | from | the byline |
|---|---|---|
| who sent the file | `device.transfer.started`, then `GET /api/v1/transfers` as `slackbot` | "Uploaded by" |
| who last told the server to print it | `device.command.requested`, then `GET /api/v1/commands/{id}` when a print starts | "Print requested by" |

- **Order:** who started the print through the server, else who asked for it, else who
  sent it. Someone who both sent the file and asked for it is named for sending it.
- **The wording is what the bot knows.** Nobody can tell who stood at the screen, so it
  never says "Started by" for such a print.
- **The sender is read at once.** The event names no person, and the server keeps who
  began a transfer only while it runs: not in its history, and not in its log. The
  reader asks from its own goroutine as the event arrives, because the loop may be
  waiting for Slack. Events come within about a second. On the Pi a printer took 1.1 to
  3.4 s only to accept a file (2026-12-24), so the answer is in time. If it is not, the
  print names nobody and the log says so.
- **Who began a transfer is kept by the transfer's id,** which stays true however late
  the answer comes. Where a file is, only the events say.
- **A request ends** when a print of the file finishes, or the file is replaced. A
  cancelled or failed print keeps it, because that is the case this is for. One the
  printer or the server refused counts for nothing.
- **A print takes what was known as it started** (`Known`), not what is known when the
  loop comes to post it.
- **No name is better than the wrong one,** because the post mentions the person. These
  drop a name:
  - a new transfer to the same place, even if the bot never learns who sent it
  - a transfer that did not land, or one that landed whose start was missed (then every
    name on that printer)
  - missed events: the server says so, and the first batch after a start counts as one.
    What is on its way then is read again at once
  - a folder with a long name, which the printer reports by its 8.3 short name
- **Kept 24 hours, in memory only,** as the user chose (2026-12-24): long enough for a
  file sent in the evening and started in the morning. A restart forgets it.
- **Not covered:** a USB stick, and a file sent to the printer's own PrusaLink, which the
  server never sees. A stick with a file of the same name in the same folder as a recent
  upload is taken for that upload.

**Until phase 2 checks membership,** `status` and `jobs` answer only when typed in
#bots. Only members can see that channel.

### Rebuild (D6)

**When it runs:** on start, and on every `resync`.

**Steps:**
1. Start buffering incoming events.
2. Read the fleet:
   - `device.list` (names, presence, `Issues`, `Dialog`)
   - `device.jobs` for each printer
   - `device.job_history` from **the time of the last event applied**. That is not the
     heartbeat, which keeps moving during a resync without a restart.
3. Compare with the state file and post what changed:
   - an open thread whose job has ended gets its ending
   - a print that ran entirely during the gap gets one line
   - a print running now with no thread gets its start message
   - an open issue with no thread gets its message
   - an issue that has cleared gets its thread closed
4. Apply the buffered events.

**Deduplication uses natural keys:** `job_id` plus "started" or "settled", and printer
plus issue reason.

**State kept:** `last_applied` (the time of the last event applied), `last_alive`
(written every minute, for the start message), the last 200 `job_threads`, and
`open_issues`. The cursor lives in memory.

## Accounts

### The kinds of account

| kind | how it is recognised | the bot may |
|---|---|---|
| **admin** | holds the `admin` role, and was made so by hand | read it, and recognise its owner through `link`. Never change it. Each change re-reads the role first |
| **member** | created by the bot, or claimed through `link`, and recorded in the state file | everything below |
| **drift** | anything else: a non-admin account the bot neither made nor had claimed | log it once a day, and never change it. A lock blocks it on the locked printer, and a rule on a printer that needs another authorization, unless it is a viewer (0.13.0, 0.15.0) |

A member is keyed by its denhac member code. It records the Slack user, the account
id, the username, and how it arrived (`created` or `claimed`).

### A member account's states

| state | role | how it gets there | how it leaves |
|---|---|---|---|
| **on** | `operator` | `signup` or a claim. From lapsed, `signup` or `password` once the person qualifies again | lapsing, or an admin's `suspend` |
| **lapsed** | `viewer` | the sweep: two failed checks at least 20 h apart | `signup` or `password` when the person qualifies again. **Deleted after 90 days** in this state |
| **suspended** | `viewer` | an admin's `suspend` | only an admin's `unsuspend` |
| **on, admin** | `admin` | an admin's `admin`, from **on** (0.5.0) | `unadmin` to **on**; `suspend` or lapsing to those states, which ends the admin |

**Off is not locked out.**
- A `viewer` can still sign in and see printers, cameras and stored files, but can
  send no command.
- Their sessions, API tokens and app pairings stay, now with viewer rights only.
- The password is never changed by turning an account off or on.

- A suspension is kept by member code and wins over everything else. While it holds,
  `signup`, `password` and claiming through `link` are all refused, even when denhac
  shows ACTIVE.
- If a suspended person also lapses, the account is deleted after 90 days, but the
  suspension record stays. Signing up again when they rejoin is refused until an admin
  lifts it.
- `unsuspend` returns the account to **on** if the person qualifies, and to **lapsed**
  if not.

### Checking membership (`internal/verify`)

1. Read the Slack profile through `Directory`.
   - Labels are resolved to field ids once, through `team.profile.get`, and the
     result is logged.
   - "Member" (`verify.member_field`) must be `Yes`.
2. Read the code from "Member Code URL" (`verify.code_field`).
   - It must match `https://denhac.org/member/<code>`, where the code is 2 to 16
     letters or digits.
   - **The bot builds the URL itself from the code.** It never fetches the profile's
     link as written.
3. `GET https://denhac.org/member/<code>`, with a 15 s timeout, at most 1 MiB, no
   redirects off denhac.org, and requests paced at least 2 s apart.
4. Parse it with `golang.org/x/net/html`. Find `div.page-content`, then read the list
   under "User Information" and the list under "Active Authorizations".
5. The result:

   | the page | means |
   |---|---|
   | 200, `Membership Status` is `ACTIVE`, and "3D Printer User" is listed | qualifies |
   | 200 with another status, or without the authorization, or a 404 | does not qualify |
   | anything else, including a page whose blocks cannot be found | **cannot tell**. It is an error, never a "no" |

   The page's other authorizations do not decide the account. The ones a printer rule
   names are recorded on the member's record (0.14.0; see "Printers that need another
   authorization").
6. **One member code has one account.** The member code, not the Slack user or the
   name, is what an account belongs to. See "One account per member code" for what
   a second request does.

**The username** starts from denhac's Display Name: lowercase, `[a-z0-9._-]`, at most
32 characters. Member codes never appear in a username.
- **Free:** it is used, and the person is not asked.
- **Taken:** the signup modal says "**exampleuser** is taken" and offers a choice:
  - the next free numbered name (`exampleuser-2`, `exampleuser-3`, …), chosen by default, so
    one click accepts it
  - a name the person types
- **Empty after cleaning:** the modal asks the person to choose, suggesting their Slack
  username, cleaned the same way.
- **A typed name** follows the same rules. It is checked when the modal is submitted:
  the shape, at most 32 characters, not taken, not reserved. A refusal shows in the
  modal beside the field, and the person tries again.
- **Reserved names** are refused: `admin_username`, `admin`, `root`, `slackbot`, and any
  name starting with `admin`.
- The account's display name on the server is denhac's Display Name as written.
- The member record keeps `based_on`, the denhac Display Name the username came from.
  A rename (below) is noticed when denhac's name differs from `based_on`, not from
  the username, so a name the person chose is not mistaken for a rename.

Tests are table tests over saved copies of the page in `testdata/denhac/`: active,
inactive, no authorization, 404, and a changed layout.

### Signup

`/prusaconnect signup`:
1. A modal opens at once.
2. **Check membership** and any suspension. If the person does not qualify or is
   suspended, show why. If their member code already has an account, follow "One
   account per member code" below.
3. **Write the journal entry:** `{op: signup, slack, code, username, at}`.
4. Call create with role `operator` and a password of three words drawn with `crypto/rand`
   from the module's own list of 1,138 short words, such as `maple-river-lantern` (about
   30 bits, 0.6.0). The server has no "change at next sign-in" flag, so the window asks
   the person to change it, with a link to the web app's account page
   (`<public_url>/settings/account`). The sign-in is rate limited and the server is
   reached only on the space's network.
   - A 409 (someone took the name between the modal and the submit) reopens the
     choice in the modal, with the next free numbered name chosen.
5. Store the member record, and close the entry.
6. Show the username and password in the modal, once, in boxes they can be copied from.
   Log an audit line without the password.

**After a crash**, the entry is finished on start:
- An account with that exact username, created no earlier than the entry, holding
  `operator` and belonging to nobody, is taken as the bot's own. The person is told to
  run `password` when they next use the bot.
- Anything else is logged. **No account is ever adopted because of its name.**

### One account per member code

Each member code has at most one member account. The server has **no rename call**
(beta.2: list, create, delete, password, role). So a new username can only come from
a new account, and the old one is then deleted. Everything here happens **on
request**, in `signup`; nothing renames or replaces an account by itself.

When `signup` finds the member code already has an account:

| the case | what happens |
|---|---|
| Same Slack user, and the username denhac's Display Name gives is the account's username | nothing changes. If the account lapsed, it is turned back on (role `operator`, password unchanged). Otherwise: "You already have **name**. Use `password` to reset it" |
| Same Slack user, and the **Display Name changed** (it differs from `based_on`) | the modal asks: "Your denhac name is now **new**. Replace your account **old** with a new one?" It says the old account and its sign-ins end, and that prints it made stay recorded under the old name. With confirm, the account is **replaced**, and the new username is chosen as for any signup, including the choice when it is taken. Without it, nothing changes |
| **Another Slack user** with the same member code | **refused**, and the account is left alone. Member codes are unique to one person (user, 2026-11-25), so this is a fault in the member data: it is logged, and the person is told to ask an admin |

**Replacing an account, through the writer:**
1. Write the journal entry `{op: replace, code, old account id, new username, slack}`.
2. Create the new account with role `operator` and a new password.
3. Move the member record to the new account id (and to the new Slack user, if it
   changed).
4. Delete the old account. Its sessions, tokens and pairings end with it.
5. Close the entry, then show the new username and password in the modal, once.

**Rules:**
- A suspended member code is never replaced. The suspension holds, and `signup` is
  refused.
- An account holding `admin` is never deleted, even when it shares the code. That is
  reported in the log instead.
- After a crash, an open entry is finished on start:
  - a new account that exists gets the member record
  - the old account is then deleted
  - so the member never ends with no account, and is never left with two
- The rate limit counts a replacement as one signup.

The cost of a replacement: print history and audit lines on the server stay with the
old, deleted account id, and the person signs in with the new name and password.

### Password reset

`/prusaconnect password`:
1. Check membership again, and refuse if suspended.
2. The person must have a member account.
3. Write the journal entry.
   - If the account is lapsed, set the role to `operator` first.
   - Then set the password. A 5xx is retried, because the server may already have
     changed the password while old sessions still live.
4. Show the new password in the modal, in a box as at signup, and log an audit line.

At most 3 signups and resets per person per 24 h, with the counters kept in the state
file.

### Linking

One flow does two jobs: it lets an admin be recognised, and it lets a member claim an
account that was there before the bot.

1. `/prusaconnect link`. The bot DMs a link to the module route
   `GET {public_url}/api/v1/modules/<namespace>/link?for=<nonce>`. The nonce is
   single-use, lasts 10 minutes, and is bound to that Slack user.
2. Opened in a browser signed in to Connect, the page accepts `user:` principals only.
   It shows a one-time code and says: "This links Slack user **@member** to Connect
   account **member**. Enter it only if you are @member."
3. `/prusaconnect link <code>`. It is accepted only from that Slack user, with at most
   5 wrong tries, and confirmed with a button. Then:
   - **An admin account** is stored as an admin link. It is used only so the bot can
     ask `access.check` before each admin action.
   - **A non-admin account**: the person must qualify, their member code must not be
     suspended, and the account must belong to nobody else. It becomes a member
     (`claimed`), and its role is set to `operator`.

### Lookup (admin only)

`/prusaconnect lookup <who>` finds a member from any one of the three handles and
shows the rest. It is for an admin who knows a person by one name and needs another:
"who is this account?", "which account is this member code?", or "what is this Slack
user called on the printer server?".

- `<who>` is a Slack mention (`@someone`), a Connect username, or a member code. The bot
  tries them in that order.
- **It needs an admin**, checked with `access.check` like `suspend`.
- **It answers ephemerally**, to the admin alone, and is never posted to a channel.
- **It reads, and changes nothing.** It reads the state file, the account list on the
  server, and the Slack user's display name. It does not contact denhac.org; the last
  sweep's result is shown instead.
- **Every lookup is logged** (`component=audit`): who asked, and what they asked for.

The answer shows:
- the member code
- the Slack user: a mention, and their display name now
- the Connect username, and the account's display name and role on the server
- the state (on, lapsed since …, suspended by … for …), and how it arrived (created or
  claimed)
- `based_on`, the denhac name the username came from
- the last sweep check and its result

When the name belongs to no member, it says what the name is instead:
- an admin account
- drift (a non-admin account the bot does not hold)
- a suspension record without an account
- or nothing at all

### Making an admin (admin only, 0.5.0)

`admin <@user|username|member code>` makes a member's own account an admin.
- **Who:** a linked admin, checked with `access.check` at the command and again at
  the click. The button belongs to the admin who asked, and expires in 10 minutes.
- **Whom:** a member the bot looks after, whose account is an `operator` on the
  server now, who is neither suspended nor lapsed, and whose member page qualifies
  at the click. Never an admin made by hand, and never the bot's own account.
- **Steps:** a journal entry, then the role `admin`, then the record marks it
  `elevated` (when, and by which admin). The member's Slack user is linked as an
  admin, unless it is linked to an admin account already, so the admin commands work
  for them at once. On restart, an open entry is finished if the server holds the
  account as admin, and dropped if not.
- **It is a risk to weigh:** a hijacked Slack session of one admin can make others.
  The user chose a button over a confirmation signed in on the server (2026-11-25).
  Every one is an audit line.

**Taking it back.**
- `unadmin <who>`, confirmed with a button, sets the role `operator`, ends the
  elevation, and removes the admin link it made. It refuses an admin made by hand.
- **Turning the account off ends the admin.** `suspend`, a lapse and the sweep set
  `viewer` through `Unadmin`. Turned on again, it is an `operator`; only `admin`
  makes it an admin again.
- **Taken away by hand:** the sweep sees an elevated account that no longer holds
  admin, ends the elevation, and treats the role it found as usual.
- An elevated admin's password is never set by the bot: `password` says to change it
  in the web app.

### Suspension (admin only)

**Why it exists:** an admin may turn an account off for a safety issue before a ban is
assessed. The suspension holds even while denhac still shows the person ACTIVE. It is
never automatic; an admin runs it.

`suspend` is confirmed with a button and checked with `access.check`. Then it goes
through the writer:
1. Write the journal entry **and** the suspension record (member code, which admin,
   the reason, the time) before touching the server.
2. Set the role to `viewer`. Live sessions and tokens lose operator rights at once.
3. Close the entry. On restart, an open entry is carried out again from step 2, which
   does nothing if the role is already `viewer`.

The admin's answer confirms each step. An audit line is logged.

### Locking printers (admin only, 0.13.0)

**Why it exists:** an admin keeps a printer for a class or for maintenance (the user,
2026-12-17: "lock/unlock [printer name]", from the admin menu). While a printer is
locked, only admins can use it on the printer server.

**The mechanism is the server's own.** The server has no lock and no maintenance
state for a printer, and no HTTP route for groups or device groups. What it has is a
block (`srv:internal/authz/doc.go`): a tuple `device:<id>#blocked@<subject>`, written
with `POST /api/v1/grants/device/{id}`, that "removes the role layer entirely, so one
deny covers every action". It beats an org role (`srv:internal/authz/lockout_test.go`,
`TestABlockOnTheCallerIsRefusedEvenWhenAnOrgConfersTheirAccess`), so a member who is an
operator through the org loses the printer. A block confers nothing, so the bot's admin
account may write it for anyone it outranks (`mayRemove` in `srv:internal/authz/grant.go`),
and the graph is read on every request, so it holds at once for live sessions, app
tokens and slicers. The web app writes the same tuple from a printer's Printer tab.

**What a block does, plainly.** It takes away observe as well as operate: the person
no longer sees the printer, or its camera, in the web app. Nothing narrower exists. A
print running when the lock is written goes on. The printer's own screen, its USB
port, and its own web page if PrusaLink is on there, are outside the server, and a lock
does not reach them; a sign on the printer does.

**Who is blocked** (`lockable` in `internal/domain/locks.go`):
- every member account the bot looks after, in any state, so turning one on again
  needs no new block
- every other account that is not a viewer (drift operators)
- never an admin, never the bot's own account, and not a viewer the bot does not look
  after, such as a display's, which cannot print anyway

The adapter refuses an admin account and the bot's own as well, because the server
would let an admin block another admin.

**Steps.** `lock` is confirmed with a button and checked with `access.check` at the
command and at the click, like `suspend`. Then, under the writer's lock:
1. Write the lock record (printer id, name, admin, reason, time) to the state file.
2. Read the account list, which must hold the bot's own account, and the blocks on
   the printer.
3. Save the ids about to be blocked under `writing`, then write each block. A write
   answered 201 is the bot's, recorded under `blocked`. One answered 200, or a block
   the printer already had, was written by hand and is not. Since 0.15.0 `writing`
   and `blocked` are in the printer's own record (`accounts.blocks.<printer id>`),
   which a printer that needs another authorization shares; the lock keeps its
   `allowed`.
4. Post the lock in #bots ("Locked by" and the admin), so members know why the printer
   left their list. `status` shows it as "Locked for admins".

`unlock` marks the record `lifting`, withdraws every block under `blocked` that no rule
still wants, and drops the lock once that is done. A printer that needs another
authorization keeps the blocks of the accounts without it. A block written by hand
outlives any lock.

**Kept in step.** After each account change the bot makes (signup, claim, `admin`,
`unadmin`), and every 5 minutes while a lock exists, each lock is compared with the
account list and the printer's blocks:
- an account that should be blocked and is not gets a block: one signed up or claimed
  while locked, one no longer an admin, an operator made by hand
- a block of the bot's on an account that should not have one is withdrawn: one made
  an admin, one deleted (the server keeps a deleted account's grants)
- **a block of the bot's that is gone was lifted by hand** by an admin on the printer's
  page. It goes under `allowed` and is not written again until the unlock. That is how
  one person, such as a class's teacher, keeps a locked printer, with no Slack command.
  Every block of the bot's gone at once (two or more) is a server that lost them, such
  as a partial restore, and they are written again.
- ids under `writing` after a crash, or after a write that failed (it may have reached
  the server all the same, as one cut off by a timeout), are the bot's if the server
  holds them (0.16.0)

A failed call leaves the record, and the next look finishes it. A list without the
bot's own account changes nothing, because it would otherwise lift every block.

**The sweep's report** of grants written by hand on single printers leaves out the
bot's own blocks.

**Not built** (the user asked for the core only): a lock that ends by itself at a
time, and naming in Slack who keeps a locked printer.

### Printers that need another authorization (0.14.0 records, 0.15.0 blocks)

**Why it exists:** most printers need only the authorization an account needs, "3D
Printer User". Some printers, which are not on the server yet, also need "Multi Tool 3D
Printer User" (the user, 2026-12-20).

**Settled with the user (2026-12-20):**
- Members without the authorization are kept off those printers with **blocks**, as a
  lock does.
- An account still needs "3D Printer User". The second authorization only adds
  printers; on its own it gives no account.
- Which printers need it is **a setting on the Extensions page**,
  `printer_authorizations`.
- A member who has just been given it can run **`/prusaconnect refresh`**.
- **The sweep both adds and takes away.** A person's own request only adds. Taking away
  works as a lapse does: two checks at least 20 h apart.

**Why blocks.** The server cannot narrow an org role on one printer:
- "A device's effective role for a principal is the highest of its direct grant, the
  grants on every device_group above it, and the org role" (`srv:internal/authz/doc.go`,
  beta.4). A grant only adds. A member is an org operator, so a grant on one printer
  gives them nothing more, and cannot give them less.
- A block is the only deny, and it beats an org role (see "Locking printers").
- The graph has user groups (`group#member`) and device groups, but beta.4 publishes
  no way to write either. `/api/v1/grants/{object_type}/{object_id}` takes only `org`,
  `device` and `resource_kind` (`administrableTypes` in
  `srv:internal/transport/http/httpapi/grants.go`), and nothing else in the server
  writes those tuples.

| option | for | against |
|---|---|---|
| **A block for every account without the authorization** (chosen) | It works on beta.4. The lock code already writes, remembers and keeps blocks in step. One deny covers every action and every credential | Those members no longer see those printers, or their cameras, in the web app. Slack still shows them in #bots and `status` |
| Every member an org viewer, plus an operator grant per member per printer | Everyone keeps seeing every printer | Turning an account off becomes one call per printer instead of one role change (D9). Every new printer needs a grant for every member |
| Wait for group routes upstream (ask 5) | Grants by group, and everyone still sees the printers | Nothing can be enforced until upstream ships it |

**The setting.** `printer_authorizations` maps a printer's name or id to the
authorization it needs:

```json
{"XL Multi": "Multi Tool 3D Printer User"}
```

- A name lets an admin fill it in before the printer is on the server. A rule matches
  the printer's id first, then its name, ignoring case.
- Refused: an empty name or authorization, a printer named twice, and the
  authorization every account needs already (`verify.authorization`).
- Changing it restarts the module, like any setting.
- `bot` lists each rule, how many members hold its authorization, and "not on the
  server yet" for a printer the server does not have.
- **A name's risk is a rename.** A printer renamed on the server no longer matches its
  rule by name. So the rule is pinned to the id the name first matched: a rename lifts
  no block, and `bot` says to rename it in the setting too (0.15.0, below).

**What a member's record keeps** (`holds`, `internal/domain/printerauth.go`):
- Only the authorizations a rule names, each with the time it was first seen. Nothing
  else from the page is stored.
- **Any check adds one** that the page lists: `signup`, `password`, a claim through
  `link`, `whoami` (also `refresh`), and the sweep.
- **Only the sweep takes one away.** It does so on a second check without it, at least
  20 h after the first, as a lapse works. A check that lists it again clears the
  first. A page that cannot be read changes nothing. With a monthly `sweep_interval`,
  the second check is the recheck 20 h later, as for a lapse.
- **A breaker.** If a full pass checks at least 2 members who held an authorization,
  and the page of none of them lists it, nobody loses it. `bot` says so. That is a
  renamed authorization or a changed page, not everyone losing it at once.
- An authorization no rule names any more is forgotten at the member's next check.
- **The role never changes.** The membership alone decides on, lapsed and suspended.
- **`refresh` is another word for `whoami`,** which already reads the page again. A
  new command would not fit the menu, which is already full at 10 choices for an
  admin in #bots.

**Built in 0.14.0:** the setting, the records, `refresh`, and what `whoami`, `lookup` and
`bot` show. **Built in 0.15.0: blocking** (`internal/domain/blocks.go`).
- **One record of blocks per printer, shared with locks.** A printer can be locked and
  need an authorization at once, and both write the same tuple. So the bot keeps, per
  printer, `accounts.blocks.<printer id>`: the blocks it wrote (`blocked`), the ones
  being written (`writing`), the rule pinned to it (`rule`), and the rule's exceptions
  (`excepted`). A lock keeps only its own `allowed`. 0.13.0 and 0.14.0 kept `blocked` and
  `writing` on the lock; they move to the printer's record when the state is read.
- **Who is blocked on a printer:**
  - **Locked:** everyone in `lockable`, as before 0.15.0, except those an admin let
    through during the lock.
  - **Not locked, and a rule names it:** every account in `lockable` except the members
    who hold the authorization, and except the rule's exceptions. That is every member
    account without it, in any state, and every other account that is not a viewer
    (drift operators). An admin and the bot's own account are never blocked.
  - **Neither:** nobody. The bot withdraws the blocks it wrote there.
- **Exceptions by hand**, as with a lock: the bot leaves alone one of its blocks that an
  admin lifted on the printer's page. Lifted while the printer is locked, it lasts until
  the unlock, and then the rule blocks that account again if it lacks the
  authorization. Lifted while only the rule applies, it lasts while the rule names the
  printer.
- **Pinned to an id.** A rule that names a printer by name is pinned to the id that
  name first matched. It stays pinned while that printer is on the server, so a rename
  lifts no block, and `bot` says to rename it in the setting too. A rule that names an
  id needs no pin.
- **Not blocking before the holders are known.** A rule's authorization is enforced
  only once a full sweep has read every member's page for it (`sweep.recorded`). A rule
  naming an authorization that no full pass has read yet makes the sweep's next look a
  full pass, 2 minutes after a start (a settings change restarts the module), so the
  holders are known before anyone is blocked. **A pass counts only if it could read at
  least 9 pages in 10** (0.16.0): one that could not, such as during a denhac outage, or
  one the membership breaker held, is tried again at the next hourly look. With
  `sweep_interval` at `0`, a rule is enforced at once, and holders run `refresh`.
- **A rule that waits leaves its printer's blocks as they are** (0.16.0): none written
  and none lifted, until the sweep has read the pages. So renaming the authorization in
  the setting, or turning the sweep on, opens the printer to nobody in between. An
  unlock of such a printer waits too, and says so.
- **Kept in step** after each account change the bot makes, after a check that gives a
  member an authorization (`signup`, `password`, `refresh`), after each sweep (an
  authorization lost, an account deleted, a rule's first full pass), a minute after a
  start, and once a day (0.16.0; 0.15.0 looked every 5 minutes). Locked printers are
  still looked at every 5 minutes. So a change the bot did not make, such as an operator
  made by hand in the web app or a printer that newly matches a rule, can take up to a
  day to be blocked on a printer that only a rule holds. `refresh` lets a new holder
  through at once.
- **Before a lock or an unlock** changes why a printer is blocked, the bot brings the
  printer in step under the reason that held until then (0.16.0). A block an admin
  lifted by hand is so filed under the reason it was lifted for: lifted for the rule,
  it survives the lock and the unlock; lifted during a lock, it ends with the lock.
- **Without a trusted account list**, a printer that wants blocks is left as it is,
  since the list decides who is blocked. Lifting blocks nobody wants (a rule removed,
  an unlock) needs no list.
- **Without the fleet**, nothing about the rules changes, not even the pin of a rule
  whose printer name was edited, and blocking goes on by id. A fleet that lists no
  printer at all is not believed.
- **A printer gone from the bot's list is left as it is** (0.16.0). On beta.4 that is a
  printer retired, which keeps its grants (`srv:internal/transport/http/httpapi/devices.go`),
  or one the module may no longer see (`srv:internal/app/modulefleet.go`), not a
  deletion. The record is marked `gone`, its blocks stay and are not looked at, and
  `bot` says so. A printer registered again gets a new id; a rule naming it by name
  moves to the new id.
- **A rule that matches no printer** is warned about once a start, and again when the
  printers' names change, with the printers whose names share a word with it.
  `bot` names them too. The server names a new printer "<model> <serial>" by default
  (`displayName` in `srv:internal/app/devicerender.go`), so a rule written ahead of a
  printer usually needs its name set to match.
- `status` does not mark such a printer (it did until 0.17.2). `whoami` names the
  printers an authorization opens or keeps from the person, `bot` shows per rule the
  printer, the holders and the accounts blocked, and an unlock says, in its answer
  and in #bots, that members with the authorization can use the printer again.
- **`bot` lists every block the bot wrote** (0.16.0), per printer, with why (locked,
  or the authorization), the accounts let through by hand, and printers gone from its
  list. It says "none" when there are none.
- **`sweep_max_changes` at `0`** also holds back taking an authorization away
  (0.16.0): the pass reports it held, so "changes nothing and only reports" holds for
  the blocks that would follow.
- **Going back** to a release before 0.15.0 needs every printer unlocked and
  `printer_authorizations` emptied first, until the Blocks line of `bot` says "none".
  An older release ignores `accounts.blocks`, so it could lift none of them.

### The sweep

Built in 0.4.0 (`internal/domain/sweep.go`). It never reacts to Slack, and it sends
nobody a message. Every change is a log line (`component=audit`), and `bot` and
`GET /status` show what the last pass did.

**When.** The module looks an hour apart, starting a few minutes after it starts. A
look does only what is due, so most looks do nothing:
- **A full pass** every `sweep_interval` (default 24 h; `720h` for about monthly; `0`
  turns the sweep off). It reads every member's page. The time of the last full pass
  is in the state file, so a restart does not cause one.
- **A recheck** of each member with one failed check, or with an authorization its page
  stopped listing (0.14.0), 20 h after that check, whatever the interval. So with a monthly interval, a former member is still turned off a
  day after the first failure, not a month.
- **Deletions** that are due, and any journal entry a failed call left open.

**For each member read, by stored code:**
- **Cannot tell** (an error: denhac down, or a page whose layout changed) → nothing
  changes. It is counted in `bot`.
- **Qualifies** → any failed check is cleared, and the time is kept as `qualified`. A
  lapsed account is **not** turned back on here; that waits for the person's own
  `signup` or `password`.
- **Does not qualify** → the first and the latest failed check are kept.
  - Once they are at least 20 h apart, the account is turned **off** as lapsed:
    the record first, then the role `viewer`. If the call fails, the next pass sets
    the role.
- **The authorizations printer rules name** (0.14.0) are recorded from every page read.
  One the page no longer lists is taken away on the second check at least 20 h after
  the first. The role does not change. See "Printers that need another authorization".
- **Deleted** once lapsed for `delete_after` (default 90 days; `0` never deletes) and
  not qualifying at any check for as long. A member who renews and never runs
  `signup` keeps their viewer account. A suspension record stays.

**Limits.**
- At most `sweep_max_changes` (default 5) accounts turned off, and at most as many
  deleted, in any 24 h. The rest wait, oldest first. `0` changes nothing and only
  reports, for a first run on a new server.
- **A breaker:** a full pass of 4 or more members in which nobody qualifies counts no
  failure against anyone. That is a changed page or a renamed authorization, not a
  wave of lapses, and the log says so.
- A real wave of lapses drains over a few days.

**A trusted account list.** Every pass that changes anything reads the account list
first. It changes nothing if the list cannot be read, or does not hold the bot's own
account.

**The same full pass also:**
- logs **drift**: non-admin accounts the bot does not hold. A person claims one with
  `link`.
- logs hand-written grants on single printers for member accounts, read from
  `/api/v1/grants/subject/{subject}/direct`. It changes neither.
- takes in **changes made by hand** on member accounts:
  - deleted on the server: the record goes
  - promoted to `admin`: the account has left the bot's care. The record goes
  - demoted to `viewer` while on: kept as a suspension "by an admin on the server",
    which `unsuspend` lifts

**Every pass** sets back to `viewer` an account that is an `operator` while lapsed or
suspended, whether restored by hand or left by a call that failed.

**No journal for the sweep's own changes.** Each is written to the record before it
reaches the server, and the next pass puts the account in step with the record. A
member with an open journal entry (a signup, claim or suspension in progress) is
left alone until it is finished.

### The bot's admin account, plainly

- The bot uses one admin account (`admin_username`, default `slackbot`).
  - **It exists on the test server.** It was created on 2026-11-25 with the user's admin
    account, over loopback on the server's own machine.
  - Its password was generated on the Pi and is stored only there, in
    `/etc/prusa-connect-local-bot/admin_password` (root, mode 600). At install it is
    copied into the module's `admin_password` secret setting, and it never passes
    through a developer's machine.
  - `internal/accounts` signs in when needed, keeps the session until shortly before
    `expires_at` (7 days), and sends it as `Bearer`.
- **`server_url`.**
  - Default `http://127.0.0.1:8080`, for a server without a certificate.
  - On a server that serves HTTPS itself (the test server since 2026-12-13):
    - Use `https://<the name on the certificate>`, port 443.
    - Loopback does not work there. The certificate does not carry 127.0.0.1, and the
      bot has no setting for another TLS server name.
    - Port 8080 is then the printers' own listener, because printer firmware speaks TLS
      1.2 with one cipher suite. It answers only the printer routes.
    - The bot trusts what the machine's certificate store trusts. A self-signed
      certificate goes into that store; see operations.md, "When the server moves to
      HTTPS".
  - Plain `http` to anything but loopback is refused, and so are Tailscale addresses
    and `*.ts.net`.
- **This password is full control of the server.** So the bot limits itself:
  - Only `MakeAdmin` writes `admin`, only on a member's operator account, and only
    for a linked admin's confirmed `admin` command. Only `Unadmin` changes an
    account that holds admin, and the service calls it only for one it made admin.
    The bot never sets an admin's password, and never touches its own account.
  - Deletion happens only in the sweep, after 90 days lapsed.
  - It writes a block only for a linked admin's confirmed `lock`, or on a printer a
    `printer_authorizations` rule names for an account without the authorization;
    never on an admin account or its own. It withdraws only the blocks it wrote
    (0.13.0, 0.15.0).
  - Every change is journaled and logged, and the server logs every action of
    `slackbot`.
- **If sign-in fails** (401, or 429 `LOGIN_LIMITED`), account work stops. `bot` and every
  account command say so until sign-in works again.
- **To rotate the password:** reset it in the web app, then paste the new one on the
  Extensions page.
- **Upstream could remove this password** with a wire capability for account
  administration, approved by the operator like `list_people`. If it arrives, only
  `internal/accounts` changes.

## Camera stills

The user chose the server's own cameras as the source (2026-11-25), with a printer's Pi
as an optional override.

**From the server (the default):**
- `internal/serverhttp` signs in as `slackbot` and reads `GET /api/v1/cameras`. Each
  camera's `device_id` says which printer it watches, so nothing is configured per
  printer. The list is read again every 5 minutes, and at once after a 404.
- A picture is `GET /api/v1/cameras/{camera}/snapshot`, the newest frame the camera's Pi
  pushed, normally at most about 15 s old.
- **Its limits:**
  - There is no fresher one to wait for.
  - A picture more than 10 minutes old is not posted. Live view pauses the pushes,
    and the bot says the camera has no recent picture.
  - A 204 means no picture yet.
  - With no `admin_password`, this source is off.

**From a Pi (an override, per printer):**
- The `cameras` setting maps a printer to its Pi's still address, such as
  `{"<printer id>": "http://<Pi LAN address>:8555/v1/cameras/cam0/still"}`. That Pi
  is then asked first, and the server is asked if it fails.
- A status posted in #bots asks with `wait=10&max_age=30`, so it gets a fresh picture,
  and a print's end asks with `max_age=60`. The printers' cameras are asked all at once,
  and 20 s bounds taking and posting them all (0.18.0), inside the 25 s an answer may
  take.
- **The guard is applied when the connection is made,** in `net.Dialer.Control`:
  private addresses only, never `100.64.0.0/10` or `fd7a:115c:a1e0::/48`, no redirects,
  at most 8 MiB, and a 15 s timeout.

## The manifest (sketch)

```yaml
kind: sink
name: slack-bot
version: 0.1.0
license: MIT
summary: Posts printer status to Slack and gives denhac members their accounts.
contract_major: 1
openapi: openapi.json
require:
  core: ">=0.1.0-beta.2 <0.2.0"
  core-device.list: "*"
  core-device.jobs: "*"
  core-device.job_history: "*"
  core-bus.subscribe: "*"
  core-access.check: "*"
permissions: [observe]
checks: [configure_resource]
check_absent_people: true
needs:
  data: true
  memory_mib: 96            # measured in phase 0
egress:
  - {host: slack.com, why: "Slack Web API and opening Socket Mode.", sends: "Status, answers, stills."}
  - {host: "*.slack.com", why: "The Socket Mode WebSocket and file uploads.", sends: "Acknowledgements and stills."}
  - {host: denhac.org, why: "Reads a member's public status page.", sends: "The member code."}
  - {option: server_url, ports: [443, 8080], why: "Signs in as the bot's account to manage member accounts.", sends: "The bot's password, account changes."}
options:   # all optional: the module idles, reporting what is missing, until set
  - {key: slack_bot_token, type: secret, default: "", summary: "Bot token, xoxb-…"}
  - {key: slack_app_token, type: secret, default: "", summary: "App token for Socket Mode, xapp-…"}
  - {key: status_channel, type: string, default: "", summary: "Channel ID of #bots"}
  - {key: public_url, type: url, default: "", summary: "Where people open Connect (no Tailscale address)"}
  - {key: server_url, type: url, default: "http://127.0.0.1:8080", summary: "Where the bot signs in"}
  - {key: admin_username, type: string, default: "slackbot", summary: "The bot's admin account"}
  - {key: admin_password, type: secret, default: "", summary: "Its password. Empty turns account features off"}
  - {key: allow_guests, type: bool, default: "false", summary: "Accept commands from Slack guests"}
  - {key: verify, type: object, default: '{"member_field":"Member","code_field":"Member Code URL","member_url":"https://denhac.org/member/"}', summary: "Where the membership facts are"}
  - {key: printer_authorizations, type: object, default: "{}", summary: "Printers that need a further authorization, by name or id (0.14.0)"}
  - {key: sweep_interval, type: duration, default: "24h", summary: "How often every member is checked"}
  - {key: sweep_max_changes, type: int, default: "5", summary: "Most accounts turned off, and most deleted, in any 24 hours"}
  - {key: delete_after, type: duration, default: "2160h", summary: "How long an account stays lapsed before it is deleted (90 days)"}
  - {key: cameras, type: object, default: "{}", summary: "Printer id to Pi camera still address"}
  - {key: notify, type: object, default: "{}", summary: "Per signal: on/off; issue_reasons"}
```

Routes: `GET /link` (the code page) and `GET /status` (health). Both need
`view_resource`.

**The namespace** comes from the module path `github.com/denhac/prusa-connect-local-bot`,
which gives `com.github.aux.denhac.prusa-connect-local-bot`. It must be fixed before
the first install. Changing it later means a reinstall and a new data directory.

## State

`<data dir>/state.json` is rewritten through a temporary file, synced, then renamed.
To spare the SD card (0.10.0), the status loop writes what matters for posting
(threads, open issues, the version) at once, but its two times (`last_alive`,
`last_applied`) at most every 10 minutes and when it stops. A save that would write
what the file holds writes nothing. Beside it, `audit.log` (`internal/auditlog`) keeps
the `component=audit` lines over a reboot, since the Pi's journal is in memory only.
It is appended, never synced line by line, and moves to `audit.log.1` at 1 MB.
Backups are the server's own (`prusa-connect backup create`, or `/prusaconnect
backup`), which take the whole data directory; docs/operations.md, "Backups". Two owners write it, the status loop and the account service. Each saves
only its own part (`status` and `accounts`), encoded while that owner holds its own
lock, so neither can race the other. Since 0.3.0 the file is schema 2:
`{"schema": 2, "status": {…}, "accounts": {…}}`. Schema 1 (0.2.x, with the status
fields at the top level) is read and converted.

```json
{
  "schema": 1,
  "last_alive": "…", "last_applied": "…",
  "members": {"ABCD": {"slack": "U012ABC", "account_id": "…", "username": "exampleuser",
              "via": "created", "based_on": "Example User", "since": "…", "state": "on",
              "failed_checks": ["…"], "lapsed_at": null,
              "holds": {"Multi Tool 3D Printer User": {"since": "…"}}}},
  "suspensions": {"ABCD": {"by": "U0ADMIN", "reason": "…", "at": "…"}},
  "locks": {"<printer id>": {"name": "MK4S Blue", "by": "U0ADMIN", "by_name": "…", "reason": "…",
            "at": "…", "allowed": {}}},
  "blocks": {"<printer id>": {"name": "XL Multi", "blocked": {"<account id>": "exampleuser"},
             "rule": {"printer": "XL Multi", "authorization": "Multi Tool 3D Printer User"},
             "excepted": {}}},
  "sweep": {"last": "…", "recorded": ["Multi Tool 3D Printer User"]},
  "admins": {"U0ADMIN": {"subject": "user:…", "linked": "…"}},
  "journal": [{"id": "…", "op": "suspend", "account_id": "…", "step": 1, "at": "…"}],
  "job_threads": {"<job id>": {"channel": "C…", "ts": "…", "posted": ["started"]}},
  "open_issues": {"<device>/<reason>": {"ts": "…"}}
}
```

- `schema` is one number. An unknown number stops the start with a clear error, and
  there are no migrations until one is needed.
- Nonces and link codes stay in memory.
- **The members, suspensions and journal are what matter.**
  - `docs/operations.md` says how to back up the file.
  - If it is lost, the server still holds every account's role. Members claim their
    accounts again with `link`, which proves ownership by signing in.
  - **Suspensions would be lost**, so the backup matters.
    - A suspended account is a `viewer`, like a lapsed one, and the server cannot
      tell them apart.
    - So after a loss, a suspended person who still qualifies could claim their
      account back to `operator` through `link`.
    - After restoring from an older copy or starting empty, an admin re-runs any
      suspension they still want.

## Failures and how they show

| failure | behaviour | where it shows |
|---|---|---|
| Not configured | the module runs idle, listing the missing settings | `/status`, `bot`, the log |
| Slack unreachable | reconnect with backoff up to 5 min; at most 500 queued messages | `/status`, the log |
| Resync, or the subscription ends | rebuild, then subscribe again | the log |
| The bot cannot sign in | account work stops | `bot`, every account command, the log |
| `SESSION_REQUIRED` or another problem code | the code and `trace_id` in the answer and the log | the answer, the log |
| denhac is down or its page changed | "cannot tell": signup and reset say "try later", and the sweep changes nothing | `bot`, the log |
| The sweep hits its limit | the rest wait for the next sweep | `bot`, the log |
| Camera 503 or timeout | the message without a picture | the log |

`GET /status` answers:
- the version and the SDK version
- Slack's state and the last event's time
- the queue depth
- whether account features are on, the last sign-in result, and the last sweep's
  counts
- open journal entries and missing settings

`bot` shows the same in Slack.

Logs go to stderr, which lands in the server's journal (`journalctl -u prusa-connect`),
in `slog` text with `component=`. Account actions are `component=audit`. Secrets print
as `[redacted]`, and a test checks this.

## Security

| threat | answer |
|---|---|
| A Slack token leaks | secret options, never logged, least scopes |
| Another workspace, or a guest | `team_id` checked on every payload; guests refused by default |
| A non-member reads printer status or stills | read commands answer members only, and post only in #bots |
| Someone claims membership they lack | denhac's software sets the fields, not the member. The bot reads them from Slack, builds the URL itself, and reads denhac's own page. One code belongs to one Slack user |
| A taken-over Slack account of a member | it can reset only its own member account, and every reset is logged. There is no daily limit (removed in 0.6.0 at the user's word). Never an admin account |
| A broken denhac page or a Slack outage | "cannot tell" never turns anyone off. Turning off needs two failed checks 20 h apart, at most 5 accounts in any 24 h, and a full pass in which somebody qualifies |
| A fake admin | admin actions need a link made through a Connect sign-in, and a check with the server every time |
| Member codes and Slack identities seen by the wrong person | only `lookup` shows them, only to a confirmed admin, only ephemerally; every lookup is logged |
| Phishing a link code | a nonce binds it to one Slack user, both sides name whom it links, wrong tries are limited, and it expires in 10 min |
| The bot's password leaks | it is full control of the server: a dedicated account, a secret, loopback or TLS only, rotated in the web app |
| A password is seen | shown once, in a modal, to its owner. Never in history or the logs. What "Done" sends back is dropped unread |
| The `cameras` or `verify` settings point somewhere bad | cameras are checked when the connection is made. denhac addresses are built from a parsed code, with no redirects off-site |

## Maintainability

- **Each outside system is one package.** `docs/compat.md` lists what each relies on:
  - the server's wire methods, events, routes, fields and problem codes
  - Slack's methods, scopes and payloads
  - the Pi camera API's routes and codes
  - denhac's two profile fields and the page markup

  It is updated in the same commit as the code.
- **Upgrading the server** (`docs/upgrading.md`):
  1. Read the release's `[sdk]` and auth changelog lines.
  2. Bump the SDK `require` and `require.core`, then run `make test`.
  3. Run `make compat-live SERVER=…`, which checks the live `/openapi.json` and event
     vocabulary against `compat.md`. `testdata/server/<version>/` holds the offline
     copy.
  4. Release, update from the Extensions page, and run the smoke checklist.
- **When denhac.org changes:** the bot says "cannot tell". Save the new page into
  `testdata/denhac/`, fix the parser and release. Only `internal/verify` changes.
- **Dependencies:** the SDK, `slack-go/slack`, `golang.org/x/net` and
  `golang.org/x/sync`. Versions are exact, `govulncheck` runs in CI, and each
  dependency has its reason written in the README.
- **Conventions:**
  - Errors are turned into domain errors at the adapter.
  - `internal/domain` does no I/O.
  - There is no package-level state.
- **Reference:** upstream's `extensions/simple-queue`, for its cursor handling, its
  `require` list and its `internal/hostfake` test host.

## Testing

| level | what | how |
|---|---|---|
| domain | the command table, policy, access rules, the notification reducer (delays, rebuild, natural keys), the account states (signup, crash recovery, suspension, lapsing, the 90 days, the sweep limits, changes made by hand) | table tests with a fake clock and fake ports |
| rendering | every message and modal | golden Block Kit JSON |
| `verify` | Slack fields by label, code parsing, page parsing, 404, cannot-tell | saved profiles and saved pages |
| `connect` | real envelopes, resync and rebuild, `access.check` | recorded envelopes over a fake host like upstream's `hostfake` |
| `accounts` | sign-in, the bearer session, renewal, each call, retrying a 5xx reset, refusing admin accounts, problem documents | `httptest` with recorded bodies, plus the OpenAPI check |
| `slack` | acknowledging within 3 s, reconnect, 429, modals, upload, team and guest checks | a fake WebSocket and Web API |
| `camera` | 200, 503, timeout, a public or Tailscale address, a redirect | `httptest` |
| boundaries | the package table | `internal/arch` import test |
| whole module | install, events, commands, the sweep | the test server's printers, the Slack app, a member who may sign up. Checklist in `docs/testing.md`. `make demo` (simulated printers) is not built |

CI runs `go test -race`, a pinned `golangci-lint`, `govulncheck`, the arch test, and
release builds for `linux/arm64` and `linux/amd64`.

## Build, release and deploy

- **Toolchain:** the Go the SDK declares, the official build from go.dev: 1.27.5 since
  the beta.4 SDK (module 0.12.3), 1.26.11 before.
- `make release` writes `bin/release/<version>/` and a `.tar.gz` of it. The directory
  holds `module.yaml`, `openapi.json`, `slack-bot_linux_arm64`, `slack-bot_linux_amd64`
  (`CGO_ENABLED=0 go build -trimpath`) and `checksums.txt`.
- **Once, with a server restart at a quiet time:** add `core.modules_local` naming
  `/var/lib/prusa-connect/modules-local/slack-bot` to the server's config.
- **Every install and update after that, with no restart:**
  1. `deploy/deploy.sh push HOST` copies a release there over SSH. It signs in with an
     SSH key, or with the sister project's `SSHPASS` and `PI_SUDO_PASSWORD`
     variables. With a key it asks for the sudo password in the terminal when sudo
     needs one. It takes a known-hosts file of its own.
  2. An admin clicks Install or Update on the Extensions page, approves the requests,
     and enters the settings.
  3. The server keeps the previous release and rolls back by itself if the new one is
     not ready within a minute.
- `deploy/deploy.sh status HOST` reads the module's journal lines. Downgrading from the
  Extensions page is tested in phase 0.

## Phases and milestones

The user commits at each milestone after reviewing it.

| phase | scope | done when (milestone) |
|---|---|---|
| — | this design | the user has reviewed `docs/design.md` |
| 0 | Done already: the Pi on beta.2, the `slackbot` account, the bearer-session check, and Go 1.26.11. Still to do: `core.modules_local` on the Pi (one restart), and the Slack app, which the user creates from its manifest. Then: Go module, skeleton, settings, idle-until-configured, Socket Mode, `help`, `bot`, `/status`, `make release`, `deploy.sh push` | the module is ready on the Pi and answers `bot`, and a server restart brings it back. Memory is measured. Checked: `access.check` on auth, the Slack facts, an Extensions-page downgrade |
| 1 | Status: the reducer, rebuild, every signal, threads, stills; `status`, `jobs` and `snap` (gone since 0.18.0) | a real print posts its start and end with a still, and a server restart mid-print posts nothing twice |
| 2 | Accounts: `internal/verify` (denhac), `internal/accounts`, the writer and journal, `signup`, `password`, `whoami`, `link`, `suspend`/`unsuspend` | a real member signs up and resets, and a non-member is refused with the reason. A suspended member stays refused while denhac says ACTIVE. A crash in each operation recovers. No password in history or the logs |
| 3 | The sweep: lapsing with two checks, deleting after 90 days, the limits, drift, changes made by hand | a former member's account turns `viewer` after two sweeps and is deleted after `delete_after` (tested with a short value). A broken page turns off at most 5 accounts |
| Later | Print control for members. Approving waiting printers. A watcher outside the Pi | each is its own design note |

## Settled with the user (2026-11-25)

- **Turning off:** an admin's suspension and a lapsed membership both move the role to
  `viewer`, and nothing else. The person may still sign in as a viewer. A lapsed
  account is deleted after 90 days.
- **Licence:** MIT.
- **Repository:** `Denhac/prusa-connect-local-bot` on GitHub. Module path
  `github.com/denhac/prusa-connect-local-bot`.
- **Who reads status:** members only. #bots is members-only, and non-members have
  #public.
- **No audit channel.** Account actions go to the server's log.
- **Ownership:** the user owns the Slack app, and the repository is in the denhac
  GitHub organisation.
- **The Pi runs the newest beta** (beta.4 since 2026-12-14).
- **The user commits.** Work stops at milestones for review.

## Licence

- This repository is **MIT**, and `module.yaml` says `license: MIT`. Prusa's own
  template for third-party modules (`prusa3d/prusa-connect-extension-example`) is MIT
  too, and the server treats the manifest's licence as free text.
- **Dependencies and their licences:**
  - `slack-go/slack`: BSD-2-Clause
  - `golang.org/x/net` and `golang.org/x/sync`: BSD-3-Clause
  - All are compatible with MIT.
- **The Prusa Connect SDK** has no licence of its own. It is under the repository's
  OCL v1.1 + Micro v1 + NoSaaS v1 + SWAtt v1. The source here only imports it, but
  release binaries contain it. So the README and `bot` say "built on Prusa Connect by
  Prusa Research", and the README names the SDK's licence. That follows the SWAtt
  add-on's attribution rule at no cost. denhac is a non-profit and offers no hosted
  service, so the Micro and NoSaaS add-ons do not bear on it.
- This is a practical reading, not legal advice.

## Upstream asks (issues for prusa3d/prusa-connect)

1. A wire capability for account administration, approved by the operator like
   `list_people`, so a module needs no password.
2. A suspend or disable call for accounts.
3. A camera read on the wire (`camera.snapshot`).
4. `egress` entries that can name a `list` or `object` option.
5. A route to write group membership and device groups (`group#member`,
   `device_group`), or a way to narrow an org role on one printer. Then access to some
   printers could follow an authorization without hiding them from everyone else.
