package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func configGetCommand() *Command {
	return &Command{
		Name:    "config get",
		Summary: "Print the settings, each with the layer that set it",
		Usage:   "config get [<path>]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteConfig,
		Notes: "Prints a kb-config record per setting: key, effective value, source (default, file, env or flag) and " +
			"from (the file, variable or flag). A path such as server.url gives one setting; a section such as server " +
			"gives its settings. Layers: built-in defaults, the user's file ($KNOWLEDGEBASE_CONFIG or " +
			"$XDG_CONFIG_HOME/knowledgebase/config.yaml), --config, then KNOWLEDGEBASE_URL, KNOWLEDGEBASE_TOKEN_FILE, KNOWLEDGEBASE_COOKIE_FILE, KNOWLEDGEBASE_CACHE and " +
			"KNOWLEDGEBASE_TIMEOUT, then --server, --token-file and --cookie-file. Tokens and cookie values are never settings.",
		Run: runConfigGet,
	}
}

func configSetCommand() *Command {
	return &Command{
		Name:    "config set",
		Summary: "Set a value in the settings file",
		Usage:   "config set <path> <value>...",
		Output:  "records",
		Args:    CompleteConfig,
		Notes: "Writes the user's settings file, or the --config file when one is given, keeping its comments, its " +
			"order and its x- keys. A known setting takes one value, checked like any other layer. An x- key takes any " +
			"value; several values make a list. Token and cookie values are never set here: use knowledgebase server login " +
			"or a credential file or environment variable. " +
			"Prints the setting's record as it now is.",
		Run: runConfigSet,
	}
}

func configUnsetCommand() *Command {
	return &Command{
		Name:    "config unset",
		Summary: "Remove values from the settings file",
		Usage:   "config unset <path>...",
		Output:  "records",
		Args:    CompleteConfig,
		Notes: "Removes each path from the user's settings file, or the --config file when one is given; the lower " +
			"layer shows again. A path the file does not set is left alone. Prints each setting's record as it now is.",
		Run: runConfigUnset,
	}
}

func configRecord(s Setting) domain.ConfigValue {
	from := s.File
	if s.Source == SourceFile && s.Line > 0 {
		from = fmt.Sprintf("%s:%d", s.File, s.Line)
	}
	return domain.ConfigValue{
		Kind: domain.KindConfig, SchemaVersion: domain.SchemaVersion,
		Key: s.Key, Value: s.Value, Source: s.Source, From: from,
	}
}

func runConfigGet(c *Context) int {
	if len(c.Args) > 1 {
		return c.Usage("give one path, or none")
	}
	cfg, err := c.Config()
	if err != nil {
		return c.Fail(err)
	}
	target := cfg.UserFile
	if cfg.Overlay != "" {
		target = cfg.Overlay
	}
	found := false
	for _, s := range cfg.All() {
		if len(c.Args) == 1 && s.Key != c.Args[0] && !strings.HasPrefix(s.Key, c.Args[0]+".") {
			continue
		}
		found = true
		if c.Out.Record(configRecord(s)) != nil || c.Out.Broken() {
			break
		}
	}
	if !found {
		return c.settingProblem(target, domain.RuleExists, fmt.Sprintf("no setting %s", Clean(c.Args[0])))
	}
	return ExitOK
}

// settingProblem reports a refused setting as a problem about the settings
// file, as report names its configuration file in its own.
func (c *Context) settingProblem(file, rule, message string) int {
	c.Problem(domain.Problem{Path: file, Rule: rule, Level: domain.LevelError, Message: message})
	return ExitProblems
}

// settingPath checks a path for config set and unset: a known setting, or a
// path through an x- key, which knowledgebase keeps but never reads.
func settingPath(path string) (configKey, bool, error) {
	if k, ok := keyFor(path); ok {
		return k, false, nil
	}
	parts := strings.Split(path, ".")
	for i, part := range parts {
		if part == "" {
			break
		}
		if strings.HasPrefix(part, "x-") && (i == 0 || (i == 1 && prefixKnown(parts[0]))) {
			return configKey{path: path}, true, nil
		}
	}
	if strings.Contains(path, "token") {
		return configKey{}, false, fmt.Errorf("no setting %s: tokens are never settings; use knowledgebase server login, --token-file or KNOWLEDGEBASE_TOKEN", Clean(path))
	}
	if strings.Contains(path, "cookie") {
		return configKey{}, false, fmt.Errorf("no setting %s: cookie values are never settings; use knowledgebase server login --cookie or --cookie-file", Clean(path))
	}
	return configKey{}, false, fmt.Errorf("no setting %s (see knowledgebase config get)", Clean(path))
}

// settingsTarget loads the settings and names the file config set and
// unset write, and their problems name: the --config file when one is
// given (it may not exist yet: set creates it), else the user's file.
func (c *Context) settingsTarget() (*Config, string, error) {
	overlay := c.Flags.String("config")
	if overlay == "" {
		cfg, err := c.Config()
		if err != nil {
			return nil, "", err
		}
		return cfg, cfg.UserFile, nil
	}
	flags := map[string]string{}
	for _, name := range []string{"server", "token-file", "cookie-file"} {
		if c.Flags.Has(name) {
			flags[name] = c.Flags.String(name)
		}
	}
	base, err := LoadConfig(c.Env.getenv, "", flags)
	if err != nil {
		return nil, "", err
	}
	target := base.expand(overlay)
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		return base, target, nil
	}
	cfg, err := c.Config()
	if err != nil {
		return nil, "", err
	}
	return cfg, target, nil
}

func runConfigSet(c *Context) int {
	if len(c.Args) < 2 {
		return c.Usage("give a path and a value")
	}
	path, values := c.Args[0], c.Args[1:]
	cfg, target, err := c.settingsTarget()
	if err != nil {
		return c.Fail(err)
	}
	k, extra, err := settingPath(path)
	if err != nil {
		return c.settingProblem(target, domain.RuleExists, err.Error())
	}
	var node *yaml.Node
	if extra {
		node = valueNode(values)
	} else {
		if len(values) != 1 {
			return c.Usage("%s takes one value", path)
		}
		value := values[0]
		normal, err := cfg.validate(k, value)
		if err != nil {
			return c.settingProblem(target, domain.RuleInput, fmt.Sprintf("%s: %v", path, err))
		}
		if k.kind != kindPath {
			value = normal
		}
		node = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
		if k.kind == kindBool {
			node.Tag = "!!bool"
		}
	}
	if err := editSettings(target, func(root *yaml.Node) error {
		return setPath(root, strings.Split(path, "."), node)
	}); err != nil {
		return c.Fail(err)
	}
	return c.printSettings(path)
}

func runConfigUnset(c *Context) int {
	if len(c.Args) == 0 {
		return c.Usage("give one or more paths")
	}
	_, target, err := c.settingsTarget()
	if err != nil {
		return c.Fail(err)
	}
	for _, path := range c.Args {
		if _, _, err := settingPath(path); err != nil {
			return c.settingProblem(target, domain.RuleExists, err.Error())
		}
	}
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		return c.printSettings(c.Args...)
	}
	if err := editSettings(target, func(root *yaml.Node) error {
		for _, path := range c.Args {
			deletePath(root, strings.Split(path, "."))
		}
		return nil
	}); err != nil {
		return c.Fail(err)
	}
	return c.printSettings(c.Args...)
}

// printSettings reloads the settings and prints the named ones as they now
// are.
func (c *Context) printSettings(paths ...string) int {
	c.cfgDone = false
	cfg, err := c.Config()
	if err != nil {
		return c.Fail(err)
	}
	for _, path := range paths {
		for _, s := range cfg.All() {
			if s.Key == path || strings.HasPrefix(s.Key, path+".") {
				_ = c.Out.Record(configRecord(s))
			}
		}
	}
	return ExitOK
}

func valueNode(values []string) *yaml.Node {
	if len(values) == 1 {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: values[0]}
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, v := range values {
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v})
	}
	return seq
}

// editSettings reads a settings file into a YAML node tree, lets edit change
// it and writes it back atomically (0600, its directory 0700). Comments,
// key order and x- keys survive because only the edited nodes change. A
// settings file linked in from elsewhere, such as a dotfiles folder, is
// written where it lives, so the link stays a link.
func editSettings(path string, edit func(*yaml.Node) error) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("settings: %w", err)
	}
	doc := &yaml.Node{Kind: yaml.DocumentNode}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, doc); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	if len(doc.Content) == 0 {
		doc.Kind = yaml.DocumentNode
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s:%d: settings must be a mapping", path, root.Line)
	}
	if err := edit(root); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if len(root.Content) == 0 {
		out.Reset()
	} else if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	_ = enc.Close()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	// A temporary file of its own (mode 0600) beside the target, so two
	// runs never write the same one, renamed over the target.
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	_, werr := tmp.Write(out.Bytes())
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("settings: %w", werr)
	}
	return nil
}

// setPath sets a dotted path in a mapping, making the mappings on the way.
func setPath(root *yaml.Node, path []string, value *yaml.Node) error {
	node := root
	for i, part := range path {
		last := i == len(path)-1
		idx := -1
		for j := 0; j+1 < len(node.Content); j += 2 {
			if node.Content[j].Value == part {
				idx = j
				break
			}
		}
		if last {
			if idx >= 0 {
				old := node.Content[idx+1]
				value.LineComment, value.HeadComment, value.FootComment = old.LineComment, old.HeadComment, old.FootComment
				node.Content[idx+1] = value
			} else {
				node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: part}, value)
			}
			return nil
		}
		if idx < 0 {
			child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: part}, child)
			node = child
			continue
		}
		child := node.Content[idx+1]
		if child.Kind != yaml.MappingNode {
			return fmt.Errorf("%s is not a mapping", strings.Join(path[:i+1], "."))
		}
		node = child
	}
	return nil
}

// deletePath removes a dotted path, and any mapping it leaves empty.
func deletePath(node *yaml.Node, path []string) bool {
	for j := 0; j+1 < len(node.Content); j += 2 {
		if node.Content[j].Value != path[0] {
			continue
		}
		if len(path) == 1 {
			removePair(node, j)
			return true
		}
		child := node.Content[j+1]
		if child.Kind != yaml.MappingNode || !deletePath(child, path[1:]) {
			return false
		}
		if len(child.Content) == 0 {
			removePair(node, j)
		}
		return true
	}
	return false
}

// removePair drops the key and value at index j of a mapping. A comment
// above the key moves to the next key, or below the mapping when it was the
// last: yaml.v3 hangs a file's opening comment on the first key, and
// removing a setting must not remove the file's comments.
func removePair(node *yaml.Node, j int) {
	if head := node.Content[j].HeadComment; head != "" {
		if j+2 < len(node.Content) {
			next := node.Content[j+2]
			next.HeadComment = strings.TrimSpace(head + "\n" + next.HeadComment)
		} else {
			node.FootComment = strings.TrimSpace(node.FootComment + "\n" + head)
		}
	}
	node.Content = append(node.Content[:j], node.Content[j+2:]...)
}
