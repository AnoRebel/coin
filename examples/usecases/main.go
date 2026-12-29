// Command usecases runs the stories in docs/use-cases.md on real local networks:
// you play every person and see what each step does underneath.
//
//	go run ./examples/usecases               # then open http://127.0.0.1:8090
//	go run ./examples/usecases --auto        # play every story in the terminal
//	go run ./examples/usecases --auto shop   # or only one
package main

import (
	"github.com/anorebel/coin/examples/internal/bank"
	"github.com/anorebel/coin/examples/internal/coop"
	"github.com/anorebel/coin/examples/internal/lender"
	"github.com/anorebel/coin/examples/internal/market"
	"github.com/anorebel/coin/examples/internal/payday"
	"github.com/anorebel/coin/examples/internal/shop"
	"github.com/anorebel/coin/examples/internal/stage"
	"github.com/anorebel/coin/examples/internal/team"
)

// scenes are in the order of docs/use-cases.md.
var scenes = []stage.Scene{payday.Scene, shop.Scene, market.Scene, coop.Scene, bank.Scene, lender.Scene, team.Scene}

func main() { stage.Main("usecases", scenes...) }
