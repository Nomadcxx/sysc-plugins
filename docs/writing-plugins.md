# Writing a plugin

How to add a plugin to this repository. Releasing it is covered in
[publishing.md](publishing.md), and the layout rules views must follow are in
[plugin-ui-rules.md](plugin-ui-rules.md).

Each directory under `plugins/` is a complete sysc-shell plugin: a
`manifest.json` plus the source of a `bin/` executable that speaks the
shell's plugin wire protocol. The protocol types come from sysc-shell's
`plugin/v1` package, consumed as a normal Go module dependency.

## Adding a plugin

1. `mkdir plugins/<name>` and write its `manifest.json` (see any existing
   plugin; `go run ./tools/validate-manifests` enforces the schema).
2. Implement the plugin as a library package in `plugins/<name>/` and a
   `main.go` under `cmd/sysc-plugin-<name>/` that handshakes via
   `plugin/v1`'s `Client` and serves its views.
3. Add the plugin to `PLUGINS` in the `Makefile` and to the table in the README.
4. Add a scene, `plugins/<name>/capture_test.go` (copy `plugins/timer/capture_test.go`),
   that builds your real panel from invented data, then run
   `make capture PLUGIN=<name>` and commit the `screenshot.png` and
   `thumbnail.webp` it writes. CI fails a new plugin without them. See
   "Thumbnails" in [publishing.md](publishing.md).
5. Validate every view tree with `v1.Validate(...)` in a test — the host
   rejects invalid trees at render time. Validation is geometry-blind, so lay
   every view out with `plugin/lint` at the sizes the host uses: see
   [plugin-ui-rules.md](plugin-ui-rules.md).

Notes the hard way taught us:

- Icon names must come from the shell's catalogue (`render.IconNames()` in
  sysc-shell: weather, battery, camera, record, notifications, close,
  schedule, ghost, sysmon gauges). They are `[a-z0-9-]` identifiers — no
  underscores — and an unknown name fails the host's conversion. A small
  Material subset also exists under underscore names (`download`, `refresh`,
  `restart_alt`, `upload`, `lock`, ...); matching entries from
  `render.MaterialIconNames()` work too. Additions need a sysc-shell font
  update.
- Text tones are `normal`, `error`, `subtle` and `accent` (the last two
  from plugin/v1 minor 1); interactive nodes need
  `ID`, `Name`, `Role`, and a non-empty `Events` list; buttons cannot carry
  children (put the icon on the button itself).
- The wire vocabulary has no grid or desktop-widget view kind; compose grids
  from rows/columns, and note that noctalia desktop widgets are not portable.

## Process lifetime

The host starts a plugin in its own process group, not the shell's. That group
is what a forced stop signals, so a plugin has to know which of its processes
may outlive it.

An orderly exit is the plugin's responsibility. When the shell closes a plugin
it writes `host.shutdown` to the plugin's standard input and waits four
seconds for the process to exit. A plugin that exits inside that window is an
orderly exit. A plugin that ignores the message is stopped the hard way: once
the four seconds are up the whole group gets `SIGTERM`, and `SIGKILL` a
quarter of a second later. The same group is signalled when the handshake is
rejected and when the shell's own context is cancelled, so a plugin that never
got as far as a handshake falls under the same rule.

```go
for {
    msg, err := c.Recv()
    if err != nil {
        return err
    }
    if _, ok := msg.(*v1.HostShutdown); ok {
        stopTheChildrenYouStarted()
        return nil
    }
}
```

The host does not touch the children of a plugin that exits on its own. A
plugin may therefore hand a process to the session on purpose, as long as that
process is not in the plugin's group:

- start it through the `open-url` host call, which goes through the session's
  own launcher and needs the `open-url` capability, or
- start it with `setsid` when it is the plugin's own binary.

What the plugin owns stays the plugin's business: stop the children it started
itself, and keep the state that should survive a restart in `state.set`, which
the host stores under the plugin's own namespace.

## Protocol history

The protocol grew for this work: plugin/v1 minor 1 adds `subtle` and
`accent` text tones (muted foreground and theme accent) and the host now
honours node Height, so views can carry text hierarchy and fixed-height
rows. The timer is the first rebuild; the rest follow its patterns.

## The shell's location

From protocol minor 26 a plugin can read the place named in Settings >
Weather instead of asking for its own coordinates. Declare the `location`
capability, which needs `"protocol": {"major": 1, "minor": 26}`, then call
`location.get` (`v1.CallLocationGet` with `v1.LocationGetParams{}`). The reply
is a `v1.Location`:

- `configured` is false when the user has set no location. Use your own
  setting then; never read it as 0,0.
- `pending` is true while a configured city is still being geocoded. Use your
  own setting until a later answer resolves it.
- `latitude`, `longitude` and `label` name the place, for example "London".

The host pushes `location.changed` (`*v1.LocationChanged`) to granted plugins
on minor 26 or later when the place changes. Ask again on your own refresh
too: a city that finishes geocoding later causes no config reload, so nothing
pushes it. Air Quality & Pollen (`cmd/sysc-plugin-airquality`) follows this
pattern, with a setting to opt out.

A credential, such as an API key, belongs in a string setting with
`"secret": true`. The shell draws it masked and keeps it out of screenshots
and screen shares.

Protocol minor 27 adds manifest-declared service actions and typed service
status. A service entry can list allowed action IDs and one `quick_action`:

```json
"services": [{
  "id": "lid-guard",
  "actions": ["enable", "disable", "toggle", "refresh", "status"],
  "quick_action": {"label": "Lid Guard", "icon": "laptop", "action": "toggle"}
}]
```

The host checks every action against this allowlist. It shows `quick_action`
on the Control Center Home page while the plugin is enabled. Its icon must
exist in the shell icon catalogue, and its action must appear in `actions`.
Plugins receive `service.action` and report observed state through
`service.status`, including `state`, `busy`, `message`, and `revision`.

The same-user CLI can request an action:

```sh
sysc-shell ipc plugin.action '{"plugin_id":"org.sysc.lid-guard","service_id":"lid-guard","action_id":"toggle"}'
```

The IPC method returns after the host queues the request. The plugin sends
`service.status` after it observes the result.

## Notification buttons

From protocol minor 29 the actions in `v1.NotifyParams.Actions` appear as
buttons on the toast, and a click comes back to the plugin that posted it as
`notify.action` (`*v1.NotifyActionEvent{ID, Key}`). `Key` is the action's key;
`ID` is the notification service's id, not the `notify` call's result. Add an
action with the key `default` and an empty label to hear a click on the toast
body. A click carries no view revision, so don't apply the stale-revision
check to it. Only the session that posted the toast hears the click: a plugin
restarted since then gets nothing. The daemon needs sysc-notify 0.2.0 or later
to show the buttons; an older one shows the toast without them. bitsub
(`cmd/sysc-plugin-bitsub`) follows this pattern.

## Coloured text

From protocol minor 30 a text node can carry `spans` instead of `text`:
`[]v1.TextSpan{Text, Tone}`, up to 64, with tones from the node tone set. The
host measures and wraps the node as the spans joined, so lint results don't
change; only the paint is coloured run by run. A host below 30 refuses a view
with spans, so check the negotiated minor (`v1.TextSpansMinor`) and send
`text` to an older host. bitsub's header shows how.
