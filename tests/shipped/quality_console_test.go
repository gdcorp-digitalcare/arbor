package shipped_test

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/check"
	"github.com/loaapp/arbor/module/quality/match"
)

// The console's quality types (web/src/infra/quality.ts) mirror the
// module's JSON field for field (docs/2026-10-04-design-resource.md §7 "The
// console"): each exported interface has the fields of its Go type's JSON
// tags, no more, no fewer, and a field the server may leave out
// (omitempty) is optional on the console's side; each string union holds
// the module's values.
func TestConsoleQualityTypesMirrorTheModule(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "infra", "quality.ts"))
	require.NoError(t, err)
	ts := tsInterfaces(string(raw))

	mirrors := map[string]struct {
		goType   any
		response bool // read by the console: what Go may omit is optional
	}{
		"QualityOrigin":           {quality.Origin{}, true},
		"QualityFeed":             {quality.Feed{}, true},
		"QualityUntil":            {quality.Until{}, true},
		"QualityBase":             {quality.Base{}, true},
		"QualityPolicy":           {quality.Policy{}, true},
		"QualitySimulated":        {quality.Simulated{}, true},
		"QualitySlice":            {match.Slice{}, true},
		"QualitySource":           {quality.Source{}, true},
		"QualityGradeRef":         {quality.GradeRef{}, true},
		"QualityHitRef":           {quality.HitRef{}, true},
		"QualityCase":             {quality.Case{}, true},
		"QualityCaseMarks":        {quality.CaseMarks{}, true},
		"QualityBands":            {quality.Bands{}, true},
		"QualityBenchmark":        {quality.Benchmark{}, true},
		"QualityHoldoutPolicy":    {quality.HoldoutPolicy{}, true},
		"QualityObjectiveTerm":    {quality.ObjectiveTerm{}, true},
		"QualityObjective":        {quality.Objective{}, true},
		"QualityPromotion":        {quality.Promotion{}, true},
		"QualityCandidate":        {quality.Candidate{}, true},
		"QualityGather":           {quality.Gather{}, true},
		"QualityMatchRef":         {quality.MatchRef{}, true},
		"QualityConclusion":       {quality.Conclusion{}, true},
		"QualityExperiment":       {quality.Experiment{}, true},
		"QualityConcluded":        {quality.Concluded{}, true},
		"QualityBaseDiff":         {quality.BaseDiff{}, true},
		"QualityWarning":          {quality.Warning{}, true},
		"QualityRunOwner":         {quality.RunOwner{}, true},
		"QualityArm":              {quality.Arm{}, true},
		"QualityProbePoint":       {quality.Probe{}, true},
		"QualityRun":              {quality.Run{}, true},
		"QualityRepeat":           {quality.Repeat{}, true},
		"QualityCostSpread":       {quality.CostSpread{}, true},
		"QualityReplay":           {quality.Replay{}, true},
		"QualityComparison":       {quality.Comparison{}, true},
		"QualityVerdict":          {check.Verdict{}, true},
		"QualityJudgeGrade":       {quality.JudgeGrade{}, true},
		"QualityGradeSource":      {quality.GradeSource{}, true},
		"QualityGrade":            {quality.Grade{}, true},
		"QualityMeasure":          {quality.Measure{}, true},
		"QualityGradeAggregate":   {quality.GradeAggregate{}, true},
		"QualityFired":            {quality.Fired{}, true},
		"QualityEvalSummary":      {quality.EvalSummary{}, true},
		"QualityArmSummary":       {quality.ArmSummary{}, true},
		"QualityGradeBrief":       {quality.GradeBrief{}, true},
		"QualityReplaySummary":    {quality.ReplaySummary{}, true},
		"QualitySummary":          {quality.Summary{}, true},
		"QualityGridCell":         {quality.GridCell{}, true},
		"QualityArmCost":          {quality.ArmCost{}, true},
		"QualityReportRun":        {quality.ReportRun{}, true},
		"QualityRunRulers":        {quality.RunRulers{}, true},
		"QualityLineagePoint":     {quality.LineagePoint{}, true},
		"QualityCandidateView":    {quality.CandidateView{}, true},
		"QualityExperimentReport": {quality.ExperimentReport{}, true},
		"QualityCurrentView":      {quality.CurrentView{}, true},
		"QualityRowVerdict":       {quality.RowVerdict{}, true},
		"QualityExperimentRow":    {quality.ExperimentRow{}, true},
		"QualityBenchmarkReading": {quality.BenchmarkReading{}, true},
		"QualityBenchmarkPoint":   {quality.BenchmarkPoint{}, true},
		"QualityHeatCell":         {quality.HeatCell{}, true},
		"QualityHeatRow":          {quality.HeatRow{}, true},
		"QualityHeatmap":          {quality.Heatmap{}, true},
		"QualityEvalJudge":        {quality.EvalJudge{}, true},
		"QualityEval":             {quality.Eval{}, true},
		"QualityProbeAnswer":      {quality.ProbeAnswer{}, true},
		"QualityFormalized":       {quality.Formalized{}, true},
		"QualityMeanN":            {quality.MeanN{}, true},
		"QualityHeatRevision":     {quality.HeatRevision{}, true},
		"QualityHeatProfile":      {quality.HeatProfile{}, true},
		"QualityExperimentCases":  {quality.ExperimentCases{}, true},
		"QualityCaseRow":          {quality.CaseRow{}, true},
		"QualityCaseGrade":        {quality.CaseGrade{}, true},
		"QualityBenchmarkPage":    {quality.BenchmarkPage{}, true},
		"QualityCaseTally":        {quality.CaseTally{}, true},
		"QualityRunHead":          {quality.RunHead{}, true},
		"QualityRunView":          {quality.RunView{}, true},
		"QualityRunViewHead":      {quality.RunViewHead{}, true},
		"QualityRunProgress":      {quality.RunProgress{}, true},
		"QualityRunCell":          {quality.RunCell{}, true},
		"QualityRunFooter":        {quality.RunFooter{}, true},
		"QualityFooterArm":        {quality.FooterArm{}, true},
		"QualityCellPage":         {quality.CellPage{}, true},
		"QualityTranscripts":      {quality.Transcripts{}, true},
		"QualityTranscript":       {quality.Transcript{}, true},
		"QualityStepView":         {quality.StepView{}, true},
		"QualityCellGrade":        {quality.CellGrade{}, true},
		"QualityCheckRow":         {quality.CheckRow{}, true},
		"QualityStepDiff":         {quality.StepDiff{}, true},
		"QualityProbeRow":         {quality.ProbeRow{}, true},
		"QualityKeptCase":         {quality.KeptCase{}, true},
	}
	var names []string
	for name := range ts {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		_, ok := mirrors[name]
		assert.True(t, ok, "quality.ts exports %s, which this test does not pair with a Go type", name)
	}
	for name, m := range mirrors {
		fields, ok := ts[name]
		if !assert.True(t, ok, "quality.ts has no interface %s", name) {
			continue
		}
		tags := jsonTags(reflect.TypeOf(m.goType))
		assert.ElementsMatch(t, keys(tags), keys(fields), "%s's fields against %T's JSON tags", name, m.goType)
		if !m.response {
			continue
		}
		for field, omitempty := range tags {
			if optional, ok := fields[field]; ok && omitempty {
				assert.True(t, optional, "%s.%s: the server leaves it out when empty (omitempty), so the console's type marks it optional", name, field)
			}
		}
	}

	unions := tsUnions(string(raw))
	for name, want := range map[string][]string{
		"QualityFeedKind":          {quality.FeedRecorded, quality.FeedGiven, quality.FeedSimulated},
		"QualityUntilKind":         {quality.UntilSteps, quality.UntilReply, quality.UntilTurn, quality.UntilRest, quality.UntilClose, quality.UntilNone},
		"QualityOutcome":           {quality.OutcomeMet, quality.OutcomeGivenUp, quality.OutcomeLimit, quality.OutcomeUntil, quality.OutcomeError},
		"QualityRunStatus":         {string(quality.RunPlanned), string(quality.RunRunning), string(quality.RunDone), string(quality.RunFailed), string(quality.RunCancelled)},
		"QualityCandidateStatus":   {string(quality.CandidateProposed), string(quality.CandidateRun), string(quality.CandidateDropped), string(quality.CandidatePromoted)},
		"QualityExperimentStatus":  {string(quality.ExperimentProposed), string(quality.ExperimentTesting), string(quality.ExperimentConcluded)},
		"QualityConclusionOutcome": {quality.OutcomePromoted, quality.OutcomeAbandoned},
		"QualityRunOwnerKind":      {quality.OwnerProbe, quality.OwnerExperiment, quality.OwnerBenchmark},
		"QualityGradeSourceKind":   {quality.SourceOnDemand, quality.SourceRun, quality.SourceProbe, quality.SourceMonitor},
		"QualityRunKind":           {quality.RunExperiment, quality.RunHoldout, quality.RunOfBenchmark},
		"QualityBand":              {quality.BandGood, quality.BandAcceptable, quality.BandPoor},
		"QualityCellState":         {quality.CellNotRun, quality.CellRunning, quality.CellDone},
		"QualityVerdictStatus":     {string(check.Pass), string(check.Fail), string(check.NA)},
	} {
		assert.ElementsMatch(t, want, unions[name], "quality.ts's %s", name)
	}
}

// jsonTags is a struct type's JSON field names (embedded structs
// flattened), each with whether it is omitempty.
func jsonTags(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if f.Anonymous && tag == "" {
			for k, v := range jsonTags(f.Type) {
				out[k] = v
			}
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = strings.Contains(opts, "omitempty")
	}
	return out
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var (
	tsComment   = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*`)
	tsInterface = regexp.MustCompile(`export interface (\w+)(?:\s+extends\s+[\w, ]+)?\s*\{`)
	tsField     = regexp.MustCompile(`(?:^|[;{\s])(\w+)(\?)?\s*:`)
	tsUnion     = regexp.MustCompile(`export type (\w+)\s*=\s*((?:\s*\|?\s*'[^']*')+)\s*;`)
	tsLiteral   = regexp.MustCompile(`'([^']*)'`)
)

// tsInterfaces reads a TypeScript file's exported interfaces: each one's
// top-level fields and whether each is optional (an inline object type's
// fields are its field's, not the interface's).
func tsInterfaces(src string) map[string]map[string]bool {
	src = tsComment.ReplaceAllString(src, "")
	out := map[string]map[string]bool{}
	for _, m := range tsInterface.FindAllStringSubmatchIndex(src, -1) {
		name := src[m[2]:m[3]]
		depth, i := 1, m[1]
		var top strings.Builder
		for ; i < len(src) && depth > 0; i++ {
			switch c := src[i]; c {
			case '{', '(', '[', '<':
				depth++
				top.WriteByte(' ')
			case '}', ')', ']', '>':
				depth--
				top.WriteByte(' ')
			default:
				if depth == 1 {
					top.WriteByte(c)
				} else {
					top.WriteByte(' ')
				}
			}
		}
		fields := map[string]bool{}
		for _, f := range tsField.FindAllStringSubmatch(top.String(), -1) {
			fields[f[1]] = f[2] == "?"
		}
		out[name] = fields
	}
	return out
}

// tsUnions reads a TypeScript file's exported unions of string literals.
func tsUnions(src string) map[string][]string {
	src = tsComment.ReplaceAllString(src, "")
	out := map[string][]string{}
	for _, m := range tsUnion.FindAllStringSubmatch(src, -1) {
		for _, l := range tsLiteral.FindAllStringSubmatch(m[2], -1) {
			out[m[1]] = append(out[m[1]], l[1])
		}
	}
	return out
}
