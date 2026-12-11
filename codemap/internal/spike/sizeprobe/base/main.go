// Command base links codemap only. It is the size baseline.
package main

import (
	"fmt"
	"time"

	"github.com/oversire/arbor/codemap"
)

func main() {
	fmt.Println(codemap.NewBuilder(codemap.BuilderOptions{Now: time.Now, Frontends: []codemap.Frontend{codemap.NewGoIndexer()}}) != nil)
}
