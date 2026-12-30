package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

// Every call and every answer of the server passes mcpGate. It gives errors
// the argument names of the tool (mcp_words.go) and, with mcp.hide_names, lets
// out only what mcp_hide_rules.go lists. A tool, field, argument or message
// that is not listed there stays inside.

type mcpGate struct {
	paths []string // configured, for mcpWords
	hide  map[string]*hideRules
	log   io.Writer

	mu   sync.Mutex
	last string // what log said last, as a job is asked about again and again
}

func newMCPGate(c *config.Config, sceneDB string) *mcpGate {
	g := &mcpGate{paths: configuredPaths(c, sceneDB), log: os.Stderr}
	if c.MCP.HideNames {
		g.hide = parsedHideRules()
	}
	return g
}

func (g *mcpGate) install(s *mcp.Server) {
	s.AddReceivingMiddleware(g.receive)
	if g.hide != nil {
		s.AddSendingMiddleware(g.send)
	}
}

func (g *mcpGate) receive(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, isCall := req.(*mcp.CallToolRequest)
		if !isCall {
			res, err := next(ctx, method, req)
			if list, ok := res.(*mcp.ListToolsResult); ok && g.hide != nil && err == nil {
				return g.listed(list)
			}
			return res, err
		}
		tool := call.Params.Name
		var args map[string]any
		_ = json.Unmarshal(call.Params.Arguments, &args) // the SDK reports what is no object
		if g.hide != nil {
			if err := g.checkCall(call, args); err != nil {
				return failedCall(err), nil
			}
		}
		res, err := next(ctx, method, req)
		out, ok := res.(*mcp.CallToolResult)
		if err != nil || !ok {
			if err != nil && g.hide != nil {
				g.logHidden(tool, err.Error())
				err = fmt.Errorf("the call of %s failed; the log of the server says why", tool)
			}
			return res, err
		}
		texts := textsIn(args)
		data := slices.Concat(texts, g.paths)
		if showsPreview(tool) {
			for _, c := range out.Content {
				if t, ok := c.(*mcp.TextContent); ok {
					t.Text = showHidden(t.Text)
				}
			}
			if raw, ok := out.StructuredContent.(json.RawMessage); ok {
				out.StructuredContent = json.RawMessage(showHidden(string(raw)))
			}
		}
		for _, c := range out.Content {
			t, ok := c.(*mcp.TextContent)
			switch {
			case !ok:
			case out.IsError:
				t.Text = wordsInError(t.Text, hideRulesOf(tool).argNames(), data)
			default:
				t.Text = wordsInJobs(t.Text, data)
			}
		}
		if raw, ok := out.StructuredContent.(json.RawMessage); ok {
			out.StructuredContent = json.RawMessage(wordsInJobs(string(raw), data))
		}
		if g.hide != nil {
			return g.answer(tool, texts, out), nil
		}
		return out, nil
	}
}

func failedCall(err error) *mcp.CallToolResult {
	var res mcp.CallToolResult
	res.SetError(mcpToolError(err))
	return &res
}

// checkCall refuses a tool that has no rules, and arguments that would answer
// questions about names. An empty one asks nothing and is dropped.
func (g *mcpGate) checkCall(call *mcp.CallToolRequest, args map[string]any) error {
	tool := call.Params.Name
	r := g.hide[tool]
	if r == nil || r.notOffered {
		return withCode(codeInvalidArgs, fmt.Errorf("%.64q is not offered while mcp.hide_names is on", tool))
	}
	dropped := false
	for _, name := range slices.Sorted(maps.Keys(args)) {
		if slices.Contains(r.args, name) {
			continue
		}
		if v := args[name]; v == nil || v == "" || fmt.Sprint(v) == "[]" {
			delete(args, name)
			dropped = true
			continue
		}
		return withCode(codeInvalidArgs, fmt.Errorf(
			"%s has no argument %.64q while mcp.hide_names is on: one that searches the names in the library is refused, because its answer would tell them", tool, name))
	}
	if dropped {
		b, err := json.Marshal(args)
		if err != nil {
			return err
		}
		call.Params.Arguments = b
	}
	return nil
}

// answer is what may leave of a result.
func (g *mcpGate) answer(tool string, texts []string, res *mcp.CallToolResult) *mcp.CallToolResult {
	f := hideFilter{texts: texts, log: func(s string) { g.logHidden(tool, s) }}
	r := g.hide[tool]
	if !res.IsError {
		raw, err := json.Marshal(res.StructuredContent)
		v, ok := f.decode(raw)
		if err != nil || !ok {
			return failedCall(errors.New(hiddenMessage(codeError, 0)))
		}
		v, _ = f.keep(r.result, v)
		b, err := json.Marshal(v)
		if err != nil {
			return failedCall(errors.New(hiddenMessage(codeError, 0)))
		}
		return &mcp.CallToolResult{StructuredContent: json.RawMessage(b), Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
	}

	var text strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			text.WriteString(t.Text)
		}
	}
	out := &mcp.CallToolResult{IsError: true}
	said := text.String()
	if v, ok := f.decode([]byte(said)); ok {
		if v, ok := v.(map[string]any); ok {
			kept, _ := f.keep(r.failure, v)
			if b, err := json.Marshal(kept); err == nil {
				out.Content = []mcp.Content{&mcp.TextContent{Text: string(b)}}
				return out
			}
		}
	}
	// The SDK's check of the arguments, made before the tool ran.
	if strings.HasPrefix(said, `validating "arguments"`) {
		out.Content = []mcp.Content{&mcp.TextContent{Text: said}}
		return out
	}
	g.logHidden(tool, said)
	return failedCall(errors.New(hiddenMessage(codeError, 0)))
}

// logHidden tells the person at the machine what the client is not told.
func (g *mcpGate) logHidden(tool, text string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	line := fmt.Sprintf("fss mcp: %s: %s\n", tool, text)
	if line != g.last {
		_, _ = io.WriteString(g.log, line)
	}
	g.last = line
}

// send clears the text of a progress notification unless it is a listed one.
func (g *mcpGate) send(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if req != nil && mcp.HasParams(req) {
			if p, ok := req.GetParams().(*mcp.ProgressNotificationParams); ok {
				p.Message, _ = hideFilter{}.text(p.Message)
			}
		}
		return next(ctx, method, req)
	}
}

const hiddenNamesNote = " In this setup the names in the user's library are left out (mcp.hide_names), whatever is said above: titles, file names, paths, people, studios and what an entry was matched to are absent from results and errors, and entries are known by their ids. That is no error."

// listed describes the tools as they are with hidden names.
func (g *mcpGate) listed(list *mcp.ListToolsResult) (*mcp.ListToolsResult, error) {
	out := *list
	out.Tools = []*mcp.Tool{}
	for _, t := range list.Tools {
		r := g.hide[t.Name]
		if r == nil || r.notOffered {
			continue
		}
		c := *t
		in, err := schemaMap(t.InputSchema)
		if err != nil {
			return nil, err
		}
		if props, ok := in["properties"].(map[string]any); ok {
			maps.DeleteFunc(props, func(name string, _ any) bool { return !slices.Contains(r.args, name) })
		}
		result, err := schemaMap(t.OutputSchema)
		if err != nil {
			return nil, err
		}
		r.result.prune(result)
		c.InputSchema, c.OutputSchema = in, result
		if r.library {
			c.Description += hiddenNamesNote
		}
		out.Tools = append(out.Tools, &c)
	}
	return &out, nil
}

func schemaMap(schema any) (map[string]any, error) {
	b, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

// hideNode is the decision about one place in an answer.
type hideNode struct {
	show bool // what is here may leave, but nothing below it without its own decision
	text bool // only a text that mcpTexts lists may leave
	site bool // only a text without a path may leave
	kids map[string]*hideNode
	when []hideWhen
}

// hideWhen adds decisions for objects whose field has one of the values.
type hideWhen struct {
	field  string
	values []string
	node   *hideNode
}

func (n *hideNode) kid(name string) *hideNode {
	if n.kids == nil {
		n.kids = map[string]*hideNode{}
	}
	if n.kids[name] == nil {
		n.kids[name] = &hideNode{}
	}
	return n.kids[name]
}

func (n *hideNode) visible() bool {
	return n != nil && (n.show || n.text || n.site ||
		slices.ContainsFunc(slices.Collect(maps.Values(n.kids)), (*hideNode).visible) ||
		slices.ContainsFunc(n.when, func(w hideWhen) bool { return w.node.visible() }))
}

type hideFilter struct {
	texts []string // the strings among the call's arguments
	log   func(string)
}

func (hideFilter) decode(raw []byte) (any, bool) {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	var v any
	return v, d.Decode(&v) == nil
}

var (
	hideURLRe = regexp.MustCompile(hideURL)
	// hidePathRe finds the start of a path of any system. An error of a disk
	// can have the code of one of a network.
	hidePathRe = regexp.MustCompile(`(?:^|[^\w<.])(?:[/~]|[A-Za-z]:[\\/]|\\\\)[^\s]`)
)

var hideKeyRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]{0,40}$`)

// keep returns what may leave of v. ok is false when nothing of it may.
func (f hideFilter) keep(n *hideNode, v any) (kept any, ok bool) {
	if !n.visible() {
		return nil, false
	}
	switch v := v.(type) {
	case nil:
		return nil, true
	case []any:
		items := n.kids["[]"]
		if !items.visible() {
			return nil, false
		}
		out := []any{}
		for _, e := range v {
			if e, ok := f.keep(items, e); ok {
				out = append(out, e)
			}
		}
		return out, true
	case map[string]any:
		if len(n.kids)+len(n.when) == 0 && len(v) > 0 && !n.show {
			return nil, false
		}
		out := map[string]any{}
		f.object(n, v, out)
		for _, w := range n.when {
			if is, _ := v[w.field].(string); slices.Contains(w.values, is) {
				f.object(w.node, v, out)
			}
		}
		f.message(n, v, out)
		return out, true
	case string:
		if n.text {
			out, ok := f.text(v)
			return out, ok
		}
		if n.site {
			return v, !hidePathRe.MatchString(hideURLRe.ReplaceAllString(v, ""))
		}
	}
	return v, n.show && len(n.kids)+len(n.when) == 0
}

func (f hideFilter) object(n *hideNode, v, out map[string]any) {
	for name, e := range v {
		at := n.kids[name]
		if at == nil && hideKeyRe.MatchString(name) {
			at = n.kids["*"]
		}
		if kept, ok := f.keep(at, e); ok {
			out[name] = joinKept(out[name], kept)
		}
	}
}

// joinKept is what two decisions about one place let out together.
func joinKept(had, more any) any {
	switch h := had.(type) {
	case map[string]any:
		if m, ok := more.(map[string]any); ok {
			for name, e := range m {
				h[name] = joinKept(h[name], e)
			}
			return h
		}
	case []any:
		if m, ok := more.([]any); ok && len(m) == len(h) {
			for i := range h {
				h[i] = joinKept(h[i], m[i])
			}
			return h
		}
	}
	return more
}

// message puts a general sentence where the message of an error stays inside,
// since an error without one is no error to a client.
func (f hideFilter) message(n *hideNode, v, out map[string]any) {
	said, isText := v["message"].(string)
	code, isError := v["code"].(string)
	if at := n.kids["message"]; at == nil || !at.text || !isText || !isError || out["message"] != nil {
		return
	}
	if f.log != nil {
		f.log(said)
	}
	status := 0
	if n, ok := v["httpStatus"].(json.Number); ok {
		s, _ := n.Int64()
		status = int(s)
	}
	out["message"] = hiddenMessage(code, status)
}

// text returns s as mcpTexts lets it out.
func (f hideFilter) text(s string) (string, bool) {
	for _, r := range parsedTexts() {
		m := r.re.FindStringSubmatchIndex(s)
		if m == nil || !f.known(r, s, m) {
			continue
		}
		if r.out == "" {
			return s, true
		}
		return string(r.re.ExpandString(nil, r.out, s, m)), true
	}
	return "", false
}

// known reports whether the parts of s that repeat an argument do.
func (f hideFilter) known(r textRule, s string, m []int) bool {
	for _, g := range r.args {
		if m[2*g] < 0 {
			continue
		}
		part := s[m[2*g]:m[2*g+1]]
		if u, ok := unquoted(part); ok {
			part = u
		}
		for _, p := range strings.Split(part, ", ") {
			if !slices.ContainsFunc(f.texts, func(t string) bool { return strings.Contains(t, p) }) {
				return false
			}
		}
	}
	return true
}

func unquoted(s string) (string, bool) {
	var out string
	err := json.Unmarshal([]byte(`"`+s+`"`), &out)
	return out, err == nil
}

// prune removes from a schema what never leaves.
func (n *hideNode) prune(schema map[string]any) {
	if items, ok := schema["items"].(map[string]any); ok && n.kids["[]"].visible() {
		n.kids["[]"].prune(items)
	}
	if of, ok := schema["additionalProperties"].(map[string]any); ok && n.kids["*"].visible() {
		n.kids["*"].prune(of)
	}
	props, _ := schema["properties"].(map[string]any)
	for name, p := range props {
		p, isMap := p.(map[string]any)
		seen := false
		for _, at := range append([]*hideNode{n.kids[name]}, n.under(name)...) {
			seen = seen || at.visible()
		}
		if !seen {
			delete(props, name)
			continue
		}
		if isMap {
			n.merged(name).prune(p)
		}
	}
	if required, ok := schema["required"].([]any); ok {
		schema["required"] = slices.DeleteFunc(required, func(e any) bool {
			name, _ := e.(string)
			at := n.kids[name]
			return !at.visible() || at.text && name != "message"
		})
	}
}

func (n *hideNode) under(name string) []*hideNode {
	var out []*hideNode
	for _, w := range n.when {
		if at := w.node.kids[name]; at != nil {
			out = append(out, at)
		}
	}
	return out
}

// merged is every decision about a field, whatever it depends on.
func (n *hideNode) merged(name string) *hideNode {
	out := &hideNode{}
	for _, at := range append([]*hideNode{n.kids[name]}, n.under(name)...) {
		out.add(at)
	}
	return out
}

func (n *hideNode) add(o *hideNode) {
	if o == nil {
		return
	}
	n.show, n.text, n.site = n.show || o.show, n.text || o.text, n.site || o.site
	n.when = append(n.when, o.when...)
	for name, k := range o.kids {
		n.kid(name).add(k)
	}
}

// hiddenMessage stands for the message of an error that may hold a name.
func hiddenMessage(code string, status int) string {
	said := map[string]string{
		codeInvalidArgs: "an argument does not fit, or something it needs is missing", codeConfig: "a setting of fss does not work",
		codeUnsupportedURL: "no scraper can be used for this", codeTransport: "a request failed", codeParse: "an answer could not be read",
		codeRefused: "fss refused to do this", codeInterrupted: "interrupted before the end",
		codeStashUnreachable: "Stash did not answer as it should", codeCoveUnreachable: "Cove did not answer as it should",
	}[code]
	said = cmp.Or(said, "it failed")
	if status != 0 {
		said += fmt.Sprintf(" (HTTP %d)", status)
	}
	return said + ". The details can name what is in the library, so they are only in the log of the server (mcp.hide_names)"
}
