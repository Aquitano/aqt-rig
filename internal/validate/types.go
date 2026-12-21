package validate

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

var (
	// diagnostic is a line of tsc --pretty false: a place, or none for one about the project.
	diagnostic = regexp.MustCompile(`^(?:(.+)\((\d+),\d+\): )?error ((?:TS|RIG)\d+): (.*)$`)
	// elaboration is a line under a diagnostic that says more about it.
	elaboration = regexp.MustCompile(`^\s+\S`)
)

// checkTypes runs tsc on the repo tools names, once its helper is written, and adds each error it
// reports. A repo without tsconfig.json, a machine without tsc, or value types that fell back to
// text for the reason untyped go unchecked, and TypesUnchecked says why. A tsc that ran and failed
// without an error of the config is a problem, so CI never passes a check that did not happen.
func (r *Report) checkTypes(ctx context.Context, tools secrets.Tools, untyped error) {
	if !tools.HasTSConfig() {
		r.TypesUnchecked = "the types went unchecked, since the repo has no " + secrets.TSConfig
		return
	}
	if untyped != nil {
		r.TypesUnchecked = "the types went unchecked, since the value types fell back to text, against which a valid value can fail"
		return
	}
	if r.Unchecked != "" {
		r.TypesUnchecked = "the types went unchecked, since the mapper needs Varlock to read " + secrets.Schema
		return
	}
	out, err := tools.TypeCheck(ctx)
	list := diagnostics(tools.Repo, string(out))
	switch {
	case len(list) > 0:
		r.add(list)
	case errors.Is(err, command.ErrNotFound):
		r.TypesUnchecked = fmt.Sprintf("the types went unchecked, since no tsc %s is on the tool path or in aqt-rig's state folder", secrets.TypeScript.Version())
		if hint := tools.MissingHint(secrets.TypeScript); hint != "" {
			r.TypesUnchecked += "; " + hint
		}
	case err != nil:
		r.add(config.Errors{&config.Error{Path: secrets.TSConfig, Message: "the types could not be checked: " + firstLine(err.Error(), string(out))}})
	}
}

// diagnostics reads tsc's errors as problems, each with tsc's code and the lines that elaborate
// it. One about the project, with no place, is a problem of tsconfig.json.
func diagnostics(repo, out string) config.Errors {
	var list config.Errors
	legacy := filepath.Join(repo, ".rig", "lib")
	readsLegacy := false
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		if found := diagnostic.FindStringSubmatch(line); found != nil {
			file, number := secrets.TSConfig, 0
			if found[1] != "" {
				file = filepath.ToSlash(inRepo(repo, found[1]))
				number, _ = strconv.Atoi(found[2])
			}
			message := found[3] + ": " + inRepo(repo, found[4])
			if found[3] == "TS18068" {
				message += ` aqt-rig enables it only for a plain JSON tsconfig.json with no extends or project references and only "contentMappers": [{"package":"./.rig/mapper"}].`
			}
			list = append(list, &config.Error{Path: file, Line: number, Message: message})
			continue
		}
		if filepath.IsAbs(line) {
			readsLegacy = readsLegacy || inLegacyLibrary(line, legacy)
			continue
		}
		if last := len(list) - 1; last >= 0 && elaboration.MatchString(line) {
			list[last].Message += "\n" + inRepo(repo, line)
		}
	}
	if readsLegacy {
		list = append(list, &config.Error{Path: secrets.TSConfig, Message: `TypeScript reads .rig/lib/ from an older aqt-rig. A fresh clone lacks those files. Remove the aqt-rig/* mapping, include .rig/aqt-rig.ts instead of .rig/**/*.ts and import the repo's copy from lib/`})
	}
	return list
}

// tsc can list a file through a different link to the checkout. A folder above the
// checkout can also be named .rig/lib, so compare the directories themselves.
func inLegacyLibrary(file, legacy string) bool {
	for dir := filepath.Dir(file); ; {
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		if strings.EqualFold(filepath.Base(parent), ".rig") && strings.EqualFold(filepath.Base(dir), "lib") &&
			config.SameFolder(dir, legacy) {
			return true
		}
		dir = parent
	}
}

// inRepo writes paths of the repo in a message of tsc relative to it.
func inRepo(repo, text string) string {
	for _, dir := range []string{repo, filepath.ToSlash(repo)} {
		text = strings.ReplaceAll(text, dir+string(filepath.Separator), "")
		text = strings.ReplaceAll(text, dir+"/", "")
	}
	return text
}

// firstLine is the first line tsc printed when it failed without an error of the config, else
// how it failed.
func firstLine(failure, out string) string {
	if line, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); line != "" {
		return "tsc failed: " + strings.TrimSpace(line)
	}
	return failure
}
