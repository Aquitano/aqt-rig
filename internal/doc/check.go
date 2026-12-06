package doc

import (
	"errors"
	"fmt"
	"slices"
)

var (
	errDesiredTop = errors.New("the values are not an object of keys")
	errINIList    = errors.New("INI holds no lists")
)

// Check says, with the path, what desired holds that the format cannot: for gitconfig a value
// outside a section, a variable deeper than a subsection, a list item that is not text, or a name
// git does not take; for INI anything deeper than one section, a list, or a key npm cannot read
// back; for TOML a null. Check and Edit share each rule for names. Look and Edit assume a
// checked value and return an error, never a panic, for one that is not.
func Check(format Format, desired *Value) error {
	switch format {
	case JSON, TOML, INI, Gitconfig:
	default:
		return fmt.Errorf("unknown format %q", format)
	}
	if desired == nil {
		return nil
	}
	if desired.Kind != Object {
		return errDesiredTop
	}
	for _, l := range Leaves(desired) {
		if err := checkLeaf(format, l.Path, l.Value); err != nil {
			return fmt.Errorf("%s: %w", l.Path, err)
		}
	}
	return nil
}

func checkLeaf(format Format, path Path, v *Value) error {
	switch format {
	case JSON:
	case TOML:
		if holdsNull(v) {
			return errTOMLNull
		}
	case INI:
		switch {
		case len(path) > 2:
			return errINIDepth
		case v.Kind == Array:
			return errINIList
		case v.Kind == Null:
			return errINIValue
		}
		return checkININames(path)
	case Gitconfig:
		return checkGit(path, v)
	}
	return nil
}

func checkGit(path Path, v *Value) error {
	if len(path) != 2 && len(path) != 3 {
		return errGitPath
	}
	if err := checkGitNames(path); err != nil {
		return err
	}
	items := []*Value{v}
	if v.Kind == Array {
		items = v.Items
	}
	if slices.ContainsFunc(items, func(item *Value) bool {
		return item.Kind == Object || item.Kind == Array || item.Kind == Null
	}) {
		return errGitValue
	}
	return nil
}

func holdsNull(v *Value) bool {
	if v.Kind == Null {
		return true
	}
	if slices.ContainsFunc(v.Items, holdsNull) {
		return true
	}
	for _, m := range v.Members {
		if holdsNull(m.Value) {
			return true
		}
	}
	return false
}
