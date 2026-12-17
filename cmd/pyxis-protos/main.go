// Command pyxis-protos writes the .proto files a program needs to declare tool
// arguments as proto messages (llmv1/tool_args.proto) into a directory, from
// the pyxis module the program depends on.
//
// Run it from the consuming module, so the files match the pyxis version in
// its go.mod (a replace directive is followed too):
//
//	go run github.com/johnewart/pyxis/cmd/pyxis-protos -out third_party/pyxis
//
// Then add the directory as an include path (protoc -I third_party/pyxis) or
// as a buf module, and import "llmv1/tool_args.proto". Do not commit the
// directory: regenerate it in the build. See docs/tool-arguments.md.
package main

import (
	"flag"
	"fmt"
	"os"

	pyxisproto "github.com/johnewart/pyxis/proto"
)

func main() {
	out := flag.String("out", "third_party/pyxis", "directory to write the .proto files into (an include path)")
	list := flag.Bool("list", false, "only print the files' import paths")
	flag.Parse()
	if *list {
		for _, p := range pyxisproto.Files() {
			fmt.Println(p)
		}
		return
	}
	if err := pyxisproto.Export(*out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
