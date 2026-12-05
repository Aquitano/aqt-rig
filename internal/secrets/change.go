package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"filippo.io/age"
	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Loaded is what Varlock made of .env.schema: every declared name, each value's broken rule,
// and whether it had a problem that is not about one value, such as a loader that failed.
type Loaded struct {
	Names  []string
	Broken map[string]string
	// Public are the names Varlock reports as not sensitive, whose messages may be shown.
	Public     []string
	Internal   []string
	RootFailed bool
}

// Load runs Varlock on the schema alone, without the .env files beside it or its cache.
// Of Varlock's other output only what noJSON allows is shown, since its report prints the first
// characters of a value that breaks its type; json-full with --agent redacts them.
func (t Tools) Load(ctx context.Context) (Loaded, error) {
	out, stderr, runErr := t.run(ctx, nil, "varlock", "load", "--format", "json-full", "--agent",
		"--include-internal", "--skip-cache", "--path", Schema)
	var doc struct {
		Config map[string]struct {
			IsSensitive *bool `json:"isSensitive"`
			IsInternal  bool  `json:"isInternal"`
		} `json:"config"`
		Errors struct {
			Root        []string          `json:"root"`
			ConfigItems map[string]string `json:"configItems"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || doc.Config == nil {
		return Loaded{}, noJSON(stderr, runErr, t.InstallHint(Varlock))
	}
	loaded := Loaded{
		Names:      slices.Sorted(maps.Keys(doc.Config)),
		Broken:     doc.Errors.ConfigItems,
		RootFailed: len(doc.Errors.Root) > 0,
	}
	for _, name := range loaded.Names {
		if doc.Config[name].IsInternal || name == OnePasswordToken {
			loaded.Internal = append(loaded.Internal, name)
		}
		if sensitive := doc.Config[name].IsSensitive; sensitive != nil && !*sensitive {
			loaded.Public = append(loaded.Public, name)
		}
	}
	return loaded, nil
}

// errSchema is a schema Varlock could not load with the values. Its own message is not shown,
// since it can quote what the schema's loader printed.
var errSchema = errors.New("varlock could not load " + Schema + " with the stored values; check its plugins and loader")

// errSchemaAlone is a schema Varlock could not load without the .env files beside it. Its own
// message is not shown, since it can quote the schema's source line or what its loader printed.
var errSchemaAlone = errors.New("varlock could not load " + Schema + "; run varlock load --path " + Schema + " in the repo to see why")

// Validate checks values, as SOPS decrypted them, against the schema that declares names.
// Varlock gets them in its environment, which wins over what the schema loads and over .env
// files, with every other declared name left out of it, so it checks exactly these values.
func (t Tools) Validate(ctx context.Context, names []string, values map[string]string) (Loaded, error) {
	t.hide, t.add = names, values
	return t.Load(ctx)
}

// Set stores value under name. The change is made and checked in a copy of the files, which
// replaces secrets.sops.json only when SOPS encrypted every value and Varlock found the new
// one of its declared type.
func (t Tools) Set(ctx context.Context, name, value string) error {
	if reserved(name) {
		return fmt.Errorf("%s is a variable sops and varlock need for themselves; pick another name", name)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	key, err := json.Marshal([]string{name})
	if err != nil {
		return err
	}
	return t.staged(func(s Tools) error {
		if _, err := os.Stat(filepath.Join(s.Repo, File)); errors.Is(err, fs.ErrNotExist) {
			if _, err := os.Stat(filepath.Join(s.Repo, Rules)); err != nil {
				return fmt.Errorf("%s has no %s yet; run aqt-rig secret allow first: %w", t.Repo, Rules, err)
			}
			if err := os.WriteFile(filepath.Join(s.Repo, File), []byte("{}\n"), 0o600); err != nil {
				return err
			}
			if _, err := s.sops(ctx, nil, "--config", Rules, "encrypt", "--in-place", File); err != nil {
				return err
			}
		}
		if err := encryptsAll(s.Repo, name); err != nil {
			return err
		}
		if _, err := s.sops(ctx, bytes.NewReader(encoded), "set", "--value-stdin", File, string(key)); err != nil {
			return err
		}
		return s.checkStored(ctx, name, value)
	}, File)
}

// checkStored checks the value set wrote: encrypted, decrypted as given, and of its type.
func (t Tools) checkStored(ctx context.Context, name, value string) error {
	if err := storedEncrypted(t.Repo, name, value); err != nil {
		return err
	}
	values, err := t.Decrypt(ctx)
	if err != nil {
		return err
	}
	if values[name] != value {
		return fmt.Errorf("SOPS did not store %s as given", name)
	}
	schema, err := t.Load(ctx)
	if err != nil {
		return err
	}
	loaded, err := t.Validate(ctx, schema.Names, values)
	switch {
	case err != nil:
		return err
	case !slices.Contains(loaded.Names, name):
		return fmt.Errorf("%s is not declared in %s; declare it there first", name, Schema)
	case loaded.RootFailed:
		return errSchema
	case loaded.Broken[name] != "":
		return fmt.Errorf("%s: %s", name, loaded.Broken[name])
	}
	return nil
}

// reserved are names the tools read from their environment, where Validate puts the values.
func reserved(name string) bool {
	upper := strings.ToUpper(name)
	return slices.Contains([]string{"PATH", "PATHEXT", "DO_NOT_TRACK", OnePasswordToken}, upper) ||
		strings.HasPrefix(upper, "SOPS_") || strings.HasPrefix(upper, "VARLOCK_")
}

// selective are the SOPS settings that leave some values in plain text.
var selective = []string{
	"encrypted_suffix", "unencrypted_regex", "encrypted_regex", "unencrypted_comment_regex", "encrypted_comment_regex",
	"mac_only_encrypted",
}

// encryptsAll fails, before any value is written, unless SOPS will encrypt the value of name:
// the file encrypts every value, and name does not end in its unencrypted suffix.
func encryptsAll(dir, name string) error {
	data, err := os.ReadFile(filepath.Join(dir, File))
	if err != nil {
		return err
	}
	var doc struct {
		SOPS map[string]json.RawMessage `json:"sops"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.SOPS == nil {
		return fmt.Errorf("%s is not a SOPS file: %w", File, errors.Join(err, errNotSOPS))
	}
	for _, setting := range selective {
		if raw, ok := doc.SOPS[setting]; ok && string(raw) != `""` && string(raw) != "false" && string(raw) != "null" {
			return fmt.Errorf("%s encrypts only some values (%s); aqt-rig needs every value encrypted", File, setting)
		}
	}
	var suffix string
	if raw, ok := doc.SOPS["unencrypted_suffix"]; ok {
		if err := json.Unmarshal(raw, &suffix); err != nil {
			return fmt.Errorf("%s: unencrypted_suffix: %w", File, err)
		}
	}
	if suffix != "" && strings.HasSuffix(name, suffix) {
		return fmt.Errorf("SOPS leaves a name ending in %s unencrypted; rename %s", suffix, name)
	}
	return nil
}

var errNotSOPS = errors.New("no sops metadata")

// storedEncrypted fails when the file holds value under name as written, which a SOPS setting
// that encryptsAll does not know would do; the staged copy with it is then deleted.
func storedEncrypted(dir, name, value string) error {
	data, err := os.ReadFile(filepath.Join(dir, File))
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	var stored string
	if json.Unmarshal(doc[name], &stored) == nil && stored == value {
		return fmt.Errorf("SOPS left %s unencrypted, so nothing was stored; check the rule in %s", name, Rules)
	}
	return nil
}

// staged copies the files SOPS and Varlock read into a folder inside the repo, lets change
// work there, and moves the files named in publish back into the repo only when it succeeds.
// One change runs at a time on a machine.
func (t Tools) staged(change func(Tools) error, publish ...string) (err error) {
	held, err := lock.Wait(filepath.Join(state.Open(t.Home).Dir(), "secret.lock"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, held.Release()) }()
	dir, original, err := stage(t.Repo)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	s := t
	s.Repo = dir
	if err := change(s); err != nil {
		return err
	}
	return publishFrom(dir, t.Repo, original, publish)
}

// stage makes the folder for a change and copies the files into it, returning what each held.
// A run that was killed leaves its folder; the lock says no other run is using one.
func stage(repo string) (string, map[string][]byte, error) {
	entries, err := os.ReadDir(repo)
	if err != nil {
		return "", nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), stagePrefix) {
			if err := os.RemoveAll(filepath.Join(repo, entry.Name())); err != nil {
				return "", nil, err
			}
		}
	}
	dir, err := os.MkdirTemp(repo, stagePrefix+"*")
	if err != nil {
		return "", nil, err
	}
	original := map[string][]byte{}
	for _, name := range []string{Schema, Rules, File} {
		data, err := os.ReadFile(filepath.Join(repo, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			original[name] = data
			err = os.WriteFile(filepath.Join(dir, name), data, 0o600)
		}
		if err != nil {
			return "", nil, errors.Join(err, os.RemoveAll(dir))
		}
	}
	return dir, original, nil
}

// publishFrom moves the changed files into the repo, unless one of the files the change read
// changed there meanwhile.
func publishFrom(dir, repo string, original map[string][]byte, publish []string) error {
	for _, name := range []string{Schema, Rules, File} {
		now, err := os.ReadFile(filepath.Join(repo, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		before, existed := original[name]
		if existed != (err == nil) || !bytes.Equal(now, before) {
			return fmt.Errorf("%s changed while the command ran, perhaps by a sync; nothing was changed, run it again", name)
		}
	}
	var done []string
	for _, name := range publish {
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := os.Rename(filepath.Join(dir, name), filepath.Join(repo, name)); err != nil {
			if len(done) > 0 {
				return fmt.Errorf("%s changed but %s did not; run the command again: %w", strings.Join(done, ", "), name, err)
			}
			return err
		}
		done = append(done, name)
	}
	return nil
}

const stagePrefix = ".aqt-rig-secret-"

var errOneKey = errors.New("give one post-quantum age public key, as aqt-rig secret key prints it")

// oneKey returns the one key recipient holds, written as age writes it.
func oneKey(recipient string) (string, error) {
	keys, err := age.ParsePostQuantumRecipients(strings.NewReader(recipient))
	switch {
	case err != nil:
		return "", fmt.Errorf("%w: %w", errOneKey, err)
	case len(keys) != 1 || strings.Contains(recipient, ","):
		return "", errOneKey
	}
	if key, ok := keys[0].(fmt.Stringer); ok {
		return key.String(), nil
	}
	return recipient, nil
}

var fileRule = regexp.MustCompile(`^` + regexp.QuoteMeta(File) + `$`)

// Allow lets recipient decrypt the secrets: it adds the key to the .sops.yaml rule SOPS uses
// for the file, encrypts the file for every key that rule lists, and checks that the file now
// names recipient. It says false when the rule listed the key already; the file is encrypted
// for the rule's keys either way, which repairs one that missed a listed key.
func (t Tools) Allow(ctx context.Context, recipient string) (bool, error) {
	recipient, err := oneKey(strings.TrimSpace(recipient))
	if err != nil {
		return false, err
	}
	var added bool
	err = t.staged(func(s Tools) error {
		path := filepath.Join(s.Repo, Rules)
		previous, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		updated, changed, err := addRecipient(previous, recipient)
		if err != nil {
			return fmt.Errorf("%s: %w", Rules, err)
		}
		if added = changed; changed {
			if err := os.WriteFile(path, updated, 0o600); err != nil {
				return err
			}
		}
		if _, err := os.Stat(filepath.Join(s.Repo, File)); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		before, err := recipients(s.Repo)
		if err != nil {
			return err
		}
		if _, err := s.sops(ctx, nil, "--config", Rules, "updatekeys", "--yes", File); err != nil {
			return err
		}
		after, err := recipients(s.Repo)
		if err != nil {
			return err
		}
		if !slices.Contains(after, recipient) {
			return fmt.Errorf("SOPS did not encrypt %s for the key; check which rule in %s matches it", File, Rules)
		}
		var dropped []string
		for _, key := range before {
			if !slices.Contains(after, key) {
				dropped = append(dropped, Short(key))
			}
		}
		if len(dropped) > 0 {
			return fmt.Errorf("the rule in %s leaves out keys %s can be read with now (%s); add them to the rule first, nothing was changed",
				Rules, File, strings.Join(dropped, ", "))
		}
		return nil
	}, Rules, File)
	return added, err
}

// recipients are the age keys the encrypted file can be read with. It fails when the file can
// also be read another way, such as with PGP or in key groups, which updatekeys could drop
// without the age keys showing it.
func recipients(dir string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(dir, File))
	if err != nil {
		return nil, err
	}
	var doc struct {
		SOPS map[string]json.RawMessage `json:"sops"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	var listed []struct {
		Recipient string `json:"recipient"`
	}
	for field, raw := range doc.SOPS {
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
			continue
		}
		if field != "age" {
			return nil, fmt.Errorf("%s can be read with %s, which aqt-rig does not manage; change its keys with sops yourself", File, field)
		}
		if err := json.Unmarshal(raw, &listed); err != nil {
			return nil, fmt.Errorf("%s: %w", File, err)
		}
	}
	keys := make([]string, 0, len(listed))
	for _, key := range listed {
		keys = append(keys, key.Recipient)
	}
	return keys, nil
}

// Short names a post-quantum key, which is about 2000 characters long, by its start.
func Short(key string) string {
	if len(key) <= 24 {
		return key
	}
	return key[:24] + "..."
}

// addRecipient adds recipient to the creation rule SOPS uses for the secrets file, the first
// one without a path_regex or with one that matches, or appends a rule for the file when none
// applies.
func addRecipient(data []byte, recipient string) ([]byte, bool, error) {
	var doc yaml.Node
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, false, err
		}
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	rule, err := creationRule(doc.Content[0])
	if err != nil {
		return nil, false, err
	}
	added, err := addKey(rule, recipient)
	if err != nil || !added {
		return data, false, err
	}
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(&doc); err != nil {
		return nil, false, err
	}
	return out.Bytes(), true, encoder.Close()
}

func creationRule(root *yaml.Node) (*yaml.Node, error) {
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("is not a mapping")
	}
	rules := value(root, "creation_rules")
	if rules == nil {
		rules = &yaml.Node{Kind: yaml.SequenceNode}
		root.Content = append(root.Content, scalar("creation_rules"), rules)
	}
	if rules.Kind != yaml.SequenceNode {
		return nil, errors.New("creation_rules is not a list")
	}
	for _, rule := range rules.Content {
		// An alias or a merge key holds keys and a path_regex this code does not see, so adding
		// an age list beside them would replace the keys SOPS reads.
		if rule.Kind != yaml.MappingNode || value(rule, "<<") != nil {
			return nil, errors.New("a creation rule is an alias, is empty or uses a << merge key, which aqt-rig does not edit; write the rule for " + File + " out, or add the key there yourself")
		}
		pattern := value(rule, "path_regex")
		if pattern == nil {
			return rule, nil
		}
		matches, err := regexp.MatchString(pattern.Value, File)
		if err != nil {
			return nil, fmt.Errorf("path_regex %q: %w", pattern.Value, err)
		}
		if matches {
			return rule, nil
		}
	}
	rule := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("path_regex"), scalar(fileRule.String())}}
	rules.Content = append(rules.Content, rule)
	return rule, nil
}

// addKey adds recipient to the rule's age keys, which SOPS takes as a list or as one string
// of keys split by commas; it keeps the form the rule has.
func addKey(rule *yaml.Node, recipient string) (bool, error) {
	if value(rule, "key_groups") != nil {
		return false, errors.New("the rule for " + File + " uses key_groups, which aqt-rig does not edit; add the key there yourself")
	}
	keys := value(rule, "age")
	switch {
	case keys == nil:
		rule.Content = append(rule.Content, scalar("age"), &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{scalar(recipient)}})
		return true, nil
	case keys.Kind == yaml.ScalarNode && keys.Tag == "!!null":
		*keys = yaml.Node{Kind: yaml.SequenceNode, Anchor: keys.Anchor, Content: []*yaml.Node{scalar(recipient)}}
		return true, nil
	case keys.Kind == yaml.SequenceNode:
		if slices.ContainsFunc(keys.Content, func(key *yaml.Node) bool { return key.Value == recipient }) {
			return false, nil
		}
		keys.Content = append(keys.Content, scalar(recipient))
		return true, nil
	case keys.Kind == yaml.ScalarNode:
		var existing []string
		for key := range strings.SplitSeq(keys.Value, ",") {
			if key = strings.TrimSpace(key); key != "" {
				existing = append(existing, key)
			}
		}
		if slices.Contains(existing, recipient) {
			return false, nil
		}
		keys.Value = strings.Join(append(existing, recipient), ",")
		return true, nil
	}
	return false, errors.New("age is neither a string nor a list")
}

func value(mapping *yaml.Node, key string) *yaml.Node {
	if mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func scalar(text string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Value: text}
}
