# Configuration

TracePipe is zero-config by default. No file is required or created on startup.

## Config file

An optional flat-TOML file is stored at:

- `$XDG_CONFIG_HOME/tracepipe/config.toml` (when `XDG_CONFIG_HOME` is set)
- `~/.config/tracepipe/config.toml` (fallback; `%USERPROFILE%\.config\tracepipe\config.toml` on Windows)

TracePipe creates or updates `config.toml` atomically only when you commit a change in **Preferences**, **Themes**, the **Theme Editor**, or **Disable/Enable Background Color**. Deleting `config.toml` restores all defaults.

### Keys

```toml
theme = "tracepipe-conduit"
context_radius = 5
time_zone = "local"
transparent = false
```

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `theme` | string | auto | Built-in theme ID or custom theme slug (empty = auto dark/light) |
| `context_radius` | integer | `5` | `1` to `25` |
| `time_zone` | string | `"local"` | `"local"` or `"utc"` (table timestamps only; inspector always keeps original value and zone) |
| `transparent` | bool | `false` | `false` (solid theme background) or `true` (omit canvas/surface fills) |

Missing, unreadable, oversized (>1 MiB), or invalid values fall back silently to defaults. Unknown keys and TOML section headers are ignored.

## Preferences modal

Open `ctrl+p` and select **Preferences**.

![Preferences modal](screenshots/07-preferences.png)

- **Context radius**: adjust `±1` to `±25` with `left`/`right` or `h`/`l`.
- **Time display**: toggle `Local` / `UTC`.
- **Background**: toggle `Solid` / `Transparent`.
- **Reset to defaults**: restores `5`, `Local`, and `Solid` in place.
- Changes live-preview immediately. Press `enter` to commit and write `config.toml`, or `esc` to roll back without writing.

## Built-in themes

Open `ctrl+p` and select **Themes** to preview and switch themes live.

![Theme picker](screenshots/08-theme-picker.png)

| Theme ID | Display name | Notes |
|---|---|---|
| `tracepipe-conduit` | Tracepipe Conduit | Default on dark terminals |
| `rose-pine-dawn` | Rosé Pine Dawn | Default on light terminals |
| `gruvbox-dark` | Gruvbox Dark | Dark |
| `deckard` | Deckard | Dark |
| `nostromo` | Nostromo | Dark |
| `rose-pine` | Rosé Pine | Dark |
| `rose-pine-moon` | Rosé Pine Moon | Dark |
| `no-color` | No Color | Disables all ANSI color/attribute output |

In **Themes**: type to fuzzy-filter, `up`/`down` to preview, `enter` to apply and save, `esc` to roll back. Select **New Theme…** to create a custom theme, or press `ctrl+e` / `ctrl+x` on a custom theme under **User** to edit or delete it.

### `--theme` flag override

`--theme <name>` overrides both auto-detection, `config.toml`, and `NO_COLOR` for that single run without rewriting `config.toml`.

```sh
tracepipe --demo --theme gruvbox-dark
```

## Theme Editor and custom themes

Custom theme files live in `$XDG_CONFIG_HOME/tracepipe/themes/<slug>.toml` (fallback `~/.config/tracepipe/themes/<slug>.toml`).

- Slugs must be 1-64 characters using lowercase letters, digits, and single `-` or `_` separators, and cannot collide with any of the 8 built-in theme IDs.
- Use the in-TUI **Theme Editor** (**Themes** -> **New Theme…** or `ctrl+e` on a user theme) to edit all 20 roles with live `#rgb`/`#rrggbb` validation and live preview. Save with `ctrl+s` or `enter`, delete with `ctrl+x` (confirmed), or cancel with `esc` without writing.

![Theme editor](screenshots/09-theme-editor.png)

### Custom theme TOML format

Flat `key = value` TOML using TracePipe's 20 palette roles plus optional `display_name` and `is_dark` (when omitted, `is_dark` is inferred from `bg_base` luminance):

```toml
display_name = "My Theme"
is_dark = true

# Brand
primary = "#7D56F4"
secondary = "#F25D94"
accent = "#04B575"
keyword = "#60A5FA"

# Foregrounds
fg_base = "#E5E7EB"
fg_subtle = "#9CA3AF"
fg_more_subtle = "#6B7280"
fg_most_subtle = "#4B5563"
on_primary = "#FFFFFF"

# Backgrounds
bg_base = "#111827"
bg_least_visible = "#161E2E"
bg_less_visible = "#1F2937"
bg_most_visible = "#374151"
separator = "#374151"

# Semantic
destructive = "#F43F5E"
error = "#FB7185"
warning = "#F59E0B"
warning_subtle = "#D97706"
info = "#38BDF8"
success = "#10B981"
```

- Missing roles fall back to `tracepipe-conduit` defaults (no theme inheritance).
- Unreadable files, oversized files (>1 MiB), invalid hex values, invalid slugs, or built-in name collisions are ignored cleanly.

## Environment variables and ASCII fallback

- `NO_COLOR`: any non-empty value activates the `no-color` theme (overridden only by an explicit `--theme <name>` flag).
- `TRACEPIPE_ASCII`: `1`, `true`, `yes`, or `on` enables ASCII icons and borders; `0`, `false`, `no`, or `off` disables it.
- Auto-detection: when `TRACEPIPE_ASCII` is unset, ASCII fallback turns on automatically for basic `TERM` values (`dumb`, `vt100`, `vt102`, `vt220`, `ansi`, `cons25`) or non-UTF-8 locales (`LC_ALL`, `LC_CTYPE`, `LANG`, first non-empty wins).
- `--ascii` / `--ascii=false` overrides environment and locale detection for that run. ASCII mode is independent of color mode.
