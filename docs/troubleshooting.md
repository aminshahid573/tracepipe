# Troubleshooting

## `no input files and stdin is a terminal`

TracePipe was started with neither piped input nor file arguments. Pipe logs into it, pass file paths, or run the demo:

```sh
docker compose logs -f | tracepipe
tracepipe app.log
tracepipe --demo
```

## `no TTY available for interactive UI`

TracePipe opens the controlling terminal (`/dev/tty` on Unix, `CONIN$`/`CONOUT$` on Windows) so it can read piped stdin while staying interactive. This error appears when running in a non-interactive environment (such as CI, cron, or a detached subprocess with no controlling TTY). Run TracePipe from an interactive terminal session.

## Empty stdin or EOF immediately

If the upstream command writes no lines and exits, TracePipe stays open at EOF showing an empty table. Check that the producer writes to stdout (redirect stderr with `2>&1` if your logger writes to stderr):

```sh
./my-server 2>&1 | tracepipe
```

## Huge or truncated lines

TracePipe handles lines larger than 64 KB without failing. Lines exceeding `1 MiB` are truncated to `1 MiB` and marked truncated so a single malformed line cannot exhaust memory. Multiline groups (panics/tracebacks) are also capped at 512 lines and `1 MiB`.

## Broken ANSI or terminal corruption

All log content is treated as untrusted. TracePipe strips ANSI escapes and control sequences—including ones encoded inside JSON strings—before rendering or copying via OSC 52. If your terminal still shows garbled glyphs (boxes or `?` characters), enable ASCII fallback:

```sh
tracepipe --ascii app.log
```

## Bad `config.toml` or custom theme files

- Missing, unreadable, oversized (>1 MiB), or invalid fields in `config.toml` are ignored and fall back silently to defaults. Delete `~/.config/tracepipe/config.toml` (or `$XDG_CONFIG_HOME/tracepipe/config.toml`) to reset cleanly.
- Custom theme files in `themes/*.toml` with invalid slugs, built-in name collisions, malformed TOML, or invalid hex colors (`#rgb`/`#rrggbb`) are skipped cleanly without blocking startup.

## Narrow `80x24` terminals

TracePipe is designed to work down to `80x24`. On narrow viewports, TracePipe compacts columns and trace badges, truncates text safely at wide-character/grapheme boundaries, and wraps inspector JSON to the terminal width. In raw inspector mode (`r`/`tab`), scroll long lines horizontally with `h`/`l` or arrow keys.

## Windows terminal caveats

- Run inside **Windows Terminal** or PowerShell/ConPTY (Windows 10 1903+ / Windows 11) for ANSI colors, Unicode glyphs, mouse wheel scrolling, and OSC 52 clipboard copy.
- **MSYS2 / Git Bash (`mintty`)** emulates terminals over pipes rather than a Win32 console, so `CONIN$`/`CONOUT$` are unavailable. Run TracePipe in Windows Terminal or PowerShell instead.
- Older `cmd.exe` / conhost sessions may need `--ascii` or `NO_COLOR=1`.
- `Ctrl+Z` suspend is a no-op on Windows; exit with `q` or `Ctrl+C`.

Windows binaries have been cross-compiled and vetted, not runtime-tested on a Windows host. See [release.md](release.md) for full details.
