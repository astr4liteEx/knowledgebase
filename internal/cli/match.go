package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/astr4liteEx/kb/internal/api"
	"github.com/astr4liteEx/kb/internal/domain"
)

// matchMaxInput and matchMaxValues are the input limits from
// .design/06-correlation-and-matching.md.
const (
	matchMaxInput  = 16 << 20
	matchMaxValues = 100000
)

// lookupBatch is how many values one /lookup request carries; the server's
// cap is 10,000. Tests lower it.
var lookupBatch = 10000

func matchCommand() *Command {
	return &Command{
		Name:    "match",
		Summary: "Turn scanner records or values into the entries their keys point at",
		Usage: "match --key <key> --type <type> [--emit <name>] [--input records|values] [--input-field <path>] " +
			"[--dedupe] [--report-missing] [--require-all] [--quiet] [--include-pending|--published-only] [<file>...]",
		Output:   "records",
		Roles:    []string{"source"},
		Args:     CompleteFiles,
		NoTables: true,
		Flags: []Flag{
			{Name: "key", Value: "<key>", Help: "The key definition to match on", Complete: CompleteKey},
			{Name: "type", Value: "<type>", Help: "Only entries of this type", Complete: CompleteType},
			{Name: "emit", Value: "<name>", Help: "kb-entry (the record and matched values), or a type emit", Complete: CompleteEmit},
			{Name: "input", Value: "records|values", Help: "Read JSON records or bare values; detected when left out"},
			{Name: "input-field", Value: "<path>", Help: "The record member holding the value, over the key's input path"},
			{Name: "dedupe", Help: "Drop byte-identical data lines"},
			{Name: "report-missing", Help: "Emit one warning per value with no entry"},
			{Name: "require-all", Help: "Make a value with no entry an error"},
			{Name: "quiet", Help: "No missing-value summary or warnings"},
			{Name: "include-pending", Help: "Include your own pending entries, marked (the default)"},
			{Name: "published-only", Help: "Leave your own pending entries out"},
		},
		Notes: "Reads kb-entry-like JSON records, or bare values, from the files named or stdin, and looks up the " +
			"entries carrying the key. The first non-blank data line decides records (a JSON object) or values; " +
			"--input overrides. Upstream problem records pass through unchanged after the results, without affecting " +
			"this command's exit status. A value line that is a JSON scalar is decoded, so `jq .plugin_id` works without -r. " +
			"Values are normalised and checked against the key's pattern; a non-scalar member is a key problem. One " +
			"entry is emitted once, with every matching input in .inputs for an emit, in first-seen input order. " +
			"--emit kb-entry (the default) prints the entry record with a matched member listing the key values; " +
			"--emit <type emit> projects it, such as finding. Your own pending entries are included and marked, with " +
			"one warning; --published-only leaves them out. A value with no entry is quiet by default with one " +
			"summary; --report-missing makes each a warning and --require-all an error. --quiet drops the summary and " +
			"warnings, not errors. Online one lookup request carries up to 10,000 values; --offline reads the cache " +
			"and gives the same records after kb sync.",
		Run: runMatch,
	}
}

func runMatch(c *Context) int {
	if c.Flags.Bool("include-pending") && c.Flags.Bool("published-only") {
		return c.Usage("--include-pending and --published-only say opposite things")
	}
	keyName := strings.TrimSpace(c.Flags.String("key"))
	typeName := strings.TrimSpace(c.Flags.String("type"))
	if keyName == "" || typeName == "" {
		return c.Usage("--key and --type are required: there is no guessing by key name alone")
	}
	mode := c.Flags.String("input")
	switch mode {
	case "", "records", "values":
	default:
		return c.Usage("--input is records or values")
	}
	inputField := strings.TrimSpace(c.Flags.String("input-field"))
	if inputField != "" && mode == "values" {
		return c.Usage("--input-field needs records; bare values are their own value")
	}
	emitName := c.Flags.String("emit")
	if emitName == "" {
		emitName = domain.KindEntry
	}
	quiet := c.Flags.Bool("quiet")

	s, code := c.source()
	if s == nil {
		return code
	}
	defer s.close()
	if code != ExitOK {
		return code
	}
	s.publishedOnly = c.Flags.Bool("published-only")

	keyDef, p, err := s.keyDef(keyName)
	if err != nil {
		return c.Report(err)
	}
	if p != nil {
		c.Problem(*p)
		return ExitProblems
	}
	typ, p, err := s.typeDef(typeName)
	if err != nil {
		return c.Report(err)
	}
	if p != nil {
		c.Problem(*p)
		return ExitProblems
	}
	var emit *domain.Emit
	emitUsesInputs := false
	if emitName != domain.KindEntry {
		for i := range typ.Emits {
			if typ.Emits[i].Name == emitName {
				emit = &typ.Emits[i]
				break
			}
		}
		if emit == nil {
			c.Problem(domain.Problem{Path: s.where(), Rule: domain.RuleRender, Level: domain.LevelError,
				Message: fmt.Sprintf("type %q has no emit %q", typeName, emitName)})
			return ExitProblems
		}
		emitUsesInputs = strings.Contains(emit.Template, ".input")
	}
	if inputField == "" {
		inputField = keyDef.Input
	}

	groups, failed, code := c.readMatchInputs(mode, inputField, keyDef)
	if code != ExitOK {
		return code
	}
	values := make([]string, 0, len(groups))
	for _, group := range groups {
		values = append(values, group.value)
	}

	var matches map[string][]*domain.Entry
	if s.offline {
		if matches, err = s.cache.Lookup(c.Ctx, keyName, values, typeName); err != nil {
			return c.Fail(err)
		}
	} else {
		if matches, err = c.matchLookup(s, keyName, typeName, values); err != nil {
			return c.Report(err)
		}
		s.keepLookup(matches)
	}
	var pending []*domain.Entry
	if !s.publishedOnly {
		matches, pending = c.mergeMatchOverlay(s, keyName, typeName, values, matches)
	}
	entries := buildEntryMatches(groups, matches, keyName)

	emitFailed, bareInputs := c.emitMatch(s, typ, emit, emitName, entries)
	if emitUsesInputs && bareInputs && !quiet {
		c.Diag.Notef("the inputs are bare values, so targets and other record context are empty; pipe full records for context")
	}
	if !quiet && len(pending) > 0 {
		c.warnPending(pending)
	}
	missingFailed := c.reportMatchMissing(groups, matches, typeName, keyName, quiet)
	if failed || emitFailed || missingFailed {
		return ExitProblems
	}
	return ExitOK
}

// matchGroup is one normalised key value and every input that carried it.
type matchGroup struct {
	value  string
	inputs []any
	path   string
	line   int
}

// readMatchInputs reads every input source, extracts and normalises the key
// values, and groups them in first-seen order. failed means some inputs were
// skipped with an error; code is non-zero when the run cannot go on.
func (c *Context) readMatchInputs(forced, field string, keyDef *domain.KeyDef) ([]*matchGroup, bool, int) {
	inputs := c.Args
	if len(inputs) == 0 {
		if c.Env.StdinTTY {
			return nil, false, c.Usage("no input: name a file, or pipe records in")
		}
		inputs = []string{"-"}
	}
	if countOf(inputs, "-") > 1 {
		return nil, false, c.Usage("- (stdin) may be given once")
	}
	var groups []*matchGroup
	byValue := map[string]*matchGroup{}
	seen := map[string]bool{}
	failed := false
	total := 0
	for _, name := range inputs {
		var reader io.Reader = c.Env.Stdin
		if name != "-" {
			f, err := os.Open(name)
			if err != nil {
				c.Problem(domain.Problem{Path: name, Rule: domain.RuleInput, Level: domain.LevelError, Message: err.Error()})
				failed = true
				continue
			}
			defer f.Close()
			reader = f
		}
		lines, err := readMatchLines(reader, &total)
		if err != nil {
			if errors.Is(err, errMatchInputTooLarge) || errors.Is(err, errMatchLineTooLong) {
				c.Problem(domain.Problem{Path: name, Rule: domain.RuleLimit, Level: domain.LevelError,
					Message: "the input is larger than 16 MiB"})
				return nil, true, ExitProblems
			}
			c.Problem(domain.Problem{Path: name, Rule: domain.RuleInput, Level: domain.LevelError, Message: err.Error()})
			failed = true
			continue
		}
		records := forced == "records"
		if forced == "" {
			records = firstLineIsRecord(lines)
		}
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			var record map[string]any
			var recordErr error
			if records || strings.HasPrefix(trimmed, "{") {
				record, recordErr = decodeMatchRecord(line)
				if recordErr == nil && record["kind"] == domain.KindProblem {
					c.Out.queueRaw([]byte(line))
					continue
				}
			}
			if c.Flags.Bool("dedupe") {
				if seen[line] {
					continue
				}
				seen[line] = true
			}
			var value string
			var input any
			if records {
				if field == "" {
					c.Problem(domain.Problem{Path: name, Line: i + 1, Rule: domain.RuleKey, Level: domain.LevelError,
						Message: fmt.Sprintf("key %q has no input path; pass --input-field for records", keyDef.Name)})
					return nil, true, ExitProblems
				}
				if recordErr != nil {
					c.Problem(domain.Problem{Path: name, Line: i + 1, Rule: domain.RuleInput, Level: domain.LevelError, Message: recordErr.Error()})
					failed = true
					continue
				}
				raw, ok := lookupPath(record, field)
				if !ok || raw == nil {
					c.matchEmpty(name, i+1, field, keyDef)
					continue
				}
				text, nonScalar := matchScalar(raw)
				if nonScalar {
					c.matchNonScalar(name, i+1, field, raw)
					failed = true
					continue
				}
				if text == "" {
					c.matchEmpty(name, i+1, field, keyDef)
					continue
				}
				value, input = text, record
			} else {
				text, inputValue, nonScalar := c.matchValueLine(line)
				if nonScalar {
					c.matchNonScalar(name, i+1, "", inputValue)
					failed = true
					continue
				}
				if text == "" {
					c.matchEmpty(name, i+1, "", keyDef)
					continue
				}
				value, input = text, text
			}
			normal := domain.NormalizeKeyValue(keyDef, value)
			if normal == "" {
				c.matchEmpty(name, i+1, field, keyDef)
				continue
			}
			normal, problems := domain.ValidateKeyValue(keyDef, value)
			if problems.HasErrors() {
				for _, problem := range problems {
					problem.Path, problem.Line = name, i+1
					c.Problem(problem)
				}
				failed = true
				continue
			}
			group := byValue[normal]
			if group == nil {
				if len(groups) >= matchMaxValues {
					c.Problem(domain.Problem{Path: name, Line: i + 1, Rule: domain.RuleLimit, Level: domain.LevelError,
						Message: fmt.Sprintf("more than %d distinct values", matchMaxValues)})
					return nil, true, ExitProblems
				}
				group = &matchGroup{value: normal, path: name, line: i + 1}
				byValue[normal] = group
				groups = append(groups, group)
			}
			group.inputs = append(group.inputs, input)
		}
	}
	return groups, failed, ExitOK
}

// firstLineIsRecord applies the input rule to the first non-blank data line:
// `{` means JSON Lines records, anything else values. Problems pass through
// and do not determine the data's input mode.
func firstLineIsRecord(lines []string) bool {
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "{") {
			record, err := decodeMatchRecord(line)
			if err == nil && record["kind"] == domain.KindProblem {
				continue
			}
			return true
		}
		return false
	}
	return false
}

// matchValueLine turns one bare-values line into its text and .inputs value.
// A complete JSON scalar is decoded; an object or array is a key problem; a
// line that is not JSON is the value itself.
func (c *Context) matchValueLine(line string) (text string, input any, nonScalar bool) {
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(line)))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err == nil {
		var extra any
		if err := dec.Decode(&extra); errors.Is(err, io.EOF) {
			if text, nonScalar = matchScalar(value); nonScalar {
				return "", value, true
			}
			return text, text, false
		}
	}
	return line, line, false
}

// matchScalar turns a JSON value into the text a key sees. nonScalar is true
// for an array or object.
func matchScalar(value any) (text string, nonScalar bool) {
	switch v := value.(type) {
	case nil:
		return "", false
	case string:
		return v, false
	case json.Number:
		return v.String(), false
	case bool:
		if v {
			return "true", false
		}
		return "false", false
	case float64:
		return fmt.Sprint(v), false
	case []any, map[string]any:
		return "", true
	default:
		return fmt.Sprint(v), false
	}
}

func (c *Context) matchEmpty(name string, line int, field string, keyDef *domain.KeyDef) {
	message := "the value is empty; skipped"
	if field != "" {
		message = fmt.Sprintf("no %s value at %q; skipped", keyDef.Name, field)
	}
	c.Problem(domain.Problem{Path: name, Line: line, Rule: domain.RuleKey, Level: domain.LevelWarning, Message: message})
}

func (c *Context) matchNonScalar(name string, line int, field string, value any) {
	kind := "an object"
	if _, ok := value.([]any); ok {
		kind = "an array"
	}
	message := fmt.Sprintf("the value is %s; explode it with jq first", kind)
	if field != "" {
		message = fmt.Sprintf("the value at %q is %s; explode it with jq first", field, kind)
	}
	c.Problem(domain.Problem{Path: name, Line: line, Rule: domain.RuleKey, Level: domain.LevelError, Message: message})
}

// decodeMatchRecord decodes one line as a JSON object with numbers kept as
// their written form.
func decodeMatchRecord(line string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var record map[string]any
	if err := dec.Decode(&record); err != nil {
		return nil, fmt.Errorf("not a JSON object: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after the JSON object")
	}
	if record == nil {
		return nil, errors.New("the JSON value is not an object")
	}
	return record, nil
}

// lookupPath follows a dotted path through JSON objects.
func lookupPath(value any, path string) (any, bool) {
	current := value
	for _, part := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[part]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

var (
	errMatchInputTooLarge = errors.New("match input is too large")
	errMatchLineTooLong   = errors.New("match input line is too long")
)

// readMatchLines reads a source's lines and counts them against the 16 MiB
// input cap. A line over the cap stops the read.
func readMatchLines(r io.Reader, total *int) ([]string, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), matchMaxInput)
	var lines []string
	for scanner.Scan() {
		line := scanner.Text()
		*total += len(line) + 1
		if *total > matchMaxInput {
			return nil, errMatchInputTooLarge
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return nil, errMatchLineTooLong
		}
		return nil, err
	}
	return lines, nil
}

// matchLookup asks the server for the entries carrying each value, in
// batches of lookupBatch.
func (c *Context) matchLookup(s *source, keyName, typeName string, values []string) (map[string][]*domain.Entry, error) {
	out := make(map[string][]*domain.Entry, len(values))
	batch := lookupBatch
	if batch <= 0 {
		batch = 10000
	}
	for start := 0; start < len(values); start += batch {
		end := start + batch
		if end > len(values) {
			end = len(values)
		}
		var resp api.LookupResponse
		body := api.LookupRequest{Key: keyName, Type: typeName, Values: values[start:end]}
		if err := s.api.Post(c.Ctx, "/lookup", body, &resp); err != nil {
			return nil, err
		}
		for _, match := range resp.Matches {
			for i := range match.Entries {
				entry := match.Entries[i]
				out[match.Value] = append(out[match.Value], &entry)
			}
		}
	}
	return out, nil
}

// keepLookup writes the published entries an online lookup returned through
// to the cache, so an offline match finds them later.
func (s *source) keepLookup(matches map[string][]*domain.Entry) {
	if s.offline {
		return
	}
	seen := map[string]bool{}
	var entries []*domain.Entry
	for _, list := range matches {
		for _, entry := range list {
			if seen[entry.ID] {
				continue
			}
			seen[entry.ID] = true
			entries = append(entries, entry)
		}
	}
	s.keepEntries(entries)
}

// mergeMatchOverlay applies the client's own open changes to the published
// lookup: a pending set replaces or re-keys an entry, a pending add joins a
// value, and a pending remove drops it. It returns the pending views that
// matched, for the one warning.
func (c *Context) mergeMatchOverlay(s *source, keyName, typeName string, values []string, published map[string][]*domain.Entry) (map[string][]*domain.Entry, []*domain.Entry) {
	overlay := s.pending()
	if overlay == nil {
		return published, nil
	}
	wanted := make(map[string]bool, len(values))
	for _, value := range values {
		wanted[value] = true
	}
	out := make(map[string][]*domain.Entry, len(published))
	seen := map[string]map[string]bool{}
	add := func(value string, entry *domain.Entry) {
		if !wanted[value] {
			return
		}
		if seen[value] == nil {
			seen[value] = map[string]bool{}
		}
		if seen[value][entry.ID] {
			return
		}
		seen[value][entry.ID] = true
		out[value] = append(out[value], entry)
	}
	byID := make(map[string]*domain.Entry)
	for value, entries := range published {
		for _, entry := range entries {
			byID[entry.ID] = entry
			view, visible := overlay.Apply(entry)
			if !visible || !containsValue(view.Keys[keyName], value) {
				continue
			}
			add(value, view)
		}
	}
	var pending []*domain.Entry
	pendingSeen := map[string]bool{}
	for _, id := range overlay.PendingIDs() {
		var view *domain.Entry
		switch overlay.Kind(id) {
		case domain.OpAdd:
			view, _ = overlay.Add(id)
		case domain.OpSet:
			if before := byID[id]; before != nil {
				view, _ = overlay.Apply(before)
			} else if entry, p, err := s.entry(id); err == nil && p == nil {
				view = entry
			}
		default:
			continue
		}
		if view == nil || view.Type != typeName {
			continue
		}
		added := false
		for _, value := range view.Keys[keyName] {
			if wanted[value] {
				add(value, view)
				added = true
			}
		}
		if added && !pendingSeen[id] {
			pendingSeen[id] = true
			pending = append(pending, view)
		}
	}
	for value, entries := range out {
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Slug != entries[j].Slug {
				return entries[i].Slug < entries[j].Slug
			}
			return entries[i].ID < entries[j].ID
		})
		out[value] = entries
	}
	return out, pending
}

func containsValue(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// matchEntry is one entry to emit and every input group it matched.
type matchEntry struct {
	entry  *domain.Entry
	values []string
	inputs []any
}

// buildEntryMatches orders entries by the first group they appear in, then
// slug, and gives each every matching group's inputs.
func buildEntryMatches(groups []*matchGroup, matches map[string][]*domain.Entry, keyName string) []*matchEntry {
	emitted := map[string]bool{}
	order := make(map[string]int, len(groups))
	byValue := make(map[string]*matchGroup, len(groups))
	for i, group := range groups {
		order[group.value] = i
		byValue[group.value] = group
	}
	type matchedGroup struct {
		order int
		group *matchGroup
	}
	var out []*matchEntry
	for _, group := range groups {
		for _, entry := range matches[group.value] {
			if emitted[entry.ID] {
				continue
			}
			emitted[entry.ID] = true
			match := &matchEntry{entry: entry}
			var matched []matchedGroup
			for _, value := range entry.Keys[keyName] {
				g, ok := byValue[value]
				if !ok {
					continue
				}
				matched = append(matched, matchedGroup{order: order[value], group: g})
			}
			sort.Slice(matched, func(i, j int) bool { return matched[i].order < matched[j].order })
			for _, item := range matched {
				match.values = append(match.values, item.group.value)
				match.inputs = append(match.inputs, item.group.inputs...)
			}
			out = append(out, match)
		}
	}
	return out
}

// emitMatch prints each entry, as the record with matched values or through
// the type's emit. bareInputs says every input was a bare value, for the
// note a host-reading emit needs.
func (c *Context) emitMatch(s *source, typ *domain.Type, emit *domain.Emit, emitName string, matches []*matchEntry) (failed bool, bareInputs bool) {
	if emitName == domain.KindEntry {
		for _, match := range matches {
			if c.Out.Record(matchEntryRecord(match)) != nil || c.Out.Broken() {
				break
			}
		}
		return false, false
	}
	bareInputs = true
	for _, match := range matches {
		for _, input := range match.inputs {
			if _, ok := input.(map[string]any); ok {
				bareInputs = false
			}
		}
	}
	entries := make([]*domain.Entry, 0, len(matches))
	for _, match := range matches {
		entries = append(entries, match.entry)
	}
	w, kept, problems, err := s.world(entries, usesLinks(emit.Template))
	if err != nil {
		c.Diag.Errorf("%v", err)
		return true, bareInputs
	}
	have := make(map[string]bool, len(kept))
	for _, entry := range kept {
		have[entry.ID] = true
	}
	for _, problem := range problems {
		if problem.Path == "" || problem.Path == "-" {
			problem.Path = s.where()
		}
		c.Problem(*problem)
		failed = true
	}
	engine := c.engine()
	for _, match := range matches {
		if !have[match.entry.ID] {
			continue
		}
		line, p := engine.Emit(c.Ctx, w, typ, match.entry, emitName, match.inputs)
		if p.HasErrors() {
			for _, problem := range p {
				if problem.Path == "" || problem.Path == "-" {
					problem.Path = s.where()
				}
				c.Problem(problem)
			}
			failed = true
			continue
		}
		if c.Out.Raw([]byte(line)) != nil || c.Out.Broken() {
			break
		}
	}
	return failed, bareInputs
}

// matchEntryRecord is the entry with the matched key values and a pending
// flag where relevant. It does not change the entry itself.
func matchEntryRecord(match *matchEntry) *domain.Entry {
	out := entryCopy(match.entry)
	if out == nil {
		return nil
	}
	if out.Extra == nil {
		out.Extra = map[string]json.RawMessage{}
	}
	if values, err := json.Marshal(match.values); err == nil {
		out.Extra["matched"] = values
	}
	if out.Status == domain.StatusPending {
		out.Extra["pending"] = json.RawMessage("true")
	}
	return out
}

// reportMatchMissing prints the quiet summary or the requested problems for
// values that matched nothing. It returns true when --require-all makes them
// errors.
func (c *Context) reportMatchMissing(groups []*matchGroup, matches map[string][]*domain.Entry, typeName, keyName string, quiet bool) bool {
	var missing []*matchGroup
	for _, group := range groups {
		if len(matches[group.value]) == 0 {
			missing = append(missing, group)
		}
	}
	if len(missing) == 0 {
		return false
	}
	if c.Flags.Bool("require-all") {
		for _, group := range missing {
			c.Problem(domain.Problem{Path: group.path, Line: group.line, Rule: "no-entry", Level: domain.LevelError,
				Message: fmt.Sprintf("no %s for %s %s", typeName, keyName, group.value)})
		}
		return true
	}
	if quiet {
		return false
	}
	if c.Flags.Bool("report-missing") {
		for _, group := range missing {
			c.Problem(domain.Problem{Path: group.path, Line: group.line, Rule: "no-entry", Level: domain.LevelWarning,
				Message: fmt.Sprintf("no %s for %s %s", typeName, keyName, group.value)})
		}
		return false
	}
	c.Diag.Notef("%d %s had no entry", len(missing), plural(len(missing), "value"))
	return false
}
