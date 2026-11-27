// Command genproto generates the gRPC contract from the OpenAPI document, so
// the gRPC API covers exactly the REST API and cannot drift from it.
//
// Inputs:  spec/openapi/openapi.json
// Outputs: spec/proto/arne/v1/node.proto           the service and messages
//
//	spec/proto/arne/v1/field_numbers.json  every field number ever assigned
//	internal/grpcapi/routes_gen.go         gRPC method -> REST route (Go)
//	python/arne/grpcapi/routes.py          the same table (Python)
//
// Every OpenAPI operation becomes one RPC named after its operationId, except
// the JSON-RPC endpoint and the OpenAPI document itself (gRPC reflection
// serves the schema). Path and query parameters become request fields, a JSON
// body becomes a `body` field, and a CBOR body becomes `bytes tx`. Header
// parameters travel as gRPC metadata. Responses reuse the component schemas.
//
// Field numbers never change once assigned: field_numbers.json records them,
// new fields take the next free number in name order, and a field that
// disappears is reserved. `-check` fails if any output is stale.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	specPath    = "spec/openapi/openapi.json"
	protoPath   = "spec/proto/arne/v1/node.proto"
	numbersPath = "spec/proto/arne/v1/field_numbers.json"
	goRoutes    = "internal/grpcapi/routes_gen.go"
	pyRoutes    = "python/arne/grpcapi/routes.py"
)

// Operations with no gRPC counterpart.
var skipped = map[string]string{
	"jsonRPC":    "JSON-RPC is its own protocol",
	"getOpenAPI": "gRPC server reflection describes the service",
}

type schema = map[string]any

type field struct {
	name     string
	typ      string // proto type, e.g. "string", "Receipt", "map<string, string>"
	repeated bool
	optional bool
	comment  string
}

type message struct {
	name    string // fully qualified within the file, e.g. "Block" or "Foo.Bar"
	comment string
	fields  []field
	nested  []*message
}

type route struct {
	Method      string   `json:"method"`
	RPC         string   `json:"rpc"`
	HTTP        string   `json:"http"`
	Path        string   `json:"path"`
	PathParams  []string `json:"path_params"`
	Query       []string `json:"query"`
	QueryRepeat []string `json:"query_repeated"`
	Headers     []string `json:"headers"`
	Body        string   `json:"body"` // "", "json", or "cbor"
	Stream      bool     `json:"stream"`
	Empty       bool     `json:"empty"`
}

type gen struct {
	doc        schema
	schemas    map[string]schema
	messages   map[string]*message // top-level by name
	order      []string
	numbers    map[string]map[string]int
	reserved   map[string][]int
	usesStruct bool
	usesEmpty  bool
}

func main() {
	check := flag.Bool("check", false, "fail if generated files are stale")
	flag.Parse()
	if err := run(*check); err != nil {
		fmt.Fprintln(os.Stderr, "genproto:", err)
		os.Exit(1)
	}
}

func run(check bool) error {
	raw, err := os.ReadFile(specPath)
	if err != nil {
		return err
	}
	var doc schema
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	g := &gen{
		doc: doc, messages: map[string]*message{},
		numbers: map[string]map[string]int{}, reserved: map[string][]int{},
	}
	g.schemas = map[string]schema{}
	for name, s := range doc["components"].(schema)["schemas"].(schema) {
		g.schemas[name] = s.(schema)
	}
	if lock, err := os.ReadFile(numbersPath); err == nil {
		var saved struct {
			Fields   map[string]map[string]int `json:"fields"`
			Reserved map[string][]int          `json:"reserved"`
		}
		if err := json.Unmarshal(lock, &saved); err != nil {
			return fmt.Errorf("%s: %w", numbersPath, err)
		}
		if saved.Fields != nil {
			g.numbers = saved.Fields
		}
		if saved.Reserved != nil {
			g.reserved = saved.Reserved
		}
	}

	routes, rpcs, err := g.operations()
	if err != nil {
		return err
	}
	proto := g.render(rpcs)
	lock, err := g.lockFile()
	if err != nil {
		return err
	}
	outputs := map[string][]byte{
		protoPath:   proto,
		numbersPath: lock,
		goRoutes:    renderGoRoutes(routes),
		pyRoutes:    renderPyRoutes(routes),
	}
	paths := make([]string, 0, len(outputs))
	for p := range outputs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var stale []string
	for _, p := range paths {
		old, _ := os.ReadFile(p)
		if bytes.Equal(old, outputs[p]) {
			continue
		}
		if check {
			stale = append(stale, p)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, outputs[p], 0o644); err != nil {
			return err
		}
		fmt.Println("wrote", p)
	}
	if len(stale) > 0 {
		return fmt.Errorf("stale: %s; run `go run ./cmd/genproto` (then `make proto`)", strings.Join(stale, ", "))
	}
	return nil
}

type rpc struct {
	name, request, response, comment string
	stream                           bool
}

var pathParam = regexp.MustCompile(`\{([a-z_]+)\}`)

func (g *gen) operations() ([]route, []rpc, error) {
	type op struct {
		path, method string
		o            schema
	}
	var ops []op
	for path, item := range g.doc["paths"].(schema) {
		for method, o := range item.(schema) {
			if m, ok := o.(schema); ok {
				ops = append(ops, op{path, method, m})
			}
		}
	}
	sort.Slice(ops, func(i, j int) bool {
		return str(ops[i].o["operationId"]) < str(ops[j].o["operationId"])
	})
	var routes []route
	var rpcs []rpc
	for _, o := range ops {
		id := str(o.o["operationId"])
		if id == "" {
			return nil, nil, fmt.Errorf("%s %s has no operationId", o.method, o.path)
		}
		if _, skip := skipped[id]; skip {
			continue
		}
		name := pascal(id)
		r := route{Method: "/arne.v1.NodeService/" + name, RPC: name, HTTP: strings.ToUpper(o.method), Path: o.path}
		req := &message{name: name + "Request", comment: fmt.Sprintf("Request for %s.", name)}
		for _, m := range pathParam.FindAllStringSubmatch(o.path, -1) {
			r.PathParams = append(r.PathParams, m[1])
		}
		params, _ := o.o["parameters"].([]any)
		byName := map[string]schema{}
		for _, p := range params {
			ps := p.(schema)
			byName[str(ps["name"])] = ps
		}
		for _, pname := range r.PathParams {
			ps := byName[pname]
			if ps == nil {
				return nil, nil, fmt.Errorf("%s: path parameter %s is not declared", id, pname)
			}
			typ, _, _, err := g.typeOf(req, pname, schemaOf(ps))
			if err != nil {
				return nil, nil, err
			}
			req.fields = append(req.fields, field{name: pname, typ: typ, comment: str(ps["description"])})
		}
		var query []string
		for _, p := range params {
			ps := p.(schema)
			switch str(ps["in"]) {
			case "query":
				query = append(query, str(ps["name"]))
			case "header":
				r.Headers = append(r.Headers, strings.ToLower(str(ps["name"])))
			}
		}
		sort.Strings(query)
		for _, qname := range query {
			ps := byName[qname]
			typ, repeated, scalar, err := g.typeOf(req, qname, schemaOf(ps))
			if err != nil {
				return nil, nil, err
			}
			if repeated {
				r.QueryRepeat = append(r.QueryRepeat, qname)
			}
			r.Query = append(r.Query, qname)
			req.fields = append(req.fields, field{name: qname, typ: typ, repeated: repeated,
				optional: scalar && !repeated, comment: str(ps["description"])})
		}
		if body, ok := o.o["requestBody"].(schema); ok {
			content := body["content"].(schema)
			switch {
			case content["application/cbor"] != nil:
				// Over gRPC the envelope travels as raw bytes; the JSON
				// wrapper REST also accepts exists for HTTP clients.
				r.Body = "cbor"
				req.fields = append(req.fields, field{name: "tx", typ: "bytes", comment: "The canonical-CBOR signed transaction envelope."})
			case content["application/json"] != nil:
				r.Body = "json"
				s := content["application/json"].(schema)["schema"].(schema)
				typ, repeated, _, err := g.typeOf(req, "body", s)
				if err != nil {
					return nil, nil, err
				}
				req.fields = append(req.fields, field{name: "body", typ: typ, repeated: repeated, comment: "The JSON request body."})
			default:
				return nil, nil, fmt.Errorf("%s: unsupported request body", id)
			}
		}
		// The first 2xx response decides the result type.
		responses := o.o["responses"].(schema)
		codes := make([]string, 0, len(responses))
		for code := range responses {
			if strings.HasPrefix(code, "2") {
				codes = append(codes, code)
			}
		}
		sort.Strings(codes)
		if len(codes) == 0 {
			return nil, nil, fmt.Errorf("%s: no success response", id)
		}
		resp := responses[codes[0]].(schema)
		content, _ := resp["content"].(schema)
		var respType string
		switch {
		case content["text/event-stream"] != nil:
			r.Stream = true
			ref := content["text/event-stream"].(schema)["x-arne-event-data"].(schema)
			data, _, _, err := g.typeOf(nil, "data", ref)
			if err != nil {
				return nil, nil, err
			}
			frame := &message{name: name + "Response", comment: "One event-stream frame.", fields: []field{
				{name: "id", typ: "string", optional: true, comment: "The frame id: a resume cursor. Absent on heartbeats."},
				{name: "event", typ: "string", comment: "block, transaction, message, cursor_expired, or heartbeat."},
				{name: "data", typ: data, comment: "The frame payload."},
			}}
			g.add(frame)
			respType = frame.name
		case content["application/json"] != nil:
			s := content["application/json"].(schema)["schema"].(schema)
			if ref := str(s["$ref"]); ref != "" {
				var err error
				respType, _, _, err = g.typeOf(nil, "", s)
				if err != nil {
					return nil, nil, err
				}
			} else {
				m := &message{name: name + "Response", comment: str(resp["description"])}
				if err := g.fill(m, s); err != nil {
					return nil, nil, fmt.Errorf("%s: %w", id, err)
				}
				g.add(m)
				respType = m.name
			}
		default:
			r.Empty = true
			g.usesEmpty = true
			respType = "google.protobuf.Empty"
		}
		g.add(req)
		comment := strings.TrimSpace(str(o.o["summary"]))
		if d := strings.TrimSpace(str(o.o["description"])); d != "" {
			comment += "\n\n" + d
		}
		comment += fmt.Sprintf("\n\nREST: %s %s", r.HTTP, r.Path)
		if len(r.Headers) > 0 {
			comment += "\nMetadata: " + strings.Join(r.Headers, ", ")
		}
		rpcs = append(rpcs, rpc{name: name, request: req.name, response: respType, comment: comment, stream: r.Stream})
		routes = append(routes, r)
	}
	for _, name := range sortedKeys(g.schemas) {
		if _, done := g.messages[name]; !done {
			if _, _, _, err := g.typeOf(nil, "", schema{"$ref": "#/components/schemas/" + name}); err != nil {
				return nil, nil, err
			}
		}
	}
	return routes, rpcs, nil
}

// hasShape reports whether an object schema names any fields.
func hasShape(s schema) bool {
	if len(s) == 0 {
		return false
	}
	if _, ok := s["properties"]; ok {
		return true
	}
	for _, key := range []string{"allOf", "oneOf"} {
		if _, ok := s[key]; ok {
			return true
		}
	}
	return str(s["type"]) != "object" && s["type"] != nil
}

func schemaOf(p schema) schema {
	if s, ok := p["schema"].(schema); ok {
		return s
	}
	return schema{"type": "string"}
}

func (g *gen) add(m *message) {
	if _, ok := g.messages[m.name]; !ok {
		g.order = append(g.order, m.name)
	}
	g.messages[m.name] = m
}

// typeOf maps a schema to a proto type. owner receives nested messages for
// inline objects; nil means the schema must be a reference or a scalar.
// It returns the type, whether the field is repeated, and whether it is a
// scalar (so it can carry explicit presence).
func (g *gen) typeOf(owner *message, fieldName string, s schema) (string, bool, bool, error) {
	if ref := str(s["$ref"]); ref != "" {
		name := ref[strings.LastIndex(ref, "/")+1:]
		if _, done := g.messages[name]; !done {
			target, ok := g.schemas[name]
			if !ok {
				return "", false, false, fmt.Errorf("unknown schema %s", ref)
			}
			if !hasShape(target) {
				// A component the REST API documents as free-form would
				// otherwise become an empty message that rejects every field.
				return "", false, false, fmt.Errorf("schema %s has no properties; describe its fields in the OpenAPI document", name)
			}
			m := &message{name: name, comment: str(target["description"])}
			g.add(m) // before filling: schemas may refer to themselves
			if err := g.fill(m, target); err != nil {
				return "", false, false, fmt.Errorf("%s: %w", name, err)
			}
		}
		return name, false, false, nil
	}
	if variants, ok := s["oneOf"].([]any); ok {
		var objects []schema
		for _, v := range variants {
			vs := v.(schema)
			if str(vs["type"]) == "null" {
				continue
			}
			objects = append(objects, vs)
		}
		if len(objects) == 1 {
			return g.typeOf(owner, fieldName, objects[0])
		}
		return g.typeOf(owner, fieldName, schema{"type": "object", "allOf": toAny(objects)})
	}
	if _, ok := s["allOf"]; ok {
		return g.inline(owner, fieldName, s)
	}
	typ := s["type"]
	if list, ok := typ.([]any); ok {
		for _, t := range list {
			if t != "null" {
				typ = t
			}
		}
	}
	switch typ {
	case "string":
		if str(s["format"]) == "binary" {
			return "bytes", false, true, nil
		}
		return "string", false, true, nil
	case "boolean":
		return "bool", false, true, nil
	case "number":
		return "double", false, true, nil
	case "integer":
		switch str(s["format"]) {
		case "uint64":
			return "uint64", false, true, nil
		case "uint32":
			return "uint32", false, true, nil
		case "int32":
			return "int32", false, true, nil
		default:
			return "int64", false, true, nil
		}
	case "array":
		items, _ := s["items"].(schema)
		if items == nil {
			g.usesStruct = true
			return "google.protobuf.Value", true, false, nil
		}
		t, rep, _, err := g.typeOf(owner, singular(fieldName), items)
		if err != nil {
			return "", false, false, err
		}
		if rep {
			g.usesStruct = true
			return "google.protobuf.ListValue", true, false, nil
		}
		return t, true, false, nil
	case "object", nil:
		props, _ := s["properties"].(schema)
		switch extra := s["additionalProperties"].(type) {
		case schema:
			if len(props) == 0 {
				t, rep, _, err := g.typeOf(owner, fieldName+"_value", extra)
				if err != nil {
					return "", false, false, err
				}
				if rep || strings.HasPrefix(t, "map<") {
					g.usesStruct = true
					return "google.protobuf.Struct", false, false, nil
				}
				return "map<string, " + t + ">", false, false, nil
			}
		}
		if len(props) == 0 {
			g.usesStruct = true
			return "google.protobuf.Struct", false, false, nil
		}
		return g.inline(owner, fieldName, s)
	}
	return "", false, false, fmt.Errorf("unsupported schema type %v", typ)
}

// inline defines a nested message for an object schema inside owner.
func (g *gen) inline(owner *message, fieldName string, s schema) (string, bool, bool, error) {
	if owner == nil {
		return "", false, false, errors.New("inline object needs a named owner")
	}
	m := &message{name: owner.name + "." + pascal(fieldName), comment: str(s["description"])}
	if err := g.fill(m, s); err != nil {
		return "", false, false, err
	}
	owner.nested = append(owner.nested, m)
	return pascal(fieldName), false, false, nil
}

// fill turns an object schema (with allOf and oneOf merged) into fields.
func (g *gen) fill(m *message, s schema) error {
	props := map[string]schema{}
	var merge func(s schema) error
	merge = func(s schema) error {
		if ref := str(s["$ref"]); ref != "" {
			target, ok := g.schemas[ref[strings.LastIndex(ref, "/")+1:]]
			if !ok {
				return fmt.Errorf("unknown schema %s", ref)
			}
			return merge(target)
		}
		for _, key := range []string{"allOf", "oneOf"} {
			if parts, ok := s[key].([]any); ok {
				for _, p := range parts {
					if err := merge(p.(schema)); err != nil {
						return err
					}
				}
			}
		}
		if p, ok := s["properties"].(schema); ok {
			for k, v := range p {
				props[k] = v.(schema)
			}
		}
		return nil
	}
	if err := merge(s); err != nil {
		return err
	}
	for _, name := range sortedKeys(props) {
		if !regexp.MustCompile(`^[a-z][a-z0-9_]*$`).MatchString(name) {
			return fmt.Errorf("property %q is not lower_snake_case", name)
		}
		typ, repeated, scalar, err := g.typeOf(m, name, props[name])
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		m.fields = append(m.fields, field{
			name: name, typ: typ, repeated: repeated, optional: scalar && !repeated,
			comment: str(props[name]["description"]),
		})
	}
	return nil
}

// number returns the stable field number for message.field.
func (g *gen) number(msg, name string) int {
	fields := g.numbers[msg]
	if fields == nil {
		fields = map[string]int{}
		g.numbers[msg] = fields
	}
	if n, ok := fields[name]; ok {
		return n
	}
	next := 1
	for _, n := range fields {
		if n >= next {
			next = n + 1
		}
	}
	for _, n := range g.reserved[msg] {
		if n >= next {
			next = n + 1
		}
	}
	fields[name] = next
	return next
}

func (g *gen) renderMessage(b *strings.Builder, m *message, indent string) {
	short := m.name[strings.LastIndex(m.name, ".")+1:]
	comment(b, indent, m.comment)
	fmt.Fprintf(b, "%smessage %s {\n", indent, short)
	for _, n := range m.nested {
		g.renderMessage(b, n, indent+"  ")
	}
	// Number new fields in name order so a run is deterministic.
	names := make([]string, len(m.fields))
	for i, f := range m.fields {
		names[i] = f.name
	}
	sort.Strings(names)
	for _, n := range names {
		g.number(m.name, n)
	}
	fields := append([]field(nil), m.fields...)
	sort.Slice(fields, func(i, j int) bool {
		return g.numbers[m.name][fields[i].name] < g.numbers[m.name][fields[j].name]
	})
	live := map[string]bool{}
	for _, f := range fields {
		live[f.name] = true
		comment(b, indent+"  ", f.comment)
		label := ""
		switch {
		case f.repeated:
			label = "repeated "
		case f.optional:
			label = "optional "
		}
		fmt.Fprintf(b, "%s  %s%s %s = %d;\n", indent, label, f.typ, f.name, g.numbers[m.name][f.name])
	}
	// A field that left the schema keeps its number reserved forever.
	for _, old := range sortedKeys(g.numbers[m.name]) {
		if !live[old] {
			g.reserved[m.name] = append(g.reserved[m.name], g.numbers[m.name][old])
			delete(g.numbers[m.name], old)
		}
	}
	if res := g.reserved[m.name]; len(res) > 0 {
		sort.Ints(res)
		parts := make([]string, len(res))
		for i, n := range res {
			parts[i] = fmt.Sprint(n)
		}
		fmt.Fprintf(b, "%s  reserved %s;\n", indent, strings.Join(parts, ", "))
	}
	fmt.Fprintf(b, "%s}\n", indent)
}

func (g *gen) render(rpcs []rpc) []byte {
	var b strings.Builder
	b.WriteString("// Code generated by cmd/genproto from spec/openapi/openapi.json. DO NOT EDIT.\n\n")
	b.WriteString("syntax = \"proto3\";\n\npackage arne.v1;\n\n")
	if g.usesEmpty {
		b.WriteString("import \"google/protobuf/empty.proto\";\n")
	}
	if g.usesStruct {
		b.WriteString("import \"google/protobuf/struct.proto\";\n")
	}
	b.WriteString("\noption go_package = \"github.com/anorebel/coin/internal/grpcapi/arnev1;arnev1\";\n\n")
	b.WriteString("// NodeService is the gRPC form of the REST API under /v1. Each method runs\n")
	b.WriteString("// the same handler as its REST route, so authentication, validation,\n")
	b.WriteString("// idempotency, and errors are identical. Send the REST Authorization header\n")
	b.WriteString("// as `authorization` metadata. Errors carry the REST error code as the\n")
	b.WriteString("// google.rpc.ErrorInfo reason.\n")
	b.WriteString("service NodeService {\n")
	for i, r := range rpcs {
		if i > 0 {
			b.WriteString("\n")
		}
		comment(&b, "  ", r.comment)
		stream := ""
		if r.stream {
			stream = "stream "
		}
		fmt.Fprintf(&b, "  rpc %s(%s) returns (%s%s);\n", r.name, r.request, stream, r.response)
	}
	b.WriteString("}\n")
	names := append([]string(nil), g.order...)
	sort.Strings(names)
	for _, name := range names {
		b.WriteString("\n")
		g.renderMessage(&b, g.messages[name], "")
	}
	return []byte(b.String())
}

func (g *gen) lockFile() ([]byte, error) {
	out, err := json.MarshalIndent(map[string]any{
		"_comment": "Field numbers assigned by cmd/genproto. Never edit or reuse a number.",
		"fields":   g.numbers,
		"reserved": g.reserved,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func renderGoRoutes(routes []route) []byte {
	var b strings.Builder
	b.WriteString("// Code generated by cmd/genproto from spec/openapi/openapi.json. DO NOT EDIT.\n\n")
	b.WriteString("package grpcapi\n\n")
	b.WriteString("// routes maps every NodeService method to the REST route it runs.\n")
	b.WriteString("var routes = []Route{\n")
	for _, r := range routes {
		fmt.Fprintf(&b, "\t{Method: %q, RPC: %q, HTTP: %q, Path: %q,\n", r.Method, r.RPC, r.HTTP, r.Path)
		fmt.Fprintf(&b, "\t\tPathParams: %s, Query: %s, QueryRepeated: %s, Headers: %s,\n",
			goStrings(r.PathParams), goStrings(r.Query), goStrings(r.QueryRepeat), goStrings(r.Headers))
		fmt.Fprintf(&b, "\t\tBody: %q, Stream: %t, Empty: %t},\n", r.Body, r.Stream, r.Empty)
	}
	b.WriteString("}\n")
	return []byte(b.String())
}

func renderPyRoutes(routes []route) []byte {
	var b strings.Builder
	b.WriteString("# Code generated by cmd/genproto from spec/openapi/openapi.json. DO NOT EDIT.\n")
	b.WriteString("\"\"\"Every NodeService method and the REST route it runs.\"\"\"\n\n")
	b.WriteString("from __future__ import annotations\n\n")
	b.WriteString("ROUTES: list[dict] = [\n")
	for _, r := range routes {
		raw, _ := json.Marshal(r)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		b.WriteString("    {\n")
		for _, k := range sortedKeys(m) {
			fmt.Fprintf(&b, "        %q: %s,\n", k, pyValue(m[k]))
		}
		b.WriteString("    },\n")
	}
	b.WriteString("]\n")
	return []byte(b.String())
}

func pyValue(v any) string {
	switch x := v.(type) {
	case bool:
		if x {
			return "True"
		}
		return "False"
	case nil:
		return "[]"
	case string:
		return fmt.Sprintf("%q", x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = pyValue(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return fmt.Sprint(v)
}

func goStrings(list []string) string {
	if len(list) == 0 {
		return "nil"
	}
	parts := make([]string, len(list))
	for i, s := range list {
		parts[i] = fmt.Sprintf("%q", s)
	}
	return "[]string{" + strings.Join(parts, ", ") + "}"
}

func comment(b *strings.Builder, indent, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, " ")
		if line == "" {
			fmt.Fprintf(b, "%s//\n", indent)
			continue
		}
		fmt.Fprintf(b, "%s// %s\n", indent, line)
	}
}

func pascal(s string) string {
	var b strings.Builder
	up := true
	for _, r := range s {
		if r == '_' || r == '-' || r == '.' {
			up = true
			continue
		}
		if up {
			b.WriteString(strings.ToUpper(string(r)))
			up = false
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func singular(s string) string {
	switch {
	case strings.HasSuffix(s, "ies"):
		return s[:len(s)-3] + "y"
	case strings.HasSuffix(s, "ses"):
		return s[:len(s)-2]
	case strings.HasSuffix(s, "s"):
		return s[:len(s)-1]
	}
	return s + "_item"
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func toAny(list []schema) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
