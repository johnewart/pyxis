// This module's path is deliberately nested under the core module's import
// path (github.com/johnewart/pyxis/embed/onnx), the same arrangement
// cmd/llmd/go.mod describes. The nesting keeps the import path readable while
// the separate go.mod keeps onnxruntime out of the root module: Go excludes a
// nested-module directory from its parent, so the root "go build ./..." never
// compiles this package and the root go.mod never requires onnxruntime.
//
// Note the caveat examples/embed/go.mod spells out: nesting under the pyxis
// import path does NOT give this module "internal" visibility. It depends only
// on github.com/johnewart/pyxis/embed.
module github.com/johnewart/pyxis/embed/onnx

go 1.26.0

require (
	github.com/johnewart/pyxis v0.0.0
	github.com/yalue/onnxruntime_go v1.13.0
)

require golang.org/x/text v0.44.0 // indirect

replace github.com/johnewart/pyxis => ../..
