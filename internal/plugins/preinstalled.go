package plugins

import "embed"

// Early Ocean releases named this scene without shipping its tracks.
//
//go:embed scenes/*.scene.json
var bundledScenes embed.FS
