// Package examples holds the example config repository, which aqt-rig new writes out.
package examples

import "embed"

// ConfigRepo holds the folder config-repo, dot files included.
//
//go:embed all:config-repo
var ConfigRepo embed.FS
