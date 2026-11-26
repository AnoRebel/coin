package p2p

import (
	"errors"
	"testing"

	"github.com/cometbft/cometbft/p2p/mock"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTraceReactorRecordsPeerSessions(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	r := NewTraceReactor(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test"))
	if len(r.GetChannels()) != 0 {
		t.Fatal("the trace reactor must not open channels")
	}
	clean, dropped := mock.NewPeer(nil), mock.NewPeer(nil)
	r.AddPeer(clean)
	r.AddPeer(dropped)
	if len(recorder.Ended()) != 0 {
		t.Fatal("a session span ended while the peer was connected")
	}
	r.RemovePeer(clean, nil)
	r.RemovePeer(dropped, errors.New("connection reset"))
	r.RemovePeer(dropped, nil) // a second removal is ignored
	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d", len(spans))
	}
	if spans[0].Status().Code == codes.Error || spans[1].Status().Code != codes.Error {
		t.Fatalf("statuses = %v, %v", spans[0].Status(), spans[1].Status())
	}
	ip := dropped.RemoteIP().String()
	for _, span := range spans {
		seen := map[string]string{}
		for _, attr := range span.Attributes() {
			seen[string(attr.Key)] = attr.Value.Emit()
			if attr.Value.Emit() == ip {
				t.Fatal("span records the peer's IP address")
			}
		}
		if seen["p2p.peer.id"] == "" || seen["p2p.peer.direction"] == "" {
			t.Fatalf("attributes = %v", seen)
		}
	}
}
