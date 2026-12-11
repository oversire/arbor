// Command ts links codemap and the four grammar packages of gotreesitter.
package main

import (
	"fmt"
	"time"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
	"github.com/oversire/arbor/codemap"
)

func main() {
	fmt.Println(codemap.NewBuilder(codemap.BuilderOptions{Now: time.Now, Frontends: []codemap.Frontend{codemap.NewGoIndexer()}}) != nil)
	for _, l := range []*gotreesitter.Language{javascript.Language(), typescript.Language(), tsx.Language(), python.Language()} {
		t, err := gotreesitter.NewParser(l).Parse([]byte("x"))
		fmt.Println(t != nil, err)
	}
}
