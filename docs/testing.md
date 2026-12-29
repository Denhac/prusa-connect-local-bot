# Testing

For whoever changes the module. The automated tests run on any machine with Go. The
checklist at the end needs the test server, the Slack app, and a member who may sign
up.

## The automated tests

```shell
make check   # gofmt, go vet and every test
make race    # the same tests under the race detector (needs a C compiler)
```

`make release` runs `make check` first. If Go 1.27.5 is not first on `PATH`, add
`GO=$HOME/sdk/go1.27.5/bin/go`.

| where | what it covers |
|---|---|
| `internal/domain` | the commands, the help text, the notification reducer, who a print names, signup, password, link, suspend, admin, locks, the printer authorization records and their blocks, the journal and recovery, and the sweep. Fakes for every port, and a clock the test moves |
| `internal/slack` | Block Kit rendering against golden files, the runner, the poster, profile reads |
| `internal/serverhttp` | the sign-in and the account, camera, grant and transfer routes, against a fake server in the shape of 0.1.0-beta.2, which beta.3 kept. It checks that no admin account and not the bot's own is changed |
| `internal/verify` | the denhac page parser and the profile reading, against made-up pages in `testdata/denhac/` |
| `internal/connect`, `internal/app` | the wire calls, and a whole module lifecycle over a pipe |
| `internal/settings`, `manifest_test.go` | each setting, and that `module.yaml`, `settings.Sent` and `openapi.json` agree |
| `internal/arch` | the import rules: only `internal/slack` imports slack-go, only `internal/app` and `internal/connect` import the SDK, and the domain imports only the standard library |

### Golden files

`internal/slack/testdata/golden/` holds the Block Kit a message renders to. After a
deliberate change to a message, regenerate them, then read the diff before
committing:

```shell
go test ./internal/slack/ -update
git diff internal/slack/testdata/
```

### Rules for test data

- **Never real member data.** No real names, member codes, Slack IDs, account IDs or
  addresses. Use made-up ones such as `ABCD`, `Example User` and `printserver.example`.
- The fixtures in `internal/verify/testdata/denhac/` are made up in the shape of the
  real page. When denhac changes the page, write a new made-up fixture from the new
  shape. Never save a real member's page.
- A test that fails must fail with what it got and what it wanted. Before trusting a
  new test that passed the first time, break the code it covers once and watch it
  fail.

## On the test server

The test server is a Raspberry Pi running prusa-connect 0.1.0-beta.4, with the module
installed from `core.modules_local`.
- Deploy as the README says.
- Read the log with `deploy/deploy.sh status rpi@<server>`, or the `journalctl` lines
  in [`operations.md`](operations.md).
- Scripts that run on the Pi must not print a token, a password, or a raw HTTP body.
- The sweep can be watched without waiting a day: its first look comes 2 minutes
  after the module starts. Every settings change restarts the module.

The checklist uses the test server's real printers.

## The checklist

Run it before a release that matters, and after a change to the area it covers. Each
line says what to do, then what must happen.

### Install and health

- [ ] Push a release and choose **Update** on the Extensions page. It becomes `ready`
      without asking again for what it already has, and the settings are kept.
- [ ] `/prusaconnect bot`. The version is the new one; Slack is connected; status
      messages and accounts are on; the sweep line is there.
- [ ] Restart the server. The module comes back by itself, and `bot` answers.
- [ ] Downgrade to the release before, then update again. Both start, and the state
      file survives.

### Status messages

- [ ] Start a real print. #bots gets the start with a camera still, and its end with a
      still in the same thread.
- [ ] Start a print from the web app as a linked member or admin. The start post says
      "Started by" and mentions them, and still does after the print ends.
- [ ] Send a file from the web app with Print, back out at the printer (its filament
      question will do), then start the file from the printer's screen. The second start
      post says "Uploaded by" and mentions them. A file from a USB stick names nobody.
- [ ] The same with a file sent from PrusaSlicer.
- [ ] Print one file, then another. Each start post names its own file. A second print
      of the same file in a row is posted about 8 seconds after it starts, or up to a
      minute when the web app was used to print another file just before.
- [ ] Press Print in the web app on a file somebody else sent, back out, and start it
      from the screen. The post says "Print requested by" and mentions the one who
      pressed Print.
- [ ] Restart the server mid-print. Nothing is posted twice, and the end still lands in
      the thread.
- [ ] A printer that waits for a person (`awaiting_operator`) mid-print posts once, as a
      new post that says what it needs and mentions the person its start post names. Send
      a file sliced for a filament that is not loaded to see one. One that waits while
      nothing prints mentions nobody. A printer that drops off mid-print posts once.
- [ ] `status` in #bots opens a window listing every printer with its state. The box
      "Post the answer in #bots" starts ticked. Ticking two printers and pressing Show
      posts their status in #bots, followed by a picture from each one that has a camera.
      The window then says "Posted in #bots." and names any picture it could not get.
- [ ] The same with "Post the answer in #bots" unticked shows the status in the window,
      and posts nothing.
- [ ] The same with every printer ticked: all the pictures arrive, and the window does
      not stay at "Adding the camera pictures…".
- [ ] `status` of a printer whose start post names somebody says the same with their
      display name, and mentions nobody, in the window and posted in #bots.
- [ ] `jobs` in #bots opens a window of every printer. Ticking some and pressing Show
      lists their last prints in the window. Outside #bots, `jobs` and `status`
      say to use #bots.
- [ ] With the bot removed from #bots, posting a status there says to invite it.
- [ ] `snap` says there is no such command, and neither `help` nor the menu lists it.

### The menu

- [ ] `/prusaconnect` alone, as a member outside #bots. A window lists the account and
      bot commands, no printer or admin commands, and says the printer ones are in #bots.
- [ ] The same in #bots lists `status` and `jobs` too. Picking `status` turns the
      window into the printer picker.
- [ ] As a linked admin, "Admin commands…" opens the admin page. `lookup`, then a person
      picked (or a username typed), shows the record in the window.
- [ ] `suspend` from the menu: its confirm button is in the window, and pressing it
      answers there.
- [ ] Closing the window before a slow answer (`backup`) arrives: the answer comes as a
      direct message.

### Accounts

- [ ] `help` as a member lists no admin commands. As a linked admin, it lists them
      under "Admins".
- [ ] `signup` as a member who qualifies. A window shows a username and a three-word
      password once, asks them to change it, and links to the account page. Signing in
      works.
- [ ] `signup` as someone whose Slack profile does not say Member, or whose page lacks
      the authorization. It is refused, with the reason in words.
- [ ] `signup` when the obvious username is taken. It offers the next free numbered
      name, or lets them type one.
- [ ] `signup` again. It says they already have the account.
- [ ] `password`. A new password is shown once, and the old one stops working.
- [ ] `signup` and `password` on an iPhone and on Android: press and hold the password,
      then copy it. "Done" closes the window, and no "Working on it…" is left behind.
- [ ] `whoami`. It shows the membership, the account and its state.
- [ ] `link`, opening the address signed in as an admin, then typing the code and
      confirming. The person is linked as an admin.
- [ ] `lookup` by mention, username and member code. Each shows the same member, and
      each lookup is an audit line.
- [ ] `suspend <who> testing`, then confirm. The account signs in as a viewer only.
      `signup`, `password` and `link` are refused for them, even though denhac says
      ACTIVE.
- [ ] `unsuspend <who>`, then confirm. The account is an operator again.
- [ ] `admin <who>`, then confirm. The account is an admin; `lookup` shows who made it
      one; `password` refuses to set its password.
- [ ] `unadmin <who>`, then confirm. The account is an operator again. `unadmin` on an
      admin made by hand is refused.
- [ ] No password appears in the server's log or in any Slack message history; it
      appears only in the window.
- [ ] Crash recovery: restart the server just after confirming a suspend. After the
      start the account is a viewer, and the journal is empty.

### Locking printers

Use a test member account and a printer nobody is printing on.

- [ ] `lock <printer> testing` as a member: refused.
- [ ] As an admin, `lock <printer> testing`, then confirm. #bots gets "🔒 … is locked:
      testing" with your name. The printer's Printer tab in the web app lists a block
      for each member account, none for an admin or `slackbot`.
- [ ] Signed in as the member: the printer is gone from their list, and a print sent to
      it from PrusaSlicer is refused. An admin still sees and uses it.
- [ ] In #bots, `status` shows it "Locked for admins: testing".
- [ ] A new member's `signup` while it is locked: their account is blocked at once.
- [ ] Lift one member's block by hand on the Printer tab. Within 5 minutes it is back,
      and the log has a `blocks: some blocks the bot wrote were gone` line.
- [ ] Write a block by hand for another account first, then `unlock <printer>` and
      confirm. #bots gets "🔓 … is unlocked". Every block the bot wrote is gone; the
      hand-written one stays.
- [ ] `/prusaconnect` menu, Admin commands…, lock: the window lists the printers and
      locks the ticked ones. unlock: the window lists only the locked ones.
- [ ] Crash recovery: restart the server just after confirming a lock. Within a few
      minutes of the start, every member account is blocked.

### Printers that need another authorization

Use a test member whose denhac page lists "Multi Tool 3D Printer User" (the holder),
a test member whose page does not (the other), and a printer nobody is printing on.

- [ ] Set `printer_authorizations` to `{"Future XL": "Multi Tool 3D Printer User"}`.
      After the restart, `bot` shows "Future XL needs Multi Tool 3D Printer User
      (… members hold it), not on the server yet".
- [ ] Try `{"Future XL": "3D Printer User"}`. The module refuses to start, and the
      instance shows why, naming `printer_authorizations`. Put the good value back at
      once: three failed starts in an hour switch the module off.
- [ ] Name the test printer instead, such as `{"MK4S Blue": "Multi Tool 3D Printer
      User"}`. Right after the restart `bot` says "applied once the sweep has read
      every member's page", and the printer's Printer tab shows no new block.
- [ ] Within about 5 minutes the log has a `sweep` line with `full=true`, and `bot`
      says "… accounts blocked". The Printer tab lists a block for the other member
      and for any operator made by hand, none for the holder, an admin or `slackbot`.
- [ ] Signed in as the other member, the printer is gone from their list. As the
      holder, it is there and takes a print.
- [ ] `whoami` as the other member says they cannot use the printer and to run
      `refresh`. As the holder it says "yes, for MK4S Blue". `lookup` shows the
      holder's authorization "since …".
- [ ] Lift the other member's block by hand on the Printer tab, then press
      Restart for the module on the Extensions page. About a minute later it is back.
- [ ] `lock` the printer, then `unlock` it. Locked, the holder is blocked too. The
      unlock answers, and posts in #bots, that members with the authorization can use
      it again; the holder's block is gone and the other's is still there.
- [ ] Rename the printer on the server. `bot` says `printer_authorizations still calls
      it "MK4S Blue": rename it there too`, and after a restart the blocks are all
      still there. Rename it back.
- [ ] `bot`'s Blocks line lists the printer with its blocks and "needs Multi Tool 3D
      Printer User".
- [ ] Set `printer_authorizations` back to `{}`. A minute after the restart every block
      the bot wrote on the printer is gone, and `bot`'s Blocks line says "none".

**Losing an authorization takes at least 20 hours**, as a lapse does. The unit tests
in `internal/domain/printerauth_test.go` and `blocks_test.go` cover the timing, the
breaker, the pins and the interplay with locks.

### Files and backups

- [ ] After an account change, `audit.log` in the data directory has its line, and the
      line is still there after the Pi reboots.
- [ ] With nothing happening for 30 minutes, `state.json` is written at most 3 or 4
      times (its modification time).
- [ ] `/prusaconnect backup` as an admin answers "Backup made" with an id. `backup list`
      shows it. As a member, it is refused.
- [ ] The same with more than a day of print history, on a server that allows the time:
      the answer comes after some minutes. A second `backup` meanwhile says one is being
      made. On beta.4 with its default limit, it says the server ran out of time.
- [ ] `deploy/deploy.sh backup rpi@<server> <dir>` saves an archive readable only by you
      that holds `files/module-data/slack-bot/state.json` and `sqlite/host.db`.

### The sweep

- [ ] After a start, `bot` shows a first full pass within a few minutes. The log has a
      `sweep` line with `full=true` and the counts.
- [ ] Set `sweep_max_changes` to `0` with a member who no longer qualifies. Over two
      passes at least 20 h apart, the account stays an operator and the pass shows it
      held.
- [ ] Set it back to `5`. At the next recheck the account becomes a viewer, and `lookup`
      shows it lapsed and the date it will be deleted.
- [ ] With `delete_after` set to `1h` on a test account that has lapsed, the next pass
      after an hour deletes the account. A suspension record of that member stays.
- [ ] In the web app, set a member's account to viewer. At the next full pass it shows
      as suspended "by an admin on the server".
- [ ] In the web app, set a lapsed account back to operator. The next pass sets it to
      viewer again.
- [ ] Make an account by hand in the web app. The next full pass logs it as drift and
      leaves it alone.

**A real lapse takes at least 20 hours.** The time between the two failed checks is
fixed in the code (`recheckAfter`) and is not a setting. The unit tests in
`internal/domain/sweep_test.go` cover the timing. On the server, the lapse lines above
are the slow part of the checklist.
