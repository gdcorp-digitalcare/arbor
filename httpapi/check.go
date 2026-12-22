package httpapi

import (
	"net/http"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// CheckView is the consistency check's answer, from the sweep and the
// residue check alike: {findings, skipped, read, next}.
type CheckView = usecase.CheckAnswer

// checkRun is GET /v1/admin/check[?app=&partition=&check=orphans,stale,…&kind=closed|archived&limit=&after=]:
// one call of the consistency sweep (usecase.ConsistencyCheck), read only.
// The query's shape is checked here, the rest by the use case.
func (s *Server) checkRun(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ConsistencyCheck == nil {
		return domain.New("unavailable.check", "this node does not run consistency checks")
	}
	q := r.URL.Query()
	limit, err := queryInt(r, "limit")
	if err != nil {
		return err
	}
	cmd := usecase.CheckCmd{App: q.Get("app"), Partition: q.Get("partition"), Kind: q.Get("kind"), Limit: int(limit), After: q.Get("after")}
	if v := q.Get("check"); v != "" {
		cmd.Checks = strings.Split(v, ",")
	}
	res, err := s.deps.ConsistencyCheck.Do(r.Context(), cmd)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// maxResidueBody bounds the body of a residue check, which carries every
// session an erase removed (usecase.MaxResidueSessions of them).
const maxResidueBody = 16 << 20

// checkResidueBody is what an erase or a purge answered it removed: an
// erase's answer is {app, partition, sessions, imported_sessions}, a purge's
// names the session and its actors. The body takes the fields the check
// reads, nothing else.
type checkResidueBody struct {
	App              string   `json:"app"`
	Partition        string   `json:"partition"`
	Sessions         []string `json:"sessions"`
	ImportedSessions []string `json:"imported_sessions"`
	Actors           []string `json:"actors"`
	// Limit and After page the check over Sessions, which the caller sends
	// whole every call: After is the cursor the last answer's next gave.
	Limit int    `json:"limit"`
	After string `json:"after"`
}

// checkResidue is POST /v1/admin/check/residue: it READS ONLY. It is a POST
// since the ids of an erase are too many for a query string (it is paged: limit
// and after in the body, the list sent whole every call), and its scope
// is admin:read, never a write's (ruling b of the checker's design).
func (s *Server) checkResidue(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ConsistencyCheck == nil {
		return domain.New("unavailable.check", "this node does not run consistency checks")
	}
	var body checkResidueBody
	if err := decodeJSONLimit(w, r, &body, false, maxResidueBody); err != nil {
		return err
	}
	sessions := append(append([]string{}, body.Sessions...), body.ImportedSessions...)
	res, err := s.deps.ConsistencyCheck.DoResidue(r.Context(), usecase.ResidueCmd{App: body.App, Partition: body.Partition, Sessions: sessions, Actors: body.Actors, Limit: body.Limit, After: body.After})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
