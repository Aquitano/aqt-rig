package config

import "path/filepath"

// ExtensionsDir holds a TypeScript repo's extensions, one folder each, at the repo root.
const ExtensionsDir = "extensions"

// checkExtensionsFolder reports an extensions folder in a repo that is not in TypeScript, where
// nothing runs it.
func checkExtensionsFolder(repo string, rig Rig, list *Errors) {
	if rig.Config != TypeScript && isDir(filepath.Join(repo, ExtensionsDir)) {
		*list = append(*list, &Error{Path: filepath.Join(repo, ExtensionsDir), Message: "extensions run only in a repo whose rig.yaml says config: ts, so aqt-rig ignores this folder"})
	}
}
