// Command all links codemap, the four grammars, gonja and purego.
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/ebitengine/purego"
	"github.com/nikolalohinski/gonja/v2"
	"github.com/nikolalohinski/gonja/v2/exec"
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
	t, err := gonja.FromString("select {{ x }}")
	if err == nil {
		out, err := t.ExecuteToString(exec.NewContext(map[string]any{"x": 1}))
		fmt.Println(out, err)
	}
	h, err := purego.Dlopen(os.Getenv("ARBOR_POLYGLOT_LIB"), purego.RTLD_NOW|purego.RTLD_LOCAL)
	fmt.Println(h != 0, err)
}
