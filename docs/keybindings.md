# Keybindings

Press `?` anywhere in the UI to view active keybindings. Headless commands (`tracepipe filter`, `tracepipe --no-tui`, `tracepipe trace`, `tracepipe diff`, `tracepipe ask`) run non-interactively and do not bind keys.

## Navigation

| Key | Action |
|---|---|
| `j`, `down` | Move down |
| `k`, `up` | Move up |
| `ctrl+d` | Half page down |
| `ctrl+u` | Half page up |
| `pgdown` | Page down |
| `pgup` | Page up |
| `g`, `home` | Go to top |
| `G`, `end` | Go to bottom |
| `n` | Next error |
| `N` | Previous error |
| Mouse wheel | Scroll |
| Mouse click | Select row |
| `h` | Toggle heatmap (main table) |
| `←`, `→` | Scrub heatmap buckets (when heatmap open) |
| Mouse click (heatmap) | Select heatmap bucket |

## Stream, filters, and views

| Key | Action |
|---|---|
| `enter` | Open JSON inspector (or apply in dialogs/inputs) |
| `space` | Pause or resume stream |
| `/` | Search logs |
| `/?` | Natural-language → native filter (type `?description` in `/` and press `enter` to review before applying) |
| `ctrl+r` | Toggle regex mode (inside `/` search) |
| `f` | Filter expression |
| `a` | Open / focus AI assistant (or setup picker if unconfigured); pins active diff in DIFF view or selected heatmap bucket |
| `1` | Toggle `DEBUG` |
| `2` | Toggle `INFO` |
| `3` | Toggle `WARN` |
| `4` | Toggle `ERROR` |
| `e` | Errors only |
| `s` | Service picker |
| `t` | Isolate trace |
| `w` | Span waterfall |
| `c` | Surrounding context (`±N`, default 5) |
| `y` | Copy selected line (sanitized, OSC 52) |
| `Y` | Copy active or selected trace as JSONL (sanitized, OSC 52) |
| `x` | Export current view as `.jsonl` |
| `p` | Pin JSON field as column |
| `m` | Mark trace for diff (A/B) |
| `d` | Diff marked traces |
| `esc` | Back / clear, restoring filters and scroll position |

## Inspector and diff keys

| Context | Key | Action |
|---|---|---|
| Inspector | `r`, `tab` | Toggle JSON / raw line view |
| Inspector (raw) | `h` / `left`, `l` / `right` | Scroll horizontally |
| Inspector (raw) | `0`, `$` | Jump to line start / line end |
| Diff view | `tab` | Switch inspect/copy side between Trace A and Trace B |
| Diff view | `a` | Explain Trace Diff (opens AI sidebar with active Trace A/B diff pinned) |
| Heatmap (scrub) | `a` | Explain Heatmap Burst (opens AI sidebar with selected bucket counts and traces pinned) |
| Heatmap (summary) | Mouse click on `a · explain burst` | Explain Heatmap Burst (uses selected bucket or auto-selects peak burst bucket) |

## General

| Key | Action |
|---|---|
| `ctrl+p` | Open command palette |
| `?` | Toggle help overlay |
| `q` | Quit (with confirmation dialog) |
| `ctrl+c` | Quit immediately |

## Command palette (`ctrl+p`)

Press `ctrl+p` from any view to fuzzy-search all commands.

![Command palette](screenshots/06-command-palette.png)

| Command | Shortcut |
|---|---|
| Search Logs | `/` |
| Filter Expression | `f` |
| Filter from Description | `/?` |
| Toggle DEBUG Level | `1` |
| Toggle INFO Level | `2` |
| Toggle WARN Level | `3` |
| Toggle ERROR Level | `4` |
| Errors Only | `e` |
| Filter by Service | `s` |
| Isolate Trace | `t` |
| Span Waterfall | `w` |
| Toggle Heatmap | `h` |
| Heatmap Mode: Switch to Service / Switch to Severity | — |
| Heatmap Resolution: Switch to 60m (Log Time) / Switch to 60s (Live) | — |
| Toggle AI Sidebar | `a` |
| Toggle AI Fullscreen | `ctrl+f` |
| Switch AI Model | `M` |
| AI Setup / Provider | — |
| Inspect Entry | `enter` |
| Pause / Resume | `space` |
| Copy Line | `y` |
| Copy Trace | `Y` |
| Copy Trace as Markdown | — |
| Copy Incident Report (Markdown) | — |
| Export Incident Report (.md) | — |
| Export JSONL | `x` |
| Pin Field Column | `p` |
| Next Error | `n` |
| Previous Error | `N` |
| Surrounding Context | `c` |
| Mark Trace for Diff | `m` |
| Diff Marked Traces | `d` |
| Themes | — |
| Preferences | — |
| Disable Background Color / Enable Background Color | — |
| Help | `?` |
| Quit | `q` |

## Modal keys

- **Preferences**: `up`/`down` move, `left`/`right` or `h`/`l` adjust value, `space` toggle/reset, `enter` commit and save, `esc` cancel.
- **Themes**: type to filter, `up`/`down`/`ctrl+k`/`ctrl+j`/`ctrl+n` move and preview, `enter` apply and save, `ctrl+e` edit custom theme, `ctrl+x` delete custom theme, `esc` cancel.
- **Theme Editor**: `up`/`down`/`tab`/`shift+tab` move between roles, type `#rgb`/`#rrggbb` to live-preview, `ctrl+s` or `enter` save, `ctrl+x` delete custom theme, `esc` cancel.
- **Filter from Description (`/?`)**: type natural-language description and press `enter` to translate; review or edit the validated TracePipe filter expression and press `enter` to apply, `tab` to edit the prompt, or `esc` to cancel.
- **AI Sidebar**: `enter` send prompt, `shift+enter`/`alt+enter`/`ctrl+j` newline, `ctrl+f` toggle fullscreen, `ctrl+o` switch model, `ctrl+t` pin/unpin context, `tab` switch focus, `esc` cancel stream / undo last AI UI action / unfocus.
