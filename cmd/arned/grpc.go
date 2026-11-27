package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/anorebel/coin/internal/grpcapi"
)

// serveGRPC serves NodeService on addr beside the REST listener. It uses the
// same TLS and client-CA settings, so a client certificate that is the admin
// credential over REST is the admin credential here too. Every method runs
// the REST handler, so API keys, OIDC, workspace roles, and rate limits apply
// unchanged. It returns a stop function; an empty addr serves nothing.
func (o *authOptions) serveGRPC(handler http.Handler, addr string) (func(), error) {
	if addr == "" {
		return func() {}, nil
	}
	config, err := o.tlsConfig()
	if err != nil {
		return nil, err
	}
	var opts []grpc.ServerOption
	if config != nil {
		cert, err := tls.LoadX509KeyPair(o.tlsCert, o.tlsKey)
		if err != nil {
			return nil, err
		}
		config.Certificates = append(config.Certificates, cert)
		config.NextProtos = []string{"h2"}
		opts = append(opts, grpc.Creds(credentials.NewTLS(config)))
	}
	server := grpc.NewServer(opts...)
	if err := grpcapi.Register(server, handler); err != nil {
		return nil, err
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("grpc: %w", err)
	}
	go func() {
		if err := server.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			fmt.Fprintln(os.Stderr, "grpc:", err)
		}
	}()
	scheme := "plaintext"
	if config != nil {
		scheme = "tls"
	}
	fmt.Printf("grpc:    %s (%s, reflection and health enabled)\n", lis.Addr(), scheme)
	return server.GracefulStop, nil
}
