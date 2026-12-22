//go:build ignore

// goshard splits one package's tests across CI jobs so that the split is
// provably a partition: no hand-kept pattern, the shards come from the
// package's own list at run time, and a check fails when the union of what
// the shards ran is not exactly that list.
//
//	go run scripts/goshard.go plan <n> [pkg]             the shard of every test
//	go run scripts/goshard.go run <k> <n> <outdir> [pkg] [-- go test flags]
//	go run scripts/goshard.go runsplit <regexp> match|rest <outdir> <pkg> [-- go test flags]
//	go run scripts/goshard.go verify <n> <dir>...        the shards' outdirs
//
// The list is `go test -list` of the package (tests, examples and fuzz
// targets; a benchmark does not run without -bench), sorted. The split by
// index deals it out: test i goes to shard i mod n. The split by name cuts
// it in two: the names the regexp matches (Go syntax, on the top-level name,
// anchored only as written) and the rest. run k, or runsplit of one side,
// tests exactly its names under -race and records the whole list
// (listed.txt) and the top-level tests that started (ran.txt); a test that
// skips itself has started. It fails when what ran is not what it planned,
// so a name the pattern did not match is seen in the shard that lost it,
// and before it runs anything when its shard is empty: runsplit fails when
// either side is, so a regexp that matches nothing, or everything, fails on
// both sides. verify fails unless every shard saw the same list, no test
// ran in two shards, no shard ran nothing, and together they ran the list
// exactly; it never asks which shard a test was dealt to, so the two
// outdirs of a split by name verify as `verify 2` as they are.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		die("usage: goshard plan|run|runsplit|verify …")
	}
	var err error
	switch os.Args[1] {
	case "plan":
		err = plan(os.Args[2:])
	case "run":
		err = run(os.Args[2:])
	case "runsplit":
		err = runsplit(os.Args[2:])
	case "verify":
		err = verify(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		die(err.Error())
	}
}

func die(msg string) {
	fmt.Fprintln(os.Stderr, "goshard: "+msg)
	os.Exit(2)
}

var listed = regexp.MustCompile(`^(Test|Example|Fuzz)\w*$`)

// list is the package's tests as `go test -list` names them, sorted.
func list(pkg string) ([]string, error) {
	out, err := exec.Command("go", "test", "-list", ".", pkg).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Stderr.Write(exit.Stderr)
		}
		return nil, fmt.Errorf("go test -list %s: %w", pkg, err)
	}
	var names []string
	for _, line := range strings.Split(string(out), "\n") {
		if listed.MatchString(line) {
			names = append(names, line)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("%s lists no test", pkg)
	}
	return names, nil
}

// shard is the names of shard k of n (1-based): every n-th of the sorted list.
func shard(names []string, k, n int) []string {
	var mine []string
	for i, name := range names {
		if i%n == k-1 {
			mine = append(mine, name)
		}
	}
	return mine
}

func count(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%q is not a count of 1 or more", s)
	}
	return n, nil
}

func plan(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: goshard plan <n> [pkg]")
	}
	n, err := count(args[0])
	if err != nil {
		return err
	}
	names, err := list(pkgOf(args[1:]))
	if err != nil {
		return err
	}
	for i, name := range names {
		fmt.Printf("%d\t%s\n", i%n+1, name)
	}
	return nil
}

func pkgOf(args []string) string {
	if len(args) > 0 && args[0] != "--" {
		return args[0]
	}
	return "."
}

// event is one line of `go test -json`.
type event struct {
	Action string
	Test   string
	Output string
}

// flagsOf is what follows "--": the flags handed to go test.
func flagsOf(args []string) []string {
	for i, a := range args {
		if a == "--" {
			return args[i+1:]
		}
	}
	return nil
}

func run(args []string) error {
	if len(args) < 3 {
		return errors.New("usage: goshard run <k> <n> <outdir> [pkg] [-- go test flags]")
	}
	k, err := count(args[0])
	if err != nil {
		return err
	}
	n, err := count(args[1])
	if err != nil {
		return err
	}
	if k > n {
		return fmt.Errorf("shard %d of %d", k, n)
	}
	outdir, rest := args[2], args[3:]
	pkg := pkgOf(rest)
	names, err := list(pkg)
	if err != nil {
		return err
	}
	mine := shard(names, k, n)
	if len(mine) == 0 {
		return fmt.Errorf("shard %d of %d of %s is empty: %d tests", k, n, pkg, len(names))
	}
	return runNames(fmt.Sprintf("shard %d of %d", k, n), pkg, outdir, names, mine, flagsOf(rest))
}

// split is the names the regexp matches and the names it does not.
func split(names []string, re *regexp.Regexp) (match, rest []string) {
	for _, name := range names {
		if re.MatchString(name) {
			match = append(match, name)
		} else {
			rest = append(rest, name)
		}
	}
	return match, rest
}

func runsplit(args []string) error {
	if len(args) < 4 || args[3] == "--" {
		return errors.New("usage: goshard runsplit <regexp> match|rest <outdir> <pkg> [-- go test flags]")
	}
	re, err := regexp.Compile(args[0])
	if err != nil {
		return fmt.Errorf("the regexp %q: %w", args[0], err)
	}
	side, outdir, pkg := args[1], args[2], args[3]
	if side != "match" && side != "rest" {
		return fmt.Errorf("the side %q is neither match nor rest", side)
	}
	names, err := list(pkg)
	if err != nil {
		return err
	}
	match, rest := split(names, re)
	// either side empty fails both: the other side would run the whole list
	// and look like a split
	if len(match) == 0 || len(rest) == 0 {
		return fmt.Errorf("%q splits the %d tests of %s into %d that match and %d that do not: a side is empty", args[0], len(names), pkg, len(match), len(rest))
	}
	mine := match
	if side == "rest" {
		mine = rest
	}
	return runNames(fmt.Sprintf("the side %s of %q", side, args[0]), pkg, outdir, names, mine, flagsOf(args[4:]))
}

// runNames tests exactly mine of the package under -race, recording the
// whole list (names) and the top-level tests that started, and fails when
// what ran is not mine.
func runNames(label, pkg, outdir string, names, mine, flags []string) error {
	if err := os.MkdirAll(outdir, 0o755); err != nil {
		return err
	}
	if err := writeLines(filepath.Join(outdir, "listed.txt"), names); err != nil {
		return err
	}
	fmt.Printf("goshard: %s of %s: %d of %d tests\n", label, pkg, len(mine), len(names))

	goArgs := append([]string{"test", "-race", "-json", "-run", "^(" + strings.Join(mine, "|") + ")$"}, flags...)
	cmd := exec.Command("go", append(goArgs, pkg)...)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	ran, skipped := tell(stdout)
	testErr := cmd.Wait()

	sort.Strings(ran)
	if err := writeLines(filepath.Join(outdir, "ran.txt"), ran); err != nil {
		return err
	}
	sort.Strings(skipped)
	if err := writeLines(filepath.Join(outdir, "skipped.txt"), skipped); err != nil {
		return err
	}
	fmt.Printf("goshard: %s of %s: %d of %d started tests skipped themselves\n", label, pkg, len(skipped), len(ran))
	if testErr != nil {
		return testErr
	}
	if missing, extra := diff(mine, ran); len(missing)+len(extra) > 0 {
		return fmt.Errorf("%s ran %d tests, planned %d: not run %v, not planned %v", label, len(ran), len(mine), missing, extra)
	}
	return nil
}

// tell prints the run as `go test` would without -v (the package's own
// lines, and the output of a test that failed or never finished), and the
// output of a top-level test that skipped itself, so a skip is seen; it
// returns the top-level tests that started and those that skipped.
func tell(r interface{ Read([]byte) (int, error) }) (ran, skipped []string) {
	open := map[string]*bytes.Buffer{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			fmt.Println(sc.Text()) // a build failure is plain text
			continue
		}
		if e.Test == "" {
			if e.Action == "output" {
				fmt.Print(e.Output)
			}
			if e.Action == "fail" {
				// a panic or a timeout: whatever was still running says why
				for _, name := range sorted(open) {
					os.Stdout.Write(open[name].Bytes())
				}
			}
			continue
		}
		top, _, _ := strings.Cut(e.Test, "/")
		switch e.Action {
		case "run":
			if e.Test == top {
				ran = append(ran, top)
				open[top] = &bytes.Buffer{}
			}
		case "output":
			if b := open[top]; b != nil {
				b.WriteString(e.Output)
			}
		case "fail":
			if e.Test == top && open[top] != nil {
				os.Stdout.Write(open[top].Bytes())
				delete(open, top)
			}
		case "skip":
			if e.Test == top && open[top] != nil {
				skipped = append(skipped, top)
				os.Stdout.Write(open[top].Bytes())
				delete(open, top)
			}
		case "pass":
			if e.Test == top {
				delete(open, top)
			}
		}
	}
	return ran, skipped
}

func sorted(m map[string]*bytes.Buffer) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func verify(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: goshard verify <n> <dir>...")
	}
	n, err := count(args[0])
	if err != nil {
		return err
	}
	dirs := args[1:]
	if len(dirs) != n {
		return fmt.Errorf("%d shards expected, %d given", n, len(dirs))
	}
	var want []string
	by := map[string]string{}
	var all []string
	for i, dir := range dirs {
		names, err := readLines(filepath.Join(dir, "listed.txt"))
		if err != nil {
			return err
		}
		if i == 0 {
			want = names
		} else if missing, extra := diff(want, names); len(missing)+len(extra) > 0 {
			return fmt.Errorf("%s lists other tests than %s: only in the first %v, only in this one %v", dir, dirs[0], missing, extra)
		}
		ran, err := readLines(filepath.Join(dir, "ran.txt"))
		if err != nil {
			return err
		}
		if len(ran) == 0 {
			return fmt.Errorf("%s ran no test", dir)
		}
		for _, name := range ran {
			if other, twice := by[name]; twice {
				return fmt.Errorf("%s ran in %s and in %s", name, other, dir)
			}
			by[name] = dir
			all = append(all, name)
		}
	}
	if len(want) == 0 {
		return errors.New("the shards list no test")
	}
	if missing, extra := diff(want, all); len(missing)+len(extra) > 0 {
		return fmt.Errorf("the shards ran %d tests of %d listed: never run %v, run but not listed %v", len(all), len(want), missing, extra)
	}
	fmt.Printf("goshard: %d shards ran the %d listed tests, each once\n", n, len(want))
	return nil
}

// diff is what a has that b lacks, and what b has that a lacks.
func diff(a, b []string) (onlyA, onlyB []string) {
	in := func(s []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range s {
			m[x] = true
		}
		return m
	}
	ma, mb := in(a), in(b)
	for _, x := range a {
		if !mb[x] {
			onlyA = append(onlyA, x)
		}
	}
	for _, x := range b {
		if !ma[x] {
			onlyB = append(onlyB, x)
		}
	}
	return onlyA, onlyB
}

func writeLines(path string, lines []string) error {
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func readLines(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}
