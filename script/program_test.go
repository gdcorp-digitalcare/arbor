package script

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// fakeCalls is a Program's Call that answers each tool by a function, and
// records what it was asked.
type fakeCalls struct {
	mu     sync.Mutex
	asked  []domain.ProgramCall
	answer func(domain.ProgramCall) (json.RawMessage, error)
}

func (f *fakeCalls) call(_ context.Context, c domain.ProgramCall) (json.RawMessage, error) {
	f.mu.Lock()
	f.asked = append(f.asked, c)
	f.mu.Unlock()
	if f.answer == nil {
		return json.RawMessage(`{"ok":true}`), nil
	}
	return f.answer(c)
}

func testProgram(code string, f *fakeCalls, tools ...string) domain.Program {
	return domain.Program{Code: code, Tools: tools, Timeout: 5 * time.Second, Call: f.call,
		Now: func(n int) int64 { return int64(1_700_000_000_000 + n) }, Random: func(n int) float64 { return float64(n) / 10 }}
}

func TestProgramReturnsItsValueAndItsLines(t *testing.T) {
	f := &fakeCalls{answer: func(c domain.ProgramCall) (json.RawMessage, error) {
		return json.RawMessage(`{"tool":"` + c.Tool + `","args":` + string(c.Args) + `}`), nil
	}}
	res, err := runProgram(context.Background(), testProgram(`
const a = await tools.billing.lookup({ z: 1, a: 2 });
console.log('looked up', a.tool, { n: 1 });
const b = await tools['a.b']();
return { a, b: b.tool };`, f, "billing.lookup", "a", "a.b"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":{"tool":"billing.lookup","args":{"a":2,"z":1}},"b":"a.b"}`, string(res.Value))
	assert.Equal(t, []string{`looked up billing.lookup {"n":1}`}, res.Logs)
	assert.Equal(t, `{"a":2,"z":1}`, string(f.asked[0].Args), "arguments are canonical JSON")
	assert.Equal(t, "{}", string(f.asked[1].Args), "no arguments are an empty object")
}

// Two calls of one tool with the same arguments are numbered in the order
// the program made them, whichever finishes first.
func TestProgramNumbersIdenticalCallsInTheOrderTheyAreMade(t *testing.T) {
	f := &fakeCalls{}
	_, err := runProgram(context.Background(), testProgram(`
await Promise.all([tools.x({ n: 1 }), tools.x({ n: 1 }), tools.x({ n: 2 })]);
await tools.x({ n: 1 });`, f, "x"))
	require.NoError(t, err)
	ns := map[string][]int{}
	for _, c := range f.asked {
		ns[string(c.Args)] = append(ns[string(c.Args)], c.N)
	}
	assert.ElementsMatch(t, []int{1, 2, 3}, ns[`{"n":1}`])
	assert.Equal(t, []int{1}, ns[`{"n":2}`])
}

// A call's failure is an Error the program may catch, with the tool
// error's code and reason; any other error stops the program and is
// Run's, as it came.
func TestProgramReadsACallsFailureAndStopsOnAnyOther(t *testing.T) {
	f := &fakeCalls{answer: func(c domain.ProgramCall) (json.RawMessage, error) {
		if c.Tool == "bad" {
			return nil, &domain.ProgramCallError{Code: "tool.blocked", Reason: "no"}
		}
		return nil, errors.New("held")
	}}
	res, err := runProgram(context.Background(), testProgram(`
try { await tools.bad({}); } catch (e) { return [e.code, e.reason, e.message, e instanceof Error]; }`, f, "bad", "stop"))
	require.NoError(t, err)
	assert.JSONEq(t, `["tool.blocked","no","no",true]`, string(res.Value))

	_, err = runProgram(context.Background(), testProgram(`
try { await tools.stop({}); } catch (e) { return 'caught'; }`, f, "bad", "stop"))
	assert.EqualError(t, err, "held", "nothing the program can catch")
}

// What the program throws is the run call's error: the message and the
// line, with the lines it logged; a syntax error names its line too.
func TestProgramFailureNamesTheLine(t *testing.T) {
	f := &fakeCalls{}
	_, err := runProgram(context.Background(), testProgram("console.log('start');\nconst x = 1;\nnull.boom;\nreturn x;", f))
	var pf *domain.ProgramFailure
	require.ErrorAs(t, err, &pf)
	assert.Equal(t, 3, pf.Line)
	assert.Contains(t, pf.Message, "TypeError")
	assert.Equal(t, []string{"start"}, pf.Logs)

	_, err = runProgram(context.Background(), testProgram("const a = 1;\nthrow new Error('nope');", f))
	require.ErrorAs(t, err, &pf)
	assert.Equal(t, 2, pf.Line)
	assert.Contains(t, pf.Message, "nope")

	_, err = runProgram(context.Background(), testProgram("const a = 1;\nconst = 2;", f))
	require.ErrorAs(t, err, &pf)
	assert.Equal(t, 2, pf.Line)
}

// Test 9 (the wall clock): a program past its timeout is interrupted, and
// the call fails; one that awaits what nothing can settle fails at once.
func TestProgramPastItsTimeoutIsStopped(t *testing.T) {
	p := testProgram("while (true) {}", &fakeCalls{})
	p.Timeout = 50 * time.Millisecond
	_, err := runProgram(context.Background(), p)
	var pf *domain.ProgramFailure
	require.ErrorAs(t, err, &pf)
	assert.Contains(t, pf.Message, "ran past its timeout of 50ms")

	_, err = runProgram(context.Background(), testProgram("await new Promise(() => {});", &fakeCalls{}))
	require.ErrorAs(t, err, &pf)
	assert.Contains(t, pf.Message, "awaits a promise nothing can settle")
}

// Test 8 (the sandbox's half): now() and random() are the recorded calls,
// and Date.now(), new Date() and Math.random() read them, numbered in the
// order the program draws.
func TestProgramTimeAndChanceAreTheRecordedCalls(t *testing.T) {
	res, err := runProgram(context.Background(), testProgram(`
return [now(), Date.now(), new Date().getTime(), new Date(5).getTime(), random(), Math.random()];`, &fakeCalls{}))
	require.NoError(t, err)
	assert.JSONEq(t, `[1700000000001,1700000000002,1700000000003,5,0.1,0.2]`, string(res.Value))
}

// Test 10 (the sandbox's half): the program's scope is the tool table: no
// ctx, no host object, no require, no bundle.
func TestProgramReachesTheToolsOnly(t *testing.T) {
	res, err := runProgram(context.Background(), testProgram(`
return [typeof ctx, typeof host, typeof require, typeof __arbor_app, typeof tools.spawn, Object.keys(tools)];`, &fakeCalls{}, "lookup"))
	require.NoError(t, err)
	assert.JSONEq(t, `["undefined","undefined","undefined","undefined","undefined",["lookup"]]`, string(res.Value))
}

func TestProgramKeepsItsLinesBounded(t *testing.T) {
	res, err := runProgram(context.Background(), testProgram(`for (let i = 0; i < 80; i++) console.log('line ' + i, 'x'.repeat(600)); return 1;`, &fakeCalls{}))
	require.NoError(t, err)
	require.NotEmpty(t, res.Logs)
	last := res.Logs[len(res.Logs)-1]
	assert.True(t, strings.HasPrefix(last, "… ") && strings.HasSuffix(last, "more lines not kept"), last)
	total := 0
	for _, l := range res.Logs[:len(res.Logs)-1] {
		assert.LessOrEqual(t, len(l), programLogLineMax+len("…"))
		total += len(l)
	}
	assert.LessOrEqual(t, total, programLogBytesMax)
}

// Test 11 (the sandbox's half): the tools as TypeScript, nested by their
// dots where they can be, flat where they cannot, with their results.
func TestDeclareToolsAsTypeScript(t *testing.T) {
	out, err := declareTools([]domain.ProgramTool{
		{Name: "billing.lookup", Description: "Looks up\nan invoice.", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`),
			Output: json.RawMessage(`{"type":"object","properties":{"total":{"type":"number"}}}`)},
		{Name: "a", Description: "A.", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "a.b", Description: "A */ B.", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "lookup-order", Description: "Orders."},
	})
	require.NoError(t, err)
	assert.Equal(t, `declare const tools: {
  /** A. */
  a(args: {}): Promise<unknown>;
  /** A *\/ B. */
  "a.b"(args: {}): Promise<unknown>;
  billing: {
    /** Looks up an invoice. */
    lookup(args: { id: string }): Promise<{ total?: number }>;
  };
  /** Orders. */
  "lookup-order"(args: {}): Promise<unknown>;
};
/** Milliseconds since the epoch, recorded: the same when the program runs again (Date.now() and new Date() read it). */
declare function now(): number;
/** A number in [0, 1), recorded: the same when the program runs again (Math.random() reads it). */
declare function random(): number;`, out)
}

// A model often writes a program as a function it then calls, or ends on the
// expression it means as the answer, with no return (seen live, 2026-11-05:
// `async function main() {...}\nmain()` came back null twice). A program's
// last statement, when it is an expression, is its value, as a notebook
// cell's is.
func TestProgramWithoutAReturnHasTheValueOfItsLastExpression(t *testing.T) {
	f := &fakeCalls{answer: func(c domain.ProgramCall) (json.RawMessage, error) {
		return json.RawMessage(`{"tool":"` + c.Tool + `"}`), nil
	}}
	for name, tc := range map[string]struct{ code, want string }{
		"a function it calls": {"async function main() {\n  const a = await tools.a();\n  return [a.tool];\n}\n\nmain()", `["a"]`},
		"with a semicolon":    {"async function main() { return 7; }\nmain();", `7`},
		"a bare expression":   {"const a = await tools.a();\n({ got: a.tool })", `{"got":"a"}`},
		"an explicit return":  {"const a = await tools.a();\nreturn a.tool;", `"a"`},
		"a return, then more": {"if (true) { return 1; }\n2", `1`},
		// seen live the same evening: the whole program is a function it
		// never calls
		"only main, never called":    {"async function main() {\n  const a = await tools.a();\n  return [a.tool];\n}", `["a"]`},
		"only one function":          {"async function answer() { return 5; }", `5`},
		"helpers and main":           {"function twice(n) { return n * 2; }\nasync function main() { return twice(4); }", `8`},
		"main with its helper after": {"async function main() { return twice(4); }\nfunction twice(n) { return n * 2; }", `8`},
	} {
		res, err := runProgram(context.Background(), testProgram(tc.code, f, "a"))
		require.NoError(t, err, name)
		assert.JSONEq(t, tc.want, string(res.Value), name)
		assert.Empty(t, res.Note, name)
	}
}

// A program that comes to nothing says so, so the model's next program ends
// in a return instead of repeating itself.
func TestProgramThatReturnsNothingIsToldSo(t *testing.T) {
	f := &fakeCalls{answer: func(domain.ProgramCall) (json.RawMessage, error) { return json.RawMessage(`{}`), nil }}
	res, err := runProgram(context.Background(), testProgram("const a = await tools.a();\nconst b = 2;", f, "a"))
	require.NoError(t, err)
	assert.JSONEq(t, `null`, string(res.Value))
	assert.Contains(t, res.Note, "return")
	// two functions, neither of them main, and nothing called: nothing to guess
	res, err = runProgram(context.Background(), testProgram("function a1() { return 1; }\nfunction a2() { return 2; }", f, "a"))
	require.NoError(t, err)
	assert.JSONEq(t, `null`, string(res.Value))
	assert.Contains(t, res.Note, "return")
	// a failure keeps the line it happened on: the implied return adds no line
	_, err = runProgram(context.Background(), testProgram("const a = 1;\nnope()", f, "a"))
	var pf *domain.ProgramFailure
	require.ErrorAs(t, err, &pf)
	assert.Equal(t, 2, pf.Line)
}

// The program's deadline is Options.WithTimeout's: a program that spins after its
// first call is stopped when the seam's context ends, with
// no wall-clock wait and none before it ends.
func TestProgramTimeoutIsTheSeams(t *testing.T) {
	asked := make(chan struct{})
	f := &fakeCalls{answer: func(domain.ProgramCall) (json.RawMessage, error) {
		close(asked)
		return json.RawMessage(`1`), nil
	}}
	end := make(chan struct{})
	var armed time.Duration
	seam := func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
		armed = d
		ctx, cancel := context.WithCancel(ctx)
		go func() {
			<-end
			cancel()
		}()
		return ctx, cancel
	}
	p := testProgram("await tools.x(); while (true) {}", f, "x")
	p.Timeout = time.Hour
	done := make(chan error, 1)
	go func() {
		_, err := runProgramWith(context.Background(), p, seam)
		done <- err
	}()
	<-asked // the program is spinning, or about to
	select {
	case err := <-done:
		t.Fatalf("the program ended before its deadline did: %v", err)
	default:
	}
	close(end)
	err := <-done
	var pf *domain.ProgramFailure
	require.ErrorAs(t, err, &pf)
	assert.Contains(t, pf.Message, "ran past its timeout of 1h0m0s")
	assert.Equal(t, time.Hour, armed)
}
