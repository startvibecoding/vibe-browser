package browser

import (
	"context"
	"strings"
	"testing"

	"github.com/startvibecoding/vibe-browser/pkg/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseElementTarget(t *testing.T) {
	tests := []struct {
		input string
		kind  targetKind
		value string
		role  string
		name  string
		ref   int
	}{
		{"#save", targetCSS, "#save", "", "", 0},
		{"@3", targetRef, "", "", "", 3},
		{"[3]", targetRef, "", "", "", 3},
		{"ref=3", targetRef, "", "", "", 3},
		{"css=#save", targetCSS, "#save", "", "", 0},
		{"loc=css:div.card", targetStrictCSS, "div.card", "", "", 0},
		{"xpath=//button[@id='save']", targetXPath, "//button[@id='save']", "", "", 0},
		{"loc=xpath://button", targetXPath, "//button", "", "", 0},
		{"href=https://example.com/a", targetHref, "https://example.com/a", "", "", 0},
		{"loc=href:/login", targetHref, "/login", "", "", 0},
		{"role=button", targetRole, "", "button", "", 0},
		{`role=button[name="Save"]`, targetRole, "", "button", "Save", 0},
		{`loc=role:textbox[name='Email address']`, targetRole, "", "textbox", "Email address", 0},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := parseElementTarget(tt.input)
			require.NoError(t, err)
			assert.Equal(t, tt.kind, got.kind)
			assert.Equal(t, tt.value, got.value)
			assert.Equal(t, tt.role, got.role)
			assert.Equal(t, tt.name, got.name)
			assert.Equal(t, tt.ref, got.ref)
		})
	}
}

func TestParseElementTargetErrors(t *testing.T) {
	for _, input := range []string{"", "   ", "@0", "@x", "loc=nope:x", "role=", "loc=css:"} {
		_, err := parseElementTarget(input)
		assert.Error(t, err, input)
	}
}

func TestLookupExpressions(t *testing.T) {
	css, err := elementTarget{kind: targetCSS, value: "#save"}.lookupExpression()
	require.NoError(t, err)
	assert.Contains(t, css, "querySelector")
	assert.Contains(t, css, "#save")

	strict, err := elementTarget{kind: targetStrictCSS, value: "button"}.lookupExpression()
	require.NoError(t, err)
	assert.Contains(t, strict, "querySelectorAll")
	assert.Contains(t, strict, "matched")

	xpath, err := elementTarget{kind: targetXPath, value: "//button"}.lookupExpression()
	require.NoError(t, err)
	assert.Contains(t, xpath, "document.evaluate")

	href, err := elementTarget{kind: targetHref, value: "/login"}.lookupExpression()
	require.NoError(t, err)
	assert.Contains(t, href, "a[href]")
	assert.Contains(t, href, "href locator matched")
}

func TestSnapshotStoresRefsAndRefActionsResolve(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Accessibility.getFullAXTree", `{"nodes":[
		{"nodeId":"1","role":{"value":"RootWebArea"},"name":{"value":"Page"},"childIds":["2"]},
		{"nodeId":"2","role":{"value":"button"},"name":{"value":"Save"},"backendDOMNodeId":42}
	]}`)

	text, err := b.Snapshot(context.Background(), &protocol.SnapshotOptions{Interactive: true})
	require.NoError(t, err)
	assert.Contains(t, text, "[1] button Save")

	b.refsMu.RLock()
	ref, ok := b.refs[1]
	b.refsMu.RUnlock()
	require.True(t, ok)
	assert.Equal(t, 42, ref.BackendNodeID)
	assert.Equal(t, "button", ref.Role)
	assert.Equal(t, "Save", ref.Name)

	f.queue("DOM.resolveNode", `{"object":{"objectId":"obj-42"}}`)
	f.queue("Runtime.callFunctionOn", runtimeResult("Save"))
	got, err := b.GetText(context.Background(), "@1")
	require.NoError(t, err)
	assert.Equal(t, "Save", got)
}

func TestIsVisibleMissingCSSReturnsFalse(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Runtime.evaluate", runtimeResult(false))

	got, err := b.IsVisible(context.Background(), "#missing")
	require.NoError(t, err)
	assert.False(t, got)
}

func TestUnknownRefReturnsActionableError(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)

	_, err := b.GetText(context.Background(), "@99")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown snapshot ref")
	assert.Contains(t, err.Error(), "run snapshot again")
}

func TestRoleLocatorResolvesFromSnapshotRefs(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Accessibility.getFullAXTree", `{"nodes":[
		{"nodeId":"1","role":{"value":"button"},"name":{"value":"Save"},"backendDOMNodeId":42}
	]}`)

	_, err := b.Snapshot(context.Background(), &protocol.SnapshotOptions{Interactive: true})
	require.NoError(t, err)

	f.queue("DOM.resolveNode", `{"object":{"objectId":"obj-42"}}`)
	f.queue("Runtime.callFunctionOn", runtimeResult(true))
	got, err := b.IsEnabled(context.Background(), `loc=role:button[name="Save"]`)
	require.NoError(t, err)
	assert.True(t, got)
}

func TestRoleLocatorAmbiguityFailsBeforeActing(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Accessibility.getFullAXTree", `{"nodes":[
		{"nodeId":"1","role":{"value":"button"},"name":{"value":"Save"},"backendDOMNodeId":41},
		{"nodeId":"2","role":{"value":"button"},"name":{"value":"Save"},"backendDOMNodeId":42}
	]}`)

	_, err := b.Snapshot(context.Background(), &protocol.SnapshotOptions{Interactive: true})
	require.NoError(t, err)

	_, err = b.GetText(context.Background(), `loc=role:button[name="Save"]`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ambiguous")
}

func TestSnapshotLocatorsOnlyWhenUnique(t *testing.T) {
	nodes := []AXNode{
		{NodeID: "1", Role: &AXValue{Value: "button"}, Name: &AXValue{Value: "Save"}, BackendDOMNodeID: 11},
		{NodeID: "2", Role: &AXValue{Value: "button"}, Name: &AXValue{Value: "Cancel"}, BackendDOMNodeID: 12},
	}
	text, refs := formatAXTreeWithRefs(nodes, &protocol.SnapshotOptions{Interactive: true, Locators: true})
	assert.Contains(t, text, `[1] button Save loc=role:button[name="Save"]`)
	assert.Contains(t, text, `[2] button Cancel loc=role:button[name="Cancel"]`)
	assert.Len(t, refs, 2)

	nodes = []AXNode{
		{NodeID: "1", Role: &AXValue{Value: "button"}, Name: &AXValue{Value: "Save"}, BackendDOMNodeID: 11},
		{NodeID: "2", Role: &AXValue{Value: "button"}, Name: &AXValue{Value: "Save"}, BackendDOMNodeID: 12},
	}
	text, _ = formatAXTreeWithRefs(nodes, &protocol.SnapshotOptions{Interactive: true, Locators: true})
	assert.NotContains(t, text, "loc=role:")
}

func TestNavigationClearsSnapshotRefs(t *testing.T) {
	f := newFakeCDP()
	b := New(f, nil)
	f.queue("Accessibility.getFullAXTree", `{"nodes":[
		{"nodeId":"1","role":{"value":"button"},"name":{"value":"Save"},"backendDOMNodeId":42}
	]}`)

	_, err := b.Snapshot(context.Background(), &protocol.SnapshotOptions{Interactive: true})
	require.NoError(t, err)

	f.queue("Page.enable", `{}`)
	f.queue("Page.navigate", `{}`)
	require.NoError(t, b.Navigate(context.Background(), "https://example.com", nil))

	b.refsMu.RLock()
	defer b.refsMu.RUnlock()
	assert.Empty(t, b.refs)
}

func TestStrictCSSExpressionEnforcesUniqueMatch(t *testing.T) {
	expr, err := elementTarget{kind: targetStrictCSS, value: "button"}.lookupExpression()
	require.NoError(t, err)
	assert.True(t, strings.Contains(expr, "throw new Error"))
}
