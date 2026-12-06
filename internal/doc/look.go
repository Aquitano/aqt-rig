package doc

// Look is what a tree holds at a leaf's path, and whether what it holds there keeps the leaf out:
// an object that holds anything, or a value that is not an object on the way to it. An empty
// object counts as nothing there, since a leaf may take its place.
func Look(format Format, tree *Value, path Path) (*Value, bool) {
	if tree == nil || len(path) == 0 {
		return nil, false
	}
	v, state := lookup(format, tree, path)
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
func (c Change) Apply(format Format, tree *Value) {
	if c.Value == nil {
		remove(format, tree, c.Path)
		return
	}
	_ = set(format, tree, c.Path, c.Value)
}

// Key is a path as a map key under the format's rule for case, so two paths that name one leaf
// have one key.
func Key(format Format, path Path) string { return canonical(format, path) }

// Clone is a copy of a tree that changes to the copy leave alone.
func Clone(v *Value) *Value { return clone(v) }
