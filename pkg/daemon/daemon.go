// Package daemon implements the vibe-browser daemon process.
//
// The daemon listens on a Unix domain socket and accepts JSON commands.
// It manages a Chrome browser instance and executes commands against it.
package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/startvibecoding/vibe-browser/internal/chrome"
	"github.com/startvibecoding/vibe-browser/pkg/browser"
	"github.com/startvibecoding/vibe-browser/pkg/protocol"
)

// Server is the daemon server that manages browser sessions.
type Server struct {
	session      string
	socketPath   string
	pidPath      string
	version      string
	listener     net.Listener
	browser      browserSession
	chrome       daemonChromeProcess
	logger       *slog.Logger
	commandMu    sync.Mutex
	lifecycleMu  sync.Mutex
	shutdownOnce sync.Once
	started      bool
	done         chan struct{}
}

type daemonChromeProcess interface {
	Kill()
	CDPWebSocketURL() string
}

type browserSession interface {
	Navigate(context.Context, string, *protocol.NavigationOptions) error
	Reload(context.Context) error
	GoBack(context.Context) error
	GoForward(context.Context) error
	Click(context.Context, string, *protocol.ClickOptions) error
	ClickAt(context.Context, float64, float64, *protocol.ClickOptions) error
	DoubleClick(context.Context, string) error
	DoubleClickAt(context.Context, float64, float64) error
	Fill(context.Context, string, string) error
	Type(context.Context, string, string, int) error
	Press(context.Context, string) error
	Hover(context.Context, string) error
	MoveMouse(context.Context, float64, float64) error
	Drag(context.Context, float64, float64, float64, float64, int) error
	Scroll(context.Context, float64, float64) error
	ScrollAt(context.Context, float64, float64, float64, float64) error
	Focus(context.Context, string) error
	Check(context.Context, string) error
	Uncheck(context.Context, string) error
	Select(context.Context, string, string) error
	Eval(context.Context, string) (any, error)
	GetText(context.Context, string) (string, error)
	GetHTML(context.Context, string) (string, error)
	GetHTMLWithOptions(context.Context, string, *protocol.HTMLOptions) (string, error)
	GetValue(context.Context, string) (string, error)
	GetAttr(context.Context, string, string) (string, error)
	IsVisible(context.Context, string) (bool, error)
	IsEnabled(context.Context, string) (bool, error)
	IsChecked(context.Context, string) (bool, error)
	GetURL(context.Context) (string, error)
	GetTitle(context.Context) (string, error)
	Snapshot(context.Context, *protocol.SnapshotOptions) (string, error)
	Screenshot(context.Context, *protocol.ScreenshotOptions) ([]byte, error)
	SetViewport(context.Context, int, int, float64) error
	SetGeolocation(context.Context, float64, float64, float64) error
	SetOffline(context.Context, bool) error
	SetHeaders(context.Context, map[string]string) error
	GetCookies(context.Context) ([]protocol.Cookie, error)
	SetCookie(context.Context, protocol.Cookie) error
	ClearCookies(context.Context) error
	WaitMS(context.Context, int) error
	WaitForSelector(context.Context, string, int) error
	WaitForText(context.Context, string, int) error
	WaitForURL(context.Context, string, int) error
	NewTab(context.Context, string) (string, error)
	CloseTab(context.Context, string) error
	Close() error
}

var (
	launchBrowser = func(ctx context.Context, opts chrome.LaunchOptions, logger *slog.Logger) (daemonChromeProcess, error) {
		return chrome.Launch(ctx, opts, logger)
	}
	connectBrowserCDP = func(ctx context.Context, wsURL string, logger *slog.Logger) (browserSession, error) {
		return browser.ConnectToCDP(ctx, wsURL, logger)
	}
	listenUnix  = net.Listen
	chmodSocket = os.Chmod
)

// Options configures the daemon server.
type Options struct {
	Session        string
	SocketDir      string
	Version        string
	Headless       bool
	ExecutablePath string
	Args           []string
	Logger         *slog.Logger
}

// NewServer creates a new daemon server.
func NewServer(opts *Options) (*Server, error) {
	if opts == nil {
		opts = &Options{}
	}

	session := opts.Session
	if session == "" {
		session = "default"
	}

	if session == "." || session == ".." || strings.ContainsAny(session, `/\\`) {
		return nil, fmt.Errorf("daemon: invalid session name %q", session)
	}

	socketDir := opts.SocketDir
	if socketDir == "" {
		socketDir = getSocketDir()
	}

	if err := os.MkdirAll(socketDir, 0755); err != nil {
		return nil, fmt.Errorf("daemon: create socket dir: %w", err)
	}

	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &Server{
		session:    session,
		socketPath: filepath.Join(socketDir, session+".sock"),
		pidPath:    filepath.Join(socketDir, session+".pid"),
		version:    opts.Version,
		logger:     logger,
		done:       make(chan struct{}),
	}, nil
}

// Start starts the daemon server.
func (s *Server) Start(ctx context.Context, launchOpts *protocol.LaunchOptions) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.started {
		return fmt.Errorf("daemon: server already started")
	}
	select {
	case <-s.done:
		return fmt.Errorf("daemon: server is shut down")
	default:
	}

	// Do not unlink a socket that still belongs to a live daemon.
	if conn, err := net.DialTimeout("unix", s.socketPath, 100*time.Millisecond); err == nil {
		conn.Close()
		return fmt.Errorf("daemon: session %q is already running", s.session)
	}
	if err := os.Remove(s.socketPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("daemon: remove stale socket: %w", err)
	}

	chromeOpts := chrome.LaunchOptions{Headless: true}
	if launchOpts != nil {
		chromeOpts.Headless = launchOpts.Headless
		chromeOpts.Browser = chrome.BrowserType(launchOpts.Browser)
		chromeOpts.ExecutablePath = launchOpts.ExecutablePath
		chromeOpts.Args = launchOpts.Args
		chromeOpts.Proxy = launchOpts.Proxy
		chromeOpts.UserDataDir = launchOpts.UserDataDir
		chromeOpts.ViewportWidth = launchOpts.ViewportWidth
		chromeOpts.ViewportHeight = launchOpts.ViewportHeight
		chromeOpts.Extensions = launchOpts.Extensions
		chromeOpts.Profile = launchOpts.Profile
	}

	s.logger.Info("daemon: launching browser", "session", s.session)
	proc, err := launchBrowser(ctx, chromeOpts, s.logger)
	if err != nil {
		return fmt.Errorf("daemon: launch browser: %w", err)
	}
	s.chrome = proc

	b, err := connectBrowserCDP(ctx, proc.CDPWebSocketURL(), s.logger)
	if err != nil {
		proc.Kill()
		return fmt.Errorf("daemon: connect to browser: %w", err)
	}
	if setter, ok := b.(interface{ SetProcessKiller(browser.ProcessKiller) }); ok {
		setter.SetProcessKiller(proc.Kill)
	}
	s.browser = b

	listener, err := listenUnix("unix", s.socketPath)
	if err != nil {
		b.Close()
		return fmt.Errorf("daemon: listen: %w", err)
	}
	if err := chmodSocket(s.socketPath, 0600); err != nil {
		listener.Close()
		b.Close()
		return fmt.Errorf("daemon: chmod socket: %w", err)
	}
	if err := os.WriteFile(s.pidPath, []byte(fmt.Sprintf("%d", os.Getpid())), 0644); err != nil {
		listener.Close()
		b.Close()
		os.Remove(s.socketPath)
		return fmt.Errorf("daemon: write pid file: %w", err)
	}

	s.listener = listener
	s.started = true
	s.logger.Info("daemon: listening", "socket", s.socketPath, "session", s.session)
	go s.acceptLoop(ctx)
	return nil
}

// acceptLoop accepts and handles incoming connections.
func (s *Server) acceptLoop(ctx context.Context) {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.done:
				return
			case <-ctx.Done():
				return
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			s.logger.Error("daemon: accept error", "err", err)
			return
		}

		go s.handleConnection(ctx, conn)
	}
}

// handleConnection handles a single client connection.
func (s *Server) handleConnection(ctx context.Context, conn net.Conn) {
	defer conn.Close()

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024) // 1MB buffer

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var req map[string]any
		if err := json.Unmarshal(line, &req); err != nil {
			s.writeResponse(conn, protocol.Response{
				Success: false,
				Error:   fmt.Sprintf("invalid JSON: %v", err),
			})
			continue
		}

		action, _ := req["action"].(string)
		resp := s.executeCommand(ctx, action, req)
		s.writeResponse(conn, resp)
	}
}

// executeCommand executes a command and returns the response.
func (s *Server) executeCommand(ctx context.Context, action string, req map[string]any) protocol.Response {
	// Shutdown must not run while holding commandMu because it waits for any
	// in-flight command to finish.
	if action == "close" {
		s.Shutdown()
		return protocol.Response{Success: true}
	}

	// A daemon owns one browser page. Serializing commands prevents concurrent
	// navigations and event waiters from consuming each other's CDP events.
	s.commandMu.Lock()
	defer s.commandMu.Unlock()

	if s.browser == nil {
		return protocol.Response{
			Success: false,
			Error:   "browser not connected",
		}
	}

	switch action {
	case "navigate", "goto":
		url, _ := req["url"].(string)
		if url == "" {
			return protocol.Response{Success: false, Error: "missing url"}
		}
		opts := &protocol.NavigationOptions{}
		if waitUntil, _ := req["waitUntil"].(string); waitUntil != "" {
			opts.WaitUntil = waitUntil
		}
		if timeout, ok := req["timeout"].(float64); ok {
			opts.Timeout = int(timeout)
		}
		if opts.WaitUntil == "" && opts.Timeout == 0 {
			opts = nil
		}
		if err := s.browser.Navigate(ctx, url, opts); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "reload":
		if err := s.browser.Reload(ctx); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "back":
		if err := s.browser.GoBack(ctx); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "forward":
		if err := s.browser.GoForward(ctx); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "click":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		if err := s.browser.Click(ctx, selector, nil); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "click_at":
		x, okX := req["x"].(float64)
		y, okY := req["y"].(float64)
		if !okX || !okY {
			return protocol.Response{Success: false, Error: "missing x or y"}
		}
		if err := s.browser.ClickAt(ctx, x, y, nil); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "dblclick":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		if err := s.browser.DoubleClick(ctx, selector); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "dblclick_at":
		x, okX := req["x"].(float64)
		y, okY := req["y"].(float64)
		if !okX || !okY {
			return protocol.Response{Success: false, Error: "missing x or y"}
		}
		if err := s.browser.DoubleClickAt(ctx, x, y); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "fill":
		selector, _ := req["selector"].(string)
		value, _ := req["value"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		if err := s.browser.Fill(ctx, selector, value); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "type":
		selector, _ := req["selector"].(string)
		text, _ := req["text"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		delay := 50
		if d, ok := req["delay"].(float64); ok {
			delay = int(d)
		}
		if err := s.browser.Type(ctx, selector, text, delay); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "press":
		key, _ := req["key"].(string)
		if key == "" {
			return protocol.Response{Success: false, Error: "missing key"}
		}
		if err := s.browser.Press(ctx, key); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "hover":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		if err := s.browser.Hover(ctx, selector); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "move":
		x, okX := req["x"].(float64)
		y, okY := req["y"].(float64)
		if !okX || !okY {
			return protocol.Response{Success: false, Error: "missing x or y"}
		}
		if err := s.browser.MoveMouse(ctx, x, y); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "drag":
		startX, okStartX := req["startX"].(float64)
		startY, okStartY := req["startY"].(float64)
		endX, okEndX := req["endX"].(float64)
		endY, okEndY := req["endY"].(float64)
		if !okStartX || !okStartY || !okEndX || !okEndY {
			return protocol.Response{Success: false, Error: "missing drag coordinates"}
		}
		steps := 1
		if value, ok := req["steps"].(float64); ok {
			steps = int(value)
		}
		if err := s.browser.Drag(ctx, startX, startY, endX, endY, steps); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "scroll":
		deltaX := 0.0
		deltaY := 0.0
		if dx, ok := req["deltaX"].(float64); ok {
			deltaX = dx
		}
		if dy, ok := req["deltaY"].(float64); ok {
			deltaY = dy
		}
		if err := s.browser.Scroll(ctx, deltaX, deltaY); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "scroll_at":
		x, _ := req["x"].(float64)
		y, _ := req["y"].(float64)
		deltaX, _ := req["deltaX"].(float64)
		deltaY, _ := req["deltaY"].(float64)
		if err := s.browser.ScrollAt(ctx, x, y, deltaX, deltaY); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "focus":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		if err := s.browser.Focus(ctx, selector); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "check":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		if err := s.browser.Check(ctx, selector); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "uncheck":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		if err := s.browser.Uncheck(ctx, selector); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "select":
		selector, _ := req["selector"].(string)
		value, _ := req["value"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		if err := s.browser.Select(ctx, selector, value); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "eval":
		expression, _ := req["expression"].(string)
		if expression == "" {
			return protocol.Response{Success: false, Error: "missing expression"}
		}
		result, err := s.browser.Eval(ctx, expression)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(result)
		return protocol.Response{Success: true, Data: data}

	case "get_text":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		text, err := s.browser.GetText(ctx, selector)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(text)
		return protocol.Response{Success: true, Data: data}

	case "get_html":
		selector, _ := req["selector"].(string)
		var htmlOpts *protocol.HTMLOptions
		// Distinguish "field absent" (apply safe default) from "field present
		// and zero" (caller explicitly wants the full document). A present
		// maxBytes of 0 means unlimited; a positive value caps the byte count.
		if maxBytes, ok := req["maxBytes"].(float64); ok {
			if htmlOpts == nil {
				htmlOpts = &protocol.HTMLOptions{}
			}
			htmlOpts.MaxBytes = int(maxBytes)
		}
		if maxChars, ok := req["maxChars"].(float64); ok {
			if htmlOpts == nil {
				htmlOpts = &protocol.HTMLOptions{}
			}
			htmlOpts.MaxChars = int(maxChars)
		}
		html, err := s.browser.GetHTMLWithOptions(ctx, selector, htmlOpts)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(html)
		return protocol.Response{Success: true, Data: data}

	case "get_value":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		value, err := s.browser.GetValue(ctx, selector)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(value)
		return protocol.Response{Success: true, Data: data}

	case "get_attr":
		selector, _ := req["selector"].(string)
		attr, _ := req["attr"].(string)
		if selector == "" || attr == "" {
			return protocol.Response{Success: false, Error: "missing selector or attr"}
		}
		value, err := s.browser.GetAttr(ctx, selector, attr)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(value)
		return protocol.Response{Success: true, Data: data}

	case "is_visible":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		visible, err := s.browser.IsVisible(ctx, selector)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(visible)
		return protocol.Response{Success: true, Data: data}

	case "is_enabled":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		enabled, err := s.browser.IsEnabled(ctx, selector)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(enabled)
		return protocol.Response{Success: true, Data: data}

	case "is_checked":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		checked, err := s.browser.IsChecked(ctx, selector)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(checked)
		return protocol.Response{Success: true, Data: data}

	case "get_url":
		url, err := s.browser.GetURL(ctx)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(url)
		return protocol.Response{Success: true, Data: data}

	case "get_title":
		title, err := s.browser.GetTitle(ctx)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(title)
		return protocol.Response{Success: true, Data: data}

	case "snapshot":
		opts := &protocol.SnapshotOptions{}
		if selector, _ := req["selector"].(string); selector != "" {
			opts.Selector = selector
		}
		if interactive, ok := req["interactive"].(bool); ok {
			opts.Interactive = interactive
		}
		if compact, ok := req["compact"].(bool); ok {
			opts.Compact = compact
		}
		if depth, ok := req["depth"].(float64); ok {
			opts.Depth = int(depth)
		}
		if urls, ok := req["urls"].(bool); ok {
			opts.URLs = urls
		}
		if locators, ok := req["locators"].(bool); ok {
			opts.Locators = locators
		}
		snapshot, err := s.browser.Snapshot(ctx, opts)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(snapshot)
		return protocol.Response{Success: true, Data: data}

	case "screenshot":
		format := "png"
		if f, ok := req["format"].(string); ok {
			format = f
		}
		fullPage := false
		if fp, ok := req["fullPage"].(bool); ok {
			fullPage = fp
		}
		opts := &protocol.ScreenshotOptions{
			Format:   format,
			FullPage: fullPage,
		}
		if quality, ok := req["quality"].(float64); ok {
			opts.Quality = int(quality)
		}
		if selector, _ := req["selector"].(string); selector != "" {
			opts.Selector = selector
		}
		if clipWidth, ok := req["clipWidth"].(float64); ok && clipWidth > 0 {
			opts.ClipWidth = clipWidth
			opts.ClipX, _ = req["clipX"].(float64)
			opts.ClipY, _ = req["clipY"].(float64)
			opts.ClipHeight, _ = req["clipHeight"].(float64)
		}
		imgData, err := s.browser.Screenshot(ctx, opts)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		// Return base64 encoded image
		data, _ := json.Marshal(map[string]any{
			"data":   imgData,
			"format": format,
		})
		return protocol.Response{Success: true, Data: data}

	case "set_viewport":
		width, _ := req["width"].(float64)
		height, _ := req["height"].(float64)
		if width == 0 || height == 0 {
			return protocol.Response{Success: false, Error: "missing width or height"}
		}
		scale := 1.0
		if s, ok := req["deviceScaleFactor"].(float64); ok {
			scale = s
		}
		if err := s.browser.SetViewport(ctx, int(width), int(height), scale); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "set_geolocation":
		lat, _ := req["latitude"].(float64)
		lng, _ := req["longitude"].(float64)
		accuracy := 100.0
		if a, ok := req["accuracy"].(float64); ok {
			accuracy = a
		}
		if err := s.browser.SetGeolocation(ctx, lat, lng, accuracy); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "set_offline":
		offline, _ := req["offline"].(bool)
		if err := s.browser.SetOffline(ctx, offline); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "set_headers":
		headers := make(map[string]string)
		if h, ok := req["headers"].(map[string]any); ok {
			for k, v := range h {
				if s, ok := v.(string); ok {
					headers[k] = s
				}
			}
		}
		if err := s.browser.SetHeaders(ctx, headers); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "cookies_get":
		cookies, err := s.browser.GetCookies(ctx)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(cookies)
		return protocol.Response{Success: true, Data: data}

	case "cookies_set":
		var cookie protocol.Cookie
		if raw, ok := req["cookie"]; ok {
			data, _ := json.Marshal(raw)
			if err := json.Unmarshal(data, &cookie); err != nil {
				return protocol.Response{Success: false, Error: "invalid cookie"}
			}
		} else {
			name, _ := req["name"].(string)
			value, _ := req["value"].(string)
			if name == "" {
				return protocol.Response{Success: false, Error: "missing cookie name"}
			}
			cookie = protocol.Cookie{Name: name, Value: value}
			cookie.Domain, _ = req["domain"].(string)
			cookie.Path, _ = req["path"].(string)
			cookie.SameSite, _ = req["sameSite"].(string)
			cookie.HTTPOnly, _ = req["httpOnly"].(bool)
			cookie.Secure, _ = req["secure"].(bool)
			if expires, ok := req["expires"].(float64); ok {
				cookie.Expires = expires
			}
		}
		if err := s.browser.SetCookie(ctx, cookie); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "cookies_clear":
		if err := s.browser.ClearCookies(ctx); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "wait_ms":
		ms, _ := req["ms"].(float64)
		if ms == 0 {
			return protocol.Response{Success: false, Error: "missing ms"}
		}
		if err := s.browser.WaitMS(ctx, int(ms)); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "wait_for_selector":
		selector, _ := req["selector"].(string)
		if selector == "" {
			return protocol.Response{Success: false, Error: "missing selector"}
		}
		timeout := protocol.DefaultWaitTimeoutMS
		if t, ok := req["timeout"].(float64); ok {
			timeout = int(t)
		}
		if err := s.browser.WaitForSelector(ctx, selector, timeout); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "wait_for_text":
		text, _ := req["text"].(string)
		if text == "" {
			return protocol.Response{Success: false, Error: "missing text"}
		}
		timeout := protocol.DefaultWaitTimeoutMS
		if t, ok := req["timeout"].(float64); ok {
			timeout = int(t)
		}
		if err := s.browser.WaitForText(ctx, text, timeout); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "wait_for_url":
		urlPattern, _ := req["url"].(string)
		if urlPattern == "" {
			return protocol.Response{Success: false, Error: "missing url"}
		}
		timeout := protocol.DefaultWaitTimeoutMS
		if t, ok := req["timeout"].(float64); ok {
			timeout = int(t)
		}
		if err := s.browser.WaitForURL(ctx, urlPattern, timeout); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "tab_new":
		url, _ := req["url"].(string)
		if url == "" {
			url = "about:blank"
		}
		targetID, err := s.browser.NewTab(ctx, url)
		if err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		data, _ := json.Marshal(map[string]string{"targetId": targetID})
		return protocol.Response{Success: true, Data: data}

	case "tab_close":
		targetID, _ := req["targetId"].(string)
		if targetID == "" {
			return protocol.Response{Success: false, Error: "missing targetId"}
		}
		if err := s.browser.CloseTab(ctx, targetID); err != nil {
			return protocol.Response{Success: false, Error: err.Error()}
		}
		return protocol.Response{Success: true}

	case "ping":
		return protocol.Response{
			Success: true,
			Data:    json.RawMessage(`"pong"`),
		}

	default:
		return protocol.Response{
			Success: false,
			Error:   fmt.Sprintf("unknown action: %s", action),
		}
	}
}

// writeResponse writes a response to the connection.
func (s *Server) writeResponse(conn net.Conn, resp protocol.Response) {
	data, err := json.Marshal(resp)
	if err != nil {
		s.logger.Error("daemon: marshal response error", "err", err)
		return
	}
	data = append(data, '\n')
	conn.Write(data)
}

// Shutdown gracefully shuts down the daemon. It is safe to call repeatedly
// and from multiple goroutines.
func (s *Server) Shutdown() {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.shutdownOnce.Do(func() {
		s.commandMu.Lock()
		defer s.commandMu.Unlock()

		s.logger.Info("daemon: shutting down", "session", s.session)
		if s.browser != nil {
			s.browser.Close()
		}
		if s.chrome != nil {
			s.chrome.Kill()
		}
		if s.listener != nil {
			s.listener.Close()
		}

		os.Remove(s.socketPath)
		os.Remove(s.pidPath)
		os.Remove(strings.TrimSuffix(s.socketPath, ".sock") + ".version")
		close(s.done)
	})
}

// Done returns a channel that is closed when the server shuts down.
func (s *Server) Done() <-chan struct{} {
	return s.done
}

// SocketPath returns the Unix socket path.
func (s *Server) SocketPath() string {
	return s.socketPath
}

// getSocketDir returns the default socket directory.
func getSocketDir() string {
	if dir := os.Getenv("VIBE_BROWSER_SOCKET_DIR"); dir != "" {
		return dir
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(os.TempDir(), "vibe-browser")
	}
	if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
		return filepath.Join(xdg, "vibe-browser")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".vibe-browser")
	}
	return filepath.Join(os.TempDir(), "vibe-browser")
}
