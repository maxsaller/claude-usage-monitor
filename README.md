# Claude Usage Monitor

A small macOS menubar app that shows how much of your Claude usage limits is left.

- **Menubar:** a circle that empties as you use Claude, and the percentage left. Both show whichever limit has the
  least left: the 5-hour window, the week, or the week for Fable.
- **Click:** one bar per limit, filled to the percentage used. The vertical line marks how much of the limit's time has
  passed. If the fill is past the line, you are using Claude faster than the limit allows for.
- **Right-click:** Refresh now, Launch at login, Quit.
- **Notifications:** one at 80% and one at 95% used, once per limit until that limit resets.

It never sends a message to a model, so it uses no tokens.

## Build and run

You need macOS 13 or later, Xcode's command line tools, Go 1.26 or later, and the Wails command line tool:

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
```

Build the app, then open it:

```sh
wails3 build
open "bin/Claude Usage Monitor.app"
```

If your shell can't find `wails3`, run `~/go/bin/wails3 build`. There is no Node step.

To install it, copy the app to Applications before you turn on Launch at login:

```sh
cp -R "bin/Claude Usage Monitor.app" /Applications/
```

The build is signed ad hoc, which is enough for the Mac that built it. Other Macs may refuse to open it, because it has
no Developer ID signature.

`wails3 task test` runs `go vet` and the unit tests.

## Launch at login

Right-click the menubar item and choose Launch at login. The app registers with macOS through `SMAppService`, so it
also appears in System Settings > General > Login Items, and you can turn it off in either place.

## Where the numbers come from

The app reads the same address that Claude Code's `/usage` uses:

```
GET https://api.anthropic.com/api/oauth/usage
Authorization: Bearer <Claude Code's sign-in token>
anthropic-beta: oauth-2025-04-20
```

**This address is not documented.** Anthropic can change or remove it at any time, and the app will then show an error
until it is updated. The app uses these fields of the answer:

| Field | Use |
|---|---|
| `limits[].kind` | `session` is the 5-hour window, `weekly_all` the week, `weekly_scoped` the week for one model |
| `limits[].percent` | percentage used |
| `limits[].resets_at` | when the limit resets; empty until the window starts |
| `limits[].scope.model.display_name` | the model's name, such as Fable |

A limit that is missing from the answer gets no bar. If Anthropic adds a weekly limit for another model, it gets a bar
too.

### How often it asks

Every 5 minutes, and when you open the popover, but never twice within 15 seconds. The line and the countdowns move
without asking.

Five minutes is deliberate. The answers say nothing about a rate limit, but people have reported being locked out of
this address for hours after asking every 30 to 120 seconds
([#31637](https://github.com/anthropics/claude-code/issues/31637),
[#30930](https://github.com/anthropics/claude-code/issues/30930)). The limit is reported to be per account
([#77477](https://github.com/anthropics/claude-code/issues/77477)), so a lockout would also affect `/usage` in Claude
Code. To change the interval, edit `pollInterval` in `monitor.go`.

After an error answer the app waits 10 minutes, then doubles the wait each time, up to an hour. It waits longer if the
server asks for that.

## Your sign-in token

- The app reads the token from the macOS keychain item `Claude Code-credentials` each time it asks for usage. It never
  changes that item.
- It sends the token only to `api.anthropic.com` and does not follow redirects. It never logs the token or writes it
  to a file.
- It does not refresh an expired token, because that could sign Claude Code out. It asks you to open Claude Code, which
  refreshes the token, and picks up the new one within a minute.

The only file the app writes is `~/Library/Application Support/claude-usage-monitor/alerts.json`. It records which
notifications were sent, so that a restart doesn't repeat them.

## When something is wrong

The circle turns into a dashed ring, and the popover says what happened: no sign-in, an expired sign-in, no connection,
or an error from Anthropic. The last numbers stay visible, with their age.

To try out a state, point the app at a file instead of Anthropic:

```sh
open --env USAGE_FIXTURE="$PWD/testdata/usage.json" "bin/Claude Usage Monitor.app"
```

A file that doesn't exist shows the "no connection" state.

## Licence

MIT. See [LICENSE](LICENSE).
