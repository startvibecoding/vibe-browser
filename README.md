# vibe-browser

Fast browser automation CLI and Go SDK for AI agents.

Inspired by [agent-browser](https://github.com/vercel-labs/agent-browser), vibe-browser provides a complete browser automation surface in Go with support for both CLI and SDK modes.

## Features

- **CLI Mode**: Run browser automation commands directly from the terminal
- **SDK Mode**: Import as a Go library for programmatic use
- **MCP Server**: Expose tools to AI agents (Claude, Cursor, etc.)
- **Daemon Mode**: Long-running browser session management
- **CDP Protocol**: Full Chrome DevTools Protocol support
- **Multi-Browser**: Chrome, Chromium, Brave, Edge support
- **Auto-Discovery**: Automatically find running browsers
- **Accessibility Snapshots**: Capture page structure for AI consumption
- **Screenshots**: Capture page or element screenshots

## Installation

### npm (Recommended)

```bash
npm install -g @startvibecoding/vibe-browser
```

### From Source

```bash
git clone https://github.com/startvibecoding/vibe-browser.git
cd vibe-browser
make build
```

### Using Go

```bash
go install github.com/startvibecoding/vibe-browser/cmd/vibe-browser@latest
```

## Quick Start

Start a daemon in one terminal to keep browser state across CLI invocations:

```bash
# Terminal 1
vibe-browser daemon --session default

# Terminal 2
vibe-browser open https://example.com
vibe-browser get title
vibe-browser screenshot --output page.png
vibe-browser snapshot --interactive
```

Without a running daemon, CLI commands retain the legacy direct mode: they
connect to a discovered browser or launch a short-lived one. Use `--cdp-url`
when connecting directly to a long-lived browser you manage yourself.

`snapshot` assigns a `[N]` ref to every interactive node. Use `@N` as the
target in the next command; refs are invalidated by navigation/reload/tab
changes and replaced by the next snapshot:

```bash
vibe-browser snapshot --interactive
vibe-browser click @3
vibe-browser get text @5
```

`snapshot --locators` also prints stable role/name locators that survive a
re-snapshot:

```bash
vibe-browser snapshot --interactive --locators
vibe-browser click 'loc=role:button[name="Save"]'
```

Selector-taking commands accept `@N`, plain CSS, strict `loc=css:...`,
`xpath=...`, `loc=href:...`, and `loc=role:role[name="..."]`. Role/name
locators resolve against the snapshot and then the live accessibility tree, and
fail clearly when ambiguous.

With `--interactive`, contenteditable rich-text editors (ProseMirror, Quill,
…) are surfaced as `editor` nodes with an `[editable:…]` marker. If the page
has no interactive elements, the command prints `(no interactive elements
found; page has N top-level nodes, retry without interactive=true)` instead
of an empty string — retry without `--interactive` rather than dumping
`get html "body"`.

## CLI Usage

### Browser Discovery

```bash
# Auto-detect running browser
vibe-browser discover

# List installed browsers
vibe-browser browsers

# List Chrome profiles
vibe-browser profiles
```

### Navigation

```bash
vibe-browser open https://example.com
vibe-browser navigate https://example.com
vibe-browser back
vibe-browser forward
vibe-browser reload
```

### Interaction

```bash
vibe-browser click @3                         # snapshot ref
vibe-browser click "button.submit"            # CSS (first match)
vibe-browser click "loc=css:button.submit"    # strict CSS (must be unique)
vibe-browser dblclick "div.item"
vibe-browser hover "a.link"
vibe-browser fill "input[name=email]" --value "user@example.com"
vibe-browser type "input" "Hello World" --delay 50
vibe-browser press Enter
vibe-browser select "select" --value "option1"
vibe-browser check "input[type=checkbox]"
vibe-browser uncheck "input[type=checkbox]"
vibe-browser focus "input"
vibe-browser scroll --x 0 --y 500
```

### Reading

```bash
vibe-browser get text "p.content"
vibe-browser get html "div.container"                  # capped at 50 KB by default
vibe-browser get html "div.container" --max-bytes 0   # full HTML, no truncation
vibe-browser get html "div.container" --max-bytes 10240 # cap at 10 KB
vibe-browser get value "input"
vibe-browser get attr "a" href
vibe-browser get url
vibe-browser get title
```

> `get html` is truncated to 50 KB by default with a `[truncated: N bytes
> total, ...]` notice to keep large pages from blowing up downstream context.
Use `--max-bytes 0` for the full document or `--max-bytes <n>` for a custom
> cap. Prefer `get text` or a narrower selector when you only need part of
> the page.

### State Checking

```bash
vibe-browser is visible "div.modal"
vibe-browser is enabled "button"
vibe-browser is checked "input[type=checkbox]"
```

### Waiting

```bash
vibe-browser wait ms 1000
vibe-browser wait selector "div.loaded"
vibe-browser wait text "Welcome"
vibe-browser wait url "/dashboard"
```

### Screenshots

```bash
vibe-browser screenshot --output page.png
vibe-browser screenshot --full-page --output full.png
vibe-browser screenshot --format jpeg --output page.jpg
```

### Browser Settings

```bash
vibe-browser set viewport --width 1920 --height 1080
vibe-browser cookies get
vibe-browser cookies clear
```

### Daemon Mode

```bash
# Start a daemon session
vibe-browser daemon --session my-session

# Connect to daemon from another terminal
vibe-browser open https://example.com --session my-session
```

### MCP Server

```bash
# Recommended: start a daemon session first
vibe-browser daemon --session my-session

# Then start MCP in another terminal
vibe-browser mcp --session my-session
```

If no daemon is available, MCP falls back to a direct browser session for the
lifetime of the MCP process.

## Flags

```
--cdp-url string        Chrome DevTools Protocol WebSocket URL
--session string        Session name (default "default")
--headless              Run in headless mode (default true)
--executable-path       Path to Chrome executable
--browser string        Browser type (chrome, chromium, brave, edge)
```

## Environment Variables

```
VIBE_BROWSER_CDP_URL    Same as --cdp-url
VIBE_BROWSER_SESSION    Same as --session
VIBE_BROWSER_BROWSER    Same as --browser
VIBE_BROWSER_DEBUG      Enable debug logging
VIBE_BROWSER_SOCKET_DIR Override socket directory
CHROME_PATH             Path to Chrome executable
```

## Supported Browsers

| Browser | macOS | Linux | Windows |
|---------|-------|-------|---------|
| Chrome | ✓ | ✓ | ✓ |
| Chromium | ✓ | ✓ | ✓ |
| Brave | ✓ | ✓ | ✓ |
| Edge | ✓ | ✓ | ✓ |
| Chrome Canary | ✓ | - | ✓ |

## SDK Usage

### Direct Mode

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    "github.com/startvibecoding/vibe-browser/pkg/client"
)

func main() {
    ctx := context.Background()

    // Connect to existing browser or launch new one
    c, err := client.Open(ctx, &client.Options{
        CDPURL: "ws://127.0.0.1:9222/devtools/browser",
    })
    if err != nil {
        log.Fatal(err)
    }
    defer c.Close()

    // Navigate to a URL
    if err := c.Navigate(ctx, "https://example.com"); err != nil {
        log.Fatal(err)
    }

    // Get the page title
    title, err := c.Title(ctx)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println("Title:", title)

    // Take a screenshot
    screenshot, err := c.Screenshot(ctx)
    if err != nil {
        log.Fatal(err)
    }
    os.WriteFile("screenshot.png", screenshot, 0644)
}
```

By default `GetHTML` returns at most 50 KB of HTML (with a truncation notice)
so large pages cannot blow up your context. Use `GetHTMLWithOptions` to opt out
or set a custom cap. Launched browsers are headless by default; set
`Options.HeadlessMode` to a pointer to `false` when a headed browser is required:

```go
// Full document, no truncation.
html, _ := c.GetHTMLWithOptions(ctx, "", &protocol.HTMLOptions{MaxBytes: 0})

// Custom 10 KB cap.
html, _ = c.GetHTMLWithOptions(ctx, "div.main", &protocol.HTMLOptions{MaxBytes: 10240})
```

### With Browser Launch

```go
package main

import (
    "context"
    "log"

    "github.com/startvibecoding/vibe-browser/pkg/client"
    "github.com/startvibecoding/vibe-browser/pkg/protocol"
)

func main() {
    ctx := context.Background()

    // Launch a new browser
    c, err := client.Open(ctx, &client.Options{
        Browser: protocol.BrowserBrave,
        Headless: true,
    })
    if err != nil {
        log.Fatal(err)
    }
    defer c.Close()

    // Use the browser...
}
```

## Architecture

```
vibe-browser/
├── cmd/vibe-browser/     # CLI binary
├── pkg/
│   ├── browser/          # High-level browser operations
│   ├── cdp/              # Chrome DevTools Protocol client
│   ├── client/           # Go SDK client
│   ├── daemon/           # Daemon server
│   ├── mcp/              # MCP server for AI agents
│   └── protocol/         # Protocol types
├── internal/
│   └── chrome/           # Browser launcher and discovery
├── npm/                  # npm packages
├── scripts/              # Build scripts
└── skills/               # AI agent skills
    └── vibe-browser/     # vibe-browser skill
        ├── SKILL.md      # Main skill file
        ├── references/   # Reference documentation
        └── templates/    # Template scripts
```

## Build

```bash
make build              # Build binary
make build-all          # Build for all platforms
make test               # Run tests
make clean              # Clean build artifacts

make npm-packages       # Build npm packages
make npm-publish-all    # Publish to npm
```

## Comparison with agent-browser

| Feature | agent-browser | vibe-browser |
|---------|--------------|--------------|
| Language | Rust | Go |
| CLI Mode | ✓ | ✓ |
| SDK Mode | Node.js | Go |
| MCP Server | ✓ | ✓ |
| Daemon Mode | ✓ | ✓ |
| CDP Protocol | ✓ | ✓ |
| Multi-Browser | Chrome, Chromium, Brave | Chrome, Chromium, Brave, Edge |
| Binary Size | ~10MB | 4.4MB (1.9MB compressed) |

## License

Apache-2.0
