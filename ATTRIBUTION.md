# Attribution

Where each plugin's behavior comes from:

| Plugin | Origin |
|---|---|
| Screen Recorder | extracted from sysc-shell |
| Notes | extracted from sysc-shell |
| Timer | extracted from sysc-shell, with deltas from the noctalia timer |
| Lid Guard | port of [Noctalia Community Lid Guard](https://github.com/noctalia-dev/community-plugins/tree/main/lid-guard), under the MIT license |
| World Clock | extracted from sysc-shell, redesigned in 2.0.0 |
| Calendar | port of the built-in sysc-shell clock-panel calendar |
| GitHub Notifications | port of noctalia community plugin |
| Mini Docker | port of noctalia community plugin |
| Herdr | port of the noctalia community plugin [herdr](https://github.com/noctalia-dev/community-plugins/tree/main/herdr) by Hy4ri |
| Hermes Agent | Hermes Agent is a Go rewrite of the behavior of Nomadcxx/noctalia-hermes-agent, MIT. The bridge script is bundled from that project's v5 port, with the local changes listed in `plugins/hermes/README.md` (approvals, model names, session resume, startup and gateway status). |
| Wallpaper Depth | port of noctalia official plugin |
| Phone Connect | port of DMS DankKDEConnect |
| AI Usage | new; patterns from noctalia ai-usagebar and DMS usage widgets |
| Faith | new; behavior from the noctalia quranwidget community plugin |
| Cat | port of noctalia cat and the DMS Cat Widget |
| ProtonVPN | new; `protonvpn` CLI backend, prior art from Noctalia, DMS and the ProtonVPN GTK app |
| Games | new; reference is the lutrisLauncher DMS plugin (hthienloc/dms-plugins) |
| VPN | new; `mullvad` and `obscura` CLI backends, visual reference from bernardopg/dms-mullvad-vpn-plugin |

Plugins marked "port of noctalia ..." are Go rewrites of behavior originally
implemented by [noctalia-dev](https://github.com/noctalia-dev) for Noctalia v5
(`plugin.toml` + Luau), under the MIT license. sysc-shell does not claim
runtime compatibility with Noctalia; only behavior is ported. Plugins marked
"port of DMS ..." are Go rewrites of behavior originally implemented by
Avenge Media for DankMaterialShell's DankKDEConnect plugin
(dms-plugin-registry #386), under the MIT license; runtime compatibility
with DMS is not claimed or preserved.

Herdr ports the behaviour of noctalia's `herdr` community plugin (Hy4ri): a
bar glyph and a panel that watch herdr terminal sessions and the coding agents
running in them. It reads herdr's own session state over its local sockets,
never the network. No reference code or artwork is used.

The Hermes Agent bar avatar `plugins/hermes/assets/hermes-icon.png` is copied
from [Nomadcxx/noctalia-hermes-agent](https://github.com/Nomadcxx/noctalia-hermes-agent)
(`hermes-agent/assets/hermes-icon.png`), under that project's MIT license,
Copyright (c) 2026 nomadx.

Cat ports the behaviour of noctalia's `cat` community plugin (DotNetRob) and
the DMS Cat Widget (xi-ve/cat-dms, dms-plugin-registry #562): a bar cat
whose pace follows CPU load. Neither reference's artwork is used. The cat is
forty original poses in sysc-shell's own icon font -- walking, galloping,
sitting, grooming, scratching, stretching and sleeping -- and the shell
animates them on its own frame clock (protocol minor 8 sprite cycles), so the
plugin sends a message per act, never per pose. It reads `/proc/stat` only.

AI Usage is a new plugin built from the patterns in its prior-art research,
including the owner's own
noctalia ai-usagebar plugin. Its codex session-file collector reads session
logs only — never authentication files, never the network — and pasted API
keys live in the host's own settings store and are sent only to their
provider's API.

The Speechify TTS row and detail pane use SpeechifyAI's [app mark](https://speechify.ai/favicon.svg) and [wordmark](https://speechify.ai/speechify-ai-logo.svg).

Faith is a new plugin whose behavior follows MezoAhmedII's Quran Widget
(noctalia community plugins, MIT); no code is shared. Its bundled data is
listed with commits and checksums in `plugins/faith/data/SOURCES.md`:

- The Berean Standard Bible (public domain since 2023) and the World English
  Bible (public domain), from the USFM in
  [HelloAOLab/bible-api](https://github.com/HelloAOLab/bible-api).
- The King James Version (1769), from
  [scrollmapper/bible_databases](https://github.com/scrollmapper/bible_databases).
  It is public domain except in the United Kingdom, where Crown letters patent
  apply.
- Cross-references from [OpenBible.info](https://www.openbible.info/labs/cross-references/),
  CC BY, by way of the same scrollmapper mirror. The five highest-voted
  references per verse are kept.
- Prayers from the 1928 and 1979 Books of Common Prayer (US editions, public
  domain), the 1891 Baltimore Catechism, Thomas Ken (1674), C. F. Alexander's
  1889 translation of St. Patrick's Breastplate, and traditional public-domain
  English wordings; Scripture prayers read the user's chosen translation.

Adam Clarke's commentary (public domain) is not bundled. When the panel is
open, it is fetched from the [Free Use Bible API](https://bible.helloao.org),
the only network request the plugin makes. Nothing about the user is sent.

VPN takes its Mullvad behavior and panel layout from bernardopg's
dms-mullvad-vpn-plugin (bernardopg/dms-mullvad-vpn-plugin, MIT), which targets
DankMaterialShell. No QML is kept; the interface is sysc-shell's own. Obscura
support runs the `obscura` CLI from Sovereign Engineering's obscuravpn-client
as an external program. None of that client's code is copied into or linked
with this plugin.

## Thumbnail assets

The catalog thumbnails are rendered by `internal/thumbnail` with these embedded
assets:

| Asset | Origin | Licence |
|---|---|---|
| Inter (Regular, ExtraBold), subset | [rsms/inter](https://github.com/rsms/inter) | SIL OFL 1.1 |
| JetBrains Mono (Bold), subset | [JetBrains/JetBrainsMono](https://github.com/JetBrains/JetBrainsMono) | SIL OFL 1.1 |
| sysc wordmark | sysc-shell (`internal/render/icons/wordmark/sysc-mark.png`) | same project |
| `github.com/HugoSmits86/nativewebp` | pure-Go WebP encoder | MIT |

The card layout follows the idea of Noctalia's community-plugins
`thumbnail.webp` requirement (one fixed size, enforced in CI); the design is
sysc's own.
