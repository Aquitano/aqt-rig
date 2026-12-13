package doc

// Look is what a tree holds at a leaf's path, and whether what it holds there keeps the leaf out:
// an object that holds anything, or a value that is not an object on the way to it. An empty
// object counts as nothing there, since a leaf may take its place.
func Look(tree *Value, path Path) (*Value, bool) {
	if tree == nil || len(path) == 0 {
		return nil, false
	}
	v, state := lookup(tree, path)
	switch {
	case state == blocked:
		return nil, true
	case state == absent || v.Kind == Object && len(v.Members) == 0:
		return nil, false
	}
	return v, v.Kind == Object
}

// Apply makes the change to a tree as Edit makes it to the file: it sets the leaf, making the
// objects on its way, or removes it with every object the removal leaves empty.
func (c Change) Apply(tree *Value) {
	if c.Value == nil {
		remove(tree, c.Path)
		return
	}
	_ = set(tree, c.Path, c.Value)
}

// Key is a path as a map key, so two paths that name one leaf have one key.
func Key(path Path) string { return pathKey(path) }

// Clone is a copy of a tree that changes to the copy leave alone.
func Clone(v *Value) *Value { return clone(v) }
