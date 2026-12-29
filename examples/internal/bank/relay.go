package bank

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
)

// relay is the line between the connector and the node. It can break.
type relay struct {
	proxy *httputil.ReverseProxy

	mu      sync.Mutex
	cutNext bool // lose the reply to the next payment, and then break
	broken  bool
}

func newRelay(node string) (*relay, error) {
	target, err := url.Parse(node)
	if err != nil {
		return nil, err
	}
	return &relay{proxy: httputil.NewSingleHostReverseProxy(target)}, nil
}

func (l *relay) set(cutNext, broken bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cutNext, l.broken = cutNext, broken
}

func (l *relay) down() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.broken
}

func (l *relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	broken := l.broken
	lose := !broken && l.cutNext && r.Method == http.MethodPost && r.URL.Path == "/v1/transactions"
	if lose {
		l.cutNext, l.broken = false, true
	}
	l.mu.Unlock()
	if lose {
		// The node gets the payment. The connector never hears the answer.
		l.proxy.ServeHTTP(httptest.NewRecorder(), r)
	}
	if lose || broken {
		panic(http.ErrAbortHandler) // drops the connection
	}
	l.proxy.ServeHTTP(w, r)
}
