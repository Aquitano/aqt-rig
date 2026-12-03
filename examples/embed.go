// Package examples holds the example config repository, which aqt-rig new writes out.
package examples

import "embed"

// ConfigRepo holds the folders config-repo and config-repo-ts, dot files included.
//
//go:embed all:config-repo all:config-repo-ts
var ConfigRepo embed.FS
