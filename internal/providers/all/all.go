// Package all links in every provider. Add a provider by importing it here.
package all

import (
	_ "github.com/pridkett/mediagen/internal/guide"
	_ "github.com/pridkett/mediagen/internal/library" // local media library tools (no provider)
	_ "github.com/pridkett/mediagen/internal/providers/comfyui"
	_ "github.com/pridkett/mediagen/internal/providers/elevenlabs"
	_ "github.com/pridkett/mediagen/internal/providers/google"
	_ "github.com/pridkett/mediagen/internal/providers/openai"
	_ "github.com/pridkett/mediagen/internal/providers/proxyinfo"
)
