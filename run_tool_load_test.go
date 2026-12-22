package arbor_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// A load beside a run call (model.md §3.3 "The run tool"): the loads of a
// response that come before its run call apply before the program starts,
// so the program may call what they loaded; the program sees the table as
// it stood at its start; a load after the run call in the same response is
// not applied, and its result says so.

// runSkillOpts is the run app with a skill whose tool, step_x, is offered
// only while the skill is loaded.
var runSkillOpts = runAppOpts{
	extra: `
  .skills([skill('extras', { description: 'More steps.', prompt: fromPrompt('extras'), tools: [step('step_x')] })])`,
	files: map[string]string{"prompts/extras.md": "Use step_x for extra steps.\n"},
}

const callStepX = `const x = await tools.step_x({ n: 7 }); return x.n;`

// loadsAndRun answers the user's message with one response of the calls
// in order, then with what the run call returned.
func loadsAndRun(calls ...scripted.Call) func(model.Request) scripted.Reply {
	return func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, domain.RunToolName) {
			for i := len(req.Items) - 1; i >= 0; i-- {
				if it := req.Items[i]; it.Kind() == domain.ItemFunctionCallResult && it.Name == domain.RunToolName {
					return scripted.Text("ran: " + it.OutputText())
				}
			}
		}
		return scripted.Calls(calls...)
	}
}

func skillLoad(name string) scripted.Call {
	return scripted.Call{Name: "skill_load", Args: map[string]any{"name": name}}
}

func runCode(code string) scripted.Call {
	return scripted.Call{Name: domain.RunToolName, Args: map[string]any{"code": code}}
}

// skillResult is the result the desk's journal holds for its skill_load.
func (f *runFixture) skillResult(t *testing.T) string {
	t.Helper()
	items, _ := f.journal()
	for _, it := range items {
		if it.Kind() == domain.ItemFunctionCallResult && it.Name == "skill_load" {
			return it.OutputText()
		}
	}
	t.Fatalf("no skill_load result in the journal")
	return ""
}

func skillLoadedEvents(r usecase.ReadLedgerResult) int {
	n := 0
	for _, st := range r.Steps {
		for _, note := range st.Notes {
			if note.Type == domain.LoopNoteType(domain.LedgerEventSkillLoaded) {
				n++
			}
		}
	}
	return n
}

func TestRunALoadBeforeTheRunCallAppliesBeforeTheProgramStarts(t *testing.T) {
	// the race the rule removes is a scheduling one: run it a few times
	for i := 0; i < 5; i++ {
		f := newRunFixture(t, runSkillOpts, arbortest.WithResponder(loadsAndRun(skillLoad("extras"), runCode(callStepX))))
		reply := f.say(t, "load extras and use it")
		assert.Equal(t, `ran: {"result":7}`, reply, "the program called what the load before it loaded")
		assert.Equal(t, []string{"/step_x"}, f.paths())
		assert.Contains(t, f.skillResult(t), `"loaded":true`)
		assert.Equal(t, 1, skillLoadedEvents(f.n.WaitQuiet(f.sid)))
	}
}

func TestRunALoadAfterTheRunCallIsNotApplied(t *testing.T) {
	f := newRunFixture(t, runSkillOpts, arbortest.WithResponder(loadsAndRun(runCode(callStepX), skillLoad("extras"))))
	reply := f.say(t, "use extras, then load it")
	assert.Contains(t, reply, "no member 'step_x'", "the program saw the table as it stood at its start: %s", reply)
	assert.Empty(t, f.paths())
	var res map[string]any
	require.NoError(t, json.Unmarshal([]byte(f.skillResult(t)), &res))
	assert.Equal(t, false, res["loaded"], "the load after the run call is not applied: %v", res)
	assert.Contains(t, res["note"], "after a run call", "its result tells the model why")
	r := f.n.WaitQuiet(f.sid)
	assert.Zero(t, skillLoadedEvents(r), "no skill was loaded:\n%s", arbortest.Dump(r))
}
