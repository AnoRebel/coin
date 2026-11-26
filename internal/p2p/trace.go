package p2p

import (
	"context"
	"fmt"
	"sync"

	cmtp2p "github.com/cometbft/cometbft/p2p"
	"github.com/cometbft/cometbft/p2p/conn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// TraceReactor records one span per peer session, from the moment the switch
// adds a peer until it removes it. It opens no channels and sends nothing, so
// adding it changes no wire behaviour. Spans carry the peer's node ID (a public
// key hash) and direction, never its IP address.
type TraceReactor struct {
	cmtp2p.BaseReactor
	tracer oteltrace.Tracer

	mu    sync.Mutex
	spans map[cmtp2p.ID]oteltrace.Span
}

// NewTraceReactor returns a reactor that records peer spans with tracer.
func NewTraceReactor(tracer oteltrace.Tracer) *TraceReactor {
	r := &TraceReactor{tracer: tracer, spans: map[cmtp2p.ID]oteltrace.Span{}}
	r.BaseReactor = *cmtp2p.NewBaseReactor("ArneTrace", r)
	return r
}

// GetChannels is empty: the reactor only observes.
func (*TraceReactor) GetChannels() []*conn.ChannelDescriptor { return nil }

// AddPeer opens the session span.
func (r *TraceReactor) AddPeer(peer cmtp2p.Peer) {
	direction := "inbound"
	if peer.IsOutbound() {
		direction = "outbound"
	}
	attrs := []attribute.KeyValue{
		attribute.String("p2p.peer.id", string(peer.ID())),
		attribute.String("p2p.peer.direction", direction),
		attribute.Bool("p2p.peer.persistent", peer.IsPersistent()),
	}
	if info, ok := peer.NodeInfo().(cmtp2p.DefaultNodeInfo); ok {
		attrs = append(attrs, attribute.String("p2p.peer.version", info.Version))
	}
	_, span := r.tracer.Start(context.Background(), "p2p.peer",
		oteltrace.WithSpanKind(oteltrace.SpanKindInternal), oteltrace.WithAttributes(attrs...))
	r.mu.Lock()
	if old, ok := r.spans[peer.ID()]; ok {
		old.End()
	}
	r.spans[peer.ID()] = span
	r.mu.Unlock()
}

// RemovePeer ends the session span; a non-nil reason marks it as an error.
func (r *TraceReactor) RemovePeer(peer cmtp2p.Peer, reason any) {
	r.mu.Lock()
	span, ok := r.spans[peer.ID()]
	delete(r.spans, peer.ID())
	r.mu.Unlock()
	if !ok {
		return
	}
	if reason != nil {
		msg := fmt.Sprint(reason)
		span.SetAttributes(attribute.String("p2p.peer.disconnect_reason", msg))
		span.SetStatus(codes.Error, msg)
	}
	span.End()
}

// Receive is never called: the reactor registers no channels.
func (*TraceReactor) Receive(cmtp2p.Envelope) {}
