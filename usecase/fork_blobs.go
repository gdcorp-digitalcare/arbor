package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// A fork owns the bytes its copied steps name (F-5, docs/bugs.md): the state
// documents of its steps (domain.StateRef of each hash their notes record)
// and the artifacts their recorded results and messages name (a tool
// result's placeholder, a recall, a child's report, a message's attachment,
// each by its ref) are written into the fork's own home when it is made. A
// read never goes through the origin, so the origin's purge takes nothing
// from the fork: the fork reads its state, archives with its states, a
// prefix of it is cut, and a fork of it has its own.

// ForkRekey is a state document the fork writes under a hash of its own: the
// document a fork's re-keying changed (ForkCmd.StateHashes), as the bytes
// the fork keeps (domain.StateDocument) and the hash those bytes have
// (domain.StateHash).
type ForkRekey struct {
	NewHash string
	Doc     []byte
}

// ForkRekeyed is the documents a fork writes itself, by the hash of the
// origin's document each replaces: WriteForkBlobs puts the document under
// its new hash and never copies the old one. Empty (nil) when no document
// changes under the fork.
type ForkRekeyed map[string]ForkRekey

// blobRef is what a ref in a recorded step looks like: art_ and the hex
// SHA-256 of the bytes (domain.ArtifactRef; a state document's ref is the
// same shape, domain.StateRef). A placeholder is JSON inside a string, and
// hex is never escaped, so the ref is found whatever wraps it.
var blobRef = regexp.MustCompile(`art_[0-9a-f]{64}`)

const (
	// ForkCopyWorkers is how many blobs a fork copies at once. The store does
	// the copy (an S3 store: two requests a blob, each a round trip of tens of
	// milliseconds), so the time of a long session's fork is its round trips
	// over this many in flight; eight keeps a node's connections to the store
	// few and brings ten thousand blobs from over half an hour to minutes.
	ForkCopyWorkers = 8

	// MaxForkBlobs is the most blobs one fork copies: a fork that would carry
	// more is refused before anything is written (limit.fork_blobs). Nothing
	// bounds a fork call but its caller's own deadline (the node's HTTP server
	// sets none on a handler), and a fork that dies on that deadline halfway
	// leaves the caller not knowing: at two requests a blob and eight at once,
	// twenty thousand blobs is about a hundred seconds at 20 ms a request,
	// which a caller can be told to wait for.
	MaxForkBlobs = 20000
)

// ForkRef is a blob of the origin's home the fork's copied rows name. A
// Required one is a blob the row says was kept: the state document a step
// changed the state to, the tool result or child report a placeholder points
// at; the origin's home lacking it refuses the fork (not_found.fork_blob,
// naming it and the step). Any other ref a row mentions (a message's
// attachment, a recall, a ref in a text) is copied when the origin's home
// holds it and left when it does not: it may name a blob of another home (the
// artifacts module's) the origin's was never meant to hold.
type ForkRef struct {
	Ref      string
	Required bool
	What     string // for a required one: what names it, for the refusal
}

// ForkScan is what one pass over the origin's ledger up to the fork point
// found: the blobs its rows name, and the steps they carry (the meter a fork
// with an until counts from), so the ledger is read once.
type ForkScan struct {
	Refs  []ForkRef
	Steps int64
	// states is the state hashes the step rows' notes record (the state
	// each changed to and the one it changed from), each once, by the actor
	// whose step records it: the documents a fork re-keys are those of the
	// actors it copies (StateHashesOf).
	states map[string][]string
	idx    map[string]int
	seen   map[string]bool
}

func (sc *ForkScan) addState(agent, h string) {
	if h == "" || sc.seen[agent+"\x00"+h] {
		return
	}
	if sc.seen == nil {
		sc.seen = map[string]bool{}
		sc.states = map[string][]string{}
	}
	sc.seen[agent+"\x00"+h] = true
	sc.states[agent] = append(sc.states[agent], h)
}

// StateHashesOf is the state hashes the steps of the actors in copied
// record, each once, in a fixed order (the actors' ids, then the order the
// ledger gave them).
func (sc *ForkScan) StateHashesOf(copied map[string]bool) []string {
	agents := make([]string, 0, len(copied))
	for id, ok := range copied {
		if ok {
			agents = append(agents, id)
		}
	}
	sort.Strings(agents)
	seen := map[string]bool{}
	var out []string
	for _, id := range agents {
		for _, h := range sc.states[id] {
			if !seen[h] {
				seen[h] = true
				out = append(out, h)
			}
		}
	}
	return out
}

func (sc *ForkScan) add(ref string, required bool, what string) {
	if i, ok := sc.idx[ref]; ok {
		if required && !sc.Refs[i].Required {
			sc.Refs[i].Required, sc.Refs[i].What = true, what
		}
		return
	}
	sc.idx[ref] = len(sc.Refs)
	sc.Refs = append(sc.Refs, ForkRef{Ref: ref, Required: required, What: what})
}

// scanText adds every ref in b as an optional one, but the exchange records
// (exchangeRef).
func (sc *ForkScan) scanText(b []byte) {
	for _, at := range blobRef.FindAllIndex(b, -1) {
		if exchangeRef(b[:at[0]]) {
			continue
		}
		sc.add(string(b[at[0]:at[1]]), false, "")
	}
}

// exchangeRef is whether the ref that follows before is a model or HTTP
// exchange's, which rides a call's record under "exchange" (CostCall.Exchange,
// Item.Arbor.Exchange, a held call's record): an audit record of the call, a
// whole request and answer that grows with the transcript, which a fork never
// read through its origin and does not copy; the fork's own calls make its own.
func exchangeRef(before []byte) bool {
	for _, key := range []string{`exchange":"`, `exchange\":\"`} {
		if bytes.HasSuffix(before, []byte(key)) {
			return true
		}
	}
	return false
}

// placeholderKinds are the placeholders whose ref is a blob the loop stored
// and its row says so (loop.Placeholder): a stored tool result and a child's
// report. A recall's ref may be a note of the memory module's, not a blob.
var placeholderKinds = map[string]bool{"tool_result": true, "child_report": true}

// placeholders adds the refs of the stored placeholders in a step's recorded
// entries as required ones: a placeholder is a JSON object in a string of an
// entry.
func (sc *ForkScan) placeholders(entries json.RawMessage, what string) {
	var v any
	if json.Unmarshal(entries, &v) != nil {
		return
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		case string:
			if !strings.HasPrefix(x, "{") || !strings.Contains(x, `"kind"`) {
				return
			}
			var ph struct {
				Kind    string `json:"kind"`
				Bytes   int    `json:"bytes"`
				Preview string `json:"preview"`
				Ref     string `json:"ref"`
				Key     string `json:"key"`
			}
			dec := json.NewDecoder(strings.NewReader(x))
			dec.DisallowUnknownFields()
			if dec.Decode(&ph) == nil && placeholderKinds[ph.Kind] && blobRef.MatchString(ph.Ref) {
				sc.add(ph.Ref, true, fmt.Sprintf("the %s of %s", strings.ReplaceAll(ph.Kind, "_", " "), what))
			}
		}
	}
	walk(v)
}

// ScanFork reads the origin's ledger once, up to the fork point at, for the
// blobs its rows name and the steps they carry: the documents of the hashes
// the step rows' notes record (domain.StateChangeOf; the one a step changed
// the state to is required, the one it changed it from is not: a boot state
// is never put), the stored results their placeholders point at, and any other
// ref in a step's recorded entries or a message's payload.
func ScanFork(ctx context.Context, l domain.Ledger, originID string, at int64) (*ForkScan, error) {
	sc := &ForkScan{idx: map[string]int{}}
	var after int64
	for {
		rows, err := l.LedgerSince(ctx, originID, after, 500)
		if err != nil {
			return nil, err
		}
		last := len(rows) < 500
		for _, e := range rows {
			if e.Pos > at {
				return sc, nil
			}
			switch {
			case e.Step != nil:
				sc.Steps += e.Step.Meter.Get(domain.CounterSteps)
				what := fmt.Sprintf("step %d of actor %s", e.Step.SessionStep, e.Step.AgentID)
				if ch, ok := domain.StateChangeOf(e.Step.Notes); ok {
					sc.addState(e.Step.AgentID, ch.Before)
					sc.addState(e.Step.AgentID, ch.SHA256)
					if ch.Changed {
						sc.add(domain.StateRef(ch.SHA256), true, "the state document of "+what)
					}
					if ch.Before != "" {
						sc.add(domain.StateRef(ch.Before), false, "")
					}
				}
				sc.placeholders(e.Step.Entries, what)
				sc.scanText(e.Step.Entries)
			case e.Entry == "message":
				sc.scanText(e.Payload)
			}
		}
		if last {
			return sc, nil
		}
		after = rows[len(rows)-1].Pos
	}
}

// AddStates adds the optional refs a copied actor's state document holds.
func (sc *ForkScan) AddStates(states map[string]json.RawMessage) {
	agents := make([]string, 0, len(states))
	for id := range states {
		agents = append(agents, id)
	}
	sort.Strings(agents)
	for _, id := range agents {
		sc.scanText(states[id])
	}
}

// WriteForkBlobs writes into the fork's home (forkID) every blob the copied
// rows name, exactly one write per ref, ForkCopyWorkers at a time: a document
// of rekeyed is put under its new hash and its old hash is not copied; every
// other ref is copied from the origin's home (ArtifactStore.Copy, inside the
// store, with no read first). A required ref the origin's home does not hold
// refuses (not_found.fork_blob, naming it and what names it); an optional one
// it does not hold is left. The first error cancels the rest, and the call
// returns it, as the store gave it (retryable when the store says so), once
// every worker has stopped: nothing is writing when the caller removes the
// home. It removes nothing itself.
//
// This is the one place the fork writes its blobs: a change that makes the
// fork's documents differ from the origin's supplies rekeyed, and writes
// nothing of its own. Returns how many refs it wrote.
func WriteForkBlobs(ctx context.Context, arts domain.ArtifactStore, originID, forkID string, refs []ForkRef, rekeyed ForkRekeyed, clock domain.Clock) (int, error) {
	by := make(map[string]ForkRekey, len(rekeyed))
	for old, rk := range rekeyed {
		by[domain.StateRef(old)] = rk
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu     sync.Mutex
		first  error
		copied int
	)
	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if first == nil {
			first = err
			cancel()
		}
	}
	one := func(r ForkRef) error {
		if rk, ok := by[r.Ref]; ok {
			art, err := arts.Put(ctx, forkID, domain.StateMIME, rk.Doc, domain.StateDocCreatedBy, clock.Now())
			if err != nil {
				return err
			}
			if art.Ref != domain.StateRef(rk.NewHash) {
				return domain.Internal("a re-keyed state document is not the document of its hash: "+rk.NewHash, nil)
			}
			return nil
		}
		err := arts.Copy(ctx, originID, forkID, r.Ref)
		switch {
		case err == nil:
			return nil
		case domain.HasCode(err, "not_found") && !r.Required:
			return errLeft
		case domain.HasCode(err, "not_found"):
			return domain.New("not_found.fork_blob", fmt.Sprintf("the fork cannot own %s: %s is not in the origin's home %s", r.What, r.Ref, originID))
		}
		return err
	}
	jobs := make(chan ForkRef)
	var wg sync.WaitGroup
	for range ForkCopyWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range jobs {
				if ctx.Err() != nil {
					continue // cancelled: drain the feed, write nothing more
				}
				switch err := one(r); {
				case err == nil:
					mu.Lock()
					copied++
					mu.Unlock()
				case err == errLeft:
				default:
					fail(err)
				}
			}
		}()
	}
feed:
	for _, r := range refs {
		select {
		case jobs <- r:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if first == nil && parent.Err() != nil {
		return copied, domain.Unavailable("the fork's blobs were not all copied: the call was canceled", parent.Err())
	}
	return copied, first
}

// errLeft marks an optional ref the origin's home does not hold.
var errLeft = fmt.Errorf("left")
