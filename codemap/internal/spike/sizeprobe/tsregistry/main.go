// Command tsregistry links codemap and the whole grammar registry of gotreesitter. It shows the cost of the registry.
package main

import (
	"fmt"
	"time"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/oversire/arbor/codemap"
)

func main() {
	fmt.Println(codemap.NewBuilder(codemap.BuilderOptions{Now: time.Now, Frontends: []codemap.Frontend{codemap.NewGoIndexer()}}) != nil)
	bt, err := grammars.ParseFile("a.py", []byte("x = 1\n"))
	fmt.Println(bt != nil, err)
}
