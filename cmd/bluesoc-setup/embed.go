//go:build bluesoc_bundle

package main

import _ "embed"

// Supplied by the build overlay. No executable assets are stored in source.
//
//go:embed payload-agent
var embeddedAgent []byte

//go:embed payload-endpoint
var embeddedEndpoint []byte

func init() {
	bundle = payload{embeddedAgent, embeddedEndpoint}
}
