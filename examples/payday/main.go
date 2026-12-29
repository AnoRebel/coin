// Command payday runs a small company's payroll on a real local network, so you
// can see each step and what it does underneath. The usecases command has the
// other stories too.
//
//	go run ./examples/payday          # then open http://127.0.0.1:8090
//	go run ./examples/payday --auto   # play the whole story in the terminal
package main

import (
	"github.com/anorebel/coin/examples/internal/payday"
	"github.com/anorebel/coin/examples/internal/stage"
)

func main() { stage.Main("payday", payday.Scene) }
