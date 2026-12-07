// Package mcp implements the Model Context Protocol server for vibe-browser.
//
// It exposes browser automation tools to MCP clients (like Claude, Cursor, etc.)
// over stdio JSON-RPC. The tools delegate to the daemon or directly to a browser.
package mcp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/startvibecoding/vibe-browser/pkg/client"
	"github.com/startvibecoding/vibe-browser/pkg/protocol"
)

// Server is the MCP server.
type Server struct {
	logger  *slog.Logger
	session string
	tools   map[string]ToolHandler
	in      io.Reader
	out     io.Writer

	clientMu sync.Mutex
	client   mcpClient
	connect  func(context.Context) (mcpClient, error)
}

// mcpClient is the subset of the SDK used by MCP tools.
type mcpClient interface {
	Navigate(context.Context, string) error
	Back(context.Context) error
	Forward(context.Context) error
	Reload(context.Context) error
	SnapshotWithOptions(context.Context, *protocol.SnapshotOptions) (string, error)
	Click(context.Context, string) error
	DoubleClick(context.Context, string) error
	Fill(context.Context, string, string) error
	TypeWithDelay(context.Context, string, string, int) error
	Press(context.Context, string) error
	Hover(context.Context, string) error
	Scroll(context.Context, float64, float64) error
	Focus(context.Context, string) error
	Check(context.Context, string) error
	Uncheck(context.Context, string) error
	Select(context.Context, string, string) error
	ScreenshotWithOptions(context.Context, *protocol.ScreenshotOptions) ([]byte, error)
	GetText(context.Context, string) (string, error)
	GetHTMLWithOptions(context.Context, string, *protocol.HTMLOptions) (string, error)
	GetValue(context.Context, string) (string, error)
	GetAttr(context.Context, string, string) (string, error)
	URL(context.Context) (string, error)
	Title(context.Context) (string, error)
	IsVisible(context.Context, string) (bool, error)
	IsEnabled(context.Context, string) (bool, error)
	IsChecked(context.Context, string) (bool, error)
	Eval(context.Context, string) (any, error)
	WaitMS(context.Context, int) error
	WaitForSelectorWithTimeout(context.Context, string, int) error
	WaitForTextWithTimeout(context.Context, string, int) error
	WaitForURLWithTimeout(context.Context, string, int) error
	SetViewport(context.Context, int, int) error
	SetGeolocation(context.Context, float64, float64, float64) error
	SetOffline(context.Context, bool) error
	SetHeaders(context.Context, map[string]string) error
	GetCookies(context.Context) ([]protocol.Cookie, error)
	SetCookie(context.Context, protocol.Cookie) error
	ClearCookies(context.Context) error
	NewTab(context.Context, string) (string, error)
	CloseTab(context.Context, string) error
	CloseSession(context.Context) error
	Close() error
}

// ToolHandler handles an MCP tool call.
type ToolHandler func(ctx context.Context, args json.RawMessage) (any, error)

// NewServer creates a new MCP server.
func NewServer(logger *slog.Logger, session string) *Server {
	if logger == nil {
		logger = slog.Default()
	}

	s := &Server{
		logger:  logger,
		session: session,
		tools:   make(map[string]ToolHandler),
		in:      os.Stdin,
		out:     os.Stdout,
		connect: func(ctx context.Context) (mcpClient, error) {
			if c, err := client.Connect(ctx, &client.Options{Session: session, Logger: logger}); err == nil {
				return c, nil
			}
			return client.Open(ctx, &client.Options{Session: session, Logger: logger})
		},
	}

	s.registerTools()
	return s
}

// registerTools registers all MCP tools.
func (s *Server) registerTools() {
	s.tools["vibe_browser_open"] = s.handleOpen
	s.tools["vibe_browser_navigate"] = s.handleNavigate
	s.tools["vibe_browser_back"] = s.handleBack
	s.tools["vibe_browser_forward"] = s.handleForward
	s.tools["vibe_browser_reload"] = s.handleReload
	s.tools["vibe_browser_snapshot"] = s.handleSnapshot
	s.tools["vibe_browser_click"] = s.handleClick
	s.tools["vibe_browser_dblclick"] = s.handleDoubleClick
	s.tools["vibe_browser_fill"] = s.handleFill
	s.tools["vibe_browser_type"] = s.handleType
	s.tools["vibe_browser_press"] = s.handlePress
	s.tools["vibe_browser_hover"] = s.handleHover
	s.tools["vibe_browser_scroll"] = s.handleScroll
	s.tools["vibe_browser_focus"] = s.handleFocus
	s.tools["vibe_browser_check"] = s.handleCheck
	s.tools["vibe_browser_uncheck"] = s.handleUncheck
	s.tools["vibe_browser_select"] = s.handleSelect
	s.tools["vibe_browser_screenshot"] = s.handleScreenshot
	s.tools["vibe_browser_get_text"] = s.handleGetText
	s.tools["vibe_browser_get_html"] = s.handleGetHTML
	s.tools["vibe_browser_get_value"] = s.handleGetValue
	s.tools["vibe_browser_get_attr"] = s.handleGetAttr
	s.tools["vibe_browser_get_url"] = s.handleGetURL
	s.tools["vibe_browser_get_title"] = s.handleGetTitle
	s.tools["vibe_browser_is_visible"] = s.handleIsVisible
	s.tools["vibe_browser_is_enabled"] = s.handleIsEnabled
	s.tools["vibe_browser_is_checked"] = s.handleIsChecked
	s.tools["vibe_browser_eval"] = s.handleEval
	s.tools["vibe_browser_wait_ms"] = s.handleWaitMS
	s.tools["vibe_browser_wait_for_selector"] = s.handleWaitForSelector
	s.tools["vibe_browser_wait_for_text"] = s.handleWaitForText
	s.tools["vibe_browser_wait_for_url"] = s.handleWaitForURL
	s.tools["vibe_browser_set_viewport"] = s.handleSetViewport
	s.tools["vibe_browser_set_geolocation"] = s.handleSetGeolocation
	s.tools["vibe_browser_set_offline"] = s.handleSetOffline
	s.tools["vibe_browser_set_headers"] = s.handleSetHeaders
	s.tools["vibe_browser_cookies_get"] = s.handleCookiesGet
	s.tools["vibe_browser_cookies_set"] = s.handleCookiesSet
	s.tools["vibe_browser_cookies_clear"] = s.handleCookiesClear
	s.tools["vibe_browser_tab_new"] = s.handleTabNew
	s.tools["vibe_browser_tab_close"] = s.handleTabClose
	s.tools["vibe_browser_session"] = s.handleSession
	s.tools["vibe_browser_close"] = s.handleClose
}

// Run starts the MCP server, reading from stdin and writing to stdout.
func (s *Server) Run(ctx context.Context) error {
	defer func() {
		if s.client != nil {
			s.client.Close()
			s.client = nil
		}
	}()
	scanner := bufio.NewScanner(s.in)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			s.logger.Warn("mcp: invalid JSON", "err", err, "line", line)
			continue
		}

		method, _ := msg["method"].(string)
		id := msg["id"]

		switch method {
		case "initialize":
			s.handleInitialize(id)
		case "tools/list":
			s.handleListTools(id)
		case "tools/call":
			s.handleToolCall(ctx, id, msg)
		case "notifications/initialized":
			// No response needed
		case "ping":
			s.writeResult(id, map[string]any{})
		default:
			s.writeError(id, -32601, fmt.Sprintf("Method not found: %s", method))
		}
	}

	return scanner.Err()
}

// handleInitialize handles the initialize request.
func (s *Server) handleInitialize(id any) {
	s.writeResult(id, map[string]any{
		"protocolVersion": "2025-11-25",
		"capabilities": map[string]any{
			"tools": map[string]any{},
		},
		"serverInfo": map[string]any{
			"name":    "vibe-browser",
			"version": "0.1.0",
		},
	})
}

// handleListTools handles the tools/list request.
func (s *Server) handleListTools(id any) {
	tools := []map[string]any{
		{
			"name":        "vibe_browser_open",
			"description": "Open a new browser or connect to an existing one",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{
						"type":        "string",
						"description": "URL to open (optional, navigates to this URL after opening)",
					},
					"headless": map[string]any{
						"type":        "boolean",
						"description": "Run in headless mode (default: true)",
					},
				},
			},
		},
		{
			"name":        "vibe_browser_navigate",
			"description": "Navigate to a URL",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{
						"type":        "string",
						"description": "URL to navigate to",
					},
				},
				"required": []string{"url"},
			},
		},
		{
			"name":        "vibe_browser_back",
			"description": "Go back in browser history",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "vibe_browser_forward",
			"description": "Go forward in browser history",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "vibe_browser_reload",
			"description": "Reload the current page",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "vibe_browser_snapshot",
			"description": "Capture an accessibility tree snapshot. Each interactive node gets a [N] ref that can be used as @N in later actions (e.g. click @3), plus optional stable loc=role:... locators with locators=true. With interactive=true, contenteditable editors are surfaced as 'editor' nodes; if no interactive elements are found a marker is returned instead of an empty string.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"interactive": map[string]any{
						"type":        "boolean",
						"description": "Only show interactive elements",
					},
					"locators": map[string]any{
						"type":        "boolean",
						"description": "Append stable role/name locators (loc=role:button[name=\"Save\"]) to ref-bearing lines",
					},
				},
			},
		},
		{
			"name":        "vibe_browser_click",
			"description": "Click an element on the page",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Target: @N snapshot ref, CSS selector, loc=css:..., loc=xpath:..., loc=href:..., or loc=role:role[name=\"...\"]",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_dblclick",
			"description": "Double-click an element",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target: @N snapshot ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_fill",
			"description": "Fill an input field with a value",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Input target: @N ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
					"value": map[string]any{
						"type":        "string",
						"description": "Value to fill",
					},
				},
				"required": []string{"selector", "value"},
			},
		},
		{
			"name":        "vibe_browser_type",
			"description": "Type text character by character",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Input target: @N ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
					"text": map[string]any{
						"type":        "string",
						"description": "Text to type",
					},
					"delay": map[string]any{
						"type":        "integer",
						"description": "Delay between keystrokes in ms (default: 50)",
					},
				},
				"required": []string{"selector", "text"},
			},
		},
		{
			"name":        "vibe_browser_press",
			"description": "Press a keyboard key",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"key": map[string]any{
						"type":        "string",
						"description": "Key to press (e.g. Enter, Tab, Escape)",
					},
				},
				"required": []string{"key"},
			},
		},
		{
			"name":        "vibe_browser_hover",
			"description": "Hover over an element",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target: @N snapshot ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_scroll",
			"description": "Scroll the page",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"deltaX": map[string]any{
						"type":        "number",
						"description": "Horizontal scroll amount",
					},
					"deltaY": map[string]any{
						"type":        "number",
						"description": "Vertical scroll amount",
					},
				},
			},
		},
		{
			"name":        "vibe_browser_focus",
			"description": "Focus an element",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target: @N snapshot ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_check",
			"description": "Check a checkbox",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Checkbox target: @N ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_uncheck",
			"description": "Uncheck a checkbox",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Checkbox target: @N ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_select",
			"description": "Select an option in a select element",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Select target: @N ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
					"value": map[string]any{
						"type":        "string",
						"description": "Value to select",
					},
				},
				"required": []string{"selector", "value"},
			},
		},
		{
			"name":        "vibe_browser_screenshot",
			"description": "Capture a screenshot of the page",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"fullPage": map[string]any{
						"type":        "boolean",
						"description": "Capture the full scrollable page",
					},
					"format": map[string]any{
						"type":        "string",
						"description": "Image format: png, jpeg, webp (default: png)",
					},
				},
			},
		},
		{
			"name":        "vibe_browser_get_text",
			"description": "Get the text content of an element",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target: @N snapshot ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_get_html",
			"description": "Get the HTML content of an element or page. The result is capped to 50 KB by default to avoid blowing up downstream LLM context; pass maxBytes=0 for the full document.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target (optional, defaults to full page): @N ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
					"maxBytes": map[string]any{
						"type":        "integer",
						"description": "Max bytes to return (default 51200). Truncated results append a notice. Use 0 to return the full document untruncated.",
					},
				},
			},
		},
		{
			"name":        "vibe_browser_get_value",
			"description": "Get the value of an input element",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target: @N snapshot ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_get_attr",
			"description": "Get an attribute value of an element",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target: @N snapshot ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
					"attr": map[string]any{
						"type":        "string",
						"description": "Attribute name",
					},
				},
				"required": []string{"selector", "attr"},
			},
		},
		{
			"name":        "vibe_browser_get_url",
			"description": "Get the current page URL",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "vibe_browser_get_title",
			"description": "Get the current page title",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "vibe_browser_is_visible",
			"description": "Check if an element is visible",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target: @N snapshot ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_is_enabled",
			"description": "Check if an element is enabled",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target: @N snapshot ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_is_checked",
			"description": "Check if a checkbox is checked",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target: @N snapshot ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_eval",
			"description": "Evaluate a JavaScript expression",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"expression": map[string]any{
						"type":        "string",
						"description": "JavaScript expression to evaluate",
					},
				},
				"required": []string{"expression"},
			},
		},
		{
			"name":        "vibe_browser_wait_ms",
			"description": "Wait for a specified number of milliseconds",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ms": map[string]any{
						"type":        "integer",
						"description": "Milliseconds to wait",
					},
				},
				"required": []string{"ms"},
			},
		},
		{
			"name":        "vibe_browser_wait_for_selector",
			"description": "Wait for an element to appear",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector": map[string]any{
						"type":        "string",
						"description": "Element target to wait for: @N ref, CSS selector, or loc=css:/xpath:/href:/role: locator",
					},
					"timeout": map[string]any{
						"type":        "integer",
						"description": "Timeout in ms (default: 30000)",
					},
				},
				"required": []string{"selector"},
			},
		},
		{
			"name":        "vibe_browser_wait_for_text",
			"description": "Wait for text to appear on the page",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"text": map[string]any{
						"type":        "string",
						"description": "Text to wait for",
					},
					"timeout": map[string]any{
						"type":        "integer",
						"description": "Timeout in ms (default: 30000)",
					},
				},
				"required": []string{"text"},
			},
		},
		{
			"name":        "vibe_browser_wait_for_url",
			"description": "Wait for the page URL to match a pattern",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{
						"type":        "string",
						"description": "URL pattern to match",
					},
					"timeout": map[string]any{
						"type":        "integer",
						"description": "Timeout in ms (default: 30000)",
					},
				},
				"required": []string{"url"},
			},
		},
		{
			"name":        "vibe_browser_set_viewport",
			"description": "Set the browser viewport size",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"width": map[string]any{
						"type":        "integer",
						"description": "Viewport width in pixels",
					},
					"height": map[string]any{
						"type":        "integer",
						"description": "Viewport height in pixels",
					},
				},
				"required": []string{"width", "height"},
			},
		},
		{
			"name":        "vibe_browser_set_geolocation",
			"description": "Set the browser geolocation",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"latitude": map[string]any{
						"type":        "number",
						"description": "Latitude",
					},
					"longitude": map[string]any{
						"type":        "number",
						"description": "Longitude",
					},
					"accuracy": map[string]any{
						"type":        "number",
						"description": "Accuracy in meters",
					},
				},
				"required": []string{"latitude", "longitude"},
			},
		},
		{
			"name":        "vibe_browser_set_offline",
			"description": "Enable or disable offline mode",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"offline": map[string]any{
						"type":        "boolean",
						"description": "Enable offline mode",
					},
				},
				"required": []string{"offline"},
			},
		},
		{
			"name":        "vibe_browser_set_headers",
			"description": "Set extra HTTP headers",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"headers": map[string]any{
						"type":        "object",
						"description": "Headers to set",
					},
				},
				"required": []string{"headers"},
			},
		},
		{
			"name":        "vibe_browser_cookies_get",
			"description": "Get all cookies",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "vibe_browser_cookies_set",
			"description": "Set a cookie",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name": map[string]any{
						"type":        "string",
						"description": "Cookie name",
					},
					"value": map[string]any{
						"type":        "string",
						"description": "Cookie value",
					},
					"domain": map[string]any{
						"type":        "string",
						"description": "Cookie domain",
					},
				},
				"required": []string{"name", "value"},
			},
		},
		{
			"name":        "vibe_browser_cookies_clear",
			"description": "Clear all cookies",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "vibe_browser_tab_new",
			"description": "Open a new browser tab",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{
						"type":        "string",
						"description": "URL to open in the new tab",
					},
				},
			},
		},
		{
			"name":        "vibe_browser_tab_close",
			"description": "Close a browser tab",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"targetId": map[string]any{
						"type":        "string",
						"description": "Target ID of the tab to close",
					},
				},
				"required": []string{"targetId"},
			},
		},
		{
			"name":        "vibe_browser_session",
			"description": "Get or manage the current session",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{
						"type":        "string",
						"description": "Session action: info, list, switch",
					},
				},
			},
		},
		{
			"name":        "vibe_browser_close",
			"description": "Close the browser and clean up",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
	}

	s.writeResult(id, map[string]any{
		"tools": tools,
	})
}

// handleToolCall handles a tools/call request.
func (s *Server) handleToolCall(ctx context.Context, id any, msg map[string]any) {
	params, _ := msg["params"].(map[string]any)
	if params == nil {
		s.writeError(id, -32602, "Missing params")
		return
	}

	toolName, _ := params["name"].(string)
	if toolName == "" {
		s.writeError(id, -32602, "Missing tool name")
		return
	}

	handler, ok := s.tools[toolName]
	if !ok {
		s.writeError(id, -32601, fmt.Sprintf("Tool not found: %s", toolName))
		return
	}

	args, err := toolArguments(params["arguments"])
	if err != nil {
		s.writeResult(id, map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": fmt.Sprintf("Error: %v", err),
				},
			},
			"isError": true,
		})
		return
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}

	result, err := handler(ctx, args)
	if err != nil {
		s.writeResult(id, map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": fmt.Sprintf("Error: %v", err),
				},
			},
			"isError": true,
		})
		return
	}

	// Format result
	var content []map[string]any

	switch v := result.(type) {
	case string:
		content = []map[string]any{
			{"type": "text", "text": v},
		}
	case []byte:
		// Image data
		content = []map[string]any{
			{
				"type":     "image",
				"data":     base64.StdEncoding.EncodeToString(v),
				"mimeType": http.DetectContentType(v),
			},
		}
	default:
		data, _ := json.MarshalIndent(v, "", "  ")
		content = []map[string]any{
			{"type": "text", "text": string(data)},
		}
	}

	s.writeResult(id, map[string]any{
		"content": content,
	})
}

func toolArguments(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		return raw, nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

// Tool handlers delegate to the SDK, which targets the configured daemon
// session (or a direct browser when one is injected).

func (s *Server) browserClient(ctx context.Context) (mcpClient, error) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	if s.client != nil {
		return s.client, nil
	}
	c, err := s.connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect browser session %q: %w", s.session, err)
	}
	s.client = c
	return c, nil
}

func (s *Server) handleOpen(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if params.URL != "" {
		if err := c.Navigate(ctx, params.URL); err != nil {
			return nil, err
		}
	}
	return "Browser opened", nil
}

func (s *Server) handleNavigate(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Navigate(ctx, params.URL); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Navigated to %s", params.URL), nil
}

func (s *Server) handleBack(ctx context.Context, args json.RawMessage) (any, error) {
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Back(ctx); err != nil {
		return nil, err
	}
	return "Navigated back", nil
}

func (s *Server) handleForward(ctx context.Context, args json.RawMessage) (any, error) {
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Forward(ctx); err != nil {
		return nil, err
	}
	return "Navigated forward", nil
}

func (s *Server) handleReload(ctx context.Context, args json.RawMessage) (any, error) {
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Reload(ctx); err != nil {
		return nil, err
	}
	return "Page reloaded", nil
}

func (s *Server) handleSnapshot(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Interactive bool   `json:"interactive"`
		Compact     bool   `json:"compact"`
		Selector    string `json:"selector"`
		Depth       int    `json:"depth"`
		URLs        bool   `json:"urls"`
		Locators    bool   `json:"locators"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.SnapshotWithOptions(ctx, &protocol.SnapshotOptions{
		Interactive: params.Interactive,
		Compact:     params.Compact,
		Selector:    params.Selector,
		Depth:       params.Depth,
		URLs:        params.URLs,
		Locators:    params.Locators,
	})
}

func (s *Server) handleClick(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Click(ctx, params.Selector); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Clicked %s", params.Selector), nil
}

func (s *Server) handleDoubleClick(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.DoubleClick(ctx, params.Selector); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Double-clicked %s", params.Selector), nil
}

func (s *Server) handleFill(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
		Value    string `json:"value"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Fill(ctx, params.Selector, params.Value); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Filled %s with %q", params.Selector, params.Value), nil
}

func (s *Server) handleType(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
		Text     string `json:"text"`
		Delay    int    `json:"delay"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	if params.Delay == 0 {
		params.Delay = 50
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.TypeWithDelay(ctx, params.Selector, params.Text, params.Delay); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Typed %q into %s", params.Text, params.Selector), nil
}

func (s *Server) handlePress(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Press(ctx, params.Key); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Pressed %s", params.Key), nil
}

func (s *Server) handleHover(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Hover(ctx, params.Selector); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Hovered over %s", params.Selector), nil
}

func (s *Server) handleScroll(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		DeltaX float64 `json:"deltaX"`
		DeltaY float64 `json:"deltaY"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Scroll(ctx, params.DeltaX, params.DeltaY); err != nil {
		return nil, err
	}
	return "Scrolled", nil
}

func (s *Server) handleFocus(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Focus(ctx, params.Selector); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Focused %s", params.Selector), nil
}

func (s *Server) handleCheck(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Check(ctx, params.Selector); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Checked %s", params.Selector), nil
}

func (s *Server) handleUncheck(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Uncheck(ctx, params.Selector); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Unchecked %s", params.Selector), nil
}

func (s *Server) handleSelect(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
		Value    string `json:"value"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Select(ctx, params.Selector, params.Value); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Selected %q in %s", params.Value, params.Selector), nil
}

func (s *Server) handleScreenshot(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Format     string  `json:"format"`
		Quality    int     `json:"quality"`
		FullPage   bool    `json:"fullPage"`
		Selector   string  `json:"selector"`
		ClipX      float64 `json:"clipX"`
		ClipY      float64 `json:"clipY"`
		ClipWidth  float64 `json:"clipWidth"`
		ClipHeight float64 `json:"clipHeight"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	if params.Format == "" {
		params.Format = "png"
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.ScreenshotWithOptions(ctx, &protocol.ScreenshotOptions{
		Format:     params.Format,
		Quality:    params.Quality,
		FullPage:   params.FullPage,
		Selector:   params.Selector,
		ClipX:      params.ClipX,
		ClipY:      params.ClipY,
		ClipWidth:  params.ClipWidth,
		ClipHeight: params.ClipHeight,
	})
}

func (s *Server) handleGetText(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.GetText(ctx, params.Selector)
}

func (s *Server) handleGetHTML(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
		MaxBytes *int   `json:"maxBytes"`
		MaxChars int    `json:"maxChars"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if params.MaxBytes == nil && params.MaxChars == 0 {
		return c.GetHTMLWithOptions(ctx, params.Selector, nil)
	}
	opts := &protocol.HTMLOptions{MaxChars: params.MaxChars}
	if params.MaxBytes != nil {
		opts.MaxBytes = *params.MaxBytes
	}
	return c.GetHTMLWithOptions(ctx, params.Selector, opts)
}

func (s *Server) handleGetValue(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.GetValue(ctx, params.Selector)
}

func (s *Server) handleGetAttr(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
		Attr     string `json:"attr"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.GetAttr(ctx, params.Selector, params.Attr)
}

func (s *Server) handleGetURL(ctx context.Context, args json.RawMessage) (any, error) {
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.URL(ctx)
}

func (s *Server) handleGetTitle(ctx context.Context, args json.RawMessage) (any, error) {
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.Title(ctx)
}

func (s *Server) handleIsVisible(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.IsVisible(ctx, params.Selector)
}

func (s *Server) handleIsEnabled(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.IsEnabled(ctx, params.Selector)
}

func (s *Server) handleIsChecked(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.IsChecked(ctx, params.Selector)
}

func (s *Server) handleEval(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Expression string `json:"expression"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.Eval(ctx, params.Expression)
}

func (s *Server) handleWaitMS(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		MS int `json:"ms"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.WaitMS(ctx, params.MS); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Waited %d ms", params.MS), nil
}

func (s *Server) handleWaitForSelector(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Timeout  int    `json:"timeout"`
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.WaitForSelectorWithTimeout(ctx, params.Selector, params.Timeout); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Found %s", params.Selector), nil
}

func (s *Server) handleWaitForText(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Timeout int    `json:"timeout"`
		Text    string `json:"text"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.WaitForTextWithTimeout(ctx, params.Text, params.Timeout); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Found text %q", params.Text), nil
}

func (s *Server) handleWaitForURL(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Timeout int    `json:"timeout"`
		URL     string `json:"url"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.WaitForURLWithTimeout(ctx, params.URL, params.Timeout); err != nil {
		return nil, err
	}
	return fmt.Sprintf("URL matched %s", params.URL), nil
}

func (s *Server) handleSetViewport(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.SetViewport(ctx, params.Width, params.Height); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Viewport set to %dx%d", params.Width, params.Height), nil
}

func (s *Server) handleSetGeolocation(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
		Accuracy  float64 `json:"accuracy"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	if params.Accuracy == 0 {
		params.Accuracy = 100
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.SetGeolocation(ctx, params.Latitude, params.Longitude, params.Accuracy); err != nil {
		return nil, err
	}
	return "Geolocation set", nil
}

func (s *Server) handleSetOffline(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Offline bool `json:"offline"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.SetOffline(ctx, params.Offline); err != nil {
		return nil, err
	}
	if params.Offline {
		return "Offline mode enabled", nil
	}
	return "Offline mode disabled", nil
}

func (s *Server) handleSetHeaders(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Headers map[string]string `json:"headers"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.SetHeaders(ctx, params.Headers); err != nil {
		return nil, err
	}
	return "Headers set", nil
}

func (s *Server) handleCookiesGet(ctx context.Context, args json.RawMessage) (any, error) {
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.GetCookies(ctx)
}

func (s *Server) handleCookiesSet(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		Name     string  `json:"name"`
		Value    string  `json:"value"`
		Domain   string  `json:"domain"`
		Path     string  `json:"path"`
		Expires  float64 `json:"expires"`
		HTTPOnly bool    `json:"httpOnly"`
		Secure   bool    `json:"secure"`
		SameSite string  `json:"sameSite"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.SetCookie(ctx, protocol.Cookie{
		Name:     params.Name,
		Value:    params.Value,
		Domain:   params.Domain,
		Path:     params.Path,
		Expires:  params.Expires,
		HTTPOnly: params.HTTPOnly,
		Secure:   params.Secure,
		SameSite: params.SameSite,
	}); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Cookie %s set", params.Name), nil
}

func (s *Server) handleCookiesClear(ctx context.Context, args json.RawMessage) (any, error) {
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.ClearCookies(ctx); err != nil {
		return nil, err
	}
	return "Cookies cleared", nil
}

func (s *Server) handleTabNew(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	if params.URL == "" {
		params.URL = "about:blank"
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	id, err := c.NewTab(ctx, params.URL)
	if err != nil {
		return nil, err
	}
	return map[string]string{"targetId": id}, nil
}

func (s *Server) handleTabClose(ctx context.Context, args json.RawMessage) (any, error) {
	var params struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.CloseTab(ctx, params.TargetID); err != nil {
		return nil, err
	}
	return fmt.Sprintf("Tab %s closed", params.TargetID), nil
}

func (s *Server) handleSession(ctx context.Context, args json.RawMessage) (any, error) {
	return map[string]any{
		"session": s.session,
		"status":  "configured",
	}, nil
}

func (s *Server) handleClose(ctx context.Context, args json.RawMessage) (any, error) {
	c, err := s.browserClient(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.CloseSession(ctx); err != nil {
		return nil, err
	}
	s.clientMu.Lock()
	s.client = nil
	s.clientMu.Unlock()
	return "Browser closed", nil
}

// writeResult writes a JSON-RPC result response.
func (s *Server) writeResult(id any, result any) {
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
	data, _ := json.Marshal(resp)
	fmt.Fprintln(s.out, string(data))
}

// writeError writes a JSON-RPC error response.
func (s *Server) writeError(id any, code int, message string) {
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	}
	data, _ := json.Marshal(resp)
	fmt.Fprintln(s.out, string(data))
}
