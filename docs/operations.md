# Running the Slack bot

For the admins who run denhac's printer server. Building and installing a release is
in the [README](../README.md#deploying), the settings are in its
[settings table](../README.md#settings), and the Slack app is in
[`slack-app.md`](slack-app.md).

## Is it working?

- **In Slack:** `/prusaconnect bot` shows the version, the Slack connection, the
  status messages, whether account features are on and why not, the last membership
  sweep, and any settings still missing.
- **On the server:** the module's page under **Settings, Extensions** shows its state.
  `GET /api/v1/modules/com.github.aux.denhac.prusa-connect-local-bot/status` answers
  the same health as `bot`, as JSON. It needs a sign-in that may view the module.
- **The log:** the module writes to the server's journal.

  ```shell
  journalctl -u prusa-connect --since today | grep slack-bot
  deploy/deploy.sh status rpi@<server>                                # from a checkout
  ```

  No line ever holds a token or a password. **On the Pi, the journal is kept in memory
  only** (Raspberry Pi OS sets journald's `Storage=volatile`). That spares the SD card,
  and every line is gone after a reboot. So the account lines (`component=audit`) are
  also kept on disk; see [the audit log](#the-audit-log).

## What the bot changes, and what it never touches

- It creates, resets, turns off and deletes the accounts of members it looks after:
  those made with `signup` or claimed with `link`.
- It makes an admin only with `/prusaconnect admin`, and takes admin only from accounts
  it made admin.
- It never changes an admin account made by hand. It never changes its own account
  (`slackbot`), and never sets an admin's password.
- On a printer an admin locks, it blocks every account but the admins (see
  [Locking printers](#locking-printers)). `unlock` lifts only the blocks it wrote.
- Every change is an audit line naming the account, and the admin when an admin asked.
  There is no audit channel in Slack.

## The bot's files

The bot keeps two files in its data directory. On a standard install that is:

```
/var/lib/prusa-connect/config/config.d/module-data/slack-bot/
```

The module logs the path when it starts ("the host granted a data directory").

### The state file, `state.json`

It holds everything the bot knows about members:
- each member code, its Slack user and its account
- the suspensions
- the admin links
- the sweep's progress
- the threads of the status messages

It is written whole, through a temporary file and a rename, so a plain copy is always
a consistent one. **Suspensions exist only in this file.** A suspended account is a
viewer, the same as a lapsed one, and the server cannot tell the two apart.

### The audit log, `audit.log`

One line for each account change, admin action, lookup and sweep pass, the same
lines the journal has as `component=audit`. Unlike the journal, it survives a reboot.

```shell
sudo tail -n 50 /var/lib/prusa-connect/config/config.d/module-data/slack-bot/audit.log
```

At 1 MB it moves to `audit.log.1`, and the one before that is deleted, so the two
together hold a long history in at most 2 MB.

### What they write to the SD card

The SD card wears with every write, so the bot writes little:
- **Status:** a post, a thread or an open issue is written at once, since a lost
  one could repeat a post after a restart. The heartbeat and the time of the last
  event are written at most every 10 minutes, and when the module stops. That is
  about 150 small writes a day, instead of one a minute plus one for every printer
  event.
- **Accounts:** written when an account changes, a few times a day.
- **The audit log:** appended a few lines a day.
- **A save that would write what the file already holds** writes nothing.

After a crash or a power cut, the start message says the bot "stopped some time
after" its last heartbeat, which can be up to 10 minutes early.

The server writes more than the bot, mostly its access-control database
(`authz.db-wal`). That is upstream, outside this module. Keep the journal volatile:
`Storage=persistent` would put every log line of every service on the card.

## Backups

**The server makes its own backups.** Each one is a consistent snapshot of:
- its configuration, with every module's settings **in plain text**: the Slack
  tokens and the `slackbot` password among them (the server keeps them so in
  `config.d/resources.json`)
- its databases, the local accounts and their password hashes among them, and since
  beta.4 the print history
- every module's data directory, this bot's `state.json` and `audit.log` included

The server keeps the last 5, on the Pi, in
`/var/lib/prusa-connect/config/config.d/upgrade/backups/`. Each is about 20 MB of
module releases and settings, plus the print history: about 190 MB for each day of it
kept, with seven printers. So make them by hand rather than on a schedule.

| to | do |
|---|---|
| Make one on the Pi now, from Slack | `/prusaconnect backup` (admins). `backup list` shows the ones kept |
| Make one and copy it off the Pi | `deploy/deploy.sh backup rpi@<server> ~/backups`, from a checkout with SSH to the Pi |
| Make one from the web app | Settings, Server, **Updates** |

A backup on the Pi protects against a bad update or a mistake, but not against a dead
SD card. **Copy one off the Pi**, after any suspension, and before any server update.
`deploy.sh backup` saves `prusa-connect-<backup id>.tar.gz`, readable only by you.
**It is as sensitive as the credentials it holds:** whoever reads it can post as the bot
in Slack and sign in to the printer server as an admin. Keep it only where admins alone
can read it. The secrets cannot be cut out of a copy: the server's restore checks every
file against the backup's checksums. If a copy is ever exposed, rotate the Slack tokens
and the `slackbot` password ([Changing credentials](#changing-credentials)).

### When the server runs out of time

`/prusaconnect backup` says "ran out of time", or the web app says the update "is not in
a state that allows this step". The server stops any request after
`core.api.request_timeout`, 30 s by default. On the Pi a backup takes about 4 s, and 0.3 s
more for each MB of print history, so 30 s is enough for about 85 MB: some 10 hours with
seven printers.

- **`deploy.sh backup` has no such limit.** It takes minutes, and works meanwhile.
- **A server release after beta.4** is due to fix it: a backup then goes on when the
  request ends (upstream commit `fd9f4eaac5`, 2026-12-18). Nothing to set.
- **On beta.4,** set `core.api.request_timeout` in `/etc/prusa-connect/config.yaml` to
  `15m` and restart the server. Running prints go on without it; a file being sent to a
  printer is cut off. Every other request that hangs is then held for as long too, so set
  it back after the update. The web app still shows
  an error after 60 s, though the backup finishes and is listed.
- **Or keep less history:** `retention` on the `history` resource `past`.

A history file in `/tmp` is in memory, and a server restart empties it.

### Restore the whole server

This puts back every account, setting and module's data as they were at the backup.
It follows the server's own steps (`prusa-connect backup restore`), which have not
been tried on this server yet.

1. Copy the archive to the Pi, and unpack it as the server's user into the backups
   directory:

   ```shell
   sudo -u prusa-connect tar -xzf prusa-connect-<id>.tar.gz \
     -C /var/lib/prusa-connect/config/config.d/upgrade/backups/
   ```

2. Wait until nothing is printing, then stop the server: `sudo systemctl stop prusa-connect`.
3. Restore it:

   ```shell
   sudo -u prusa-connect sh -c 'cd /var/lib/prusa-connect &&
     bin/prusa-connect backup restore <id> -config /etc/prusa-connect/config.yaml'
   ```

4. Start the server: `sudo systemctl start prusa-connect`.

### Restore only the bot's records

1. Take `files/module-data/slack-bot/state.json` out of the archive.
2. Wait until nothing is printing, then stop the server. The running module would
   overwrite the file on its next change.
3. Copy it over `state.json` in the data directory. Keep its owner (`prusa-connect`)
   and its mode (600).
4. Start the server.

### After a restore

Anything done since the backup is missing from the bot's records. Look it up in
`audit.log`, and redo it:
- **Suspensions made since:** run `suspend` again for anyone who should still be
  suspended.
- **Signups since** (only the bot's records restored): those accounts are now
  drift. The members claim them with `/prusaconnect link`.
- **Admins made with `admin` since:** they show as admins made by hand, which the bot
  no longer manages. Take admin away in the web app, or leave it.

### If the bot's records are lost with no backup

The module starts with an empty file. The server still has every account and role.
- Members claim their accounts again with `/prusaconnect link`, which proves who they
  are by signing in.
- Every suspension is gone. A suspended person who still qualifies could claim their
  account and become an operator again. Re-run each suspension you still want, from
  `audit.log` if it survived, before telling members to link.
- Admin links are gone too. Each admin runs `/prusaconnect link` once.

## Everyday admin tasks

You need your admin account linked first: run `/prusaconnect link` once, and open the
address it sends you while signed in as your admin account. `/prusaconnect help` shows
the admin commands only once you are linked.

| task | command |
|---|---|
| Back up the server and the bot's records | `backup`; see [Backups](#backups) |
| Find out whose account something is | `lookup @someone`, `lookup <username>` or `lookup <member code>` |
| Turn someone off at once, for a safety issue | `suspend @someone <reason>`. They stay a viewer while denhac still says ACTIVE, until you `unsuspend` them |
| See who is suspended | `suspend` alone |
| Make a member an admin, and take it back | `admin @someone`, `unadmin @someone` |
| Keep a printer for a class or for maintenance | `lock <printer> [reason]`, or `lock` alone to tick printers; see [Locking printers](#locking-printers) |
| Let members use it again | `unlock <printer>`, or `unlock` alone |
| See which printers are locked | `lock` alone, or `status` in #bots |

**A typed `@mention` reaches the bot as plain text** unless the slash command has
"Escape channels, users, and links" switched on (`should_escape` in the app manifest).
Until then, name people by username or member code.

**A member says their code "belongs to another Slack user".** Member codes are unique,
so this is a fault in denhac's member data or a Slack profile. Fix it there. The bot
refuses the signup and never moves the account.

**Someone deleted or changed a member's account in the web app.** The next full sweep
takes it in:
- **Deleted:** the bot forgets the record.
- **Made admin:** the bot stops managing the account.
- **Set to viewer:** the bot keeps it as a suspension "by an admin on the server".
- **Set back to operator while suspended or lapsed:** the bot sets it to viewer again.

## Locking printers

`/prusaconnect lock <printer> [reason]` keeps a printer for admins: for a class, or while
it is being fixed. It asks for a click, then posts in #bots that the printer is locked,
by whom and why. `/prusaconnect unlock <printer>` gives it back. Both are on the admin
page of the `/prusaconnect` menu, as windows with a box to tick for each printer. The
printer's name can be typed in part, such as `lock mk4s blue nozzle swap`.

**What members see.** The printer leaves their printer list in the web app, camera
included, and they can send it nothing: no print, from the web app, a slicer or an app
token. In #bots, `status` shows it as "Locked for admins". Admins see and use it as
before.

**What a lock does not do.**
- It does not stop a print that is running. Stop it on the printer or in the web app.
- It does not reach the printer itself: its screen, its USB port, or its own web page
  if PrusaLink is on there. Put a sign on the printer.

**Letting one person keep it,** such as a class's teacher who is not an admin: open the
printer in the web app, Printer tab, and lift that person's block by hand. The bot sees
it within 5 minutes and leaves it lifted until the printer is unlocked.

**How it works.** The bot writes the server's own block on that printer for each
member account, and for any other account that is not an admin or a viewer. The web app
shows them on the printer's Printer tab and on each person's page. An account made or
claimed while the printer is locked is blocked at once; one made an admin is let
through. Changes made by hand are taken in within 5 minutes. `unlock` lifts only the
blocks the bot wrote, so a block an admin wrote by hand stays. Every lock and unlock is
an audit line (`printer locked`, `printer unlocked`).

## Printers that need another authorization

Most printers need only the authorization every account needs ("3D Printer User").
Some can need one more, such as "Multi Tool 3D Printer User". Name those printers in
the `printer_authorizations` setting on the Extensions page, by the printer's name as
the server shows it, or by its id:

```json
{"XL Multi": "Multi Tool 3D Printer User"}
```

You can set it before the printer is on the server. `bot` lists each rule: the
printer, how many members hold its authorization, how many accounts are blocked, and
"not on the server yet" until the server has a printer of that name.

**What members see.** A member without the authorization loses that printer from their
printer list in the web app, camera included, and can send it nothing, as with a
lock. `status` in #bots does not mark it. `whoami` tells them which printers they
cannot use and to run `refresh` once denhac gives them the authorization. Members who
hold it, and admins, use the printer as before.

**When it starts.** After you save the setting the module restarts, and within a few
minutes the sweep reads every member's page for the new authorization. Only then are
the others blocked, so a holder is never blocked while the bot does not know yet.
`bot` says "applied once the sweep has read every member's page" until then. If
denhac cannot be reached, the sweep tries again every hour until it can read at least
9 pages in 10, and nobody is blocked meanwhile. Changing the authorization's name in
the setting works the same way, and leaves the printer's blocks as they are until
then.

**Name the printer exactly as the server shows it.** The server names a new printer
"<model> <serial>" until you rename it, so a rule written ahead, such as "Prusa XL",
matches nothing until the printer is renamed to that, or the rule is changed to its
name or id. Until then the rule blocks nobody: `bot` says "not on the server yet" and
names printers with a similar name, and the log warns once.

**How often.** The bot keeps a printer that only a rule holds in step a minute after
every restart and then once a day, and at once after anything it does itself (signup,
`refresh`, `admin`, the sweep). So an operator account made by hand in the web app, or
a printer that newly matches a rule, can reach the printer for up to a day; restart
the module to apply it within a minute or so (**Restart** on the Extensions page; saving
settings that have not changed restarts nothing). Locked printers are still checked
every 5 minutes.

**Letting one person use it without the authorization:** lift their block by hand on
the printer's Printer tab, as with a lock. The bot leaves it lifted while the rule
names the printer. A lock on the printer blocks them again for the lock's time.

**A lock on such a printer** blocks everyone but admins, as any lock does. The unlock
gives the printer back to the members who hold the authorization only, and says so.

**Renaming the printer** on the server keeps it blocked: the bot remembers which
printer the name matched. `bot` then says to rename it in `printer_authorizations`
too. **Removing a rule** lifts every block the bot wrote for it a minute after the
restart.

**A printer gone from the bot's list**, such as one retired when it was registered
again, keeps its blocks: the bot leaves them as they are and `bot` says so. A rule
naming it by name moves to the printer that now has the name.

**`bot`'s Blocks line** lists every block the bot wrote, per printer and why, and the
accounts let through by hand. It says "none" when there are none.

**Who holds the authorization:**
- A member's authorizations are read from their denhac page at `signup`, `password`,
  `link` and `whoami`, and by the daily sweep. A member who has just been given the
  authorization runs `/prusaconnect refresh` (the same as `whoami`) for it to count at
  once.
- The sweep takes an authorization away when the member page has not listed it on two
  checks at least 20 hours apart. If every member who held it loses it in one full
  sweep (2 or more of them), nobody loses it, and `bot` says its name may have changed
  at denhac. With `sweep_max_changes` at `0` nobody loses it either: the sweep only
  reports it, as held.
- `lookup` shows, for each such authorization, since when the member has held it.

## The membership sweep

Once a day by default, the bot reads every member's denhac page.
- **Turning off:** a member who fails two checks at least 20 hours apart becomes a
  viewer.
- **Deleting:** after 90 days off, and no check that qualifies in that time, the
  account is deleted. Its suspension, if any, is kept.
- **Logging:** it also logs accounts it does not manage, and grants written by hand
  on single printers. It changes neither.

**The safety limits:**
- At most `sweep_max_changes` (default 5) accounts are turned off in any 24 hours,
  and at most as many deleted.
- A full sweep of 4 or more members in which nobody qualifies counts against nobody.
  That looks like a changed page or a renamed authorization, and the log says so.
- When denhac cannot be reached, or its page cannot be read, nothing counts against
  anyone.

**Settings to steer it:**

| to | set |
|---|---|
| Watch a first run without changing anything | `sweep_max_changes` to `0`. Nothing is turned off, deleted, or loses an authorization; `bot` and the log show what would have been held |
| Pause it | `sweep_interval` to `0` |
| Check monthly instead | `sweep_interval` to `720h`. A member with a failed check is still checked again 20 hours later |
| Never delete accounts | `delete_after` to `0` |

Changing a setting restarts the module. That causes no extra sweep: the time of the
last full sweep is kept in the state file.

## Changing credentials

- **The bot's server password** (`slackbot`):
  1. As another admin, reset `slackbot`'s password in the web app.
  2. Paste the new one into `admin_password` on the module's settings page.
  3. Account features and camera stills come back once it signs in again.

  On the test server the password is also kept in
  `/etc/prusa-connect-local-bot/admin_password` (root only). Update that file too.
- **The Slack tokens:** see [`slack-app.md`](slack-app.md). Paste new ones into
  `slack_bot_token` and `slack_app_token`. A stored secret reads back as `xxxxx`, and
  sending `xxxxx` back keeps the stored value.
- **Never paste a token or password into Slack or a chat.** If one leaks, rotate it.

## When the server moves to HTTPS

When the server gets a certificate of its own (`core.api.tls`), the bot's two addresses
change with it:

- **`server_url`:** `https://<the name on the certificate>`. The default,
  `http://127.0.0.1:8080`, stops working twice over:
  - The certificate does not carry 127.0.0.1.
  - Port 8080 is usually then the printers' own listener, which answers only the
    printer routes.
- **`public_url`:** the same `https://` address, so `link` and the password window send
  people to it.

The certificate also has to be one the server machine trusts, because the bot checks it
against the system's certificate store:

- **A Let's Encrypt certificate:** nothing to do.
- **A self-signed one, while waiting for a real one:** add it to the machine's store
  before saving the two settings. Saving restarts the module, and the module reads the
  store when it starts:
  ```
  sudo cp <certificate>.pem /usr/local/share/ca-certificates/<name>.crt
  sudo update-ca-certificates
  ```
  Once the real certificate is in place, remove that file and run
  `sudo update-ca-certificates --fresh`.

Both settings take effect when saved; the module restarts on its own. Run
`/prusaconnect bot`, then post a `status` in #bots: its camera pictures show that the bot
signs in.

## Updating and going back

- **To update:** `deploy/deploy.sh push`, then **Update** on the Extensions page, as in
  the README. If the new version does not start within a minute, the server goes back
  by itself.
- **To go back by hand:** push the older release from a checkout,
  `deploy/deploy.sh push rpi@<server> bin/release/<version>`, then install it. Since
  beta.4 the server refuses an older release than the one installed
  (`MODULE_DOWNGRADE_REFUSED`) unless the install allows a downgrade: `POST
  /api/v1/modules` with `"allow_downgrade": true` and `version` set to the older one.
  0.12.3 to 0.12.1 and back was tested this way on beta.4; the state file carried over
  both ways. On the server, `deploy.sh` also keeps the release it replaced, as
  `/var/lib/prusa-connect/modules-local/slack-bot.previous`.
- **An install comes only from a release the server lists** since beta.4: the
  `core.modules_local` folder that `deploy.sh push` fills, the modules folder's
  `index.json`, or the marketplace. `from` must name that folder.
- **The state file has been schema 2 since 0.3.0.** Going back to a release before
  0.3.0 is not supported.
- **Before going back to a release before 0.15.0, unlock every printer and empty
  `printer_authorizations`, then wait until the Blocks line of `bot` says "none"** (a
  minute after the restart). An
  older release does not read the blocks a rule wrote, and its unlock would lift
  none of them. Otherwise lift them by hand on each printer's Printer tab.
- **Going back to a release before 0.14.0 forgets which members hold the
  authorizations in `printer_authorizations`.** 0.14.0 or later learns them again at
  each member's next check, so the daily sweep restores them within a day.
- **Going back to a release before 0.17.0 during a print** can turn its "Uploaded by" or
  "Print requested by" into "Started by" when it ends.
- **Unlock every printer before going back to a release before 0.13.0.** An older
  release keeps the locks in the state file but does not read them, so it cannot lift
  their blocks. Otherwise lift them by hand on each printer's Printer tab.

## When something is wrong

| you see | meaning | do |
|---|---|---|
| `bot`: Slack "token refused" | a Slack token was revoked or pasted wrong | new tokens from the Slack app, then the settings page |
| Status messages fail with `missing_scope` (log) | the app lacks a scope, or its approval is pending | approve or reinstall the app with the scopes in `slack/app-manifest.yaml` |
| "The bot is not in this channel" / `not_in_channel` | the bot user was never invited | `/invite @printer-bot` in #bots |
| "Account features are off: admin_password is not set" | no password for `slackbot` | set `admin_password` |
| Account commands say the bot cannot reach the server, and the log shows 401 or `LOGIN_LIMITED` | `slackbot`'s password changed, or too many sign-ins | set the current password. A login limit clears by itself |
| The same, and the log shows `x509:` | the bot does not trust the server's certificate, or `server_url` names an address the certificate does not carry, such as 127.0.0.1 | see [When the server moves to HTTPS](#when-the-server-moves-to-https) |
| The same, and the log shows 404 `ROUTE_NOT_FOUND` | `server_url` still points at port 8080, which became the printers' own listener when the server moved to HTTPS | set `server_url` to the server's `https://` name |
| "Linking is off: the module's public_url is not set" | `link` needs the address people open the server at | set `public_url` |
| `signup` says the bot "cannot check your membership" | denhac.org or Slack did not answer, or the member page's layout changed | try later. If it lasts, see whether the page changed (`internal/verify`) |
| `bot`: the sweep says "no member checked qualifies…" | the breaker held a full sweep | look at a member page by hand. If the authorization was renamed, set `verify.authorization` |
| `bot`: the sweep says "no member who held … has it on their page now" | the breaker kept a full sweep from taking an authorization from everyone at once | look at a member page by hand. If denhac renamed the authorization, change it in `printer_authorizations` |
| A print started at the printer's screen names nobody in #bots | the file came from a USB stick or straight to the printer's PrusaLink, it was sent over 24 hours ago, or the module or the server restarted since | nothing. If the log says "could not tell who sent a file" at the time it was sent, the reason is on that line |
| The log says "the instruction the server names did not start this print" | a print told to start through the server never began, and its instruction turned up on a later one | nothing: the bot leaves out "Started by" for it |
| A member says a printer is gone from their list | the printer is locked, or a rule says it needs an authorization they do not hold | `status` in #bots says when it is locked, and their `whoami` when it needs an authorization. A member just given the authorization runs `/prusaconnect refresh` |
| A member who holds the authorization is still blocked | their page has not been read since denhac gave it, or an admin let them through by hand during a lock that is still on | they run `refresh`; `lookup` shows whether the bot records the authorization |
| `bot`: a printer authorization says "applied once the sweep has read every member's page" for longer than a few minutes | the sweep is waiting on denhac, or its account list could not be read | wait for the next look; the log's `sweep` lines say why |
| `bot`: a printer authorization says "not on the server yet" for a printer that is there | the name in `printer_authorizations` is not the printer's name on the server | use the printer's name exactly as `status` shows it, or its id |
| `bot`: a printer authorization says "not applied yet" | the printer was added or renamed since the bot's daily look | wait for the next one, or press **Restart** on the Extensions page, which applies it about a minute later |
| The bot stops answering after a setting was saved, and the Extensions page says the module refused its settings | a value the bot does not take, such as a `sweep_interval` under `1h`. The server saves it before the bot reads it, and does not go back to the old one | set a value it takes and save; the bot starts again on its own |
| `lock` says the bot "could not block every account on it yet" | the server refused a block, or the account list could not be read | nothing: the bot tries again every 5 minutes. If it lasts, the log's `lock:` lines say why |
| A member still sees a locked printer | they are an admin, a block was lifted by hand, or their account was made in the last 5 minutes | look at the printer's Printer tab in the web app |
| A status posted in #bots has no picture of a printer, and the window does not say why | no camera on the server for that printer, and no `cameras` override | add the camera on the server |
