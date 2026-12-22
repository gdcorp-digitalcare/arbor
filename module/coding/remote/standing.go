package remote

import (
	"encoding/json"

	"github.com/loaapp/workspace/engine"
)

// stand reads where the workspace stands after a call that can have changed
// it, and puts it in the reply's state: the head, whether the tree is dirty
// and, where asked, the process table (the local place's replies carry them).
// One git_status read (a page of one file is enough: its total says whether
// the tree differs) and, for processes, the listing. If a read fails the
// operation's own result stays as it is and says standing is unknown; the
// state then carries no head and no dirty flag, never a clean one.
func (r *run) stand(rep *engine.Reply, processes bool) {
	res, err := r.invoke("git_status", map[string]any{"limit": 1}, false, false)
	var d struct {
		Head  string `json:"head"`
		Total int64  `json:"total"`
	}
	if err == nil {
		err = into("git_status", res, nil, &d)
	}
	var views []engine.ProcessView
	if err == nil && processes {
		views, _, err = r.listProcesses()
	}
	if err != nil {
		var m map[string]json.RawMessage
		if json.Unmarshal(rep.Result, &m) == nil {
			m["standing"] = mustJSON("unknown")
			rep.Result = mustJSON(m)
		}
		return
	}
	rep.State.Head, rep.State.Dirty = d.Head, yes(d.Total > 0)
	if processes {
		rep.State.Processes = views
	}
}
