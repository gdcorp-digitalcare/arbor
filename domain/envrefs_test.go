package domain_test

import (
	"strings"
	"testing"

	"github.com/loaapp/arbor/domain"
)

func TestNodeEnvNamesHoldTheReservedFamilies(t *testing.T) {
	got := domain.NodeEnvNames("")
	for _, want := range []string{"ARBOR_*", "AWS_*", "GOOGLE_*", "GCP_*", "AZURE_*"} {
		if !contains(got, want) {
			t.Errorf("NodeEnvNames lacks %s: %v", want, got)
		}
	}
	if got := domain.NodeEnvNames("ROOTKEY"); !contains(got, "ROOTKEY") {
		t.Errorf("the master key's variable is reserved: %v", got)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestMasterKeyEnvVar(t *testing.T) {
	for ref, want := range map[string]string{
		"${ROOT}":         "ROOT",
		" ${ROOT} ":       "ROOT",
		"secret:ROOT":     "ROOT",
		"secret:env/root": "root", // the pinned spelling reserves its variable too (an embedder's resolver may map env/X onto X; review S1 of the root-key PR)
		"":                "",
		"literal":         "",
		"x${ROOT}":        "ROOT",
	} {
		if got := domain.MasterKeyEnvVar(ref); got != want {
			t.Errorf("MasterKeyEnvVar(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestEnvRefPolicyAllowsOnlyWhatIsListed(t *testing.T) {
	p, err := domain.NewEnvRefPolicy("OPENAI_KEY, STRIPE_*", "")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"OPENAI_KEY":    true,
		"STRIPE_SECRET": true,
		"STRIPE_":       true,
		"STRIPE":        false,
		"OPENAI_KEY2":   false,
		"HOME":          false,
		"PATH":          false,
		"ARBOR_SECRET":  false,
		"AWS_ACCESS":    false,
	} {
		if got := p.Allows(name); got != want {
			t.Errorf("Allows(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestEnvRefPolicyEmptyAllowsNothing(t *testing.T) {
	var zero domain.EnvRefPolicy
	p, err := domain.NewEnvRefPolicy("", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"HOME", "OPENAI_KEY", "ARBOR_SECRET"} {
		if zero.Allows(n) || p.Allows(n) {
			t.Errorf("an empty policy allows %s", n)
		}
	}
}

func TestEnvRefPolicyRefusesAListThatNamesOrCoversAReservedName(t *testing.T) {
	for _, list := range []string{
		"ARBOR_SECRET", "ARBOR_*", "AWS_SECRET_ACCESS_KEY", "AWS_*", "AWS_ACC*", "GOOGLE_APPLICATION_CREDENTIALS",
		"GCP_*", "AZURE_CLIENT_SECRET", "A*", "*", "AR*", "OK_KEY,ARBOR_POSTGRES_URL", "aws_x", "ROOT", "RO*",
	} {
		_, err := domain.NewEnvRefPolicy(list, "${ROOT}")
		if !domain.HasCode(err, "req.invalid") {
			t.Errorf("list %q: want req.invalid, got %v", list, err)
			continue
		}
		if !strings.Contains(err.Error(), "reserved") {
			t.Errorf("list %q: the refusal does not say reserved: %v", list, err)
		}
	}
}

func TestEnvRefPolicyRefusesAMalformedList(t *testing.T) {
	for _, list := range []string{"A-B", "X*Y", "1ABC", "a b", "$X", "${X}"} {
		if _, err := domain.NewEnvRefPolicy(list, ""); !domain.HasCode(err, "req.invalid") {
			t.Errorf("list %q: want req.invalid, got %v", list, err)
		}
	}
}

func TestEnvRefPolicyReservedBeatsTheList(t *testing.T) {
	p, err := domain.NewEnvRefPolicy("OK_*", "${ROOT}")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"ARBOR_SECRET", "AWS_X", "GOOGLE_X", "GCP_X", "AZURE_X", "ROOT", "arbor_secret"} {
		if !p.Reserved(n) || p.Allows(n) {
			t.Errorf("%s: reserved=%v allows=%v", n, p.Reserved(n), p.Allows(n))
		}
	}
	if p.Reserved("OK_A") || !p.Allows("OK_A") {
		t.Error("OK_A is listed and not reserved")
	}
}

func TestEnvRefDetailsNameTheVariableAndTheFlagAndNeverAValue(t *testing.T) {
	p, _ := domain.NewEnvRefPolicy("LISTED", "")
	if ds := domain.EnvRefDetails(p, "k", "${LISTED}/x"); len(ds) != 0 {
		t.Errorf("a listed name passes: %v", ds)
	}
	if ds := domain.EnvRefDetails(p, "k", "plain text"); len(ds) != 0 {
		t.Errorf("a literal passes: %v", ds)
	}
	if ds := domain.EnvRefDetails(p, "k", "secret:ANYTHING"); len(ds) != 0 {
		t.Errorf("a secret: reference may name a plane record, no write-time refusal: %v", ds)
	}
	ds := domain.EnvRefDetails(p, "http.x.credential", "Bearer ${HOME} ${ARBOR_SECRET} ${LISTED}")
	if len(ds) != 2 {
		t.Fatalf("want two details, got %v", ds)
	}
	for _, d := range ds {
		if d.Field != "http.x.credential" || !strings.Contains(d.Message, "--env-refs") {
			t.Errorf("detail %+v", d)
		}
	}
	if !strings.Contains(ds[0].Message, "HOME") || !strings.Contains(ds[1].Message, "ARBOR_SECRET") {
		t.Errorf("details do not name the variables: %v", ds)
	}
}

func TestReservedCatchesAPaddedName(t *testing.T) {
	p, err := domain.NewEnvRefPolicy("", "${ROOT}")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"ARBOR_SECRET ", " ARBOR_SECRET", "ARBOR_SECRET\n", "\tAWS_X", "ROOT "} {
		if !p.Reserved(n) || p.Allows(n) {
			t.Errorf("%q: reserved=%v allows=%v", n, p.Reserved(n), p.Allows(n))
		}
	}
	if p.Reserved("kv/data/x") || p.Reserved("HARMLESS ") {
		t.Error("an unreserved name stays unreserved")
	}
}
