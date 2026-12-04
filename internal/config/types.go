package config

// TypesDir holds, for each folder of a TypeScript repo that holds TypeScript, the $rig.ts that
// types the sources of that folder. tsconfig.json finds it through rootDirs.
const TypesDir = ".rig/types"

// SkippedFolders hold no TypeScript of the repo's own and no source a module may name.
var SkippedFolders = []string{".git", ".rig", "node_modules"}
