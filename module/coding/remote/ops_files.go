package remote

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
)

// ---- read -------------------------------------------------------------------------------------

type readArgs struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
	Limit  int64  `json:"limit"`
}

type readResult struct {
	Path       string `json:"path"`
	Version    string `json:"version"`
	Lines      string `json:"lines"`
	TotalLines int64  `json:"total_lines"`
	Cut        bool   `json:"cut"`
	NextOffset int64  `json:"next_offset"`
	Content    string `json:"content"`
}

func (r *run) read() (engine.Reply, error) {
	var a readArgs
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	if ref, ok := strings.CutPrefix(a.Path, engine.ArtifactPrefix); ok {
		return r.readStored(ref, a)
	}
	args := map[string]any{"path": a.Path}
	if a.Offset > 0 {
		args["offset"] = a.Offset
	}
	if a.Limit > 0 {
		args["limit"] = a.Limit
	}
	res, err := r.invoke("read", args, false, false)
	if err != nil {
		if isDirectoryRefusal(err) {
			return r.readDirectory(a.Path)
		}
		return engine.Reply{}, err
	}
	var d readResult
	if err := into("read", res, readForm, &d); err != nil {
		return engine.Reply{}, err
	}
	from, to := linesRange(d.Lines)
	var text string
	switch {
	case d.TotalLines == 0:
		text = "(the file is empty)\n"
	default:
		text = d.Content
		if d.Cut {
			text += fmt.Sprintf("[showing lines %d-%d of %d; continue with offset=%d]\n", from, to, d.TotalLines, d.NextOffset)
		}
	}
	result := map[string]any{"path": d.Path, "text": text, "lines": d.TotalLines, "from": from, "to": to}
	if d.Cut {
		result["next"] = d.NextOffset
	}
	return engine.Reply{
		Result: mustJSON(result),
		Fact:   &engine.Fact{Kind: engine.FactRead, Body: mustJSON(map[string]any{"path": d.Path, "hash": d.Version, "from": from, "to": to, "lines": d.TotalLines})},
		State:  engine.StateDelta{Shown: map[string]string{d.Path: d.Version}},
	}, nil
}

// isDirectoryRefusal says read was refused because the path is a directory:
// the daemon's req.invalid.params whose reason says so (a directory is not
// read, it is listed).
func isDirectoryRefusal(err error) bool {
	e := domain.As(err)
	return e != nil && e.Code == "req.invalid.params" && strings.Contains(e.Reason, " is a directory, and read takes a file")
}

// readDirectory answers a read of a directory as the engine does, with the
// directory's entries (its listing, one level).
func (r *run) readDirectory(path string) (engine.Reply, error) {
	res, err := r.invoke("list", map[string]any{"path": path, "depth": 1}, false, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d listResult
	if err := into("list", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	rel := strings.TrimSuffix(d.Path, "/")
	var b strings.Builder
	fmt.Fprintf(&b, "%s/ (a directory; list shows its tree)\n", rel)
	for _, e := range d.Entries {
		name := e.Path[strings.LastIndex(e.Path, "/")+1:]
		if e.Kind == "dir" {
			fmt.Fprintf(&b, "%s/\n", name)
		} else {
			fmt.Fprintf(&b, "%s (%d bytes)\n", name, e.Size)
		}
	}
	if len(d.Entries) == 0 {
		b.WriteString("(empty)\n")
	}
	return engine.Reply{Result: mustJSON(map[string]any{"path": rel, "text": b.String()})}, nil
}

// linesRange reads the daemon's "first-last".
func linesRange(s string) (from, to int64) {
	a, b, _ := strings.Cut(s, "-")
	from, _ = strconv.ParseInt(a, 10, 64)
	to, _ = strconv.ParseInt(b, 10, 64)
	return from, to
}

// readStored reads what a command's output was kept as: the engine names it
// artifact:<ref>, and on a remote workspace the ref is the process whose whole
// output the daemon keeps. Its lines are numbered and paged as a file's.
func (r *run) readStored(ref string, a readArgs) (engine.Reply, error) {
	const readLines = 2000
	from, limit := int(a.Offset), int(a.Limit)
	if from == 0 {
		from = 1
	}
	if limit == 0 {
		limit = readLines
	}
	name := engine.ArtifactPrefix + ref
	kept, err := r.readKept(ref, from-1+limit)
	if err != nil {
		if e := domain.As(err); e != nil && strings.HasPrefix(e.Code, "not_found.process") {
			return engine.Reply{}, domain.New("not_found.artifact", "this workspace keeps no stored output "+ref).WithRetryable(false)
		}
		return engine.Reply{}, err
	}
	ls := kept.lines
	if !kept.complete && len(ls) < from-1+limit {
		return engine.Reply{}, scanRefusal(fmt.Sprintf("the range from line %d", from))
	}
	if len(ls) == 0 {
		return engine.Reply{Result: mustJSON(map[string]any{"path": name, "text": "(the file is empty)\n", "lines": 0, "from": 0, "to": 0})}, nil
	}
	if from > len(ls) {
		return engine.Reply{}, domain.Invalid(fmt.Sprintf("offset %d is past the end: %s has %d lines; read from an offset of 1 to %d", from, name, len(ls), len(ls)),
			domain.FieldDetail("offset", "max", strconv.Itoa(len(ls))))
	}
	text, first, to := numbered(ls, from, limit)
	result := map[string]any{"path": name, "from": first, "to": to}
	if kept.complete {
		result["lines"] = len(ls)
	}
	if to < len(ls) || !kept.complete {
		result["next"] = to + 1
		text += fmt.Sprintf("[showing lines %d-%d; continue with offset=%d]\n", first, to, to+1)
	}
	if kept.dropped > 0 {
		text += fmt.Sprintf("[the first %d bytes of the output are no longer kept]\n", kept.dropped)
	}
	result["text"] = text
	return engine.Reply{Result: mustJSON(result)}, nil
}

// ---- write ------------------------------------------------------------------------------------

type changedFile struct {
	Path    string `json:"path"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Op      string `json:"op"`
	MovedTo string `json:"moved_to"`
}

func (r *run) write() (engine.Reply, error) {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Shown   string `json:"shown"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	args := map[string]any{"path": a.Path, "content": a.Content}
	if a.Shown != "" {
		args["version"] = version(a.Shown)
	}
	res, err := r.invoke("write", args, true, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Path    string        `json:"path"`
		Version string        `json:"version"`
		Bytes   int64         `json:"bytes"`
		Lines   int64         `json:"lines"`
		Files   []changedFile `json:"files"`
	}
	if err := into("write", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	before := ""
	for _, f := range d.Files {
		if f.Path == d.Path {
			before = unabsent(f.Before)
		}
	}
	created := before == ""
	body := map[string]any{"path": d.Path, "before": before, "after": d.Version, "bytes": d.Bytes, "lines": d.Lines, "created": created}
	if created {
		// a file made whole: its lines are the lines added, none removed
		body["added"], body["removed"] = d.Lines, 0
	} else {
		noDiff(body)
	}
	text := fmt.Sprintf("wrote %s (%d bytes, %d lines)", d.Path, d.Bytes, d.Lines)
	if repeated(res) {
		text = fmt.Sprintf("wrote %s (%d bytes, %d lines; already written: a repeated call)", d.Path, d.Bytes, d.Lines)
		body["repeated"] = true
	}
	return engine.Reply{
		Result: mustJSON(map[string]any{"path": d.Path, "text": text, "bytes": d.Bytes, "lines": d.Lines}),
		Fact:   &engine.Fact{Kind: engine.FactWrite, Body: mustJSON(body)},
		State:  engine.StateDelta{Dirty: yes(true), Shown: map[string]string{d.Path: d.Version}},
	}, nil
}

// ---- edit -------------------------------------------------------------------------------------

type editItem struct {
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all"`
}

func (r *run) edit() (engine.Reply, error) {
	var a struct {
		Path string `json:"path"`
		editItem
		Edits []editItem `json:"edits"`
		Shown string     `json:"shown"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	multi := len(a.Edits) > 0
	items := a.Edits
	if multi {
		if a.OldString != "" || a.NewString != "" {
			return engine.Reply{}, domain.Invalid("give old_string and new_string, or edits, not both", domain.FieldDetail("edits", "conflict", "one form"))
		}
	} else {
		items = []editItem{a.editItem}
	}
	edits := make([]map[string]any, len(items))
	for i, e := range items {
		edits[i] = map[string]any{"old": e.OldString, "new": e.NewString, "replace_all": e.ReplaceAll}
	}
	args := map[string]any{"path": a.Path, "edits": edits}
	if a.Shown != "" {
		args["version"] = version(a.Shown)
	}
	res, err := r.invoke("edit", args, true, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Path    string        `json:"path"`
		Version string        `json:"version"`
		Files   []changedFile `json:"files"`
		Edits   []struct {
			Status string `json:"status"`
			Line   int64  `json:"line"`
			Reason string `json:"reason"`
		} `json:"edits"`
		Region  string `json:"region"`
		Drifted *bool  `json:"drifted"`
	}
	if err := into("edit", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	before := ""
	for _, f := range d.Files {
		if f.Path == d.Path {
			before = unabsent(f.Before)
		}
	}
	outcomes := make([]map[string]any, len(d.Edits))
	applied := 0
	for i, e := range d.Edits {
		o := map[string]any{"index": i, "status": e.Status}
		if e.Line > 0 {
			o["line"] = e.Line
		}
		if e.Reason != "" {
			o["reason"] = e.Reason
		}
		outcomes[i] = o
		if e.Status == "applied" {
			applied++
		}
	}
	if len(d.Edits) == 0 {
		applied = len(items) // a call answered from its receipt names no outcomes: the change was made
	}
	text := fmt.Sprintf("edited %s (%d %s applied)", d.Path, applied, plural(applied, "edit", "edits"))
	if repeated(res) {
		text = "the edit is applied already (a repeated call): " + d.Path + " is as that call left it"
	}
	for i, e := range d.Edits {
		if e.Status != "applied" {
			text += fmt.Sprintf("\nedit %d: %s: %s", i+1, e.Status, e.Reason)
		}
	}
	if d.Region != "" {
		text += "\n" + strings.TrimSuffix(d.Region, "\n")
	}
	body := map[string]any{"path": d.Path, "before": before, "after": d.Version, "replaced": applied}
	noDiff(body)
	if d.Drifted != nil && *d.Drifted {
		body["drifted"] = true
	}
	result := map[string]any{"path": d.Path, "text": text, "replaced": applied}
	if multi {
		statuses := make([]string, len(d.Edits))
		for i, e := range d.Edits {
			statuses[i] = e.Status
		}
		body["edits"] = statuses
		result["applied"], result["edits"] = applied, outcomes
	}
	if repeated(res) {
		body["repeated"] = true
	}
	return engine.Reply{
		Result: mustJSON(result),
		Fact:   &engine.Fact{Kind: engine.FactEdit, Body: mustJSON(body)},
		State:  engine.StateDelta{Dirty: yes(true), Shown: map[string]string{d.Path: d.Version}},
	}, nil
}

// ---- patch ------------------------------------------------------------------------------------

func (r *run) patch() (engine.Reply, error) {
	var a struct {
		Patch string `json:"patch"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	if strings.TrimSpace(a.Patch) == "" {
		return engine.Reply{}, domain.Invalid("patch is required: the whole patch, from *** Begin Patch to *** End Patch", domain.FieldDetail("patch", "required", "a patch"))
	}
	res, err := r.invoke("patch", map[string]any{"patch": a.Patch}, true, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Files []changedFile `json:"files"`
	}
	if err := into("patch", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	// a move is two entries: the path it left (moved_to) and the path it went
	// to; the engine says it once, at the new path, with from
	arrived := map[string]changedFile{}
	left := map[string]string{}
	for _, f := range d.Files {
		if f.MovedTo != "" {
			left[f.MovedTo] = f.Path
		}
		arrived[f.Path] = f
	}
	counts := patchCounts(a.Patch)
	rep := engine.Reply{State: engine.StateDelta{Dirty: yes(true), Shown: map[string]string{}}}
	var text strings.Builder
	text.WriteString("Success. Updated the following files:\n")
	n := 0
	for _, f := range d.Files {
		if f.MovedTo != "" {
			continue // said with the path it went to
		}
		n++
		body := map[string]any{"path": f.Path, "op": f.Op, "via": engine.OpPatch}
		if c, ok := counts[f.Path]; ok {
			body["added"], body["removed"] = c.added, c.removed
		} else {
			noDiff(body)
		}
		before, after := unabsent(f.Before), unabsent(f.After)
		if from, moved := left[f.Path]; moved {
			body["from"] = from
			before = unabsent(arrived[from].Before)
			fmt.Fprintf(&text, "%s %s -> %s\n", f.Op, from, f.Path)
		} else {
			fmt.Fprintf(&text, "%s %s\n", f.Op, f.Path)
		}
		if before != "" {
			body["before"] = before
		}
		if after != "" {
			body["after"] = after
			rep.State.Shown[f.Path] = after
		}
		if repeated(res) {
			body["repeated"] = true
		}
		rep.Facts = append(rep.Facts, engine.Fact{Kind: engine.FactEdit, Body: mustJSON(body)})
	}
	rep.Result = mustJSON(map[string]any{"text": text.String(), "files": n})
	return rep, nil
}

// ---- list -------------------------------------------------------------------------------------

type listResult struct {
	Path    string `json:"path"`
	Entries []struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
		Size int64  `json:"size"`
	} `json:"entries"`
	Total int64 `json:"total"`
	Cut   bool  `json:"cut"`
}

func (r *run) list() (engine.Reply, error) {
	var a struct {
		Path  string `json:"path"`
		Depth int64  `json:"depth"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	args := map[string]any{}
	if a.Path != "" {
		args["path"] = a.Path
	}
	if a.Depth > 0 {
		args["depth"] = a.Depth
	}
	res, err := r.invoke("list", args, false, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d listResult
	if err := into("list", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	base := strings.TrimSuffix(d.Path, "/")
	if base == "" {
		base = "."
	}
	var b strings.Builder
	baseDepth := 0
	if base != "." {
		fmt.Fprintf(&b, "%s/\n", base)
		baseDepth = strings.Count(base, "/") + 1
	}
	for _, e := range d.Entries {
		level := strings.Count(e.Path, "/") - baseDepth
		name := e.Path[strings.LastIndex(e.Path, "/")+1:]
		indent := strings.Repeat("  ", max(level, 0))
		if base != "." {
			indent += "  "
		}
		if e.Kind == "dir" {
			fmt.Fprintf(&b, "%s%s/\n", indent, name)
		} else {
			fmt.Fprintf(&b, "%s%s (%d bytes)\n", indent, name, e.Size)
		}
	}
	switch {
	case d.Total == 0:
		b.WriteString("(no files)\n")
	case d.Cut:
		fmt.Fprintf(&b, "[showing %d of %d entries; narrow with path, or a smaller depth, or find files with glob]\n", len(d.Entries), d.Total)
	}
	return engine.Reply{Result: mustJSON(map[string]any{"text": b.String(), "truncated": d.Cut})}, nil
}

// ---- outline ----------------------------------------------------------------------------------

func (r *run) outline() (engine.Reply, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	args := map[string]any{}
	if a.Path != "" {
		args["path"] = a.Path
	}
	res, err := r.invoke("outline", args, false, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Entries []struct {
			Path      string `json:"path"`
			Line      int64  `json:"line"`
			Signature string `json:"signature"`
		} `json:"entries"`
		Files []struct {
			Path string `json:"path"`
		} `json:"files"`
		Total        int64 `json:"total"`
		FilesRead    int64 `json:"files_read"`
		Cut          bool  `json:"cut"`
		FilesNotRead bool  `json:"files_not_read"`
	}
	if err := into("outline", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	var b strings.Builder
	var paths []string
	byPath := map[string][]int{}
	for i, e := range d.Entries {
		if _, seen := byPath[e.Path]; !seen {
			paths = append(paths, e.Path)
		}
		byPath[e.Path] = append(byPath[e.Path], i)
	}
	for _, f := range d.Files {
		if _, seen := byPath[f.Path]; !seen {
			paths = append(paths, f.Path)
			byPath[f.Path] = nil
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		b.WriteString(p + "\n")
		if len(byPath[p]) == 0 {
			b.WriteString("  (no definitions found)\n")
		}
		for _, i := range byPath[p] {
			e := d.Entries[i]
			fmt.Fprintf(&b, "  %d: %s\n", e.Line, e.Signature)
		}
	}
	if len(paths) == 0 {
		b.WriteString("no code files here")
		if a.Path != "" && a.Path != "." {
			b.WriteString(" under " + a.Path)
		}
		b.WriteByte('\n')
	}
	truncated := d.Cut
	if d.Cut {
		fmt.Fprintf(&b, "[%d of %d definitions shown; narrow it with path: a directory or a file]\n", len(d.Entries), d.Total)
	}
	if d.FilesNotRead {
		b.WriteString("[more files not read; narrow it with path]\n")
		truncated = true
	}
	return engine.Reply{Result: mustJSON(map[string]any{"text": b.String(), "total": d.Total, "files": d.FilesRead, "truncated": truncated})}, nil
}

// ---- glob -------------------------------------------------------------------------------------

func (r *run) glob() (engine.Reply, error) {
	var a struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
		Limit   int64  `json:"limit"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	args := map[string]any{"pattern": a.Pattern}
	if a.Path != "" {
		args["path"] = a.Path
	}
	if a.Limit > 0 {
		args["limit"] = a.Limit
	}
	res, err := r.invoke("glob", args, false, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Paths []string `json:"paths"`
		Total int64    `json:"total"`
		Cut   bool     `json:"cut"`
	}
	if err := into("glob", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	var b strings.Builder
	for _, p := range d.Paths {
		b.WriteString(p + "\n")
	}
	switch {
	case d.Total == 0:
		fmt.Fprintf(&b, "no files match %s", a.Pattern)
		if a.Path != "" && a.Path != "." {
			fmt.Fprintf(&b, " under %s", a.Path)
		}
		b.WriteString("\n")
	case d.Cut:
		fmt.Fprintf(&b, "[showing %d of %d files, newest first; %d more: narrow the pattern or path, or raise limit (at most %d)]\n",
			len(d.Paths), d.Total, d.Total-int64(len(d.Paths)), 500)
	}
	paths := d.Paths
	if paths == nil {
		paths = []string{}
	}
	return engine.Reply{Result: mustJSON(map[string]any{"text": b.String(), "paths": paths, "total": d.Total, "truncated": d.Cut})}, nil
}

// ---- grep -------------------------------------------------------------------------------------

type grepItem struct {
	path  string
	line  string // content mode: the whole `path:line: text`
	count int64
}

func (r *run) grep() (engine.Reply, error) {
	var a struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
		Include string `json:"include"`
		Mode    string `json:"mode"`
		Limit   int64  `json:"limit"`
		Offset  int64  `json:"offset"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	if a.Offset < 0 {
		return engine.Reply{}, domain.Invalid("offset is 0 or more", domain.FieldDetail("offset", "min", "0 or more"))
	}
	limit := a.Limit
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	mode := a.Mode
	if mode == "" {
		mode = "files"
	}
	// the daemon pages by an opaque cursor and the engine by an item offset:
	// pages are read from the start until the asked items are in hand
	var items []grepItem
	var matches, files, skipped int64
	got := "files"
	cursor := ""
	for page := 0; page < 40; page++ {
		args := map[string]any{"pattern": a.Pattern, "mode": mode, "limit": 100}
		if a.Path != "" {
			args["path"] = a.Path
		}
		if a.Include != "" {
			args["include"] = a.Include
		}
		if cursor != "" {
			args["cursor"] = cursor
		}
		res, err := r.invoke("grep", args, false, false)
		if err != nil {
			return engine.Reply{}, err
		}
		var d struct {
			Mode         string `json:"mode"`
			TotalMatches int64  `json:"total_matches"`
			TotalFiles   int64  `json:"total_files"`
			SkippedFiles int64  `json:"skipped_files"`
			Files        []struct {
				Path  string `json:"path"`
				Count int64  `json:"count"`
			} `json:"files"`
			Matches    string `json:"matches"`
			Cut        bool   `json:"cut"`
			NextCursor string `json:"next_cursor"`
			TooMany    bool   `json:"too_many"`
		}
		if err := into("grep", res, grepForm, &d); err != nil {
			return engine.Reply{}, err
		}
		got, matches, files, skipped = d.Mode, d.TotalMatches, d.TotalFiles, d.SkippedFiles
		for _, f := range d.Files {
			items = append(items, grepItem{path: f.Path, count: f.Count})
		}
		if d.Matches != "" {
			for _, l := range strings.Split(strings.TrimSuffix(d.Matches, "\n"), "\n") {
				items = append(items, grepItem{line: l})
			}
		}
		if !d.Cut || d.NextCursor == "" || int64(len(items)) >= a.Offset+limit {
			break
		}
		cursor = d.NextCursor
	}
	byFile := mode == "content" && got == "files"
	total := files
	if got == "content" {
		total = matches
	}
	var shown []grepItem
	if a.Offset < int64(len(items)) {
		shown = items[a.Offset:min(a.Offset+limit, int64(len(items)))]
	}
	truncated := a.Offset+int64(len(shown)) < total
	var b strings.Builder
	for _, it := range shown {
		switch got {
		case "files":
			fmt.Fprintf(&b, "%s (%d)\n", it.path, it.count)
		case "count":
			fmt.Fprintf(&b, "%s: %d\n", it.path, it.count)
		default:
			b.WriteString(it.line + "\n")
		}
	}
	switch {
	case total == 0:
		fmt.Fprintf(&b, "no matches for %s\n", a.Pattern)
	case got == "count":
		fmt.Fprintf(&b, "total: %d matches in %d files\n", matches, files)
	case a.Offset >= total:
		fmt.Fprintf(&b, "[offset %d is past the last of %d items]\n", a.Offset, total)
	}
	if byFile {
		fmt.Fprintf(&b, "[%d lines match in %d files, past the %d a search shows: these are the files with their counts; narrow with path, include or a more specific pattern]\n", matches, files, 1000)
	}
	result := map[string]any{"total": total, "truncated": truncated}
	if truncated {
		next := a.Offset + int64(len(shown))
		fmt.Fprintf(&b, "[showing items %d-%d of %d; continue with offset=%d, or narrow with path, include or a more specific pattern]\n", a.Offset+1, next, total, next)
		result["next"] = next
	}
	result["text"] = b.String()
	_ = skipped // the engine's result does not carry it
	return engine.Reply{Result: mustJSON(result)}, nil
}

// noDiff marks a fact whose diff is not had from a remote workspace: the host
// answers the versions before and after and no diff, so no counts are made
// up. diff_unavailable keeps the counts out of a summary; diff_why says it is
// the host that cannot say (not a change resumed after a crash), for the layer
// that words the fact to word it so.
func noDiff(body map[string]any) {
	body["diff_unavailable"] = true
	body["diff_why"] = "remote"
}

type lineCounts struct{ added, removed int }

// patchCounts are the lines each file of a patch adds and removes, read from
// the patch itself (its hunks are the diff's lines): for an added file and an
// updated one, at the path the patch leaves it at. A deleted file is not here:
// the patch says not what it held.
func patchCounts(patch string) map[string]lineCounts {
	out := map[string]lineCounts{}
	var path string
	var live bool
	flush := func(c lineCounts) {
		if live {
			out[path] = c
		}
	}
	var cur lineCounts
	kind := ""
	for _, l := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(l, "*** Add File: "):
			flush(cur)
			path, kind, live, cur = strings.TrimSpace(strings.TrimPrefix(l, "*** Add File: ")), "add", true, lineCounts{}
		case strings.HasPrefix(l, "*** Update File: "):
			flush(cur)
			path, kind, live, cur = strings.TrimSpace(strings.TrimPrefix(l, "*** Update File: ")), "update", true, lineCounts{}
		case strings.HasPrefix(l, "*** Delete File: "):
			flush(cur)
			path, kind, live, cur = "", "delete", false, lineCounts{}
		case strings.HasPrefix(l, "*** Move to: "):
			path = strings.TrimSpace(strings.TrimPrefix(l, "*** Move to: "))
		case strings.HasPrefix(l, "*** End Patch"):
			flush(cur)
			live = false
		case strings.HasPrefix(l, "***"), strings.HasPrefix(l, "@@"):
		case kind != "" && strings.HasPrefix(l, "+"):
			cur.added++
		case kind == "update" && strings.HasPrefix(l, "-"):
			cur.removed++
		}
	}
	flush(cur)
	return out
}
