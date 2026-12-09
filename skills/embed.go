// Package skills holds the aqt-rig agent skill, which aqt-rig skill prints and installs.
package skills

import _ "embed"

// Name is the folder name of the aqt-rig agent skill.
const Name = "aqt-rig"

// Markdown is the embedded skills/aqt-rig/SKILL.md.
//
//go:embed aqt-rig/SKILL.md
var Markdown []byte
