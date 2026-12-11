// Command base links codemap only. It is the size baseline.
package main

import (
	"fmt"
	"time"

	"github.com/oversire/arbor/codemap"
)

func main() {
	fmt.Println(codemap.NewBuilder(codemap.NewGoIndexer(), time.Now) != nil)
}
