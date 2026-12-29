# Changelog

Newest first. Each heading is a version in `module.yaml`. A change to what the
module ships raises that version, so the server's Extensions page offers it as an
update.

## 0.19.4 - 2026-12-28

- **A start post no longer carries the file of the print before when the printer is slow to
  name its own.** The server shows a new print under the last file until the printer says
  which one it is. The bot waited 8 seconds for that, and an MK4S took 13, so the post named
  the file somebody else had printed, and tagged nobody. The bot now waits up to a minute
  when the printer was just told to print another file.

## 0.19.3 - 2026-12-26

- **The post about a printer that needs a person says what it needs.** Prusa's printers
  send most questions as a code and no words, and the bot dropped the code, so the post
  only said "the printer is waiting". It now says, for example, "the filament this file
  needs is not loaded, or is of another type", and links to Prusa's page about the code. A
  code the bot has no words for is posted as its number, with the link.
- `status` says the same after "Asking:".

## 0.19.2 - 2026-12-26

- **A printer that needs a person tags the one whose print is waiting.** The post in #bots
  ends with the same line as the print's start post, such as "Started by @someone", so they
  are notified. It names nobody when the start post named nobody, or when nothing is
  printing.

## 0.19.1 - 2026-12-26

- **Too many wrong codes at `link` no longer lock a person out** until the module restarts.
  Starting again with `link`, as the answer says to, works.
- **A change the printer server refused is tried until it goes through.** The bot said "It
  will try again" and did so once. Now each hourly look tries again: turning a claimed
  account on, turning a suspended one off, and deleting an account a signup replaced.
- **A claimed account is no longer suspended by mistake.** One the bot could not turn on
  at first could be filed as suspended "by an admin on the server", even when the second
  try worked.
- **A lifted suspension stays lifted.** One whose first try had failed at the server could
  be carried out again after an admin lifted it.
- **One slow window no longer holds up everyone else.** While a window's answer took a
  moment, commands from other people waited too, and Slack could tell them the command
  failed.

## 0.19.0 - 2026-12-26

Less to maintain: about 750 fewer lines of code, and a design document less than half as
long.

- **A block has no exceptions.** Until now, a block an admin lifted by hand on a printer's
  Printer tab let that person keep the printer. The bot now writes it again: within 5
  minutes on a locked printer, and at its next look on one that needs an authorization.
  For a class whose teacher is not an admin, use `admin @teacher` and `unadmin` after.
- **The menu no longer waits while the bot is busy with the printer server,** such as
  while it writes a lock's blocks. Neither do `help` and the names in start posts.
- **The `cameras` setting is gone,** with the way to read a camera Pi directly. Pictures
  come from the printer server's cameras, as they did with the setting empty. The server
  drops the stored value at the update.
- **`GET /status` is gone.** `/prusaconnect bot` shows the same. The page `link` opens
  stays.
- `status --here` is gone. The window's box posts the status in #bots.
- `jobs` alone opens its window at once and then fills it in, as `status` does.
- An answer that could not be shown in its window, because it was closed, now comes with
  the window's title.
- State files from before 0.15.0 are no longer fully read; docs/operations.md, "Updating
  and going back", says what that means for an old backup.

**Before this update,** wait until no printer is being locked or unlocked, and look at
`bot`: accounts "let through by hand" on its Blocks line lose the printer.

## 0.18.2 - 2026-12-25

- **`backup` waits for a long backup.** A server that keeps a week of print history needs
  minutes to copy it, and the bot gave up after 30 seconds. It now waits up to 20
  minutes. When the server closes the connection before it answers, as beta.4 does after
  60 seconds, the bot finds the finished backup in the server's list.
- When the server stops a backup at its own time limit, `backup` says so. Beta.4 allows
  30 seconds, enough for about 10 hours of history from seven printers.
  docs/operations.md says what to do about it.
- A second `backup` while the bot is making one starts nothing and says so.
- `deploy/deploy.sh backup` works again on a server whose print history is in the
  service's private `/tmp`, where the first-run wizard can put it.

## 0.18.1 - 2026-12-25

- The box in the `status` window that posts the answer in #bots starts ticked. Untick it
  to see the status in the window alone.

## 0.18.0 - 2026-12-25

- **A status posted in #bots brings the camera pictures with it.** After the status, the
  bot posts a fresh picture from each of the chosen printers that has a camera. The
  window says which pictures it could not get. A status shown only in the window posts
  nothing, as before. `status --here` does the same.
- **`snap` is gone**, and `snapshot`, `cam` and `camera` with it: `status` does its work.
  The menu, `help` and the box to tick in the `status` window say that the pictures come
  along.
- The cameras are asked for their pictures all at once instead of one after the other,
  so a slow camera holds up the rest less.

## 0.17.3 - 2026-12-24

- **`status` says whose print it is**, in the words of the start post ("Started by",
  "Print requested by" or "Uploaded by"). It gives the person's Slack display name and
  does not mention them, so nobody is notified. A print whose person the bot does not
  know has no such line.

## 0.17.2 - 2026-12-24

- **`status` is easier to read**, in the window and in #bots. Each printer has the full
  width to itself instead of a cell in a two-column grid: a dot, its name and its state,
  then the file and a progress bar with the time left, each on a line of its own.
  - Green is free, blue is working, yellow waits for a person (paused, asking something,
    or finished with the print still on the bed), red is an error, and white is offline.
  - A file's name is shown without its extension and without what PrusaSlicer puts at its
    end (nozzle, layer height, material, printer, time), and a very long one is
    shortened. Posts and `jobs` still give the full name.
  - A printer that needs another authorization is no longer marked as such in `status`.
    `whoami` still says which printers a member cannot use, and why.
  - Temperatures show only when a heater is on or still at 50 °C or more. A heater at its
    target shows one number, and one on its way "180 → 215 °C".

## 0.17.1 - 2026-12-24

- **The new username and password can be copied on a phone.** Slack on an iPhone does not
  let anyone select the text of a window, so `signup` and `password` now show both in
  text boxes. Press and hold one to copy it. Editing a box changes nothing on the server.
- Those windows have a "Done" button, because Slack asks for one on any window with a
  text box. It closes the window. Slack sends the bot what the boxes hold when it is
  pressed, and the bot drops that without reading or logging it.

## 0.17.0 - 2026-12-24

- **A print started at the printer's screen says whose it is.** Backing out at the
  printer to change the filament and starting again from its screen makes a second
  print, which named nobody. Its post in #bots now ends with one of:
  - "Uploaded by @someone": who sent the file to that printer, from the web app or
    from PrusaSlicer through the server.
  - "Print requested by @someone": who last told the server to print it, when that is
    not the person who sent it, or nobody knows who did. It holds until a print of the
    file finishes. A request the printer refused does not count.

  Both are kept for 24 hours, in memory only, so a restart of the server or the module
  forgets them. A file from a USB stick, or sent to the printer's own PrusaLink, names
  nobody. Neither does a file whose sender is in doubt.
- **"Started by" is checked.** The server can hand the instruction of a print that never
  began to that printer's next one. The sender is no longer named when the instruction
  was for another file, when its file was replaced since, or when it is over 10 minutes
  older than the print. The log says so.
- **A start post names the right file.** For up to a few seconds the server can have a
  new print under the file of the one before. The bot now reads it again, and posts a
  second print of the same file in a row 8 seconds later than before, once it is sure.
- The module follows three more event types (`device.transfer.started`,
  `device.transfer.settled`, `device.command.requested`) and reads
  `GET /api/v1/transfers`. It asks for no new permission.

## 0.16.2 - 2026-12-24

- `bot` says of a printer authorization that is "not applied yet" that the bot looks
  once a day, and a minute after a restart. It still said "every few minutes", which
  0.16.0 changed.
- `sweep_interval` and `delete_after` say on the Extensions page that the shortest time
  they take is `1h`, and the refusal of a shorter one says it more plainly. The server
  saves a refused value and the module stays stopped until it is corrected.
- The docs say to press Restart on the Extensions page to apply a printer authorization
  at once. "Save any setting" was wrong: saving without a change restarts nothing.

## 0.16.1 - 2026-12-20

- The printer windows and the help say "Choose" where they said "Tick": "Choose
  printers and see their last prints", "Choose the printers to lock", and so on, in
  `status`, `jobs`, `snap`, `lock` and `unlock`.

## 0.16.0 - 2026-12-20

Fixes from an architecture review of 0.15.0, and a slower cadence for printers that
need an authorization.
- **A printer that only a rule holds is kept in step a minute after each start and
  then once a day**, and at once after anything the bot does itself (signup, link,
  `refresh`, `admin`, each sweep). 0.15.0 looked every 5 minutes. Locked printers are
  still looked at every 5 minutes, and the 5-minute look now touches them alone.
- **A rule that waits for the sweep leaves its printer's blocks as they are.** In
  0.15.0 it lifted them until the sweep had read every member's page: renaming the
  authorization in the setting, turning the sweep on, or editing a rule while the
  printers could not be read opened the printer for some minutes. An unlock of such a
  printer now waits too, and says so.
- **A full sweep opens a new rule only if it could read at least 9 member pages in
  10.** One during a denhac outage is tried again at the next hourly look, so holders
  are not blocked because their page could not be read.
- **Before a lock or an unlock, the printer is brought in step under the reason that
  held until then**, so a block an admin lifted by hand keeps the reason it was lifted
  for: lifted for the rule, it outlasts the lock; lifted during the lock, it ends with
  it.
- **A block write that fails stays under `writing`**, and the next look takes it for
  the bot's own if the server holds it. Before, a write cut off by a timeout or a
  restart could leave a block the bot would never lift. This was so for locks since
  0.13.0.
- **A printer gone from the bot's list is left as it is**, its blocks with it, and
  `bot` says so. On beta.4 such a printer is retired or out of the module's sight,
  which keeps its grants; 0.15.0 forgot it.
- **`bot` has a Blocks line**: every block the bot wrote, per printer, with why and the
  accounts let through by hand, or "none". It is what to wait for before going back
  to an older release. GET /status has it as `blocks`.
- **A rule that matches no printer** is warned about once a start and when the
  printers change, and `bot` names printers with a similar name. The server names a
  new printer "<model> <serial>", so a rule such as "Prusa XL" matches only once the
  printer is renamed to that.
- **`sweep_max_changes` 0 also holds back taking an authorization away**, and reports
  it held.
- **The rename breaker for an authorization trips at 2 holders**, down from 4: if
  every holder loses it in one pass, nobody does.
- A pass over the blocks reads the account list only when some printer needs it, and
  stops after 2 minutes, so a server that hangs no longer holds up account commands.

## 0.15.0 - 2026-12-20

Printers that need a second authorization are enforced: every account without it is
blocked on them.
- A printer that `printer_authorizations` names is blocked for every account whose
  member's page does not list the authorization, in any state, and for every other
  account that is not a viewer. Admins and the bot's own account never are. It is the
  same block a lock writes: the printer leaves those members' list in the web app,
  camera included, and takes nothing from them.
- Nobody is blocked until a full sweep has read every member's page for the
  authorization. A rule naming one that no full sweep has read makes the sweep's next
  look a full pass, a few minutes after the restart a settings change causes, so its
  holders are never blocked while the bot does not know them yet. With the sweep off,
  a rule applies at once.
- `signup`, `password` and `refresh` let a new holder through at once. The sweep blocks
  a member again once it takes the authorization away (two checks at least 20 hours
  apart). The blocks are kept in step after every account change and every 5 minutes.
- Locks and rules share one record of blocks per printer, `accounts.blocks` in the
  state file. 0.13.0 and 0.14.0 kept a lock's blocks on the lock; they move there when
  the state is read. Unlocking a printer that needs an authorization gives it back to
  the members who hold it only, and the unlock says so in its answer and in #bots.
- A block an admin lifts by hand on a printer that needs an authorization stays
  lifted while the rule names the printer. One lifted during a lock lasts until the
  unlock, as before.
- A rule that names a printer by name is pinned to that printer's id, so renaming the
  printer on the server lifts no block; `bot` says to rename it in the setting too.
  The pins hold while the printers cannot be read. A printer deleted from the server is
  forgotten.
- `status` shows such a printer as "needs <authorization>", `whoami` names the printers
  an authorization opens or keeps from the person, and `bot` shows per rule the holders
  and the accounts blocked. GET /status has `rules` in place of 0.14.0's
  `printer_rules` and `holders`.
- **Before going back to an older release**, unlock every printer and empty
  `printer_authorizations` until `bot` shows no blocks: an older release does not read
  them.

## 0.14.0 - 2026-12-20

Groundwork for printers that need a second authorization, such as "Multi Tool 3D
Printer User". **Nobody's access changes in this version.**
- A new setting, `printer_authorizations`, names the printers that need an
  authorization beyond the one an account needs, by printer name or id, such as
  `{"XL Multi": "Multi Tool 3D Printer User"}`. It may name a printer the server does
  not have yet. A rule that is empty, names a printer twice, or names the authorization
  every account needs already refuses the start, with the reason.
- Each member's record keeps which of those authorizations their denhac page lists
  (`holds` in the state file), and nothing else from the page. `signup`, `password`,
  `link` and `whoami` record one at once. The sweep records them too. It takes one away
  only after two checks without it at least 20 hours apart, as a lapse works. A full
  sweep that would take an authorization from all of its 4 or more holders at once
  takes it from nobody, and says so. An account's role never changes because of this.
- `/prusaconnect refresh` is another word for `whoami`, which reads the member's page
  again. A member who has just been given the authorization runs it. `whoami` shows
  each authorization a rule names, `lookup` shows since when the member has held it,
  and `bot` lists the rules, how many members hold each, and printers not on the
  server yet.
- An account needs "3D Printer User" as before. A second authorization will only add
  printers.
- Planned next: blocking members without the authorization on those printers, with
  the blocks a lock writes. `docs/design.md`, "Printers that need another
  authorization", says why blocks (a grant only adds, and beta.4 has no route for
  groups) and how they will share the lock's records.
- Going back to 0.13.0 forgets the records; 0.14.0 learns them again at the next
  check.

## 0.13.0 - 2026-12-17

- Admins can lock printers, to keep them for a class or for maintenance:
  `/prusaconnect lock <printer> [reason]` and `/prusaconnect unlock <printer>`, each
  confirmed with a button. Alone, each opens a window with a box to tick for each
  printer, and both are on the admin page of the `/prusaconnect` menu.
- A lock writes the server's own block on that printer (`device:<id>#blocked`) for
  every account that could use it: each member account the bot looks after, in any
  state, and any other account that is not a viewer. Admins and the bot's own account
  are never blocked. A blocked account loses the printer from its list, and can send
  it nothing, through the web app, an app token or a slicer. A print already running
  goes on, and the printer's own screen and USB port are not reached.
- The bot keeps a lock in step: an account made while the printer is locked is
  blocked at once, one made an admin is let through, and changes made by hand on the
  server are taken in within 5 minutes. A block an admin lifts by hand on the printer's
  page stays lifted until the unlock, which is how one person, such as a class's
  teacher, keeps a locked printer.
- `unlock` withdraws only the blocks the bot wrote, so a block written by hand
  outlives a lock. A lock or unlock cut short by a crash or a server error is finished
  at the next look.
- A lock and an unlock are posted in #bots with who did it and the reason, `status`
  shows a locked printer as "locked for admins", and the sweep's report of grants
  written by hand leaves out the bot's own blocks.
- No new permission: the blocks are written as the bot's admin account, like the
  account changes. The state file keeps the locks under `accounts.locks`, and an older
  version reads the file and ignores them (unlock first before going back: an older
  version cannot lift them).

## 0.12.3 - 2026-12-14

- Built against the SDK `v0.1.0-beta.4`, which needs Go 1.27.5, and tested on a
  prusa-connect 0.1.0-beta.4 server. Nothing the module uses changed, and the state file
  is written byte for byte as before.

## 0.12.2 - 2026-12-13

- The manifest declares port 443 as well as 8080 for `server_url`. A server that serves
  HTTPS itself is reached at the name on its certificate, on 443. 8080 stays for the
  default, plain http on loopback. The server shows this list on the Extensions page and
  does not enforce it, so 0.12.1 already worked over HTTPS. The `server_url` summary
  says which address to use.
- The operations guide says what to change when the server moves to HTTPS: both
  addresses, and the machine's certificate store while the certificate is self-signed.
  Two new troubleshooting rows cover `x509:` and a 404 from the printers' port. The
  test server moved on 2026-12-13.

## 0.12.1 - 2026-12-13

- Built against the SDK `v0.1.0-beta.3`, and tested on a prusa-connect 0.1.0-beta.3
  server. Nothing the module uses changed. Beta.3 names a new backup by its time and
  version alone, such as `20261213T203500Z-0.1.0-beta.3`, and `backup list` shows it so.

## 0.12.0 - 2026-11-28

- `/prusaconnect` alone opens a menu: one choice for each command the person may run
  there, the printer commands only in #bots, and for an admin, "Admin commands…" on a
  page of its own (Slack draws at most 10 choices). A command that takes words asks
  for them on a second page: a Slack user to pick, or a username or member code to
  type, and a reason. Typing a command still works, and `help` still lists them.
- The command picked answers in the menu's window: its message, its own window (the
  printer pickers, signup, a new password) and its confirm buttons. A window closed
  meanwhile gets the answer as a direct message.

## 0.11.0 - 2026-11-28

- A print's start post in #bots says who started it: "Started by @someone", a Slack
  mention, for a member or a linked admin. An account the bot links to nobody is named
  by its username. The line stays when the post is replaced by the outcome. A print
  started at the printer's own screen, or one that began while the bot was not
  running, names nobody.
- The bot reads who sent the start instruction from the server's command record
  (`GET /api/v1/commands/{id}`), signed in as `slackbot`, since who commanded a printer
  is audit the server tells only an admin. Without `admin_password` prints name nobody.

## 0.10.0 - 2026-11-26

- Fewer writes to the Pi's SD card. The status part of the state file is written at once
  only when a post, a thread or an open issue changes; its heartbeat and last-event time
  wait up to 10 minutes, and are written when the module stops. A save that changes
  nothing writes nothing. Idle, that is about 150 small writes a day instead of 1,440,
  and a print no longer writes on every event.
- After a crash, the start message says the bot "stopped some time after" its last
  heartbeat.
- `audit.log` in the data directory keeps the account lines (`component=audit`) over a
  reboot, since the Pi's journal is in memory only. It moves to `audit.log.1` at 1 MB.
- `/prusaconnect backup` (admins) makes the server's own backup of its settings,
  accounts and every module's data, kept on the Pi; `backup list` shows the ones kept.
- `deploy/deploy.sh backup HOST [DIR]` makes one and copies it off the Pi, readable
  only by you. `docs/operations.md` says how to restore.

## 0.9.1 - 2026-11-26

- A window whose answer was ready at once (such as `jobs` for a printer with no
  prints) could stay at "Working on it…": the answer reached Slack before the
  window's acknowledgement, which then replaced it. An answer ready within 2 seconds
  now goes in the acknowledgement, and a later one waits until after it.
- `jobs` reads each printer's history within 5 seconds, and says when it could not
  read one, rather than "no prints".

## 0.9.0 - 2026-11-26

- `jobs` opens a window with a box to tick for each printer, even when there is only
  one, and shows the ticked printers' last prints in it. Typing a printer's name still
  answers at once.

## 0.8.1 - 2026-11-26

- `snap` opens its window even when only one printer has a camera.

## 0.8.0 - 2026-11-26

- `snap` opens a window with a box to tick for each printer that has a camera, and
  posts a fresh picture from each ticked one in #bots. The window says how each went.
  With only one camera it posts that one at once, and typing a printer's name still
  posts at once.
- `snapshot`, `cam` and `camera` work as `snap`. Help lists them at the end of snap's
  line, with no lines of their own.

## 0.7.0 - 2026-11-26

- `status` opens a window with a box to tick for each printer, showing its state. The
  ticked printers' status replaces the list in the window, or is posted in #bots when
  "Post the answer in #bots" is ticked. Typing a printer's name, or `--here`, still
  answers at once.
- Windows can hold several fields, and boxes to tick (a menu past 10 choices).

## 0.6.2 - 2026-11-26

- No more limit of 3 signups or password resets per person a day.
- The new-password window says old sign-ins were logged off, in plain words.

## 0.6.0 - 2026-11-26

- `help` groups the commands under headings, each as code with its summary, and lists
  the admin commands only for a linked admin the server confirms.
- Passwords the bot makes are three short words, such as `maple-river-lantern`, from a
  list of 1,138 written for the module. The window asks the person to change it after
  they sign in, and links to their account page when `public_url` is set.

## 0.5.0 - 2026-11-25

- `admin <who>` makes a member's own account an admin, confirmed with a button. It
  takes a linked admin, a member the bot looks after whose account is an operator,
  not suspended or lapsed, and whose member page qualifies. Their Slack user is
  linked as an admin, so the admin commands work for them at once.
- `unadmin <who>` takes it back. The bot takes admin only from accounts it made admin;
  admins made by hand stay untouched.
- Suspending, or a lapse found by the sweep, turns an elevated admin to viewer and
  ends the admin. Admin taken away in the web app is noticed by the next full sweep.
- `password` never sets an admin's password; `lookup` and `whoami` show who is an
  admin the bot made.

## 0.4.0 - 2026-11-25

- The membership sweep, phase 3 of `docs/design.md`. Every `sweep_interval` (default
  daily) it checks each member's page:
  - two failed checks at least 20 hours apart turn the account to viewer (lapsed). A
    member with one failed check is checked again 20 hours later, whatever the interval
  - an account lapsed for `delete_after` (default 90 days), whose member has not
    qualified at a check for as long, is deleted. A suspension record stays
  - at most `sweep_max_changes` (default 5) accounts are turned off, and at most as
    many deleted, in any 24 hours; the rest wait, oldest first. `0` only reports
  - a full sweep of 4 or more members in which nobody qualifies counts no failure
    against anyone, since that is a changed page or authorization name
  - "cannot tell" (denhac down, a changed layout) never counts against anyone
- The sweep takes in changes made on the server: an account deleted or made admin
  there is forgotten, one set to viewer is kept as a suspension, and one set back to
  operator while lapsed or suspended is set to viewer again. It logs accounts the bot
  does not look after, and grants written by hand on single printers, and touches
  neither.
- Unfinished journal entries are retried at every sweep, not only at a start.
- `unsuspend` keeps the suspension when the account cannot be turned back on.
- `bot` and `GET /status` show the last sweep; `lookup` shows a member's last check
  and when a lapsed account will be deleted.

## 0.3.2 - 2026-11-25

- Passwords the bot makes are 12 characters, down from 24.
- `snap` in a channel the bot has not been invited to says to invite it.

## 0.3.1 - 2026-11-25

- `snap` logs why it could not get or post a picture, instead of only telling the
  person it failed.

## 0.3.0 - 2026-11-25

- Accounts, phase 2 of `docs/design.md`. denhac members whose member page shows ACTIVE
  and the "3D Printer User" authorization:
  - `signup` makes an operator account, and shows the password once, in a window. A
    taken name offers the next free numbered name, or the person types their own. A
    changed denhac name offers to replace the account
  - `password` sets a new password on their own account, and turns a lapsed account
    back on
  - `whoami` says what the bot knows about them
  - `link` claims an account made before the bot, or recognises an admin
- Admins (linked to an account the server confirms is an admin) get `suspend`,
  `unsuspend` and `lookup`.
- Every account change is journaled and finished after a crash. The bot never creates,
  changes or deletes an account that holds admin, nor its own.
- The settings `public_url` and `verify`. The state file is schema 2; schema 1 is read
  and converted.
- The Slack app's command sends mentions escaped (`should_escape: true`).

## 0.2.1 - 2026-11-25 (on the test server only)

- Camera stills come from the server's own cameras, found by printer, signed in as the
  bot's account (`admin_password`). A Pi address in `cameras` still wins for that
  printer, and lets `snap` wait for a fresh picture.
- The settings `server_url`, `admin_username` and `admin_password`.

## 0.2.0 - 2026-11-25 (on the test server only)

- Status in the status channel (#bots), phase 1 of `docs/design.md`:
  - each print's start, with its ending threaded under it and a camera still
  - a printer waiting for a person, after 30 s, and when it is answered
  - a printer that drops off during a print, after 2 min, and when it is back
  - the bot's own start, after a gap or a new version
- After a restart, the bot reads the fleet again and posts only what it missed,
  never the same thing twice.
- `/prusaconnect status`, `jobs` and `snap`, in #bots.
- The settings `cameras` and `issue_reasons`.
- Log lines no longer carry a timestamp of their own: the server's log has one.

## 0.1.0 - 2026-11-25

- The module skeleton (phase 0 of `docs/design.md`).
  - It runs under the server, reads its settings, and idles until it has the Slack
    tokens.
  - It connects to Slack over Socket Mode.
  - It answers `/prusaconnect help` and `/prusaconnect bot` to anyone in the workspace
    except guests.
  - `GET /status` reports its health.
