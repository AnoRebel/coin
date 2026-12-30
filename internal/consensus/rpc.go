package consensus

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	cmtpubsub "github.com/cometbft/cometbft/libs/pubsub"
	cmtnode "github.com/cometbft/cometbft/node"
	rpcserver "github.com/cometbft/cometbft/rpc/jsonrpc/server"

	"github.com/anorebel/coin/internal/hostcheck"
)

// StartNode starts a CometBFT node and serves its RPC. CometBFT would serve the
// RPC itself, but it has no place for a Host check, so this does what its
// startRPC does with hostcheck in front. allowedOrigins names the public
// addresses the RPC may be reached by.
func StartNode(n *cmtnode.Node, allowedOrigins []string) error {
	cfg := n.Config().RPC
	addresses := cfg.ListenAddress
	var listeners []net.Listener
	closeAll := func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}
	for _, address := range strings.FieldsFunc(addresses, func(r rune) bool { return r == ',' || r == ' ' }) {
		l, err := rpcserver.Listen(address, cfg.MaxOpenConnections)
		if err != nil {
			closeAll()
			return err
		}
		listeners = append(listeners, l)
	}

	// An empty address keeps CometBFT from opening its own listener.
	cfg.ListenAddress = ""
	err := n.Start()
	cfg.ListenAddress = addresses
	if err != nil {
		closeAll()
		return err
	}
	env, err := n.ConfigureRPC()
	if err != nil {
		closeAll()
		return errors.Join(err, n.Stop())
	}

	server := rpcserver.DefaultConfig()
	server.MaxRequestBatchSize = cfg.MaxRequestBatchSize
	server.MaxBodyBytes = cfg.MaxBodyBytes
	server.MaxHeaderBytes = cfg.MaxHeaderBytes
	// broadcast_tx_commit must be able to answer before the write times out.
	server.WriteTimeout = max(server.WriteTimeout, cfg.TimeoutBroadcastTxCommit+time.Second)
	routes := env.GetRoutes()
	logger := n.Logger.With("module", "rpc-server")
	for _, l := range listeners {
		mux := http.NewServeMux()
		ws := rpcserver.NewWebsocketManager(routes,
			rpcserver.OnDisconnect(func(remote string) {
				if err := n.EventBus().UnsubscribeAll(context.Background(), remote); err != nil && !errors.Is(err, cmtpubsub.ErrSubscriptionNotFound) {
					logger.Error("Failed to unsubscribe addr from events", "addr", remote, "err", err)
				}
			}),
			rpcserver.ReadLimit(server.MaxBodyBytes),
			rpcserver.WriteChanCapacity(cfg.WebSocketWriteBufferSize),
		)
		ws.SetLogger(logger.With("protocol", "websocket"))
		mux.HandleFunc("/websocket", ws.WebsocketHandler)
		mux.HandleFunc("/v1/websocket", ws.WebsocketHandler)
		rpcserver.RegisterRPCFuncs(mux, routes, logger)
		go func() {
			if err := rpcserver.Serve(l, hostcheck.Handler(mux, allowedOrigins), logger, server); err != nil && n.IsRunning() {
				logger.Error("Error serving server", "err", err)
			}
		}()
	}
	go func() {
		<-n.EventBus().Quit() // the first thing a stopping node closes; its stores go last
		closeAll()
	}()
	return nil
}
