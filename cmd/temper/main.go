package main

import (
	"github.com/Vala-Claims/temper/internal/cli"
	"github.com/Vala-Claims/temper/internal/prsandbox"
)

func main() {
	prsandbox.RunBridge()
	cli.Execute()
}
