<p align="center">
  <img src="assets/header.webp" width="920" alt="sysc-plugins">
</p>

The official plugins for [sysc-shell](https://github.com/Nomadcxx/sysc-shell). Each one is a small Go
program the shell starts and talks to over a pipe, so a plugin that crashes takes nothing else down with
it.

<p align="center">
  <img src="assets/gallery.webp" alt="Examples of official sysc-shell plugin panels" width="920" loading="lazy"><br>
  <sub>AI Usage, Calendar, Cat, Faith, Games, GitHub Notifications, Phone Connect, Mini Docker, Moonbit, Notes, ProtonVPN, Screen Recorder, Screenshot, Pomodoro Timer, Wallpaper Depth and World Clock, captured from fixture data.</sub>
</p>

[Documentation site](https://nomadcxx.github.io/sysc/docs/plugins/) · [Plugins](#plugins) · [Installation](#installation) · [Writing plugins](#writing-plugins)

## Plugins

| Plugin | What it does | Needs |
|---|---|---|
| **AI Usage** | AI coding-assistant quotas in the bar, with a detail panel and threshold alerts | |
| **Air Quality & Pollen** | Global air quality and UV, with Australian pollen and thunderstorm asthma alerts for supported locations | |
| **bitsub** | Subscriptions, renewals and trials: keep or cancel from the bar, with reminders, a calendar mirror and MCP tools | `bitsubd` (archPC or any reachable host); [setup](plugins/bitsub/README.md) |
| **Calendar** | Read-only calendar with event views and details | evolution-data-server |
| **Cat** | A bar cat that walks and gallops with CPU load, and grooms, stretches and naps when the machine is idle | |
| **Faith** | A cross in the bar that offers a prayer, and a Scripture panel with cross-references and commentary | |
| **Games** | Multi-launcher game deck: Steam, Lutris, Heroic and Faugus — launch games, see what's running, session history, cover art | Steam / Lutris / Heroic / Faugus (any subset) |
| **GitHub Notifications** | Triage unread GitHub notifications and contribution activity from the panel | `gh` |
| **Herdr** | Monitor herdr terminal sessions and coding agents from the bar, with a session panel | `herdr` |
| **Hermes Agent** | Hermes status, chat, approvals, sessions and models from the bar, for a local or remote bridge | `python3` and `hermes` (Local mode) |
| **Lid Guard** | Toggle lid-close inhibition from the bar, Control Center, or detail panel | systemd user manager, `systemctl`, `systemd-run`, `systemd-inhibit`, `sleep` |
| **Mini Docker** | The Docker whale in the bar, with a panel to manage containers | `docker` |
| **Moonbit** | System cleaner: scan and clean progress from the bar, with a category review panel | `moonbit` |
| **Notes** | Markdown notes and pastel sticky notes for an Obsidian folder, with one box to search or start a note | |
| **Phone Connect** | A paired phone's battery, notifications and recent photos, over KDE Connect | `kdeconnect-cli` |
| **Pomodoro Timer** | Work and break sessions in the bar | |
| **Privacy Audit** | Read-only privacy grades and VPN checks in the Control Centre | `privacybit` (optional) |
| **PrivadoVPN** | Turn PrivadoVPN on and off, and choose a country or city | NetworkManager, a desktop keyring and a PrivadoVPN subscription |
| **ProtonVPN** | Quick connect, server picker and protection status | `protonvpn` |
| **Screen Recorder** | Record the screen or a window, with optional audio and a replay buffer | `gpu-screen-recorder` |
| **Screenshot** | Region, window or screen capture from a bar button, using the shell's own capture engine | |
| **VPN** | Mullvad and Obscura status, connect and location picker, with quick tiles for auto-connect, local network, lockdown and DNS blocking | `mullvad` or `obscura` |
| **ThinkPad** | Fan speed, keyboard backlight and the lid logo light, with profiles that come back on every boot | |
| **System Updates** | Pending repo, AUR and Flatpak updates in the bar, a reboot-needed marker, and updates run in a terminal you can watch | `pacman` (`pacman-contrib` optional) |
| **Wallpaper Depth** | Depth masks for image wallpapers, so scenery can sit in front of the shell's centred clock | `python3` |
| **World Clock** | Labelled clocks for other cities in the bar and panel | |

The manager lists tagged releases. Moonbit and Lid Guard can still be installed from local source checkouts.

## Installation

**Requires:** sysc-shell, and whatever a plugin lists under **Needs**.

### From the shell

Released plugins show up in the shell's plugin manager, which installs them from this repository's
catalog:

```bash
sysc-shell ipc panel.toggle '{"panel":"plugin"}'
```

### AUR

On Arch, install [sysc-plugins-git](https://aur.archlinux.org/packages/sysc-plugins-git) with
your AUR helper:

```sh
yay -S sysc-plugins-git
```

This development package builds the official plugin bundle and installs it
under `/usr/share/sysc-shell/plugins`. Enable the plugins you want in Settings.
Keep one install source per plugin ID; a catalog install or checkout alongside
the packaged copy creates a duplicate.

[Documentation](https://nomadcxx.github.io/sysc/docs/).

### From source

**Requires:** Go 1.26.4+ and `make`. Calendar also needs `pkg-config` and the
evolution-data-server development files (`libecal-2.0`, `json-glib-1.0`); without them
`make install` skips Calendar with a notice and installs the other 16 plugins.

```bash
git clone https://github.com/Nomadcxx/sysc-plugins
cd sysc-plugins
make install
```

`make install` builds every plugin and symlinks each directory into
`$XDG_CONFIG_HOME/sysc-shell/plugins` (usually `~/.config/sysc-shell/plugins`) under its manifest id
(for example `org.sysc.timer`). Because they are symlinks, the clone has to stay where it is. Then
open the plugin manager and enable the ones you want.

To update, pull and run `make install` again.

> World Clock 2.0.0 saves its zones in a new format. Going back to 1.2.0 loses the zone list the next
> time it saves.

## Writing plugins

- [Writing a plugin](docs/writing-plugins.md): layout, the manifest, and what the host will reject
- [Plugin UI rules](docs/plugin-ui-rules.md): sizes and layout checks every view must pass
- [Publishing](docs/publishing.md): per-plugin release tags, the catalog, the thumbnail every plugin ships, and
  running your own plugin source

Any git repository can be a plugin source. Copy the catalog tooling from here and keep a
`catalog.json` at the root of the default branch.

## Development

```bash
make build      # build every plugin into plugins/<dir>/bin/
make test       # go test -race ./...
make validate   # check every manifest.json
make catalog-validate
```

## Attribution

Several plugins port behavior from Noctalia and DankMaterialShell plugins. No runtime compatibility
with either is claimed. Faith bundles public-domain and CC BY texts. Sources and licenses are listed
in [ATTRIBUTION.md](ATTRIBUTION.md).

The VPN plugin is not affiliated with Mullvad VPN AB or Sovereign Engineering Inc. (Obscura). Their
names and marks identify the services the plugin controls.

## License

MIT

---

<a href="https://github.com/Nomadcxx"><img src="https://raw.githubusercontent.com/Nomadcxx/Nomadcxx/main/assets/rama-mark.svg" height="22" alt="RAMA"></a> — terminal-native tooling for the linux desktop.
[More projects →](https://github.com/Nomadcxx) · [Sponsor](https://github.com/sponsors/Nomadcxx) ❤️
