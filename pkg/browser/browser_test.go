package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/startvibecoding/vibe-browser/pkg/cdp"
	"github.com/startvibecoding/vibe-browser/pkg/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeCDP struct {
	blockMethod      string
	navigationEvents []cdp.Event
	responses        map[string][]json.RawMessage
	calls            []fakeCall
	events           chan cdp.Event
	connected        bool
	closeErr         error
	sendErr          error
}

type fakeCall struct {
	method string
	params any
}

func newFakeCDP() *fakeCDP {
	return &fakeCDP{
		responses: make(map[string][]json.RawMessage),
		events:    make(chan cdp.Event, 8),
		connected: true,
	}
}

func (f *fakeCDP) queue(method string, result string) {
	f.responses[method] = append(f.responses[method], json.RawMessage(result))
}

func (f *fakeCDP) Send(ctx context.Context, method string, params any) (*cdp.Message, error) {
	if method == "Page.navigate" {
		for _, event := range f.navigationEvents {
			f.events <- event
		}
	}
	f.calls = append(f.calls, fakeCall{method: method, params: params})
	if method == f.blockMethod {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	items := f.responses[method]
	if len(items) == 0 {
		return &cdp.Message{Result: json.RawMessage(`{}`)}, nil
	}
	result := items[0]
	f.responses[method] = items[1:]
	return &cdp.Message{Result: result}, nil
}

func (f *fakeCDP) Events() <-chan cdp.Event { return f.events }
func (f *fakeCDP) Close() error {
	f.connected = false
	return f.closeErr
}
func (f *fakeCDP) IsConnected() bool { return f.connected }

func runtimeResult(value any) string {
	data, _ := json.Marshal(map[string]any{
		"result": map[string]any{"value": value},
	})
	return string(data)
}

func TestBrowserEvalAndAccessors(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", runtimeResult("https://example.com/a"))
	f.queue("Runtime.evaluate", runtimeResult("Example"))
	f.queue("Runtime.evaluate", runtimeResult("Hello"))
	f.queue("Runtime.evaluate", runtimeResult("<h1>Hello</h1>"))
	f.queue("Runtime.evaluate", runtimeResult("typed"))
	f.queue("Runtime.evaluate", runtimeResult("main"))
	f.queue("Runtime.evaluate", runtimeResult(true))
	f.queue("Runtime.evaluate", runtimeResult(false))
	f.queue("Runtime.evaluate", runtimeResult(true))
	f.queue("Runtime.evaluate", runtimeResult(float64(42)))

	ctx := context.Background()
	gotURL, err := b.GetURL(ctx)
	require.NoError(t, err)
	assert.Equal(t, "https://example.com/a", gotURL)

	title, err := b.GetTitle(ctx)
	require.NoError(t, err)
	assert.Equal(t, "Example", title)

	text, err := b.GetText(ctx, "h1")
	require.NoError(t, err)
	assert.Equal(t, "Hello", text)

	html, err := b.GetHTML(ctx, "h1")
	require.NoError(t, err)
	assert.Equal(t, "<h1>Hello</h1>", html)

	value, err := b.GetValue(ctx, "input")
	require.NoError(t, err)
	assert.Equal(t, "typed", value)

	attr, err := b.GetAttr(ctx, "main", "id")
	require.NoError(t, err)
	assert.Equal(t, "main", attr)

	visible, err := b.IsVisible(ctx, "main")
	require.NoError(t, err)
	assert.True(t, visible)

	enabled, err := b.IsEnabled(ctx, "button")
	require.NoError(t, err)
	assert.False(t, enabled)

	checked, err := b.IsChecked(ctx, "input")
	require.NoError(t, err)
	assert.True(t, checked)

	eval, err := b.Eval(ctx, "21 * 2")
	require.NoError(t, err)
	assert.Equal(t, float64(42), eval)
}

func TestBrowserEvalReportsRuntimeException(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", `{"exceptionDetails":{"text":"Uncaught","exception":{"description":"Error: boom"}}}`)

	_, err := b.Eval(context.Background(), "throw new Error('boom')")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtime exception: Error: boom")
}

func TestBrowserEvalHelpers(t *testing.T) {
	assert.Equal(t, "", resultString(nil))
	assert.Equal(t, "", resultString(&runtimeEvalResult{}))
	assert.Equal(t, "42", resultString(&runtimeEvalResult{Result: struct {
		Value any    `json:"value"`
		Type  string `json:"type"`
	}{Value: float64(42)}}))
	assert.False(t, resultBool(nil))
	assert.False(t, resultBool(&runtimeEvalResult{}))
}

func TestBrowserEvalPropagatesInvalidJSON(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", `{`)

	_, err := b.Eval(context.Background(), "1")
	require.Error(t, err)
}

func TestBrowserNavigationAndWaitForLoad(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Page.enable", `{}`)
	f.queue("Page.navigate", `{"loaderId":"new","frameId":"main"}`)
	f.navigationEvents = []cdp.Event{{Method: "Page.lifecycleEvent", Params: json.RawMessage(`{"loaderId":"new","frameId":"main","name":"load"}`)}}
	f.queue("Page.enable", `{}`)
	f.events <- cdp.Event{Method: "Page.loadEventFired"}

	err := b.Navigate(context.Background(), "https://example.com", &protocol.NavigationOptions{
		WaitUntil: "load",
		Timeout:   1000,
	})
	require.NoError(t, err)
	require.Len(t, f.calls, 3)
	assert.Equal(t, "Page.enable", f.calls[0].method)
	assert.Equal(t, "Page.setLifecycleEventsEnabled", f.calls[1].method)
	assert.Equal(t, "Page.navigate", f.calls[2].method)
}

func TestBrowserNavigationErrorText(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Page.enable", `{}`)
	f.queue("Page.navigate", `{"errorText":"bad url"}`)

	err := b.Navigate(context.Background(), "bad", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad url")
}

func TestConnectToCDPExistingPageTarget(t *testing.T) {
	restoreHTTP := stubBrowserHTTP(t, func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "/json/list", r.URL.Path)
		return browserJSONResponse(200, `[{"id":"page-1","type":"page","webSocketDebuggerUrl":"ws://page"}]`), nil
	})
	defer restoreHTTP()
	restoreConnect := stubBrowserConnect(t, func(ctx context.Context, wsURL string, logger *slog.Logger) (cdpClient, error) {
		assert.Equal(t, "ws://page", wsURL)
		return newFakeCDP(), nil
	})
	defer restoreConnect()

	b, err := ConnectToCDP(context.Background(), "ws://127.0.0.1:9222/devtools/browser/abc", nil)
	require.NoError(t, err)
	require.NotNil(t, b.pageTarget)
	assert.Equal(t, "page-1", b.pageTarget.ID)
	assert.True(t, b.IsConnected())
}

func TestConnectToCDPCreatesPageWhenMissing(t *testing.T) {
	restoreHTTP := stubBrowserHTTP(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/json/list":
			return browserJSONResponse(200, `[{"id":"worker-1","type":"service_worker"}]`), nil
		case "/json/new":
			require.Equal(t, http.MethodPut, r.Method)
			return browserJSONResponse(200, `{"id":"page-2","type":"page","webSocketDebuggerUrl":"ws://created"}`), nil
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
			return nil, nil
		}
	})
	defer restoreHTTP()
	restoreConnect := stubBrowserConnect(t, func(ctx context.Context, wsURL string, logger *slog.Logger) (cdpClient, error) {
		assert.Equal(t, "ws://created", wsURL)
		return newFakeCDP(), nil
	})
	defer restoreConnect()

	b, err := ConnectToCDP(context.Background(), "ws://127.0.0.1:9222/devtools/browser/abc", nil)
	require.NoError(t, err)
	require.NotNil(t, b.pageTarget)
	assert.Equal(t, "page-2", b.pageTarget.ID)
}

func TestConnectToCDPErrors(t *testing.T) {
	t.Run("list targets", func(t *testing.T) {
		restoreHTTP := stubBrowserHTTP(t, func(r *http.Request) (*http.Response, error) {
			return browserJSONResponse(200, `not-json`), nil
		})
		defer restoreHTTP()
		_, err := ConnectToCDP(context.Background(), "ws://127.0.0.1:9222/devtools/browser/abc", nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "list targets")
	})

	t.Run("create target", func(t *testing.T) {
		restoreHTTP := stubBrowserHTTP(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/json/list" {
				return browserJSONResponse(200, `[]`), nil
			}
			return browserJSONResponse(200, `not-json`), nil
		})
		defer restoreHTTP()
		_, err := ConnectToCDP(context.Background(), "ws://127.0.0.1:9222/devtools/browser/abc", nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "create target")
	})

	t.Run("connect page target", func(t *testing.T) {
		restoreHTTP := stubBrowserHTTP(t, func(r *http.Request) (*http.Response, error) {
			return browserJSONResponse(200, `[{"id":"page-1","type":"page","webSocketDebuggerUrl":"ws://page"}]`), nil
		})
		defer restoreHTTP()
		restoreConnect := stubBrowserConnect(t, func(ctx context.Context, wsURL string, logger *slog.Logger) (cdpClient, error) {
			return nil, errors.New("dial failed")
		})
		defer restoreConnect()
		_, err := ConnectToCDP(context.Background(), "ws://127.0.0.1:9222/devtools/browser/abc", nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "connect to page target")
	})
}

func TestBrowserInputMethods(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", runtimeResult(map[string]any{"x": 10, "y": 20, "width": 30, "height": 40}))
	f.queue("Runtime.evaluate", runtimeResult(map[string]any{"x": 1, "y": 2, "width": 4, "height": 6}))
	f.queue("Runtime.evaluate", runtimeResult(true))
	f.queue("Runtime.evaluate", runtimeResult(true))
	f.queue("Runtime.evaluate", runtimeResult(true))
	f.queue("Runtime.evaluate", runtimeResult(true))
	f.queue("Runtime.evaluate", runtimeResult(true))

	ctx := context.Background()
	require.NoError(t, b.Click(ctx, "#ok", &protocol.ClickOptions{Button: "left", ClickCount: 2, Delay: 1}))
	require.NoError(t, b.Hover(ctx, "#ok"))
	require.NoError(t, b.Fill(ctx, "input", "abc"))
	require.NoError(t, b.Type(ctx, "input", "xy", 0))
	require.NoError(t, b.Press(ctx, "Enter"))
	require.NoError(t, b.Focus(ctx, "input"))
	require.NoError(t, b.Check(ctx, "input"))
	require.NoError(t, b.Uncheck(ctx, "input"))
	require.NoError(t, b.Select(ctx, "select", "a"))
	require.NoError(t, b.Scroll(ctx, 1, 2))

	methods := make([]string, 0, len(f.calls))
	for _, call := range f.calls {
		methods = append(methods, call.method)
	}
	assert.Contains(t, methods, "Input.dispatchMouseEvent")
	assert.Contains(t, methods, "Input.insertText")
	assert.Contains(t, methods, "Input.dispatchKeyEvent")
}

func TestBrowserCoordinateInputMethods(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	ctx := context.Background()

	require.NoError(t, b.ClickAt(ctx, 10, 20, &protocol.ClickOptions{Button: "right", Delay: 1}))
	require.NoError(t, b.DoubleClickAt(ctx, 30, 40))
	require.NoError(t, b.MoveMouse(ctx, 50, 60))
	require.NoError(t, b.Drag(ctx, 0, 10, 30, 40, 3))
	require.NoError(t, b.ScrollAt(ctx, 70, 80, 5, 6))

	require.Len(t, f.calls, 11)
	first := f.calls[0].params.(map[string]any)
	assert.Equal(t, "mousePressed", first["type"])
	assert.Equal(t, float64(10), first["x"])
	assert.Equal(t, float64(20), first["y"])
	assert.Equal(t, "right", first["button"])

	doubleClick := f.calls[2].params.(map[string]any)
	assert.Equal(t, 2, doubleClick["clickCount"])
	assert.Equal(t, float64(30), doubleClick["x"])
	assert.Equal(t, float64(40), doubleClick["y"])

	move := f.calls[4].params.(map[string]any)
	assert.Equal(t, "mouseMoved", move["type"])
	assert.Equal(t, float64(50), move["x"])
	assert.Equal(t, float64(60), move["y"])

	dragMoves := []struct{ x, y float64 }{{10, 20}, {20, 30}, {30, 40}}
	for i, want := range dragMoves {
		params := f.calls[6+i].params.(map[string]any)
		assert.Equal(t, "mouseMoved", params["type"])
		assert.Equal(t, want.x, params["x"])
		assert.Equal(t, want.y, params["y"])
		assert.Equal(t, 1, params["buttons"])
	}
	dragRelease := f.calls[9].params.(map[string]any)
	assert.Equal(t, "mouseReleased", dragRelease["type"])
	assert.Equal(t, float64(30), dragRelease["x"])
	assert.Equal(t, float64(40), dragRelease["y"])

	scroll := f.calls[10].params.(map[string]any)
	assert.Equal(t, "mouseWheel", scroll["type"])
	assert.Equal(t, float64(70), scroll["x"])
	assert.Equal(t, float64(80), scroll["y"])
	assert.Equal(t, float64(5), scroll["deltaX"])
	assert.Equal(t, float64(6), scroll["deltaY"])
}

func TestBrowserDragDefaultsNonPositiveStepsToOne(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)

	require.NoError(t, b.Drag(context.Background(), 1, 2, 3, 4, 0))
	require.Len(t, f.calls, 3)
	move := f.calls[1].params.(map[string]any)
	assert.Equal(t, float64(3), move["x"])
	assert.Equal(t, float64(4), move["y"])
}

func TestBrowserDoubleClick(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", runtimeResult(map[string]any{"x": 10, "y": 20, "width": 30, "height": 40}))

	require.NoError(t, b.DoubleClick(context.Background(), "#ok"))
	require.Len(t, f.calls, 3)
	params := f.calls[1].params.(map[string]any)
	assert.Equal(t, 2, params["clickCount"])
}

func TestBrowserScreenshotOptions(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	png := []byte("png data")
	f.queue("Runtime.evaluate", runtimeResult(map[string]any{"x": 3, "y": 4, "width": 50, "height": 60}))
	f.queue("Page.captureScreenshot", `{"data":"`+base64.StdEncoding.EncodeToString(png)+`"}`)

	got, err := b.Screenshot(context.Background(), &protocol.ScreenshotOptions{
		Format:   "png",
		FullPage: true,
		Selector: "#card",
	})
	require.NoError(t, err)
	assert.Equal(t, png, got)

	require.Len(t, f.calls, 2)
	params, ok := f.calls[1].params.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "png", params["format"])
	assert.Equal(t, true, params["captureBeyondViewport"])
	clip := params["clip"].(map[string]any)
	assert.Equal(t, float64(3), clip["x"])
	assert.Equal(t, float64(50), clip["width"])
}

func TestBrowserScreenshotExplicitClipOverridesSelector(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", runtimeResult(map[string]any{"x": 3, "y": 4, "width": 50, "height": 60}))
	f.queue("Page.captureScreenshot", `{"data":"`+base64.StdEncoding.EncodeToString([]byte("clip"))+`"}`)

	_, err := b.Screenshot(context.Background(), &protocol.ScreenshotOptions{
		Selector:   "#card",
		ClipX:      8,
		ClipY:      9,
		ClipWidth:  10,
		ClipHeight: 11,
	})
	require.NoError(t, err)
	params := f.calls[1].params.(map[string]any)
	clip := params["clip"].(map[string]any)
	assert.Equal(t, float64(8), clip["x"])
	assert.Equal(t, float64(11), clip["height"])
}

func TestBrowserSnapshotFormatting(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("DOM.enable", `{}`)
	f.queue("Accessibility.enable", `{}`)
	f.queue("Accessibility.getFullAXTree", `{"nodes":[
		{"nodeId":"1","role":{"value":"RootWebArea"},"name":{"value":"Page"},"childIds":["2","3"]},
		{"nodeId":"2","role":{"value":"button"},"name":{"value":"Save"},"properties":[{"name":"disabled","value":{"value":true}}]},
		{"nodeId":"3","role":{"value":"StaticText"},"name":{"value":"Ignored by interactive"}}
	]}`)

	got, err := b.Snapshot(context.Background(), &protocol.SnapshotOptions{Interactive: true})
	require.NoError(t, err)
	assert.Contains(t, got, "[1] button Save [disabled]")
	assert.NotContains(t, got, "StaticText")
}

func TestBrowserPageSettingsCookiesAndTabs(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Network.getCookies", `{"cookies":[{"name":"sid","value":"1"}]}`)
	f.queue("Target.createTarget", `{"targetId":"target-1"}`)

	ctx := context.Background()
	require.NoError(t, b.SetViewport(ctx, 800, 600, 2))
	require.NoError(t, b.SetGeolocation(ctx, 1.2, 3.4, 5))
	require.NoError(t, b.SetOffline(ctx, true))
	require.NoError(t, b.SetHeaders(ctx, map[string]string{"X-Test": "1"}))
	cookies, err := b.GetCookies(ctx)
	require.NoError(t, err)
	assert.Equal(t, []protocol.Cookie{{Name: "sid", Value: "1"}}, cookies)
	require.NoError(t, b.SetCookie(ctx, protocol.Cookie{Name: "a", Value: "b", Domain: "example.com", Path: "/", HTTPOnly: true, Secure: true, SameSite: "Lax", Expires: 123}))
	require.NoError(t, b.ClearCookies(ctx))
	target, err := b.NewTab(ctx, "about:blank")
	require.NoError(t, err)
	assert.Equal(t, "target-1", target)
	require.NoError(t, b.CloseTab(ctx, target))
	require.NoError(t, b.Reload(ctx))
	f.queue("Page.getNavigationHistory", `{"currentIndex":1,"entries":[{"id":12},{"id":34}]}`)
	f.queue("Page.getNavigationHistory", `{"currentIndex":0,"entries":[{"id":12},{"id":34}]}`)
	require.NoError(t, b.GoBack(ctx))
	assert.Equal(t, fakeCall{"Page.navigateToHistoryEntry", map[string]any{"entryId": 12}}, f.calls[len(f.calls)-1])
	require.NoError(t, b.GoForward(ctx))
	assert.Equal(t, fakeCall{"Page.navigateToHistoryEntry", map[string]any{"entryId": 34}}, f.calls[len(f.calls)-1])
}

func TestBrowserWaitHelpers(t *testing.T) {
	t.Run("selector succeeds", func(t *testing.T) {
		f := newFakeCDP()
		b := New(f, nil)
		f.queue("Runtime.evaluate", runtimeResult(true))
		require.NoError(t, b.WaitForSelector(context.Background(), "#ready", 200))
	})

	t.Run("text succeeds", func(t *testing.T) {
		f := newFakeCDP()
		b := New(f, nil)
		f.queue("Runtime.evaluate", runtimeResult("hello world"))
		require.NoError(t, b.WaitForText(context.Background(), "world", 200))
	})

	t.Run("url succeeds", func(t *testing.T) {
		f := newFakeCDP()
		b := New(f, nil)
		f.queue("Runtime.evaluate", runtimeResult("https://example.com/done"))
		require.NoError(t, b.WaitForURL(context.Background(), "/done", 200))
	})

	t.Run("ms observes context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		require.ErrorIs(t, bWithFake().WaitMS(ctx, 1000), context.Canceled)
	})
}

func TestBrowserConnectionAndClose(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	killed := false
	b.SetProcessKiller(func() { killed = true })

	assert.True(t, b.IsConnected())
	require.NoError(t, b.Close())
	assert.True(t, killed)
	assert.False(t, b.IsConnected())
}

func TestBrowserUsesPageClientWhenPresent(t *testing.T) {
	browserCDP := newFakeCDP()
	pageCDP := newFakeCDP()
	b := New(browserCDP, nil)
	b.pageCDP = pageCDP
	pageCDP.queue("Runtime.evaluate", runtimeResult("https://page.example"))

	assert.True(t, b.IsConnected())
	url, err := b.GetURL(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "https://page.example", url)
	assert.Empty(t, browserCDP.calls)
	require.NoError(t, b.Close())
	assert.False(t, pageCDP.IsConnected())
	assert.False(t, browserCDP.IsConnected())
}

func TestBrowserCloseReturnsClientError(t *testing.T) {
	f := newFakeCDP()
	f.closeErr = errors.New("close failed")
	b := New(f, nil)

	err := b.Close()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "close failed")
}

func TestBrowserCDPClientForFakeReturnsNil(t *testing.T) {
	assert.Nil(t, bWithFake().CDPClient())
}

func TestFormatAXTreeEmpty(t *testing.T) {
	assert.Equal(t, "(empty page)", formatAXTree(nil, nil))
}

func TestTruncateHTMLNoLimitWhenUnlimited(t *testing.T) {
	big := strings.Repeat("x", 1000)
	// nil opts applies the default 50KB cap, so 1KB fits untouched.
	assert.Equal(t, big, truncateHTML(big, nil))
	// non-nil opts with MaxBytes == 0 explicitly disables byte truncation.
	assert.Equal(t, big, truncateHTML(big, &protocol.HTMLOptions{MaxBytes: 0}))
	// a MaxBytes larger than the content returns it untouched.
	assert.Equal(t, big, truncateHTML(big, &protocol.HTMLOptions{MaxBytes: 2000}))
}

func TestTruncateHTMLAppliesByteCapWithNotice(t *testing.T) {
	html := strings.Repeat("x", 500)
	got := truncateHTML(html, &protocol.HTMLOptions{MaxBytes: 100})
	assert.LessOrEqual(t, len(got), 100)
	assert.Contains(t, got, "[truncated: 500 bytes total")
	assert.Contains(t, got, "use a narrower selector or GetText")
	// The original content prefix is preserved.
	assert.True(t, strings.HasPrefix(got, strings.Repeat("x", 1)))
}

func TestTruncateHTMLAppliesDefaultCapViaGetHTML(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	// Exceed the 50 KB default so GetHTML (no opts) truncates.
	big := strings.Repeat("a", protocol.DefaultHTMLMaxBytes+2000)
	f.queue("Runtime.evaluate", runtimeResult(big))

	got, err := b.GetHTML(context.Background(), "")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(got), protocol.DefaultHTMLMaxBytes)
	assert.Contains(t, got, fmt.Sprintf("[truncated: %d bytes total", len(big)))
}

func TestGetHTMLWithOptionsUnlimitedOnExplicitZero(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	big := strings.Repeat("a", 2000)
	f.queue("Runtime.evaluate", runtimeResult(big))

	got, err := b.GetHTMLWithOptions(context.Background(), "", &protocol.HTMLOptions{MaxBytes: 0})
	require.NoError(t, err)
	assert.Equal(t, big, got)
}

func TestGetHTMLWithOptionsSelector(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", runtimeResult("<h1>Hi</h1>"))

	got, err := b.GetHTMLWithOptions(context.Background(), "h1", &protocol.HTMLOptions{MaxBytes: 100})
	require.NoError(t, err)
	assert.Equal(t, "<h1>Hi</h1>", got)
}

func TestTruncateHTMLRuneAligned(t *testing.T) {
	// multi-byte runes: each 'é' is 2 bytes. A byte cap that lands mid-rune
	// must back up to a rune boundary so the result stays valid UTF-8.
	html := strings.Repeat("é", 100) // 200 bytes
	got := truncateHTML(html, &protocol.HTMLOptions{MaxBytes: 99})
	assert.LessOrEqual(t, len(got), 99)
	assert.True(t, utf8.ValidString(got))
}

func TestTruncateHTMLAppliesCharCap(t *testing.T) {
	html := strings.Repeat("z", 500)
	got := truncateHTML(html, &protocol.HTMLOptions{MaxChars: 10})
	assert.Contains(t, got, "[truncated: 500 bytes total, 500 chars total")
	// The visible prefix is capped to the char budget (minus the notice room
	// only matters for the byte path; char path keeps the full 10 runes).
	prefix := strings.TrimSuffix(got, got[strings.Index(got, "[truncated"):])
	runeCount := utf8.RuneCountInString(prefix)
	assert.LessOrEqual(t, runeCount, 10)
}

func TestTruncateHTMLTinyCapFallsBackToShortNotice(t *testing.T) {
	// maxBytes (20) is smaller than the full notice (~88 bytes) but larger
	// than the short marker "[truncated]" (11). The result must still respect
	// the hard 20-byte cap and carry a marker.
	html := strings.Repeat("x", 1000)
	got := truncateHTML(html, &protocol.HTMLOptions{MaxBytes: 20})
	assert.LessOrEqual(t, len(got), 20)
	assert.Contains(t, got, "[truncated]")
	assert.NotContains(t, got, "bytes total")
}

func TestTruncateHTMLTooSmallForAnyNotice(t *testing.T) {
	// maxBytes (5) is smaller than even "[truncated]"; the result is just
	// rune-aligned content with no notice, still honoring the cap.
	html := strings.Repeat("x", 1000)
	got := truncateHTML(html, &protocol.HTMLOptions{MaxBytes: 5})
	assert.LessOrEqual(t, len(got), 5)
	assert.NotContains(t, got, "[")
}

func TestRuneAlignedPrefix(t *testing.T) {
	assert.Equal(t, "", runeAlignedPrefix("abc", 0))
	assert.Equal(t, "ab", runeAlignedPrefix("abc", 2))
	// multi-byte: each 'é' is 2 bytes; n=5 yields two whole runes (4 bytes).
	assert.Equal(t, strings.Repeat("é", 2), runeAlignedPrefix(strings.Repeat("é", 10), 5))
	// n larger than the string returns the whole string.
	assert.Equal(t, "abc", runeAlignedPrefix("abc", 99))
	// negative budget yields an empty prefix.
	assert.Equal(t, "", runeAlignedPrefix("abc", -1))
}

func TestFormatAXTreeInteractiveEmptyReturnsMarker(t *testing.T) {
	// Page has nodes but none are interactive: an interactive snapshot must
	// not return "" (which agents read as "page is blank").
	nodes := []AXNode{
		{NodeID: "1", Role: &AXValue{Value: "RootWebArea"}, Name: &AXValue{Value: "Page"}, ChildIDs: []string{"2"}},
		{NodeID: "2", Role: &AXValue{Value: "paragraph"}, Name: &AXValue{Value: "Just text"}},
	}
	got := formatAXTree(nodes, &protocol.SnapshotOptions{Interactive: true})
	assert.NotEqual(t, "", got)
	assert.Contains(t, got, "no interactive elements found")
	assert.Contains(t, got, "1 top-level nodes")
	assert.Contains(t, got, "retry without interactive=true")
}

func TestFormatAXTreeContenteditableSurfacedAsEditor(t *testing.T) {
	// A ProseMirror-style editor: the editable container has a non-interactive
	// role ("generic") plus an "editable" property. It must be surfaced with a
	// reference ID and an editor label, even in interactive mode.
	nodes := []AXNode{
		{NodeID: "1", Role: &AXValue{Value: "RootWebArea"}, Name: &AXValue{Value: "Page"}, ChildIDs: []string{"2"}},
		{
			NodeID:     "2",
			Role:       &AXValue{Value: "generic"},
			Name:       &AXValue{Value: ""},
			Properties: []AXProperty{{Name: "editable", Value: AXValue{Value: "richtext"}}},
			ChildIDs:   []string{"3"},
		},
		{NodeID: "3", Role: &AXValue{Value: "paragraph"}, Name: &AXValue{Value: "hello"}},
	}
	got := formatAXTree(nodes, &protocol.SnapshotOptions{Interactive: true})
	assert.Contains(t, got, "[1] editor")
	assert.Contains(t, got, "[editable:richtext]")
	// The non-editable paragraph child is not surfaced in interactive mode.
	assert.NotContains(t, got, "paragraph")
}

func TestFormatAXTreeInteractiveStillShowsStandardRoles(t *testing.T) {
	nodes := []AXNode{
		{NodeID: "1", Role: &AXValue{Value: "RootWebArea"}, Name: &AXValue{Value: "Page"}, ChildIDs: []string{"2", "3"}},
		{NodeID: "2", Role: &AXValue{Value: "button"}, Name: &AXValue{Value: "Save"}},
		{NodeID: "3", Role: &AXValue{Value: "slider"}, Name: &AXValue{Value: "Volume"}},
	}
	got := formatAXTree(nodes, &protocol.SnapshotOptions{Interactive: true})
	assert.Contains(t, got, "[1] button Save")
	// slider/spinbutton/searchbox now get ref IDs too (previously they were
	// filtered in but never received a ref).
	assert.Contains(t, got, "[2] slider Volume")
}

func TestEditableStateDetectsContenteditable(t *testing.T) {
	assert.Equal(t, "richtext", editableState(&AXNode{
		Properties: []AXProperty{{Name: "editable", Value: AXValue{Value: "richtext"}}},
	}))
	assert.Equal(t, "plaintext", editableState(&AXNode{
		Properties: []AXProperty{{Name: "editable", Value: AXValue{Value: "plaintext"}}},
	}))
	assert.Equal(t, "", editableState(&AXNode{
		Properties: []AXProperty{{Name: "focusable", Value: AXValue{Value: true}}},
	}))
	assert.Equal(t, "", editableState(&AXNode{
		Properties: []AXProperty{{Name: "editable", Value: AXValue{Value: "false"}}},
	}))
}

func TestExtractHostPort(t *testing.T) {
	host, port := extractHostPort("wss://localhost:9333/devtools/browser/abc")
	assert.Equal(t, "localhost", host)
	assert.Equal(t, 9333, port)

	host, port = extractHostPort("ws://127.0.0.1/devtools/browser/abc")
	assert.Equal(t, "127.0.0.1", host)
	assert.Equal(t, 9222, port)
}

func bWithFake() *Browser {
	return New(newFakeCDP(), nil)
}

func TestWaitForLoadVariants(t *testing.T) {
	t.Run("domcontentloaded", func(t *testing.T) {
		f := newFakeCDP()
		b := New(f, nil)
		f.queue("Page.navigate", `{"loaderId":"new","frameId":"main"}`)
		f.navigationEvents = []cdp.Event{{Method: "Page.lifecycleEvent", Params: json.RawMessage(`{"loaderId":"old","frameId":"main","name":"DOMContentLoaded"}`)}}
		require.ErrorIs(t, b.Navigate(context.Background(), "about:blank", &protocol.NavigationOptions{WaitUntil: "domcontentloaded", Timeout: 20}), context.DeadlineExceeded)
	})

	t.Run("networkidle", func(t *testing.T) {
		f := newFakeCDP()
		b := New(f, nil)
		f.queue("Page.navigate", `{"loaderId":"new","frameId":"main"}`)
		f.navigationEvents = []cdp.Event{{Method: "Page.lifecycleEvent", Params: json.RawMessage(`{"loaderId":"new","frameId":"main","name":"networkIdle"}`)}}
		require.NoError(t, b.Navigate(context.Background(), "about:blank", &protocol.NavigationOptions{WaitUntil: "networkidle", Timeout: 100}))
	})

	t.Run("unknown state", func(t *testing.T) {
		require.NoError(t, bWithFake().Navigate(context.Background(), "about:blank", &protocol.NavigationOptions{WaitUntil: "commit"}))
	})
}

func TestResolveNodeID(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("DOM.getDocument", `{"root":{"nodeId":7}}`)
	f.queue("DOM.querySelector", `{"nodeId":9}`)

	nodeID, err := b.resolveNodeID(context.Background(), "#x")
	require.NoError(t, err)
	assert.Equal(t, 9, nodeID)
}

func TestResolveNodeIDMissing(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("DOM.getDocument", `{"root":{"nodeId":7}}`)
	f.queue("DOM.querySelector", `{"nodeId":0}`)

	_, err := b.resolveNodeID(context.Background(), "#missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "element not found")
}

func TestResolveElementBoxEmpty(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", runtimeResult(map[string]any{"x": 1, "y": 2, "width": 0, "height": 3}))

	_, _, _, _, err := b.resolveElementBox(context.Background(), "#empty")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty bounding box")
}

func TestBrowserClickUsesViewportCoordinatesAfterScrollIntoView(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", runtimeResult(map[string]any{"x": 10, "y": 20, "width": 30, "height": 40}))

	require.NoError(t, b.Click(context.Background(), "#below", nil))

	var expression string
	for _, call := range f.calls {
		if call.method != "Runtime.evaluate" {
			continue
		}
		params := call.params.(map[string]any)
		expression, _ = params["expression"].(string)
	}
	assert.Contains(t, expression, "scrollIntoView")
	assert.NotContains(t, expression, "window.scrollX")
	for _, call := range f.calls {
		if call.method == "Input.dispatchMouseEvent" {
			params := call.params.(map[string]any)
			assert.Equal(t, float64(25), params["x"])
			assert.Equal(t, float64(40), params["y"])
		}
	}
}

func TestFormatAXTreeOptions(t *testing.T) {
	nodes := []AXNode{
		{NodeID: "root", Role: &AXValue{Value: "Root"}, ChildIDs: []string{"section"}},
		{NodeID: "section", Role: &AXValue{Value: "section"}, ChildIDs: []string{"button"}},
		{
			NodeID: "button", Role: &AXValue{Value: "button"}, Name: &AXValue{Value: "Save"},
			Properties: []AXProperty{{Name: "url", Value: AXValue{Value: "/save"}}},
		},
	}

	got := formatAXTree(nodes, &protocol.SnapshotOptions{Compact: true, Depth: 1, URLs: true})
	assert.Equal(t, "Root\nsection\n", got)

	got = formatAXTree(nodes, &protocol.SnapshotOptions{Compact: true, URLs: true})
	assert.Contains(t, got, "button Save [url:/save]")
	assert.NotContains(t, got, "  ")
}

func TestFormatAXTreeTraversesIgnoredNodes(t *testing.T) {
	nodes := []AXNode{
		{NodeID: "root", Ignored: true, ChildIDs: []string{"button"}},
		{NodeID: "button", Role: &AXValue{Value: "button"}, Name: &AXValue{Value: "Save"}},
	}
	assert.Contains(t, formatAXTree(nodes, nil), "button Save")
}

func TestBrowserSnapshotSelectorFiltersSubtree(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("DOM.getDocument", `{"root":{"nodeId":1}}`)
	f.queue("DOM.querySelector", `{"nodeId":2}`)
	f.queue("DOM.describeNode", `{"node":{"backendNodeId":42}}`)
	f.queue("Accessibility.getFullAXTree", `{"nodes":[{"nodeId":"root","backendDOMNodeId":1,"role":{"value":"Root"},"childIds":["main"]},{"nodeId":"main","backendDOMNodeId":42,"role":{"value":"main"},"childIds":["button"]},{"nodeId":"button","role":{"value":"button"},"name":{"value":"Save"}}]}`)

	got, err := b.Snapshot(context.Background(), &protocol.SnapshotOptions{Selector: "main", Compact: true})
	require.NoError(t, err)
	assert.Equal(t, "main\n[1] button Save\n", got)
}

func TestAXSubtree(t *testing.T) {
	nodes := []AXNode{
		{NodeID: "root", ChildIDs: []string{"a", "b"}},
		{NodeID: "a", ChildIDs: []string{"child"}},
		{NodeID: "child"},
		{NodeID: "b"},
	}
	subtree := axSubtree(nodes, "a")
	require.Len(t, subtree, 2)
	assert.Equal(t, "a", subtree[0].NodeID)
	assert.Equal(t, "child", subtree[1].NodeID)
}

func TestNavigateTimeoutCoversCDPCommands(t *testing.T) {
	for _, tc := range []struct{ method, waitUntil string }{
		{"Page.enable", "load"},
		{"Page.navigate", ""},
	} {
		t.Run(tc.method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFakeCDP()
				f.blockMethod = tc.method
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				start := time.Now()
				err := New(f, nil).Navigate(ctx, "about:blank", &protocol.NavigationOptions{WaitUntil: tc.waitUntil, Timeout: 50})
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, 50*time.Millisecond, time.Since(start))
			})
		})
	}
}

func TestWaitTimeoutInterruptsBlockedEvaluation(t *testing.T) {
	for name, wait := range map[string]func(*Browser, context.Context, string, int) error{
		"selector": (*Browser).WaitForSelector,
		"text":     (*Browser).WaitForText,
		"url":      (*Browser).WaitForURL,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFakeCDP()
				f.blockMethod = "Runtime.evaluate"
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				start := time.Now()
				err := wait(New(f, nil), ctx, "#ready", 150)
				require.ErrorContains(t, err, "timeout waiting for")
				require.Len(t, f.calls, 1)
				assert.Equal(t, 150*time.Millisecond, time.Since(start))
			})
		})
	}
}

func TestWaitForSelectorTimeout(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", runtimeResult(false))

	err := b.WaitForSelector(context.Background(), "#never", 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timeout")
}

func TestConnectToExplicitPage(t *testing.T) {
	const endpoint = "wss://example.test/devtools/page/second?token=test"
	defer stubBrowserConnect(t, func(ctx context.Context, wsURL string, logger *slog.Logger) (cdpClient, error) {
		require.Equal(t, endpoint, wsURL)
		return newFakeCDP(), nil
	})()
	b, err := ConnectToCDP(context.Background(), endpoint, nil)
	require.NoError(t, err)
	assert.Equal(t, "second", b.pageTarget.ID)
}

func TestWaitMSCompletes(t *testing.T) {
	start := time.Now()
	require.NoError(t, bWithFake().WaitMS(context.Background(), 1))
	assert.GreaterOrEqual(t, time.Since(start), time.Millisecond)
}

type browserRoundTripFunc func(*http.Request) (*http.Response, error)

func (f browserRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func stubBrowserHTTP(t *testing.T, fn browserRoundTripFunc) func() {
	t.Helper()
	old := http.DefaultTransport
	http.DefaultTransport = fn
	return func() {
		http.DefaultTransport = old
	}
}

func browserJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(bytes.NewBufferString(body)),
		Header:     make(http.Header),
	}
}

func stubBrowserConnect(t *testing.T, fn func(context.Context, string, *slog.Logger) (cdpClient, error)) func() {
	t.Helper()
	old := connectCDP
	connectCDP = fn
	return func() {
		connectCDP = old
	}
}
