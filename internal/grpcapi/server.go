// Package grpcapi serves the REST API over gRPC.
//
// Every NodeService method runs the REST handler for its route in-process:
// the request message becomes an HTTP request (path and query parameters, a
// JSON or CBOR body, and metadata as headers), and the handler's JSON reply is
// decoded into the response message. Authentication, workspace roles, rate
// limits, idempotency, and error codes are therefore the REST ones, not a
// second implementation. The method-to-route table is generated with the
// proto from the OpenAPI document (cmd/genproto).
//
// Responses are decoded strictly: a field the handler returns that the
// schema lacks is an Internal error rather than silently dropped, and the
// parity test calls every method both ways.
package grpcapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/anorebel/coin/internal/grpcapi/arnev1"
)

// Route is one NodeService method and the REST route it runs.
type Route struct {
	Method, RPC, HTTP, Path string
	PathParams, Query       []string
	QueryRepeated, Headers  []string
	Body                    string // "", "json", or "cbor"
	Stream, Empty           bool
}

// Routes returns the method-to-route table.
func Routes() []Route { return append([]Route(nil), routes...) }

// ErrorDomain is the google.rpc.ErrorInfo domain of every error.
const ErrorDomain = "arne.network"

// Always forwarded from metadata, beside each route's own header parameters.
var forwardedHeaders = []string{"authorization", "traceparent", "x-request-id"}

// Reply headers passed back as gRPC header metadata.
var replyHeaders = []string{"Idempotent-Replay", "Retry-After", "Deprecation", "Sunset", "Link", "Traceparent", "X-Request-Id"}

// Register adds NodeService, the health service, and server reflection to s.
// handler is the REST API (api.New).
func Register(s *grpc.Server, handler http.Handler) error {
	file, err := protoregistry.GlobalFiles.FindFileByPath("arne/v1/node.proto")
	if err != nil {
		return err
	}
	service := file.Services().ByName("NodeService")
	desc := grpc.ServiceDesc{
		ServiceName: string(service.FullName()),
		HandlerType: (*arnev1.NodeServiceServer)(nil),
		Metadata:    file.Path(),
	}
	for _, r := range routes {
		method := service.Methods().ByName(protoreflect.Name(r.RPC))
		if method == nil {
			return fmt.Errorf("grpcapi: %s is not in the proto", r.RPC)
		}
		in, err := protoregistry.GlobalTypes.FindMessageByName(method.Input().FullName())
		if err != nil {
			return err
		}
		out, err := protoregistry.GlobalTypes.FindMessageByName(method.Output().FullName())
		if err != nil {
			return err
		}
		c := &call{route: r, handler: handler, in: in, out: out}
		if r.Stream {
			desc.Streams = append(desc.Streams, grpc.StreamDesc{
				StreamName: r.RPC, ServerStreams: true, Handler: c.stream,
			})
		} else {
			desc.Methods = append(desc.Methods, grpc.MethodDesc{MethodName: r.RPC, Handler: c.unary})
		}
	}
	s.RegisterService(&desc, struct {
		arnev1.UnimplementedNodeServiceServer
	}{})
	healthpb.RegisterHealthServer(s, health.NewServer())
	reflection.Register(s)
	return nil
}

type call struct {
	route   Route
	handler http.Handler
	in, out protoreflect.MessageType
}

func (c *call) unary(_ any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	req := c.in.New().Interface()
	if err := dec(req); err != nil {
		return nil, err
	}
	run := func(ctx context.Context, req any) (any, error) {
		httpReq, err := c.request(ctx, req.(proto.Message))
		if err != nil {
			return nil, err
		}
		rec := &recorder{header: http.Header{}, status: http.StatusOK}
		c.handler.ServeHTTP(rec, httpReq)
		if err := sendHeaders(ctx, rec.header); err != nil {
			return nil, err
		}
		if rec.status >= 400 {
			return nil, restError(rec.status, rec.body.Bytes())
		}
		if c.route.Empty {
			return &emptypb.Empty{}, nil
		}
		out := c.out.New().Interface()
		if err := protojson.Unmarshal(rec.body.Bytes(), out); err != nil {
			return nil, status.Errorf(codes.Internal, "%s: the REST reply does not match the proto schema: %v", c.route.RPC, err)
		}
		return out, nil
	}
	if interceptor == nil {
		return run(ctx, req)
	}
	return interceptor(ctx, req, &grpc.UnaryServerInfo{FullMethod: c.route.Method}, run)
}

func (c *call) stream(_ any, stream grpc.ServerStream) error {
	req := c.in.New().Interface()
	if err := stream.RecvMsg(req); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	httpReq, err := c.request(ctx, req)
	if err != nil {
		return err
	}
	w := &sseWriter{header: http.Header{}, call: c, stream: stream, cancel: cancel}
	c.handler.ServeHTTP(w, httpReq)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return w.err
	}
	if w.status >= 400 {
		return restError(w.status, w.pending.Bytes())
	}
	return nil
}

// request builds the REST request for one RPC.
func (c *call) request(ctx context.Context, msg proto.Message) (*http.Request, error) {
	m := msg.ProtoReflect()
	fields := m.Descriptor().Fields()
	path := c.route.Path
	for _, name := range c.route.PathParams {
		f := fields.ByName(protoreflect.Name(name))
		value := scalarString(m.Get(f), f)
		if value == "" {
			return nil, status.Errorf(codes.InvalidArgument, "%s is required", name)
		}
		// Escape each segment; a slash only separates segments where the
		// route allows it (the proof key path).
		segments := strings.Split(value, "/")
		for i, s := range segments {
			segments[i] = url.PathEscape(s)
		}
		path = strings.Replace(path, "{"+name+"}", strings.Join(segments, "/"), 1)
	}
	query := url.Values{}
	for _, name := range c.route.Query {
		f := fields.ByName(protoreflect.Name(name))
		if f.IsList() {
			list := m.Get(f).List()
			for i := 0; i < list.Len(); i++ {
				query.Add(name, scalarString(list.Get(i), f))
			}
			continue
		}
		if m.Has(f) {
			query.Set(name, scalarString(m.Get(f), f))
		}
	}
	target := path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var body []byte
	contentType := ""
	switch c.route.Body {
	case "json":
		f := fields.ByName("body")
		var value any = map[string]any{}
		if m.Has(f) {
			value = toJSON(m.Get(f).Message())
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "body: %v", err)
		}
		body, contentType = raw, "application/json"
	case "cbor":
		body, contentType = m.Get(fields.ByName("tx")).Bytes(), "application/cbor"
	}
	req, err := http.NewRequestWithContext(ctx, c.route.HTTP, target, bytes.NewReader(body))
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	md, _ := metadata.FromIncomingContext(ctx)
	for _, key := range append(append([]string(nil), forwardedHeaders...), c.route.Headers...) {
		for _, v := range md.Get(key) {
			req.Header.Add(key, v)
		}
	}
	// The caller's address and TLS state drive rate limits and admin mTLS,
	// exactly as on the REST listener.
	if p, ok := peer.FromContext(ctx); ok {
		if p.Addr != nil {
			req.RemoteAddr = p.Addr.String()
		}
		if info, ok := p.AuthInfo.(credentials.TLSInfo); ok {
			state := info.State
			req.TLS = &state
		}
	}
	return req, nil
}

func sendHeaders(ctx context.Context, h http.Header) error {
	md := metadata.MD{}
	for _, key := range replyHeaders {
		if v := h.Values(key); len(v) > 0 {
			md.Set(strings.ToLower(key), v...)
		}
	}
	if len(md) == 0 {
		return nil
	}
	return grpc.SetHeader(ctx, md)
}

// restError turns a REST error envelope into a gRPC status carrying the REST
// code as ErrorInfo.reason.
func restError(httpStatus int, body []byte) error {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &envelope)
	reason, message := envelope.Error.Code, envelope.Error.Message
	if reason == "" {
		reason, message = "HTTP_"+strconv.Itoa(httpStatus), strings.TrimSpace(string(body))
	}
	st := status.New(grpcCode(httpStatus), message)
	if detailed, err := st.WithDetails(&errdetails.ErrorInfo{
		Reason: reason, Domain: ErrorDomain,
		Metadata: map[string]string{"http_status": strconv.Itoa(httpStatus)},
	}); err == nil {
		st = detailed
	}
	return st.Err()
}

func grpcCode(httpStatus int) codes.Code {
	switch httpStatus {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity,
		http.StatusUnsupportedMediaType:
		return codes.InvalidArgument
	case http.StatusUnauthorized:
		return codes.Unauthenticated
	case http.StatusForbidden:
		return codes.PermissionDenied
	case http.StatusNotFound:
		return codes.NotFound
	case http.StatusConflict:
		return codes.Aborted
	case http.StatusPreconditionFailed:
		return codes.FailedPrecondition
	case http.StatusTooManyRequests:
		return codes.ResourceExhausted
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return codes.Unimplemented
	case http.StatusServiceUnavailable:
		return codes.Unavailable
	case http.StatusGatewayTimeout:
		return codes.DeadlineExceeded
	}
	return codes.Internal
}

// JSON renders a message the way the REST API writes JSON: see toJSON.
func JSON(m proto.Message) any { return toJSON(m.ProtoReflect()) }

// toJSON renders a message as the REST handlers expect it: proto field
// names, integers as JSON numbers (protojson would quote 64-bit ones), only
// fields that are set, and well-known JSON types as their JSON value.
func toJSON(m protoreflect.Message) any {
	switch m.Descriptor().FullName() {
	case "google.protobuf.Struct", "google.protobuf.Value", "google.protobuf.ListValue":
		raw, _ := protojson.Marshal(m.Interface())
		var v any
		_ = json.Unmarshal(raw, &v)
		return v
	}
	out := map[string]any{}
	m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case f.IsList():
			list := v.List()
			items := make([]any, list.Len())
			for i := range items {
				items[i] = valueJSON(list.Get(i), f)
			}
			out[string(f.Name())] = items
		case f.IsMap():
			entries := map[string]any{}
			v.Map().Range(func(k protoreflect.MapKey, mv protoreflect.Value) bool {
				entries[k.String()] = valueJSON(mv, f.MapValue())
				return true
			})
			out[string(f.Name())] = entries
		default:
			out[string(f.Name())] = valueJSON(v, f)
		}
		return true
	})
	return out
}

func valueJSON(v protoreflect.Value, f protoreflect.FieldDescriptor) any {
	switch f.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return toJSON(v.Message())
	case protoreflect.Int32Kind, protoreflect.Int64Kind, protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return json.Number(strconv.FormatInt(v.Int(), 10))
	case protoreflect.Uint32Kind, protoreflect.Uint64Kind, protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return json.Number(strconv.FormatUint(v.Uint(), 10))
	case protoreflect.BytesKind:
		return v.Bytes()
	}
	return v.Interface()
}

func scalarString(v protoreflect.Value, f protoreflect.FieldDescriptor) string {
	switch f.Kind() {
	case protoreflect.StringKind:
		return v.String()
	case protoreflect.BoolKind:
		return strconv.FormatBool(v.Bool())
	case protoreflect.Int32Kind, protoreflect.Int64Kind, protoreflect.Sint32Kind, protoreflect.Sint64Kind:
		return strconv.FormatInt(v.Int(), 10)
	case protoreflect.Uint32Kind, protoreflect.Uint64Kind:
		return strconv.FormatUint(v.Uint(), 10)
	case protoreflect.DoubleKind, protoreflect.FloatKind:
		return strconv.FormatFloat(v.Float(), 'g', -1, 64)
	}
	return fmt.Sprint(v.Interface())
}

// recorder buffers a unary REST reply.
type recorder struct {
	header http.Header
	status int
	wrote  bool
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) WriteHeader(code int) {
	if !r.wrote {
		r.status, r.wrote = code, true
	}
}
func (r *recorder) Write(p []byte) (int, error) {
	r.wrote = true
	return r.body.Write(p)
}

// sseWriter turns a REST event stream into stream messages as frames arrive.
type sseWriter struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	started bool
	pending bytes.Buffer
	call    *call
	stream  grpc.ServerStream
	cancel  context.CancelFunc
	err     error
}

func (w *sseWriter) Header() http.Header { return w.header }

func (w *sseWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = code
	}
}

func (w *sseWriter) Flush() {}

func (w *sseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.err != nil {
		return 0, w.err
	}
	w.pending.Write(p)
	if w.status >= 400 {
		return len(p), nil
	}
	if !w.started {
		w.started = true
		md := metadata.MD{}
		for _, key := range replyHeaders {
			if v := w.header.Values(key); len(v) > 0 {
				md.Set(strings.ToLower(key), v...)
			}
		}
		if err := w.stream.SendHeader(md); err != nil {
			return w.fail(err)
		}
	}
	for {
		raw := w.pending.Bytes()
		end := bytes.Index(raw, []byte("\n\n"))
		if end < 0 {
			return len(p), nil
		}
		frame := string(raw[:end])
		w.pending.Next(end + 2)
		if err := w.send(frame); err != nil {
			return w.fail(err)
		}
	}
}

func (w *sseWriter) fail(err error) (int, error) {
	w.err = err
	w.cancel()
	return 0, err
}

func (w *sseWriter) send(frame string) error {
	var id, event, data string
	hasID := false
	for _, line := range strings.Split(frame, "\n") {
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch key {
		case "id":
			id, hasID = value, true
		case "event":
			event = value
		case "data":
			data += value
		}
	}
	if event == "" && data == "" {
		return nil // the opening retry frame or a comment
	}
	out := w.call.out.New()
	fields := out.Descriptor().Fields()
	if hasID {
		out.Set(fields.ByName("id"), protoreflect.ValueOfString(id))
	}
	out.Set(fields.ByName("event"), protoreflect.ValueOfString(event))
	if data != "" {
		dataField := fields.ByName("data")
		payload := out.NewField(dataField).Message()
		if err := protojson.Unmarshal([]byte(data), payload.Interface()); err != nil {
			return status.Errorf(codes.Internal, "event %q does not match the proto schema: %v", event, err)
		}
		out.Set(dataField, protoreflect.ValueOfMessage(payload))
	}
	return w.stream.SendMsg(out.Interface())
}

// Reason returns the REST error code an error from this server carries.
func Reason(err error) (string, bool) {
	st, ok := status.FromError(err)
	if !ok {
		return "", false
	}
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok && info.Domain == ErrorDomain {
			return info.Reason, true
		}
	}
	return "", false
}
