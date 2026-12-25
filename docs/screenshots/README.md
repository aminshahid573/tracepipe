# Screenshots capture checklist

Capture all 12 screenshots at a clean terminal size (recommended `120x34` or `140x38` on the default `tracepipe-conduit` theme unless noted) and save them in `docs/screenshots/` using these exact filenames.

| Filename | Command / Setup | Keys / State to capture |
|---|---|---|
| `01-main-table.png` | `tracepipe --demo` | Default main stream table showing top bar (`LIVE`, level chips, sparkline), mixed services, trace badges, colored deltas, and footer. |
| `02-json-inspector.png` | `tracepipe --demo` | Press `e`, select an error row (ideally one with a stack trace), press `enter` to open the floating JSON inspector. |
| `03-waterfall.png` | `tracepipe --demo` | Press `e`, select an error or slow trace row, press `w` to open the nested span waterfall with durations, error bar, and critical path. |
| `04-trace-view.png` | `tracepipe --demo` | Press `e`, select an error row, press `t` to show the chronological cross-service trace view with right-aligned deltas. |
| `05-context.png` | `tracepipe --demo` | Move to an error row and press `c` to open surrounding `±5` context view. |
| `06-command-palette.png` | `tracepipe --demo` | Press `ctrl+p` to open the command palette modal (optionally type a short query or leave unfiltered to show shortcuts and Preferences/Themes). |
| `07-preferences.png` | `tracepipe --demo` | Press `ctrl+p`, select **Preferences**, press `enter` to show Context radius, Time display, and Background controls. |
| `08-theme-picker.png` | `tracepipe --demo` | Press `ctrl+p`, select **Themes**, press `enter` to show **New Theme…**, **System**, and **User** (if custom themes exist) sections. |
| `09-theme-editor.png` | `tracepipe --demo` | From **Themes**, select **New Theme…**, enter a slug (e.g. `conduit-custom`), press `enter` to show the grouped role editor with hex input and live preview. |
| `10-diff.png` | `tracepipe --demo` | Press `m` on one trace, move to a second trace (e.g. an error/slow trace), press `m`, then press `d` to open the side-by-side two-trace diff view. |
| `11-transparent.png` | `tracepipe --demo` (in a terminal with a visible/textured or distinct background) | Press `ctrl+p`, run **Disable Background Color** to show transparent mode over the terminal background. |
| `12-ascii-no-color.png` | `NO_COLOR=1 tracepipe --demo --ascii` | Main table (or waterfall) rendered with zero ANSI colors and pure 7-bit ASCII borders, sparklines, and glyphs. |
