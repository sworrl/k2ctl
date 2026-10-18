// Package widget embeds the k2share browser widget.
//
// widget.js is generated: it is widget.src.js, decode.js and ed25519.js bundled
// with three.js (from web/node_modules, tree-shaken and minified) by esbuild, so a
// site embeds one file from one origin and the relay needs no build step at run
// time. The generated file is checked in; regenerate it after editing a source with
//
//	go generate ./internal/share/relay/widget
//
// which needs web/node_modules installed (npm install in web/). TestBundleFresh
// fails when the sources are newer than the bundle.
package widget

import _ "embed"

//go:generate ../../../../web/node_modules/esbuild/bin/esbuild widget.src.js --bundle --minify --format=iife --target=es2020 --legal-comments=inline --log-level=warning --alias:three=../../../../web/node_modules/three/build/three.module.js --outfile=widget.js

// JS is the bundled widget served at /widget.js.
//
//go:embed widget.js
var JS []byte
