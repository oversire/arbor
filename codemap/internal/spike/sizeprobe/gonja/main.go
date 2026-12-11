// Command gonja links codemap and gonja v2.
package main

import (
	"fmt"
	"time"

	"github.com/nikolalohinski/gonja/v2"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/oversire/arbor/codemap"
)

func main() {
	fmt.Println(codemap.NewBuilder(codemap.BuilderOptions{Now: time.Now, Frontends: []codemap.Frontend{codemap.NewGoIndexer()}}) != nil)
	t, err := gonja.FromString("select {{ x }}")
	if err != nil {
		fmt.Println(err)
		return
	}
	out, err := t.ExecuteToString(exec.NewContext(map[string]any{"x": 1}))
	fmt.Println(out, err)
}
