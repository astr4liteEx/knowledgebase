package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/ktr0731/go-fuzzyfinder"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// The Picker seam keeps the selection interaction behind one small interface:
// go-fuzzyfinder in a real terminal, a line menu when it cannot start, and a
// fake in tests. The command owns the entries, labels and preview text; a
// picker returns indexes into the items it was given.
type Picker interface {
	Choose(ctx context.Context, env *Env, items []pickItem, opts pickOptions) ([]int, error)
}

// pickItem is one selectable row. Label is one safe line; Search is the text
// the line fallback filters on; Preview is called only for the focused row.
type pickItem struct {
	Label   string
	Search  string
	Preview func(width, height int) string
}

// pickOptions carries the mode and the line menu's width.
type pickOptions struct {
	Multi  bool
	Header string
	Width  int
}

const pickPageSize = 10

var (
	errPickAbort       = errors.New("selection cancelled")
	errPickUnavailable = errors.New("picker unavailable")
)

// defaultPicker prefers the embedded fuzzy finder on a terminal and falls
// back to the line menu when the terminal library cannot start. Setting
// KNOWLEDGEBASE_PICKER=line or =fuzzy selects one explicitly.
type defaultPicker struct{}

func (defaultPicker) Choose(ctx context.Context, env *Env, items []pickItem, opts pickOptions) ([]int, error) {
	switch strings.ToLower(strings.TrimSpace(env.getenv("KNOWLEDGEBASE_PICKER"))) {
	case "line":
		return linePicker{}.Choose(ctx, env, items, opts)
	case "fuzzy":
		return fuzzyPicker{}.Choose(ctx, env, items, opts)
	}
	if !env.StdinTTY || !env.StderrTTY || env.getenv("TERM") == "dumb" {
		return linePicker{}.Choose(ctx, env, items, opts)
	}
	indexes, err := fuzzyPicker{}.Choose(ctx, env, items, opts)
	if err == nil || errors.Is(err, errPickAbort) {
		return indexes, err
	}
	if errors.Is(err, errPickUnavailable) {
		fmt.Fprintln(env.Stderr, "knowledgebase: fuzzy picker unavailable; using the line picker")
		return linePicker{}.Choose(ctx, env, items, opts)
	}
	return nil, err
}

// fuzzyPicker is the embedded go-fuzzyfinder UI: Find for one, FindMulti for
// several, with a preview of the focused row.
type fuzzyPicker struct{}

func (fuzzyPicker) Choose(ctx context.Context, env *Env, items []pickItem, opts pickOptions) ([]int, error) {
	indexes := make([]int, len(items))
	for i := range indexes {
		indexes[i] = i
	}
	itemFunc := func(i int) string { return items[i].Label }
	options := []fuzzyfinder.Option{fuzzyfinder.WithContext(ctx)}
	if opts.Header != "" {
		options = append(options, fuzzyfinder.WithHeader(opts.Header))
	}
	options = append(options, fuzzyfinder.WithPreviewWindow(func(i, width, height int) string {
		if i < 0 || i >= len(items) || items[i].Preview == nil {
			return ""
		}
		return items[i].Preview(width, height)
	}))
	if opts.Multi {
		chosen, err := fuzzyfinder.FindMulti(indexes, itemFunc, options...)
		return chosen, mapPickError(err)
	}
	chosen, err := fuzzyfinder.Find(indexes, itemFunc, options...)
	if err != nil {
		return nil, mapPickError(err)
	}
	return []int{chosen}, nil
}

// mapPickError separates a user cancel from a terminal the library could not
// start; only the latter is a reason to fall back to the line menu.
func mapPickError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fuzzyfinder.ErrAbort):
		return errPickAbort
	case strings.Contains(err.Error(), "failed to initialize the fuzzy finder"):
		return fmt.Errorf("%w: %v", errPickUnavailable, err)
	default:
		return err
	}
}

// linePicker is the fallback menu: numbered entries on stderr, filtered with
// /text, previewed with v <n>, and paged ten at a time. In multi mode a
// number toggles, a marks every match, c clears and an empty line confirms.
type linePicker struct{}

func (linePicker) Choose(ctx context.Context, env *Env, items []pickItem, opts pickOptions) ([]int, error) {
	return chooseLine(ctx, env.Stdin, env.Stderr, opts.Width, items, opts)
}

func chooseLine(ctx context.Context, in io.Reader, out io.Writer, width int, items []pickItem, opts pickOptions) ([]int, error) {
	reader := bufio.NewScanner(in)
	reader.Buffer(make([]byte, 1024), 4096)
	matched := make([]int, 0, len(items))
	for i := range items {
		matched = append(matched, i)
	}
	page := 0
	marked := map[int]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start := page * pickPageSize
		end := min(start+pickPageSize, len(matched))
		if len(matched) == 0 {
			fmt.Fprintln(out, "\nNo entries match. Enter / to clear the filter.")
		} else {
			line := fmt.Sprintf("\nEntries %d–%d of %d", start+1, end, len(matched))
			if opts.Multi {
				line += fmt.Sprintf(" · %d selected", len(marked))
			}
			fmt.Fprintln(out, line+":")
			for i := start; i < end; i++ {
				fmt.Fprintln(out, lineItem(i, items[matched[i]], opts.Multi && marked[matched[i]], width, opts.Multi))
			}
		}
		if opts.Multi {
			fmt.Fprint(out, "Number toggles, /text filters, v <n> previews, a all, c clear, n/p pages, q cancels, enter confirms: ")
		} else {
			fmt.Fprint(out, "Number to choose, /text filters, v <n> previews, n/p pages, q cancels: ")
		}
		if !reader.Scan() {
			if err := reader.Err(); err != nil {
				return nil, fmt.Errorf("read picker input: %w", err)
			}
			return nil, errPickAbort
		}
		answer := strings.TrimSpace(reader.Text())
		switch {
		case answer == "q":
			return nil, errPickAbort
		case answer == "n":
			if end < len(matched) {
				page++
			}
		case answer == "p":
			if page > 0 {
				page--
			}
		case strings.HasPrefix(answer, "/"):
			matched = filterPickIndexes(items, strings.TrimSpace(answer[1:]))
			page = 0
		case strings.HasPrefix(answer, "v "):
			n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(answer, "v ")))
			if err == nil && n > start && n <= end {
				showPreview(out, width, items[matched[n-1]], n)
			} else {
				fmt.Fprintln(out, "Choose a number on this page to preview.")
			}
		case answer == "a" && opts.Multi:
			for _, index := range matched {
				marked[index] = true
			}
		case answer == "c" && opts.Multi:
			marked = map[int]bool{}
		case answer == "" && opts.Multi:
			if len(marked) == 0 {
				fmt.Fprintln(out, "nothing selected")
				continue
			}
			return sortedMarks(marked), nil
		default:
			n, err := strconv.Atoi(answer)
			if err != nil || n <= start || n > end {
				fmt.Fprintln(out, "Choose a number on this page, or use /text, v <n>, n, p or q.")
				continue
			}
			index := matched[n-1]
			if opts.Multi {
				marked[index] = !marked[index]
				continue
			}
			return []int{index}, nil
		}
	}
}

func lineItem(number int, item pickItem, marked bool, width int, multi bool) string {
	prefix := fmt.Sprintf("%d.", number+1)
	if multi {
		if marked {
			prefix += " [x]"
		} else {
			prefix += " [ ]"
		}
	}
	line := prefix + " " + Clean(item.Label)
	if width > 0 {
		line = cut(line, width)
	}
	return line
}

func sortedMarks(marked map[int]bool) []int {
	out := make([]int, 0, len(marked))
	for i, on := range marked {
		if on {
			out = append(out, i)
		}
	}
	sort.Ints(out)
	return out
}

// filterPickIndexes matches every word against the item's searchable text, as
// the old menu matched every word over its visible identity, summary, tags
// and keys.
func filterPickIndexes(items []pickItem, query string) []int {
	words := strings.Fields(strings.ToLower(query))
	matches := make([]int, 0, len(items))
	if len(words) == 0 {
		for i := range items {
			matches = append(matches, i)
		}
		return matches
	}
	for i, item := range items {
		haystack := strings.ToLower(item.Search)
		if haystack == "" {
			haystack = strings.ToLower(item.Label)
		}
		matched := true
		for _, word := range words {
			if !strings.Contains(haystack, word) {
				matched = false
				break
			}
		}
		if matched {
			matches = append(matches, i)
		}
	}
	return matches
}

// showPreview prints a preview to stderr, one safe line at a time, and never
// to stdout. The caller's preview may contain newlines; each line is cleaned
// and cut here so the menu cannot be driven by entry text.
func showPreview(out io.Writer, width int, item pickItem, number int) {
	fmt.Fprintf(out, "\nPreview %d: %s\n", number, Clean(item.Label))
	if item.Preview == nil {
		return
	}
	preview := item.Preview(width, 20)
	for _, line := range strings.Split(strings.TrimRight(preview, "\n"), "\n") {
		line = Clean(line)
		if width > 0 {
			line = cut(line, width)
		}
		fmt.Fprintln(out, line)
	}
	fmt.Fprintln(out)
}

// pickEntry is the single-select compatibility wrapper the old tests use.
func pickEntry(in io.Reader, out io.Writer, entries []*domain.Entry, width int) (*domain.Entry, error) {
	items := make([]pickItem, len(entries))
	for i := range entries {
		items[i] = pickItemFor(entries[i])
	}
	idx, err := chooseLine(context.Background(), in, out, width, items, pickOptions{Width: width})
	if err != nil || len(idx) == 0 {
		return nil, err
	}
	return entries[idx[0]], nil
}
