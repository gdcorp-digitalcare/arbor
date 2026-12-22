package script

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grafana/sobek"
	"github.com/grafana/sobek/ast"
	"github.com/grafana/sobek/parser"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/tsgen"
)

// The run tool's sandbox (domain.ProgramHost, docs/model.md §3.3 "The run
// tool"). A program is the body of an async function the model wrote; it
// runs in a VM of its own, made for the one run: nothing of the bundle is
// in it (no ctx, no host object, no require, no other agent's tools), only
// the ECMAScript built-ins and what is set here: `tools`, the agent's tools
// a program may call as async functions; now() and random(), recorded by
// the loop, behind Date.now(), new Date() and Math.random() too; and a
// console whose lines come back with the result. Every call goes to the
// loop (Program.Call), which runs it through its stages and journals it;
// the VM keeps the program's memory between calls. The program is data
// (the run call's arguments, journaled), so a resumed turn runs the code
// it ran before.

// programHost is the activation's ProgramHost, handed to the loop with the
// turn (runLoop).
type programHost struct {
	// withTimeout derives the program's deadline (Options.WithTimeout)
	withTimeout func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)
}

func (programHost) Declare(tools []domain.ProgramTool) (string, error) { return declareTools(tools) }

func (h programHost) Run(ctx context.Context, p domain.Program) (domain.ProgramResult, error) {
	return runProgramWith(ctx, p, h.withTimeout)
}

// The console's bounds: lines kept, the bytes of one line, and in all.
const (
	programLogLines    = 50
	programLogLineMax  = 500
	programLogBytesMax = 8 << 10
)

// declareTools renders the tools as the TypeScript the run tool's
// description carries: `declare const tools: {...}` nested by the paths
// domain.ProgramToolPaths gives, each a method with its description, its
// parameters and its result (unknown where the tool declares no output),
// and the recorded clock and chance.
func declareTools(tools []domain.ProgramTool) (string, error) {
	type node struct {
		kids map[string]*node
		tool *domain.ProgramTool
	}
	root := &node{kids: map[string]*node{}}
	names := make([]string, 0, len(tools))
	byName := map[string]*domain.ProgramTool{}
	for i := range tools {
		names = append(names, tools[i].Name)
		byName[tools[i].Name] = &tools[i]
	}
	for name, path := range domain.ProgramToolPaths(names) {
		n := root
		for _, part := range path {
			k := n.kids[part]
			if k == nil {
				k = &node{kids: map[string]*node{}}
				n.kids[part] = k
			}
			n = k
		}
		n.tool = byName[name]
	}
	var b strings.Builder
	var render func(n *node, indent string) error
	render = func(n *node, indent string) error {
		keys := make([]string, 0, len(n.kids))
		for k := range n.kids {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			kid := n.kids[k]
			if t := kid.tool; t != nil {
				params := "{}"
				if len(t.Parameters) > 0 {
					s, err := tsgen.TypeString(t.Parameters)
					if err != nil {
						return fmt.Errorf("%s: params: %w", t.Name, err)
					}
					params = s
				}
				result := "unknown"
				if len(t.Output) > 0 {
					s, err := tsgen.TypeString(t.Output)
					if err != nil {
						return fmt.Errorf("%s: output: %w", t.Name, err)
					}
					result = s
				}
				if d := docComment(t.Description); d != "" {
					fmt.Fprintf(&b, "%s/** %s */\n", indent, d)
				}
				fmt.Fprintf(&b, "%s%s(args: %s): Promise<%s>;\n", indent, tsKey(k), params, result)
			}
			if len(kid.kids) > 0 {
				fmt.Fprintf(&b, "%s%s: {\n", indent, tsKey(k))
				if err := render(kid, indent+"  "); err != nil {
					return err
				}
				fmt.Fprintf(&b, "%s};\n", indent)
			}
		}
		return nil
	}
	b.WriteString("declare const tools: {\n")
	if err := render(root, "  "); err != nil {
		return "", err
	}
	b.WriteString("};\n")
	b.WriteString("/** Milliseconds since the epoch, recorded: the same when the program runs again (Date.now() and new Date() read it). */\n")
	b.WriteString("declare function now(): number;\n")
	b.WriteString("/** A number in [0, 1), recorded: the same when the program runs again (Math.random() reads it). */\n")
	b.WriteString("declare function random(): number;")
	return b.String(), nil
}

// docComment is a description as one line of a doc comment.
func docComment(s string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "*/", "*\\/")
}

// tsKey is a property name as TypeScript writes it: bare when it is an
// identifier, quoted otherwise.
func tsKey(k string) string {
	if p := domain.ProgramToolPaths([]string{k})[k]; len(p) == 1 && p[0] == k && !strings.ContainsAny(k, ".-") && identifierRE.MatchString(k) {
		return k
	}
	q, _ := json.Marshal(k)
	return string(q)
}

var identifierRE = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// program is one run of a program: its VM, the queue the calls' settlements
// come back on, and what it counted and logged.
type program struct {
	p    domain.Program
	vm   *sobek.Runtime
	loop *eventLoop
	// ctx is the turn's: the calls run under it. drive bounds every VM
	// entry: the program's wall clock.
	ctx   context.Context
	drive context.Context
	occ   map[string]int // calls by tool and arguments
	nowN  int
	randN int
	logs  []string
	bytes int
	more  int
	wg    sync.WaitGroup
}

// errProgramStop ends the drive when a call stopped the program (a held
// call, the turn's failure): the error the call returned.
type errProgramStop struct{ err error }

func (e errProgramStop) Error() string { return e.err.Error() }

// runProgram runs p to its end in a VM of its own.
func runProgram(ctx context.Context, p domain.Program) (domain.ProgramResult, error) {
	return runProgramWith(ctx, p, nil)
}

// runProgramWith is runProgram with the program's deadline derived by
// withTimeout; nil is context.WithTimeout.
func runProgramWith(ctx context.Context, p domain.Program, withTimeout func(context.Context, time.Duration) (context.Context, context.CancelFunc)) (domain.ProgramResult, error) {
	if withTimeout == nil {
		withTimeout = context.WithTimeout
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = domain.DefaultRunTimeout
	}
	drive, cancel := withTimeout(ctx, timeout)
	defer cancel()
	pr := &program{p: p, vm: sobek.New(), loop: newEventLoop(), ctx: ctx, drive: drive, occ: map[string]int{}}
	// every call in flight settles before the run returns, whatever ended
	// it: its outcome is the loop's to journal
	defer pr.wg.Wait()
	if err := pr.install(); err != nil {
		return domain.ProgramResult{}, err
	}
	prg, err := sobek.Compile("program.js", "(async function () {"+impliedReturn(p.Code)+"\n})", false)
	if err != nil {
		return domain.ProgramResult{}, pr.failure(err.Error(), syntaxLine(err.Error()))
	}
	var promise *sobek.Promise
	err = guard(drive, pr.vm, func() error {
		fn, err := pr.vm.RunProgram(prg)
		if err != nil {
			return err
		}
		call, ok := sobek.AssertFunction(fn)
		if !ok {
			return errors.New("the program is no function")
		}
		v, err := call(sobek.Undefined())
		if err != nil {
			return err
		}
		promise, _ = promiseOf(v)
		return nil
	})
	if err == nil {
		settled := func() bool { return promise == nil || promise.State() != sobek.PromiseStatePending }
		err = pr.loop.run(drive, settled)
	}
	var stop errProgramStop
	switch {
	case errors.As(err, &stop):
		return domain.ProgramResult{}, stop.err
	case ctx.Err() != nil:
		return domain.ProgramResult{}, ctx.Err()
	case drive.Err() != nil:
		return domain.ProgramResult{}, pr.failure(fmt.Sprintf("it ran past its timeout of %s and was stopped", timeout), 0)
	case errors.Is(err, errStalled):
		return domain.ProgramResult{}, pr.failure("it awaits a promise nothing can settle", 0)
	case err != nil:
		return domain.ProgramResult{}, pr.thrown(jsErr(err))
	}
	if promise != nil && promise.State() == sobek.PromiseStateRejected {
		return domain.ProgramResult{}, pr.thrown(rejection(promise.Result()))
	}
	var result sobek.Value = sobek.Undefined()
	if promise != nil {
		result = promise.Result()
	}
	note := ""
	if result == nil || sobek.IsUndefined(result) {
		note = domain.ProgramReturnedNothing
	}
	value, err := stringify(pr.vm, result)
	if err != nil {
		return domain.ProgramResult{}, pr.failure("its return value is no JSON value: "+jsErr(err).Error(), 0)
	}
	return domain.ProgramResult{Value: value, Logs: pr.lines(), Note: note}, nil
}

// impliedReturn gives a program that ends on an expression that
// expression's value, as a notebook cell has: a model often writes a
// function and then calls it (`main()`), or only defines it, or ends on the
// object it means as the answer, with no return, and the program would come
// to nothing. The
// return is written in front of the last statement, on its own line, so a
// failure still names the line the model wrote. Code that does not parse is
// returned as it came: the compile reports it.
func impliedReturn(code string) string {
	const head = "(async function () {"
	prog, err := parser.ParseFile(nil, "program.js", head+code+"\n})", 0)
	if err != nil || len(prog.Body) != 1 {
		return code
	}
	es, ok := prog.Body[0].(*ast.ExpressionStatement)
	if !ok {
		return code
	}
	fn, ok := es.Expression.(*ast.FunctionLiteral)
	if !ok || fn.Body == nil || len(fn.Body.List) == 0 {
		return code
	}
	if name := onlyFunctions(fn.Body.List); name != "" {
		// the whole program is functions it never calls: run the one it
		// means (main, or the only one)
		return code + "\nreturn " + name + "();"
	}
	last, ok := fn.Body.List[len(fn.Body.List)-1].(*ast.ExpressionStatement)
	if !ok {
		return code
	}
	at := int(last.Idx0()) - 1 - len(head) // Idx is 1-based, into the wrapped source
	if at < 0 || at > len(code) {
		return code
	}
	// the node starts inside any parentheses around the expression
	// (`({ a: 1 })`): the return goes in front of them
	for {
		j := at
		for j > 0 && (code[j-1] == ' ' || code[j-1] == '\t') {
			j--
		}
		if j == 0 || code[j-1] != '(' {
			break
		}
		at = j - 1
	}
	return code[:at] + "return " + code[at:]
}

// onlyFunctions names the function a program means to run when every
// statement of it declares a function and so nothing would run: main when
// it declares one, else the only function it declares; "" otherwise.
func onlyFunctions(list []ast.Statement) string {
	var names []string
	for _, st := range list {
		d, ok := st.(*ast.FunctionDeclaration)
		if !ok || d.Function == nil || d.Function.Name == nil {
			return ""
		}
		names = append(names, string(d.Function.Name.Name))
	}
	for _, n := range names {
		if n == "main" {
			return n
		}
	}
	if len(names) == 1 {
		return names[0]
	}
	return ""
}

// install sets the program's globals: tools, now, random (behind the
// clock and chance the VM's Date and Math read), console.
func (pr *program) install() error {
	vm := pr.vm
	vm.SetTimeSource(func() time.Time { pr.nowN++; return time.UnixMilli(pr.p.Now(pr.nowN)) })
	vm.SetRandSource(func() float64 { pr.randN++; return pr.p.Random(pr.randN) })
	tools := vm.NewObject()
	for name, path := range domain.ProgramToolPaths(pr.p.Tools) {
		obj := tools
		for _, part := range path[:len(path)-1] {
			next, ok := obj.Get(part).(*sobek.Object)
			if !ok || next == nil {
				next = vm.NewObject()
				if err := obj.Set(part, next); err != nil {
					return err
				}
			}
			obj = next
		}
		if err := obj.Set(path[len(path)-1], hostFn(vm, pr.toolFn(name))); err != nil {
			return err
		}
	}
	console := vm.NewObject()
	for _, level := range []string{"log", "info", "warn", "error", "debug"} {
		if err := console.Set(level, hostFn(vm, pr.logFn())); err != nil {
			return err
		}
	}
	for k, v := range map[string]any{
		"tools":   tools,
		"console": console,
		// the same recorded clock and chance Date.now() and Math.random() read
		"now": hostFn(vm, func(sobek.FunctionCall) sobek.Value {
			pr.nowN++
			return vm.ToValue(pr.p.Now(pr.nowN))
		}),
		"random": hostFn(vm, func(sobek.FunctionCall) sobek.Value {
			pr.randN++
			return vm.ToValue(pr.p.Random(pr.randN))
		}),
	} {
		if err := vm.Set(k, v); err != nil {
			return err
		}
	}
	return nil
}

// toolFn is one tool as the program calls it: one object of arguments in,
// a promise of the result out. The call is numbered here, on the VM, in the
// order the program makes it; it runs off the VM, and its settlement comes
// back on the program's queue.
func (pr *program) toolFn(name string) func(sobek.FunctionCall) sobek.Value {
	return func(call sobek.FunctionCall) sobek.Value {
		vm := pr.vm
		arg := call.Argument(0)
		args := json.RawMessage(`{}`)
		if !sobek.IsUndefined(arg) && !sobek.IsNull(arg) {
			obj, isObj := arg.(*sobek.Object)
			if !isObj || obj.ClassName() == "Array" || obj.ClassName() == "Function" {
				p, _, reject := vm.NewPromise()
				_ = reject(vm.NewTypeError(fmt.Sprintf("tools.%s takes one object of arguments", name)))
				return vm.ToValue(p)
			}
			raw, err := stringify(vm, arg)
			if err != nil {
				panic(err)
			}
			args = canonicalJSON(raw)
		}
		key := name + "\x00" + string(args)
		pr.occ[key]++
		in := domain.ProgramCall{Tool: name, Args: args, N: pr.occ[key]}
		p, resolve, reject := vm.NewPromise()
		done := pr.loop.begin()
		pr.wg.Add(1)
		go func() {
			defer pr.wg.Done()
			defer done()
			// the call runs under the turn's ctx, not the program's clock: a
			// call in flight when the clock runs out finishes and is
			// journaled, and the program is stopped after it
			out, err := recovering(pr.ctx, func(ctx context.Context) (any, error) {
				return pr.p.Call(ctx, in)
			})
			pr.loop.post(func() error {
				var ce *domain.ProgramCallError
				switch {
				case err == nil:
					return guard(pr.drive, vm, func() error {
						raw, _ := out.(json.RawMessage)
						v, err := settleValue(vm, JSONResult(raw))
						if err != nil {
							return reject(vm.NewGoError(err))
						}
						return resolve(v)
					})
				case errors.As(err, &ce):
					return guard(pr.drive, vm, func() error {
						e := vm.NewGoError(errors.New(ce.Reason))
						_ = e.Set("code", ce.Code)
						_ = e.Set("reason", ce.Reason)
						return reject(e)
					})
				default:
					return errProgramStop{err: err}
				}
			})
		}()
		return vm.ToValue(p)
	}
}

// logFn is console.log and its siblings: the arguments joined as a line
// (a string as itself, anything else as JSON), kept within the bounds.
func (pr *program) logFn() func(sobek.FunctionCall) sobek.Value {
	return func(call sobek.FunctionCall) sobek.Value {
		parts := make([]string, 0, len(call.Arguments))
		for _, a := range call.Arguments {
			if s, ok := a.Export().(string); ok {
				parts = append(parts, s)
				continue
			}
			raw, err := stringify(pr.vm, a)
			if err != nil || string(raw) == "null" && !sobek.IsNull(a) {
				parts = append(parts, a.String())
				continue
			}
			parts = append(parts, string(raw))
		}
		line := strings.Join(parts, " ")
		if len(line) > programLogLineMax {
			line = line[:programLogLineMax] + "…"
		}
		if len(pr.logs) >= programLogLines || pr.bytes+len(line) > programLogBytesMax {
			pr.more++
			return sobek.Undefined()
		}
		pr.logs = append(pr.logs, line)
		pr.bytes += len(line)
		return sobek.Undefined()
	}
}

// lines is what the program logged, with a note of what was dropped.
func (pr *program) lines() []string {
	out := append([]string(nil), pr.logs...)
	if pr.more > 0 {
		out = append(out, fmt.Sprintf("… %d more lines not kept", pr.more))
	}
	return out
}

// failure is the program's own failure, with its lines.
func (pr *program) failure(msg string, line int) error {
	return &domain.ProgramFailure{Message: msg, Line: line, Logs: pr.lines()}
}

// thrown is what the program threw: its message and the line it threw at.
func (pr *program) thrown(err error) error {
	var se *scriptError
	if errors.As(err, &se) {
		msg := se.msg
		if strings.HasPrefix(msg, "GoError: ") {
			msg = strings.TrimPrefix(msg, "GoError: ")
		}
		return pr.failure(msg, stackLine(se.stack))
	}
	return pr.failure(err.Error(), 0)
}

var (
	stackLineRE  = regexp.MustCompile(`program\.js:(\d+):`)
	syntaxLineRE = regexp.MustCompile(`[Ll]ine (\d+):`)
)

// stackLine is the line of the program a stack names first.
func stackLine(stack string) int {
	if m := stackLineRE.FindStringSubmatch(stack); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// syntaxLine is the line a syntax error names.
func syntaxLine(msg string) int {
	if m := syntaxLineRE.FindStringSubmatch(msg); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return stackLine(msg)
}

// canonicalJSON is a JSON value with its objects' keys sorted (numbers as
// written), so a call's arguments compare whatever order they were built
// in.
func canonicalJSON(raw json.RawMessage) json.RawMessage {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return raw
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}
