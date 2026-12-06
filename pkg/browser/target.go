package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// elementTarget is a parsed element selector. Vibe-browser accepts plain CSS
// selectors for backward compatibility, plus the snapshot-ref / stable-locator
// forms that agent-facing tools advertise:
//
//	@12                          snapshot ref from the latest snapshot
//	[12]                         same, matching the printed [12] marker
//	ref=12                       same
//	css=...                      CSS selector
//	xpath=...                    XPath expression
//	href=...                     anchor href
//	role=button[name="Save"]     accessibility role + name
//	loc=css:...                  strict CSS (must match exactly one element)
//	loc=xpath:...                XPath
//	loc=href:...                 anchor href
//	loc=role:button[name="Save"] accessibility role + name
//
// loc=css: intentionally differs from a bare CSS selector: it requires a
// unique match, so an agent gets an honest error instead of silently acting on
// the first of several nodes.
type elementTarget struct {
	kind  targetKind
	raw   string
	value string
	role  string
	name  string
	ref   int
}

type targetKind int

const (
	targetCSS targetKind = iota
	targetStrictCSS
	targetXPath
	targetHref
	targetRef
	targetRole
)

func (t elementTarget) needsObject() bool {
	return t.kind == targetRef || t.kind == targetRole
}

var roleLocatorPattern = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_-]*)(?:\[name=(.+)\])?$`)

func parseElementTarget(input string) (elementTarget, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return elementTarget{}, fmt.Errorf("empty selector")
	}

	t := elementTarget{kind: targetCSS, raw: raw, value: raw}

	switch {
	case strings.HasPrefix(raw, "@"):
		n, err := parseRefID(strings.TrimPrefix(raw, "@"))
		if err != nil {
			return elementTarget{}, fmt.Errorf("invalid snapshot ref %q: %w", raw, err)
		}
		t.kind, t.value, t.ref = targetRef, "", n
		return t, nil
	case strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]"):
		n, err := parseRefID(strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]"))
		if err == nil {
			t.kind, t.value, t.ref = targetRef, "", n
			return t, nil
		}
	case strings.HasPrefix(raw, "ref="):
		n, err := parseRefID(strings.TrimPrefix(raw, "ref="))
		if err != nil {
			return elementTarget{}, fmt.Errorf("invalid snapshot ref %q: %w", raw, err)
		}
		t.kind, t.value, t.ref = targetRef, "", n
		return t, nil
	case strings.HasPrefix(raw, "loc="):
		return parseLocatorTarget(raw, strings.TrimPrefix(raw, "loc="))
	case strings.HasPrefix(raw, "css="):
		t.kind, t.value = targetCSS, strings.TrimPrefix(raw, "css=")
		return validateTargetValue(t)
	case strings.HasPrefix(raw, "xpath="):
		t.kind, t.value = targetXPath, strings.TrimPrefix(raw, "xpath=")
		return validateTargetValue(t)
	case strings.HasPrefix(raw, "href="):
		t.kind, t.value = targetHref, strings.TrimPrefix(raw, "href=")
		return validateTargetValue(t)
	case strings.HasPrefix(raw, "role="):
		return parseRoleTarget(raw, strings.TrimPrefix(raw, "role="))
	default:
		t.kind, t.value = targetCSS, raw
		return t, nil
	}

	return t, nil
}

func parseLocatorTarget(raw, body string) (elementTarget, error) {
	// A locator is always scheme-prefixed: loc=css:#id. Accept a bare
	// "loc=#id" as CSS for tolerance, but prefer the explicit form.
	idx := strings.IndexByte(body, ':')
	if idx < 0 {
		t := elementTarget{kind: targetStrictCSS, raw: raw, value: body}
		return validateTargetValue(t)
	}
	scheme, value := body[:idx], body[idx+1:]
	t := elementTarget{raw: raw, value: value}
	switch scheme {
	case "css":
		t.kind = targetStrictCSS
	case "xpath":
		t.kind = targetXPath
	case "href":
		t.kind = targetHref
	case "role":
		t.kind = targetRole
		return parseRoleTarget(raw, value)
	default:
		return elementTarget{}, fmt.Errorf("unsupported locator scheme %q; use loc=css:, loc=xpath:, loc=href:, or loc=role:", scheme)
	}
	return validateTargetValue(t)
}

func parseRoleTarget(raw, body string) (elementTarget, error) {
	m := roleLocatorPattern.FindStringSubmatch(strings.TrimSpace(body))
	if m == nil {
		return elementTarget{}, fmt.Errorf("invalid role locator %q; use role=button[name=\"Save\"]", raw)
	}
	t := elementTarget{
		kind: targetRole,
		raw:  raw,
		role: m[1],
	}
	if m[2] != "" {
		t.name = unquoteLocatorName(m[2])
	}
	return t, nil
}

func validateTargetValue(t elementTarget) (elementTarget, error) {
	if strings.TrimSpace(t.value) == "" {
		return elementTarget{}, fmt.Errorf("empty value in selector %q", t.raw)
	}
	return t, nil
}

func parseRefID(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("expected a positive integer")
	}
	if n <= 0 {
		return 0, fmt.Errorf("expected a positive integer")
	}
	return n, nil
}

func unquoteLocatorName(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if v, err := strconv.Unquote(s); err == nil {
			return v
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		inner := s[1 : len(s)-1]
		inner = strings.ReplaceAll(inner, `\'`, `'`)
		inner = strings.ReplaceAll(inner, `\\`, `\`)
		return inner
	}
	return s
}

// lookupExpression returns a JavaScript expression that evaluates to the
// matching element, or null when nothing matches. Strict locators throw on
// multiple matches instead of silently selecting the first.
func (t elementTarget) lookupExpression() (string, error) {
	q := jsString(t.value)
	switch t.kind {
	case targetCSS:
		return fmt.Sprintf("document.querySelector(%s)", q), nil
	case targetStrictCSS:
		return fmt.Sprintf(
			`(function(){var m=document.querySelectorAll(%s);`+
				`if(m.length===1)return m[0];`+
				`if(m.length===0)return null;`+
				`throw new Error('locator matched '+m.length+' elements: '+%s);})()`,
			q, q), nil
	case targetXPath:
		return fmt.Sprintf(
			`(function(){var r=document.evaluate(%s,document,null,XPathResult.FIRST_ORDERED_NODE_TYPE,null);return r.singleNodeValue;})()`,
			q), nil
	case targetHref:
		return fmt.Sprintf(
			`(function(){var t=%s;var all=document.querySelectorAll('a[href]');var m=[];`+
				`for(var i=0;i<all.length;i++){var raw=all[i].getAttribute('href');`+
				`if(raw===t||all[i].href===t)m.push(all[i]);}`+
				`if(m.length===1)return m[0];if(m.length===0)return null;`+
				`throw new Error('href locator matched '+m.length+' elements: '+t);})()`,
			q), nil
	default:
		return "", fmt.Errorf("selector %q is not a DOM-document selector", t.raw)
	}
}

func jsString(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

// executeOnTarget runs a JavaScript function body with the resolved target as
// `this`. CSS/XPath/href targets are evaluated in the page; ref and role
// targets are resolved to a CDP object first, which keeps @N usable even when
// the element has no unique CSS selector.
func (b *Browser) executeOnTarget(ctx context.Context, t elementTarget, fn string) (*runtimeEvalResult, error) {
	if t.needsObject() {
		return b.callOnTargetObject(ctx, t, fn)
	}

	lookup, err := t.lookupExpression()
	if err != nil {
		return nil, err
	}
	expr := fmt.Sprintf(
		`(function(){var el=%s;if(!el)throw new Error(%s);return (function(){%s}).call(el);})()`,
		lookup, jsString("Element not found: "+t.raw), fn,
	)
	return b.eval(ctx, expr)
}

func (b *Browser) callOnTargetObject(ctx context.Context, t elementTarget, fn string) (*runtimeEvalResult, error) {
	backendNodeID, err := b.backendNodeIDForTarget(ctx, t)
	if err != nil {
		return nil, err
	}
	objectID, err := b.resolveObjectID(ctx, backendNodeID)
	if err != nil {
		return nil, err
	}
	defer func() {
		_, _ = b.getClient().Send(ctx, "Runtime.releaseObject", map[string]any{"objectId": objectID})
	}()

	msg, err := b.getClient().Send(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId":            objectID,
		"functionDeclaration": "function(){" + fn + "}",
		"returnByValue":       true,
		"awaitPromise":        true,
	})
	if err != nil {
		return nil, err
	}

	var result runtimeEvalResult
	if err := json.Unmarshal(msg.Result, &result); err != nil {
		return nil, err
	}
	if result.ExceptionDetails != nil {
		text := result.ExceptionDetails.Text
		if result.ExceptionDetails.Exception != nil && result.ExceptionDetails.Exception.Description != "" {
			text = result.ExceptionDetails.Exception.Description
		}
		return nil, fmt.Errorf("runtime exception: %s", text)
	}
	return &result, nil
}

func (b *Browser) resolveObjectID(ctx context.Context, backendNodeID int) (string, error) {
	if backendNodeID <= 0 {
		return "", fmt.Errorf("snapshot ref has no backend node id; run snapshot again")
	}
	_, _ = b.getClient().Send(ctx, "DOM.enable", nil)
	msg, err := b.getClient().Send(ctx, "DOM.resolveNode", map[string]any{
		"backendNodeId": backendNodeID,
	})
	if err != nil {
		return "", fmt.Errorf("resolve node: %w", err)
	}
	var result struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := json.Unmarshal(msg.Result, &result); err != nil {
		return "", err
	}
	if result.Object.ObjectID == "" {
		return "", fmt.Errorf("node is no longer attached; run snapshot again")
	}
	return result.Object.ObjectID, nil
}

func (b *Browser) backendNodeIDForTarget(ctx context.Context, t elementTarget) (int, error) {
	switch t.kind {
	case targetRef:
		b.refsMu.RLock()
		ref, ok := b.refs[t.ref]
		b.refsMu.RUnlock()
		if !ok {
			return 0, fmt.Errorf("unknown snapshot ref %s; run snapshot again", t.raw)
		}
		return ref.BackendNodeID, nil
	case targetRole:
		if id, found, err := b.roleFromSnapshot(t.role, t.name); err != nil {
			return 0, err
		} else if found {
			return id, nil
		}
		return b.roleFromAXTree(ctx, t.role, t.name)
	default:
		return 0, fmt.Errorf("selector %q does not resolve to a snapshot node", t.raw)
	}
}

func (b *Browser) roleFromSnapshot(role, name string) (int, bool, error) {
	b.refsMu.RLock()
	defer b.refsMu.RUnlock()
	if len(b.refs) == 0 {
		return 0, false, nil
	}
	var matches []snapshotRef
	for _, ref := range b.refs {
		if ref.Role == role && ref.Name == name {
			matches = append(matches, ref)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0].BackendNodeID, true, nil
	case 0:
		return 0, false, nil
	default:
		return 0, false, fmt.Errorf("role locator %s is ambiguous (%d matches); use a CSS selector or re-snapshot", formatRoleLocator(role, name), len(matches))
	}
}

func (b *Browser) roleFromAXTree(ctx context.Context, role, name string) (int, error) {
	client := b.getClient()
	_, _ = client.Send(ctx, "Accessibility.enable", nil)
	msg, err := client.Send(ctx, "Accessibility.getFullAXTree", nil)
	if err != nil {
		return 0, fmt.Errorf("role locator: get accessibility tree: %w", err)
	}
	var result struct {
		Nodes []AXNode `json:"nodes"`
	}
	if err := json.Unmarshal(msg.Result, &result); err != nil {
		return 0, err
	}

	var matches []AXNode
	for i := range result.Nodes {
		node := &result.Nodes[i]
		if node.Ignored || node.BackendDOMNodeID <= 0 {
			continue
		}
		axRole := axRoleValue(node)
		displayRole := axDisplayRole(node, axRole)
		if displayRole == role && axNameValue(node) == name {
			matches = append(matches, *node)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0].BackendDOMNodeID, nil
	case 0:
		return 0, fmt.Errorf("role locator %s not found; run snapshot again or use a CSS selector", formatRoleLocator(role, name))
	default:
		return 0, fmt.Errorf("role locator %s is ambiguous (%d matches); use a CSS selector", formatRoleLocator(role, name), len(matches))
	}
}

func formatRoleLocator(role, name string) string {
	if name == "" {
		return "loc=role:" + role
	}
	return "loc=role:" + role + "[name=" + strconv.Quote(name) + "]"
}

func (b *Browser) setSnapshotRefs(refs map[int]snapshotRef) {
	b.refsMu.Lock()
	b.refs = refs
	b.refsMu.Unlock()
}

func (b *Browser) clearSnapshotRefs() {
	b.refsMu.Lock()
	b.refs = make(map[int]snapshotRef)
	b.refsMu.Unlock()
}

// executeOnTargetIfFound is the is-* variant: a plain CSS/XPath/href target
// that matches nothing returns false (historical behavior), while an unknown
// snapshot ref still fails loudly so stale refs never look "absent".
func (b *Browser) executeOnTargetIfFound(ctx context.Context, t elementTarget, fn string) (*runtimeEvalResult, error) {
	if t.needsObject() {
		return b.executeOnTarget(ctx, t, fn)
	}
	lookup, err := t.lookupExpression()
	if err != nil {
		return nil, err
	}
	expr := fmt.Sprintf(
		`(function(){var el=%s;if(!el)return false;return (function(){%s}).call(el);})()`,
		lookup, fn,
	)
	return b.eval(ctx, expr)
}

func (b *Browser) targetExists(ctx context.Context, t elementTarget) bool {
	if t.needsObject() {
		_, err := b.executeOnTarget(ctx, t, "return true;")
		return err == nil
	}
	lookup, err := t.lookupExpression()
	if err != nil {
		return false
	}
	result, err := b.eval(ctx, "!!("+lookup+")")
	return err == nil && resultBool(result)
}
