# Accessibility

`Spotify-ipfinder` targets keyboard usability, readable contrast, and predictable behavior across both its native Windows flyout and terminal UI.

## Native Win32 + GDI+ Flyout

- **Contrast**: text and UI controls are checked against WCAG 2.2 AA targets (`>= 4.5:1` for text, `>= 3.0:1` for interactive controls). Dark `#121212` ink on `#1DB954` green accents measures `7.24:1`.
- **Keyboard navigation**: every control can be reached and operated without a mouse:
  - `Esc` closes the flyout
  - `Tab` / `Shift+Tab` moves focus forward and backward
  - `←` / `→` switches tabs or adjusts segmented choices
  - `↑` / `↓` moves through lists
  - `Home` / `End` / `PgUp` / `PgDn` jumps within lists
  - `Enter` / `Space` activates the focused control
  - `1` / `2` / `3` jumps directly to the Overview, IPs, and Settings tabs
- **Focus visibility**: focused controls show a high-contrast `#1ED760` or `#FFFFFF` focus ring.
- **Display scaling**: the window uses Per-Monitor DPI v2 scaling so text and icons stay sharp from 100% to 200% scale.
- **Reduced motion**: animations respect Windows' live `SPI_GETCLIENTAREAANIMATION` setting.
- **Non-color state indicators**: every status uses an icon and text label alongside color, so state never depends on color alone.

## CLI and Terminal UI

- **No color**: pass `--no-color` or set the `NO_COLOR` environment variable to disable ANSI colors.
- **Plain fallback**: when stdout is not an interactive terminal, the menu falls back to plain line-based prompts.
- **Localization**: all UI text is available in Russian and English (`--lang ru` or `--lang en`).

## Reporting accessibility issues

If you run into a contrast problem, keyboard trap, scaling bug, or unreadable label, open an issue on [GitHub Issues](https://github.com/Faboris1/Spotify-ipfinder/issues). Include your Windows build, DPI scale, mode (Tray Flyout or CLI), and whether reduced motion or `NO_COLOR` is enabled.
