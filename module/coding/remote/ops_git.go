package remote

import (
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
)

type statusFile struct {
	Path  string `json:"path"`
	State string `json:"state"`
	From  string `json:"from,omitempty"`
}

func (r *run) status() (engine.Reply, error) {
	var branch, head, upstream string
	var ahead, behind *int64
	files := []statusFile{}
	cursor := ""
	for page := 0; page < 20; page++ {
		args := map[string]any{}
		if cursor != "" {
			args["cursor"] = cursor
		}
		res, err := r.invoke("git_status", args, false, false)
		if err != nil {
			return engine.Reply{}, err
		}
		var d struct {
			Branch     string       `json:"branch"`
			Head       string       `json:"head"`
			Upstream   string       `json:"upstream"`
			Ahead      *int64       `json:"ahead"`
			Behind     *int64       `json:"behind"`
			Files      []statusFile `json:"files"`
			Cut        bool         `json:"cut"`
			NextCursor string       `json:"next_cursor"`
		}
		if err := into("git_status", res, nil, &d); err != nil {
			return engine.Reply{}, err
		}
		branch, head, upstream, ahead, behind = d.Branch, d.Head, d.Upstream, d.Ahead, d.Behind
		files = append(files, d.Files...)
		if !d.Cut || d.NextCursor == "" {
			break
		}
		cursor = d.NextCursor
	}
	dirty := len(files) > 0
	var b strings.Builder
	fmt.Fprintf(&b, "on %s at %s", branch, short(head))
	if !dirty {
		b.WriteString(", the tree is clean")
	}
	for _, f := range files {
		fmt.Fprintf(&b, "\n%s %s", f.State, f.Path)
	}
	result := map[string]any{"text": b.String(), "branch": branch, "head": head, "files": files, "dirty": dirty}
	if ahead != nil {
		result["upstream"], result["ahead"] = upstream, *ahead
		if behind != nil {
			result["behind"] = *behind
		}
	}
	return engine.Reply{
		Result: mustJSON(result),
		State:  engine.StateDelta{Head: head, Dirty: yes(dirty)},
	}, nil
}

func (r *run) diff() (engine.Reply, error) {
	var a struct {
		Ref  string `json:"ref"`
		Path string `json:"path"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	const maxLines = 2000 * 8 // the pages read: far past what an inline diff holds
	var text strings.Builder
	var added, removed, totalLines int64
	var offset int64 = 1
	cut := false
	for text.Len() <= engine.MaxInlineDiff {
		args := map[string]any{}
		if a.Ref != "" {
			args["from"] = a.Ref
		}
		if a.Path != "" {
			args["path"] = a.Path
		}
		if offset > 1 {
			args["offset"] = offset
		}
		res, err := r.invoke("git_diff", args, false, false)
		if err != nil {
			return engine.Reply{}, err
		}
		var d struct {
			Insertions int64  `json:"insertions"`
			Deletions  int64  `json:"deletions"`
			TotalLines int64  `json:"total_lines"`
			Cut        bool   `json:"cut"`
			NextOffset int64  `json:"next_offset"`
			Diff       string `json:"diff"`
		}
		if err := into("git_diff", res, diffForm, &d); err != nil {
			return engine.Reply{}, err
		}
		added, removed, totalLines = d.Insertions, d.Deletions, d.TotalLines
		text.WriteString(d.Diff)
		cut = d.Cut
		if !d.Cut || d.NextOffset <= offset || d.NextOffset > maxLines {
			break
		}
		offset = d.NextOffset
	}
	out := map[string]any{"added": added, "removed": removed}
	body := text.String()
	switch {
	case body == "" && !cut:
		body = "no changes"
	case len(body) > engine.MaxInlineDiff || cut:
		if len(body) > engine.MaxInlineDiff {
			body = engine.ValidUTF8([]byte(body[:engine.MaxInlineDiff]), false)
		}
		body += fmt.Sprintf("\n[the diff is %d lines; the first %d bytes are shown: narrow it with path]", totalLines, engine.MaxInlineDiff)
		out["diff_truncated"] = true
	}
	out["text"] = body
	return engine.Reply{Result: mustJSON(out)}, nil
}

func (r *run) log() (engine.Reply, error) {
	var a struct {
		Limit int64 `json:"limit"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	args := map[string]any{}
	if a.Limit > 0 {
		args["limit"] = a.Limit
	}
	res, err := r.invoke("git_log", args, false, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Commits []struct {
			Commit  string `json:"commit"`
			Author  string `json:"author"`
			Date    string `json:"date"`
			Subject string `json:"subject"`
		} `json:"commits"`
	}
	if err := into("git_log", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	type commit struct {
		Hash    string `json:"hash"`
		Author  string `json:"author"`
		Email   string `json:"email"`
		At      string `json:"at"`
		Subject string `json:"subject"`
	}
	commits := make([]commit, len(d.Commits))
	var b strings.Builder
	for i, c := range d.Commits {
		name, email := c.Author, ""
		if n, rest, ok := strings.Cut(c.Author, " <"); ok {
			name, email = n, strings.TrimSuffix(rest, ">")
		}
		commits[i] = commit{Hash: c.Commit, Author: name, Email: email, At: c.Date, Subject: c.Subject}
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s %s %s (%s)", short(c.Commit), clockOf(c.Date), c.Subject, name)
	}
	return engine.Reply{Result: mustJSON(map[string]any{"text": b.String(), "commits": commits})}, nil
}

// clockOf is an RFC 3339 time as the log's line shows it, "2006-01-02 15:04".
func clockOf(rfc string) string {
	if len(rfc) >= 16 && rfc[10] == 'T' {
		return rfc[:10] + " " + rfc[11:16]
	}
	return rfc
}

func (r *run) commit() (engine.Reply, error) {
	var a struct {
		Message string   `json:"message"`
		Paths   []string `json:"paths"`
		At      string   `json:"at"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	if strings.TrimSpace(a.Message) == "" {
		return engine.Reply{}, domain.Invalid("a commit has a message: give message", domain.FieldDetail("message", "required", "the commit's message"))
	}
	args := map[string]any{"message": a.Message}
	if len(a.Paths) > 0 {
		args["paths"] = a.Paths
	}
	res, err := r.invoke("git_commit", args, true, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Committed bool   `json:"committed"`
		Commit    string `json:"commit"`
		Branch    string `json:"branch"`
	}
	if err := into("git_commit", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	// A call sent again after a restart of the host (which forgets the ids of
	// commits) finds nothing to commit and a head that is not the one the
	// actor recorded (at): if the newest commit is this one's message, the
	// commit was made by the call before, and is answered as it was.
	if !d.Committed && a.At != "" && d.Commit != a.At {
		if r.newestIs(a.Message) {
			d.Committed = true
		}
	}
	var dirty *bool // the standing read says whether the tree is dirty
	if !d.Committed {
		return engine.Reply{
			Result: mustJSON(map[string]any{"text": "nothing to commit: the tree has no changes", "hash": d.Commit, "committed": false}),
			State:  engine.StateDelta{Head: d.Commit, Dirty: dirty},
		}, nil
	}
	body := map[string]any{"hash": d.Commit, "message": a.Message, "branch": d.Branch}
	if len(a.Paths) > 0 {
		body["paths"] = a.Paths
	}
	return engine.Reply{
		Result: mustJSON(map[string]any{"text": fmt.Sprintf("committed %s on %s", short(d.Commit), d.Branch), "hash": d.Commit, "committed": true}),
		Fact:   &engine.Fact{Kind: engine.FactCommit, Body: mustJSON(body)},
		State:  engine.StateDelta{Head: d.Commit, Dirty: dirty},
	}, nil
}

// checkout moves the workspace's branch to ref on the host (its git_reset: the engine's own checkout, the same
// refusals, a dirty tree committed first as a checkpoint, the commits the branch leaves kept under a saved ref).
func (r *run) checkout() (engine.Reply, error) {
	var a struct {
		Ref string `json:"ref"`
	}
	if err := r.decode(&a); err != nil {
		return engine.Reply{}, err
	}
	if strings.TrimSpace(a.Ref) == "" {
		return engine.Reply{}, domain.Invalid("a checkout names the ref to move to: give ref", domain.FieldDetail("ref", "required", "a commit, a branch, a tag or a checkpoint"))
	}
	res, err := r.invoke("git_reset", map[string]any{"ref": a.Ref}, true, false)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Branch     string `json:"branch"`
		Head       string `json:"head"`
		Previous   string `json:"previous"`
		Checkpoint string `json:"checkpoint"`
		Saved      string `json:"saved"`
		Dirty      bool   `json:"dirty"`
	}
	if err := into("git_reset", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	text := fmt.Sprintf("the tree is at %s on %s", short(d.Head), d.Branch)
	if d.Checkpoint != "" {
		text += fmt.Sprintf("; the dirty tree was committed first as checkpoint %s", short(d.Checkpoint))
	}
	body := map[string]any{"ref": a.Ref, "head": d.Head, "branch": d.Branch}
	result := map[string]any{"text": text, "head": d.Head}
	if d.Checkpoint != "" {
		body["checkpoint"], result["checkpoint"] = d.Checkpoint, d.Checkpoint
	}
	if d.Saved != "" {
		body["saved"] = d.Saved
	}
	return engine.Reply{Result: mustJSON(result), Fact: &engine.Fact{Kind: engine.FactCheckout, Body: mustJSON(body)},
		State: engine.StateDelta{Head: d.Head, Dirty: engine.Yes(d.Dirty), ClearShown: true}}, nil
}

func (r *run) push() (engine.Reply, error) {
	res, err := r.invoke("git_push", map[string]any{}, true, true)
	if err != nil {
		return engine.Reply{}, err
	}
	var d struct {
		Branch string `json:"branch"`
		Head   string `json:"head"`
		Pushed bool   `json:"pushed"`
	}
	if err := into("git_push", res, nil, &d); err != nil {
		return engine.Reply{}, err
	}
	text := fmt.Sprintf("pushed %s at %s", d.Branch, short(d.Head))
	if !d.Pushed {
		text = fmt.Sprintf("%s is at %s on the remote already", d.Branch, short(d.Head))
	}
	return engine.Reply{
		Result: mustJSON(map[string]any{"text": text, "branch": d.Branch, "head": d.Head}),
		Fact:   &engine.Fact{Kind: engine.FactPush, Body: mustJSON(map[string]any{"branch": d.Branch, "head": d.Head})},
	}, nil
}

// newestIs says the host's newest commit has the first line of message as its
// subject.
func (r *run) newestIs(message string) bool {
	res, err := r.invoke("git_log", map[string]any{"limit": 1}, false, false)
	if err != nil {
		return false
	}
	var d struct {
		Commits []struct {
			Subject string `json:"subject"`
		} `json:"commits"`
	}
	if into("git_log", res, nil, &d) != nil || len(d.Commits) < 1 {
		return false
	}
	first, _, _ := strings.Cut(message, "\n")
	return d.Commits[0].Subject == first
}
