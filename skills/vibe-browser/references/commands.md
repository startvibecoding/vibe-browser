# Commands Reference

Complete reference for all vibe-browser CLI commands. Works on macOS, Linux, and Windows.

## Browser Discovery

```bash
vibe-browser discover                # Auto-detect running browser
vibe-browser browsers                # List installed browsers
vibe-browser profiles                # List Chrome profiles
```

## Navigation

```bash
vibe-browser open [url]              # Open browser, optionally navigate
vibe-browser navigate <url>          # Navigate to URL
vibe-browser back                    # Go back in history
vibe-browser forward                 # Go forward in history
vibe-browser reload                  # Reload current page
```

## Element targets

Every command that takes a `<selector>` accepts the same target forms:

```bash
vibe-browser click @3                         # snapshot ref from the latest snapshot
vibe-browser click "button.submit"            # plain CSS (first match, backward compatible)
vibe-browser click "loc=css:button.submit"    # strict CSS: must match exactly one element
vibe-browser click "xpath=//button[@id='go']"  # XPath
vibe-browser click "loc=href:/login"          # anchor href
vibe-browser click 'loc=role:button[name="Save"]'  # accessibility role + name
```

`@N` refs are assigned by `snapshot` and stay valid until the page changes or
the next snapshot. They are ideal for the snapshot → act loop; locators are
better when a target must stay stable across snapshots. A unique role/name
locator is printed by `snapshot --locators`.

Refs live in the daemon session. In direct mode, take a snapshot and use the
ref in the same process/connection.

## Interaction

```bash
vibe-browser click <selector>        # Click an element
vibe-browser dblclick <selector>     # Double-click an element
vibe-browser hover <selector>        # Hover over element
vibe-browser focus <selector>        # Focus an element
vibe-browser fill <selector> --value <text>  # Clear and fill input
vibe-browser type <selector> <text>  # Type without clearing
vibe-browser type <selector> <text> --delay <ms>  # Type with delay
vibe-browser press <key>             # Press keyboard key
vibe-browser check <selector>        # Check checkbox
vibe-browser uncheck <selector>      # Uncheck checkbox
vibe-browser select <selector> --value <value>  # Select dropdown option
vibe-browser scroll --x <px> --y <px>  # Scroll page
```

## Reading

```bash
vibe-browser snapshot                # Full accessibility tree
vibe-browser snapshot --interactive  # Interactive elements only
vibe-browser snapshot --interactive --compact  # Compact mode
vibe-browser snapshot --interactive --locators # Also print unique loc=role: locators
vibe-browser get text <selector>     # Get element text
vibe-browser get html <selector>     # Get element HTML (capped at 50 KB by default)
vibe-browser get html <selector> --max-bytes 0       # Get full HTML, no truncation
vibe-browser get html <selector> --max-bytes 10240   # Cap at 10 KB
vibe-browser get value <selector>    # Get input value
vibe-browser get attr <selector> <attr>  # Get attribute
vibe-browser get url                 # Get current URL
vibe-browser get title               # Get page title
```

With `snapshot --interactive`, contenteditable rich-text editors (e.g.
ProseMirror, Quill) are surfaced as `editor` nodes with an `[editable:...]`
marker so agents can target them. If a page has no interactive elements at
all, the command prints `(no interactive elements found; page has N
top-level nodes, retry without interactive=true)` instead of an empty string
— that means the page is not blank, retry without `--interactive`.

> **Size cap on `get html`**: by default the result is truncated to 50 KB and
> a `[truncated: N bytes total, ...]` notice is appended so large pages cannot
> blow up downstream LLM context. Pass `--max-bytes 0` for the full document
> or `--max-bytes <n>` for a custom cap. Use a narrower selector or `get text`
> when you only need part of the page.

## State Checking

```bash
vibe-browser is visible <selector>   # Check if visible
vibe-browser is enabled <selector>   # Check if enabled
vibe-browser is checked <selector>   # Check if checked
```

## Waiting

```bash
vibe-browser wait ms <milliseconds>  # Wait for duration
vibe-browser wait selector <selector>  # Wait for element (CSS, @N, or locator)
vibe-browser wait text <text>        # Wait for text
vibe-browser wait url <pattern>      # Wait for URL
```

## Screenshots

```bash
vibe-browser screenshot                          # Output to stdout
vibe-browser screenshot --output <file>          # Save to file
vibe-browser screenshot --format png             # PNG format (default)
vibe-browser screenshot --format jpeg            # JPEG format
vibe-browser screenshot --full-page              # Capture full scroll height
```

## JavaScript

```bash
vibe-browser eval <expression>       # Evaluate JavaScript
```

## Browser Settings

```bash
vibe-browser set viewport --width <px> --height <px>  # Set viewport
vibe-browser set geolocation <lat> <lng>  # Set geolocation
vibe-browser set offline             # Enable offline mode
```

## Cookies

```bash
vibe-browser cookies get             # Get all cookies
vibe-browser cookies clear           # Clear all cookies
```

## Tabs

```bash
vibe-browser tab new [url]           # Open new tab
vibe-browser tab list                # List tabs
vibe-browser tab close <tabId>       # Close tab
```

## Session Management

```bash
vibe-browser daemon --session <name> # Start daemon session (macOS/Linux only)
vibe-browser mcp --session <name>    # Start MCP server
vibe-browser close                   # Close browser
```

> **Windows Note**: The `daemon` command uses Unix domain sockets and is not available on Windows. On Windows, use direct CDP connections (`--cdp-url`) or launch browser per command.

## Global Flags

```bash
--cdp-url <url>        # Chrome DevTools Protocol WebSocket URL
--session <name>       # Session name (default "default")
--headless             # Run in headless mode (default true)
--executable-path <path>  # Path to Chrome executable
--browser <type>       # Browser type (chrome, chromium, brave, edge)
```

## Environment Variables

```bash
VIBE_BROWSER_CDP_URL      # Same as --cdp-url
VIBE_BROWSER_SESSION      # Same as --session
VIBE_BROWSER_BROWSER      # Same as --browser
VIBE_BROWSER_SOCKET_DIR   # Override socket directory (see platform defaults below)
VIBE_BROWSER_DEBUG        # Enable debug logging
CHROME_PATH               # Path to Chrome executable
```

### Setting Environment Variables by Platform

#### macOS / Linux (bash/zsh)

```bash
export VIBE_BROWSER_CDP_URL="ws://127.0.0.1:9222/devtools/browser"
export VIBE_BROWSER_SESSION="my-session"
export CHROME_PATH="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
```

#### Windows (PowerShell)

```powershell
$env:VIBE_BROWSER_CDP_URL = "ws://127.0.0.1:9222/devtools/browser"
$env:VIBE_BROWSER_SESSION = "my-session"
$env:CHROME_PATH = "C:\Program Files\Google\Chrome\Application\chrome.exe"
```

#### Windows (cmd)

```cmd
set VIBE_BROWSER_CDP_URL=ws://127.0.0.1:9222/devtools/browser
set VIBE_BROWSER_SESSION=my-session
set CHROME_PATH=C:\Program Files\Google\Chrome\Application\chrome.exe
```

## Platform-Specific Defaults

| Setting | macOS | Linux | Windows |
|---------|-------|-------|---------|
| Socket directory | `~/.vibe-browser/` or `$XDG_RUNTIME_DIR/vibe-browser/` | `~/.vibe-browser/` or `$XDG_RUNTIME_DIR/vibe-browser/` | `%TEMP%\vibe-browser\` |
| Shell examples | bash/zsh | bash/zsh | PowerShell, cmd |
| Path separator | `/` | `/` | `\` (in file paths) |
