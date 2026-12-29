# Design: a Slack module for prusa-connect local

What this module is built on, what was decided and why. It is for whoever changes the
module. What it does for the people who use and run it is in
[operations.md](operations.md); what it relies on from each side is in
[compat.md](compat.md); building, deploying and the settings are in the
[README](../README.md). The code's own comments say how each part works.

Server source: `prusa3d/prusa-connect` (paths below prefixed `srv:`). The facts were read
at `v0.1.0-beta.2` and checked again up to beta.4, which the test server runs.

## Summary

- A **service module** for the self-hosted prusa-connect server, in **Go**, against the
  server's published extension SDK. The server starts it, supervises it, and holds its
  settings and secrets.
- It talks to Slack over **Socket Mode**, an outbound WebSocket, so the server needs no
  public address.
- It posts prints and printers that need a person to **#bots**, the members' channel.
- **It owns every non-admin account, on request only.** A denhac member with the "3D
  Printer User" authorization makes an operator account and resets its password with
  `/prusaconnect`. A daily sweep turns the accounts of former members to viewer, and
  deletes them after 90 days.
- Admins can suspend accounts, make and unmake admins, and lock printers. A printer can
  need a further authorization.
- Each outside system has exactly one package that knows it.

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
     printers need only "3D Printer User". The XL needs "Multi Tool 3D Printer User" as
     well. An account still needs "3D Printer User".
   - **Admins lock printers** for a class or for maintenance (2026-12-17).
   - **No exceptions** to the authorization a printer needs (2026-12-26). The bot treats
     a lock the same way.
4. Camera pictures come from the printer server's own cameras. (First planned from the
   camera Pis directly; the user settled on the server's, and the direct way was taken
   out in 0.19.0.)
5. **Maintainable** when either side changes: the server and SDK are `0.x` beta, and
   Slack and denhac.org change on their own schedules.
6. No product traffic over Tailscale addresses (sister project rule).
7. **Workflow:** the user reviews and makes every commit. Work stops at milestones for
   that.

## Facts the design rests on

Each was read in the source or checked live.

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
  - On an update, the server keeps the stored settings the new manifest still declares
    with the same type, and drops the rest (`carriedSettings` in
    `srv:internal/app/modulesettings.go`). So an option can be taken out safely.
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

### Slack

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
| D1 | A **service module** | The user asked for it. The host supervises it and keeps its secrets | A separate systemd service |
| D2 | **Go**, with the published SDK at the version the Pi runs | An upgrade is a version bump, and a wire change fails the build | Rust over a hand-written wire |
| D3 | **Slack Socket Mode** | Outbound only, which fits a LAN-only server | HTTP events, which need the server on the internet |
| D4 | **`slack-go/slack`**, only in `internal/slack` | The mature Go client, kept to one package | A hand-written client |
| D5 | Fleet and events through the **wire, as the module itself** (`observe`) | No token; the operator approves the permission | Server HTTP with a token |
| D6 | **The fleet is the truth and events are signals.** Rebuild from the fleet on start and on Resync | Replay is small and does not survive a server restart | A saved cursor |
| D7 | Account changes through the **HTTP API, signed in as a dedicated bot admin** | The only credential the server accepts for these calls | Admin API token and page session: both refused by kind |
| D8 | **denhac decides who qualifies**, behind `domain.Verifier`, in `internal/verify` | Site policy, which changes on its own schedule | Checks spread through the commands |
| D9 | **Turning an account off = set its role to `viewer`, and nothing else** | The user's choice. No suspend call exists. The graph is read on every request, so it holds at once for live sessions. It is one call, so it cannot be left half done | Scrambling the password. Deleting at once |
| D10 | **Former members are found by a sweep.** Two failed checks at least 20 h apart turn the account off; 90 days later it is deleted; at most `sweep_max_changes` of each in 24 h | The user asked for a slow poll. Two checks ride out a denhac glitch, and the limit and the breaker keep a broken page from turning off everyone | Profile events. A cap that waits for an admin |
| D11 | **One writer of accounts.** One lock is held across each change, and the change is in a journal before it reaches the server. Readers never wait for it: every save publishes a snapshot they read instead | Commands, the sweep and admins can target one account, and a crash must not lose a suspension. The lock is held while the server answers, so a reader that took it would keep the menu from opening in Slack's 3 seconds | A lock per user. Readers on the writer's lock |
| D12 | **Admins are recognised by the server.** An admin links once, and every admin action asks `access.check` | One source of truth | A list of Slack ids |
| D13 | **Printer status only in #bots** | #bots is the members' channel | Anyone in the workspace |
| D14 | **No audit channel.** Every account action is a log line (`component=audit`), kept in `audit.log` as well | The user decided against a channel. The Pi's journal is lost at a reboot | An audit channel |
| D15 | Camera stills from the **server's cameras** | The server knows which camera watches which printer, so nothing is configured twice | The camera Pis directly: built, never used, taken out in 0.19.0 |
| D16 | State in **one JSON file in the data directory**, written atomically | Always present, small and readable | The record store (wizard installs have none), or a database |
| D17 | **Admins can make a member's own account an admin**, confirmed with a button. The bot takes admin only from accounts it made admin | The user asked for it, and chose the member's own account, undo by the bot, and a button | A second account per person. A confirmation signed in on the server, which is safer against a hijacked Slack session |
| D18 | **Admins can lock a printer**: the bot writes the server's own block for every account that could use it | A block is the server's only deny on one printer, and it beats any role | A role change for everyone. A guard that stops prints after they start |
| D19 | **Printers that need another authorization** use the same blocks, for every account whose member lacks it | A grant only adds, so a block is the only way to narrow an operator on one printer | A grant per member per printer. Waiting for group routes upstream |
| D20 | **A print started at the printer's screen names who sent the file**, from a record kept 24 hours in memory | The user asked for it. The server tells an admin account who began a transfer while it runs | "Started by", which the bot cannot know. A record on disk |
| D21 | **Blocks have no exceptions** (0.19.0): the bot writes again a block that was lifted by hand | The user never needs one for a printer's authorization, and a lock works the same way. Until 0.18.2 a lifted block meant "let this person through", which the bot had to tell apart from a crash, a failed call and a restored server | Exceptions by hand. A command that lets one person through |

## Architecture

| package | knows | must not know |
|---|---|---|
| `internal/domain` | commands, policy, notification rules, the account lifecycle, the message model, and the ports the others implement | Slack, the SDK, HTTP, denhac, files |
| `internal/slack` | Socket Mode, the Web API, Block Kit, windows, rate limits, profile lookups | the SDK, the server, denhac |
| `internal/verify` | denhac's Slack fields, the member page, what "qualifies" means | Slack's client, the server |
| `internal/connect` | the SDK's clients and event payloads | Slack, the HTTP API |
| `internal/serverhttp` | the server's HTTP API as `slackbot`: sign-in, accounts, grants, cameras, transfers, commands, backups | Slack, the SDK |
| `internal/store`, `internal/auditlog` | the state file and the audit log | everything else |
| `internal/settings` | option keys, types, validation | how they are used |
| `internal/app` | building and running the above | protocol details |

### What each package may know

`internal/arch/imports_test.go` enforces the table: slack-go only in `internal/slack`, the
SDK only in `internal/connect` and `internal/app`, and `internal/domain` on the standard
library alone.

### What runs

| goroutine | does |
|---|---|
| wire | `conn.Serve`, in `internal/app` |
| Slack | connects and reconnects, acknowledges, and starts a goroutine per command, at most 8 at once |
| events | follows the server's event stream, and hands batches to the status loop without ever waiting for it: a full queue drops the batch and asks for a rebuild |
| status loop | owns the reducer and the status part of the state file, and posts |
| sweep | looks every hour for what is due. It reads member pages without the writer's lock, and takes it to apply what it found |
| blocks | every 5 minutes while a printer is locked, and every printer a minute after a start and then daily |

On a stop, the module signs out of the server (1 s at most), then writes the state file
and closes the Slack connection (2 s at most), because the host kills it after 5.

### Commands

`Commands()` in `internal/domain/commands.go` is the one table. Help, the menu, what a
command does, and what its window of printers and its confirm button go on to do all
come from it, so a command is added in one place.

- **Admin commands ask first.** The question is kept under a random token, belongs to
  the admin who asked, and lasts 10 minutes. The click checks all of that, and that they
  are still an admin, once for every command (`Bot.confirmed`).
- **A window opens at once** with a placeholder, because Slack takes it only within 3 s,
  and is then filled in.

### The menu

`/prusaconnect` alone opens a window with one choice for each command the person may run
there. A command that takes words asks them on a second page, builds the text a person
would type, and runs it through the same path with the same checks. The command answers
in the menu's window. Slack draws at most 10 radio buttons, so the admin commands are a
page of their own, and a test holds each page to 10.

### Passwords in Slack

Passwords appear only in windows, never in a message, because a window is in no history.
They are in text boxes since the Slack app on an iPhone copies from nothing else. Slack
asks for a submit on a window with a box, and the submit carries what the box holds: the
runner acknowledges it empty, which closes the window, before anything reads or logs it.
The boxes' ids are used by no other window, because Slack keeps what a box of the same id
held when one window replaces another.

## Status to #bots

The rules live in `internal/domain/notify.go`, a reducer that does no I/O: events, fleet
snapshots and the clock go in, and posts, replies and updates come out.
- A print has one message, by its job id. Its end is a reply in the thread with a still,
  and the message itself is rewritten with the outcome.
- A printer that needs a person is posted after 30 seconds, so a question answered at
  once posts nothing. It is a post of its own, not a reply or an edit, and ends with the
  byline of the print that waits: Slack notifies the person a new post mentions, and
  nobody of an edit.
- What it needs is the printer's own title or text, else what its code means. Prusa's
  firmware sends most questions as a code alone. `internal/domain/question.go` has words
  for the codes that can stop a print, and `https://prusa.io/<code>` is Prusa's page for
  every code. Prusa's own texts are not copied: they are under the GPL, and this module is
  MIT.
- A printer that drops off is posted after 2 minutes, and only mid-print.
- A start of the module is posted only after a gap of 2 minutes or on a new version, since
  every settings change restarts it.

### Who started a print

The start post ends with "Started by @someone", and keeps it when the outcome replaces
the post.
- `device.job.started` carries the `command_id` of the instruction that started the
  print. A print started at the printer's own screen has none; see
  [who sent a file](#who-sent-a-file).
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
- **The instruction must have started this print.** The server holds an
  accepted start until the printer's next print (`printStarts` in
  `srv:internal/app/devicejobevents.go`), so one that never opened a print can turn up
  on somebody else's. The bot follows `device.command.requested`, which carries the
  file, and does not believe an instruction that was for another file, whose file was
  replaced since, or that is over 10 minutes older than the print. One it cannot compare
  is believed: an 8.3 short name, or one from before the bot started.

### Which file a print is of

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

**It waits up to a minute when the printer was just told to print another file.** The
server asks for the file's name (`SEND_JOB_INFO`) in the queue that holds the start
instruction, and a printer answers one at a time. On 2026-12-28 an MK4S started the print
17 s after it was told to, and answered the instruction 13 s after that, with "Can't print
now" although it was printing. The name came then, and the post had gone out with the
file before. Of 43 starts in three days, this was the only one the 8 seconds missed. The
loop posts nothing else while it waits, which is why it does not always wait that long.

### Who sent a file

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

### Rebuild

On a start, and whenever the server says continuity is gone, the loop reads the fleet,
each printer's prints and the history since **the last event applied** (not the
heartbeat, which keeps moving during a gap). The reducer compares that with what it
remembers and posts what changed: endings of prints it posted, prints that ran entirely
meanwhile, prints running now, and printers waiting. Job ids and issue reasons are the
keys, so nothing is posted twice.

## Accounts

### The kinds of account

| kind | how it is recognised | the bot may |
|---|---|---|
| **admin** | holds the `admin` role, made so by hand | recognise its owner through `link`, and never change it |
| **member** | made by the bot, or claimed through `link`, and in the state file | everything below |
| **drift** | any other non-admin account | log it once a day and never change it. Locks and rules block it, unless it is a viewer |

### A member account's states

| state | role | how it gets there | how it leaves |
|---|---|---|---|
| **on** | `operator` | `signup` or a claim | lapsing, or `suspend` |
| **lapsed** | `viewer` | the sweep: two failed checks | `signup` or `password` once the person qualifies again. Deleted after 90 days |
| **suspended** | `viewer` | an admin's `suspend` | only `unsuspend` |
| **on, admin** | `admin` | an admin's `admin` | `unadmin`; suspending and lapsing end it too |

- A suspension is kept by member code and wins over everything else, a lapse and a
  deletion included. It exists only in the bot's state file: to the server, a suspended
  account is a viewer like any other.
- An account set to `viewer` in the web app is taken for a suspension by an admin.

### Checking membership

The scheme is in `internal/verify`: the Slack profile says Member, its "Member Code URL"
gives a code, and the page for that code shows ACTIVE and "3D Printer User".
- **The bot builds the address from the code** and never fetches the profile's link.
- **An error means "cannot tell", never "no".** A page whose blocks cannot be found is an
  error, so a changed layout refuses and turns off nobody.
- Members cannot change those Slack fields.

### One account per member code

An account belongs to the member code, not to the Slack user or the name.
- **The server has no rename.** When denhac's display name changes, `signup` offers to
  replace the account: a new one is made, then the old one deleted. What the old account
  printed stays recorded under the old id.
- **Another Slack user with the same code** is refused. Codes are unique to one person,
  so it is a fault in the member data.
- **After a crash, no account is adopted because of its name:** only an operator account
  with the journal's username, made no earlier than the entry, that belongs to nobody.

### Linking

`link` proves which account on the server is yours: a DM carries a single-use address, the
page it opens on the server shows a code to the signed-in person, and the code typed in
Slack links the two. An admin account becomes an admin link, used only to ask
`access.check`. Any other becomes a member account, if the person qualifies.

### Locking printers

**The mechanism is the server's own.** It has no lock, and no route for groups. What it
has is a block (`srv:internal/authz/doc.go`): a tuple `device:<id>#blocked@<subject>` that
"removes the role layer entirely, so one deny covers every action". It beats an org role
(`srv:internal/authz/lockout_test.go`), it confers nothing, so the bot's admin account may
write it for anyone it outranks, and the graph is read on every request.

**What a block does, plainly.** It takes away observe as well as operate: the person no
longer sees the printer or its camera in the web app. Nothing narrower exists. A running
print goes on, and the printer's own screen, USB port and PrusaLink are out of reach.

**Who is blocked** (`lockable`): every member account in any state, so turning one on
needs no new block, and every other account that is not a viewer. Never an admin, and
never the bot's own. The adapter refuses those as well, because the server would let one
admin block another.

**One record per printer** (`accounts.blocks` in the state file) holds the blocks the bot
wrote, shared by locks and rules, because both write the same tuple.
- An account is recorded before its block is written. After a crash or a failed call, the
  next look writes what is missing, and nothing on the server is unaccounted for.
- The bot withdraws only what is in its record, so a block an admin wrote by hand
  outlives any lock.
- A block that is gone is written again (D21).
- **A list of accounts without the bot's own is not believed.** It would lift every block
  at once.

### Printers that need another authorization

**Why blocks.** "A device's effective role for a principal is the highest of its direct
grant, the grants on every device_group above it, and the org role"
(`srv:internal/authz/doc.go`). A grant only adds, and a member is an org operator, so a
grant on one printer can give them nothing less. The graph has groups, but beta.4
publishes no way to write them (`administrableTypes` in
`srv:internal/transport/http/httpapi/grants.go`).

**The setting** `printer_authorizations` maps a printer's name or id to the authorization.
- **A name is pinned to the id it first matched**, so a rename on the server lifts no
  block. An id alone would be simpler, but the server gives a printer a new id when it is
  registered again, and the rule would then block nobody.
- **A printer gone from the bot's list is left as it is.** On beta.4 that is one retired,
  which keeps its grants, or one the module may no longer see.
- A fleet that lists no printer at all is not believed.

**Who holds it.** Each member's record keeps which of the named authorizations their page
listed. Any check adds one. Only the sweep takes one away, on a second check at least 20 h
after the first, as a lapse works.

**Nobody is blocked before the holders are known.** A rule applies once a full sweep has
read at least 9 member pages in 10 for its authorization. Until then the printer's blocks
stay as they are, neither written nor lifted.

**Two holders losing it in one pass, with nobody left holding it,** is taken for a renamed
authorization, and nobody loses it.

### The sweep

It never reacts to Slack and sends nobody a message.
- **A full pass** every `sweep_interval` reads every member's page. In between it only
  rechecks members with a failed check, deletes what is due, and tries again each change
  in the journal that a failed call left open.
- **The breaker:** a full pass of 4 or more members in which nobody qualifies counts no
  failure against anyone.
- **The limits:** at most `sweep_max_changes` accounts turned off, and as many deleted, in
  24 h. `0` changes nothing and only reports.
- **Its own changes need no journal.** Each is in the record first, and the next pass puts
  the account in step with the record.
- It takes in what an admin changed by hand: an account deleted, made admin, set to viewer,
  or set back to operator while it should be off.

### The bot's admin account, plainly

The bot signs in as an ordinary admin account (`admin_username`, default `slackbot`), with
its password in a secret setting. **That password is full control of the server**, so the
bot limits itself:
- Only `MakeAdmin` writes `admin`, only on an operator account, and only for a linked
  admin's confirmed command. Only `Unadmin` changes an account that holds admin, and it is
  called only for one the bot made admin.
- It never sets an admin's password, and never touches its own account.
- It deletes only in the sweep, and when a member replaces their own account.
- It writes blocks only for a lock or a rule, and withdraws only its own.
- `server_url` is https, or plain http to loopback, and never a Tailscale address.

Upstream could make this password unnecessary with a wire capability for account
administration (ask 1). Then only `internal/serverhttp` changes.

## State

`state.json` in the data directory has two parts, `status` and `accounts`, each written by
its one owner under that owner's own lock. It is written to a temporary file, synced and
renamed. `schema` is one number, and a file of another stops the start.

**The SD card is spared:** threads and accounts are written at once, the two heartbeat
times at most every 10 minutes, and a save that changes nothing writes nothing.

**The members, the suspensions and the journal are what matter.** If the file is lost,
members claim their accounts again with `link`, but suspensions are gone, so a suspended
person who still qualifies could become an operator again. Hence the backup.

## Security

| threat | answer |
|---|---|
| A Slack token leaks | secret settings, never logged, least scopes |
| Another workspace, or a guest | the team id is checked on every payload; guests are refused by default |
| Someone claims membership they lack | denhac's software sets the Slack fields, and the bot reads denhac's own page. One code belongs to one Slack user |
| A taken-over Slack account of a member | it can reset only its own account, and every reset is logged. Never an admin account |
| A taken-over Slack account of an admin | it can make other admins (D17). Every one is an audit line |
| A broken denhac page | "cannot tell" turns nobody off, and the sweep's two checks, limits and breaker hold the rest |
| A fake admin | an admin link needs a sign-in on the server, and the server is asked at every action |
| Phishing a link code | a nonce binds it to one Slack user, both sides name whom it links, wrong tries are limited, and it expires in 10 minutes |
| The bot's password leaks | it is full control of the server: a dedicated account, a secret, loopback or TLS only |
| A password is seen | shown once, in a window, to its owner |

## Upgrading the server or the SDK

1. Read the release's `[sdk]` and auth lines in the server's changelog.
2. Raise the SDK in `go.mod`, and `require.core` in `module.yaml` if it needs it. Then run
   `make check`.
3. Compare [compat.md](compat.md) with the release, and update it.
4. Release, update on the Extensions page, and run the checklist in
   [testing.md](testing.md).

**Long backups.** Beta.4 makes a backup inside the request that asked for it. It stops the
request after `core.api.request_timeout`, and drops a connection it has not answered within
60 s. Upstream commit `fd9f4eaac5` (2026-12-17) lets the backup go on by itself, and lifts
the 60 s for it. No release had it as of 2026-12-26, so look for the commit in a release
(`git tag --contains fd9f4eaac5`), not for a version number. Once the Pi runs one:
- `core.api.request_timeout` on the Pi can go back to 30 s.
- `lookFor` in `internal/serverhttp/backups.go`, which finds a backup whose answer was
  lost, can go. It still helps when a connection drops for another reason.
- **`DoSlow` stays.** The server still answers only once the backup is done, which can take
  minutes, and the bot's other calls give up after 30 s.

## Licence

- This repository is **MIT**, and `module.yaml` says `license: MIT`. Prusa's own
  template for third-party modules (`prusa3d/prusa-connect-extension-example`) is MIT
  too, and the server treats the manifest's licence as free text.
- **Dependencies and their licences:**
  - `slack-go/slack`: BSD-2-Clause
  - `golang.org/x/net`: BSD-3-Clause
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
