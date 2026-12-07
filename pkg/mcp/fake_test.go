package mcp

import (
	"context"

	"github.com/startvibecoding/vibe-browser/pkg/protocol"
)

type fakeMCPClient struct {
	timeout int
	mcpClient
	calls          []string
	navigateURL    string
	snapshotOpts   *protocol.SnapshotOptions
	screenshotOpts *protocol.ScreenshotOptions
	htmlOpts       *protocol.HTMLOptions
	cookie         protocol.Cookie
	headers        map[string]string
	err            error
}

func (f *fakeMCPClient) record(name string) error {
	f.calls = append(f.calls, name)
	return f.err
}

func (f *fakeMCPClient) Navigate(_ context.Context, url string) error {
	f.navigateURL = url
	return f.record("navigate")
}
func (f *fakeMCPClient) Back(context.Context) error    { return f.record("back") }
func (f *fakeMCPClient) Forward(context.Context) error { return f.record("forward") }
func (f *fakeMCPClient) Reload(context.Context) error  { return f.record("reload") }
func (f *fakeMCPClient) SnapshotWithOptions(_ context.Context, opts *protocol.SnapshotOptions) (string, error) {
	f.snapshotOpts = opts
	return "snapshot", f.record("snapshot")
}
func (f *fakeMCPClient) Click(_ context.Context, selector string) error {
	return f.record("click:" + selector)
}
func (f *fakeMCPClient) DoubleClick(_ context.Context, selector string) error {
	return f.record("dblclick:" + selector)
}
func (f *fakeMCPClient) Fill(_ context.Context, selector, value string) error {
	return f.record("fill:" + selector + ":" + value)
}
func (f *fakeMCPClient) TypeWithDelay(_ context.Context, selector, text string, delay int) error {
	return f.record("type")
}
func (f *fakeMCPClient) Press(_ context.Context, key string) error { return f.record("press:" + key) }
func (f *fakeMCPClient) Hover(_ context.Context, selector string) error {
	return f.record("hover:" + selector)
}
func (f *fakeMCPClient) Scroll(_ context.Context, x, y float64) error { return f.record("scroll") }
func (f *fakeMCPClient) Focus(_ context.Context, selector string) error {
	return f.record("focus:" + selector)
}
func (f *fakeMCPClient) Check(_ context.Context, selector string) error {
	return f.record("check:" + selector)
}
func (f *fakeMCPClient) Uncheck(_ context.Context, selector string) error {
	return f.record("uncheck:" + selector)
}
func (f *fakeMCPClient) Select(_ context.Context, selector, value string) error {
	return f.record("select:" + selector + ":" + value)
}
func (f *fakeMCPClient) ScreenshotWithOptions(_ context.Context, opts *protocol.ScreenshotOptions) ([]byte, error) {
	f.screenshotOpts = opts
	return []byte("png"), f.record("screenshot")
}
func (f *fakeMCPClient) GetText(_ context.Context, selector string) (string, error) {
	return "text", f.record("get_text:" + selector)
}
func (f *fakeMCPClient) GetHTMLWithOptions(_ context.Context, selector string, opts *protocol.HTMLOptions) (string, error) {
	f.htmlOpts = opts
	return "<html></html>", f.record("get_html:" + selector)
}
func (f *fakeMCPClient) GetValue(_ context.Context, selector string) (string, error) {
	return "value", f.record("get_value:" + selector)
}
func (f *fakeMCPClient) GetAttr(_ context.Context, selector, attr string) (string, error) {
	return "/next", f.record("get_attr:" + selector + ":" + attr)
}
func (f *fakeMCPClient) URL(context.Context) (string, error) {
	return "https://example.com", f.record("url")
}
func (f *fakeMCPClient) Title(context.Context) (string, error) {
	return "Example", f.record("title")
}
func (f *fakeMCPClient) IsVisible(_ context.Context, selector string) (bool, error) {
	return true, f.record("is_visible:" + selector)
}
func (f *fakeMCPClient) IsEnabled(_ context.Context, selector string) (bool, error) {
	return false, f.record("is_enabled:" + selector)
}
func (f *fakeMCPClient) IsChecked(_ context.Context, selector string) (bool, error) {
	return true, f.record("is_checked:" + selector)
}
func (f *fakeMCPClient) Eval(_ context.Context, expression string) (any, error) {
	return 42, f.record("eval:" + expression)
}
func (f *fakeMCPClient) WaitMS(_ context.Context, ms int) error { return f.record("wait_ms") }
func (f *fakeMCPClient) Close() error                           { return f.record("disconnect") }
func (f *fakeMCPClient) WaitForSelectorWithTimeout(_ context.Context, selector string, timeout int) error {
	f.timeout = timeout
	return f.record("wait_for_selector:" + selector)
}
func (f *fakeMCPClient) WaitForTextWithTimeout(_ context.Context, text string, timeout int) error {
	f.timeout = timeout
	return f.record("wait_for_text:" + text)
}
func (f *fakeMCPClient) WaitForURLWithTimeout(_ context.Context, url string, timeout int) error {
	f.timeout = timeout
	return f.record("wait_for_url:" + url)
}
func (f *fakeMCPClient) SetViewport(_ context.Context, width, height int) error {
	return f.record("set_viewport")
}
func (f *fakeMCPClient) SetGeolocation(_ context.Context, lat, lng, accuracy float64) error {
	return f.record("set_geolocation")
}
func (f *fakeMCPClient) SetOffline(_ context.Context, offline bool) error {
	return f.record("set_offline")
}
func (f *fakeMCPClient) SetHeaders(_ context.Context, headers map[string]string) error {
	f.headers = headers
	return f.record("set_headers")
}
func (f *fakeMCPClient) GetCookies(context.Context) ([]protocol.Cookie, error) {
	return []protocol.Cookie{{Name: "sid", Value: "1"}}, f.record("cookies_get")
}
func (f *fakeMCPClient) SetCookie(_ context.Context, cookie protocol.Cookie) error {
	f.cookie = cookie
	return f.record("cookies_set")
}
func (f *fakeMCPClient) ClearCookies(context.Context) error { return f.record("cookies_clear") }
func (f *fakeMCPClient) NewTab(_ context.Context, url string) (string, error) {
	return "target-1", f.record("tab_new:" + url)
}
func (f *fakeMCPClient) CloseTab(_ context.Context, id string) error {
	return f.record("tab_close:" + id)
}
func (f *fakeMCPClient) CloseSession(context.Context) error { return f.record("close") }
