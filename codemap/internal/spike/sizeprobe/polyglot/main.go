// Command polyglot links codemap and purego, and loads the polyglot library from ARBOR_POLYGLOT_LIB.
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/ebitengine/purego"
	"github.com/oversire/arbor/codemap"
)

func main() {
	fmt.Println(codemap.NewBuilder(codemap.BuilderOptions{Now: time.Now, Frontends: []codemap.Frontend{codemap.NewGoIndexer()}}) != nil)
	h, err := purego.Dlopen(os.Getenv("ARBOR_POLYGLOT_LIB"), purego.RTLD_NOW|purego.RTLD_LOCAL)
	fmt.Println(h != 0, err)
}
