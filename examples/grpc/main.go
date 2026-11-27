// Command grpc is a minimal gRPC client for a node started with
// --grpc-listen: it reads the status and an account, then follows finalized
// blocks until interrupted.
//
//	go run ./examples/grpc -addr 127.0.0.1:9090 -address arce-devnet1...
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/anorebel/coin/internal/grpcapi/arnev1"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9090", "node gRPC address")
	address := flag.String("address", "", "account to read")
	token := flag.String("token", os.Getenv("ARNE_TOKEN"), "API key or JWT, sent as authorization metadata")
	blocks := flag.Int("blocks", 3, "finalized blocks to print before exiting (0 follows forever)")
	flag.Parse()

	conn, err := grpc.NewClient(*addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	client := arnev1.NewNodeServiceClient(conn)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+*token)
	}

	status, err := client.GetStatus(ctx, &arnev1.GetStatusRequest{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s at height %d\n", status.GetNetwork(), status.GetHeight())

	if *address != "" {
		account, err := client.GetAccount(ctx, &arnev1.GetAccountRequest{Address: *address})
		if err != nil {
			log.Fatal(err)
		}
		for asset, amount := range account.GetBalances() {
			fmt.Printf("%s: %d base units\n", asset, amount)
		}
	}

	stream, err := client.StreamEvents(ctx, &arnev1.StreamEventsRequest{Stream: ptr("blocks")})
	if err != nil {
		log.Fatal(err)
	}
	for seen := 0; *blocks == 0 || seen < *blocks; seen++ {
		frame, err := stream.Recv()
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("block %d with %d transactions\n", frame.GetData().GetHeight(), len(frame.GetData().GetTxHashes()))
	}
}

func ptr[T any](v T) *T { return &v }
