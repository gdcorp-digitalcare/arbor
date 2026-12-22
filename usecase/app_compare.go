package usecase

import (
	"context"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- view/compare -----------------------------------------------------------------

// RevisionCompareQuery names the two revisions.
type RevisionCompareQuery struct {
	A, B int
}

// RevisionCompareSide is one side of a comparison.
type RevisionCompareSide struct {
	Revision int    `json:"revision"`
	Release  string `json:"release"`
}

// RevisionCompareFile is a file the two releases differ on, with its lines added
// and removed.
type RevisionCompareFile struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	Plus   int    `json:"plus"`
	Minus  int    `json:"minus"`
	Diff   string `json:"diff"`
}

// RevisionCompareView is view/compare.
type RevisionCompareView struct {
	Env   string                 `json:"env,omitempty"`
	AsOf  time.Time              `json:"as_of"`
	App   string                 `json:"app"`
	A     RevisionCompareSide    `json:"a"`
	B     RevisionCompareSide    `json:"b"`
	Keys  []catalog.ConfigChange `json:"keys"`
	Files []RevisionCompareFile  `json:"files"` // [] when the two run one release
}

// Compare runs view/compare for app: b's configuration against a's, key
// by key, and the files when their releases differ.
func (u AppViews) Compare(ctx context.Context, app string, q RevisionCompareQuery) (RevisionCompareView, error) {
	if err := requireApp(app); err != nil {
		return RevisionCompareView{}, err
	}
	if q.A <= 0 || q.B <= 0 {
		return RevisionCompareView{}, domain.Invalid("compare names two revisions", domain.FieldDetail("a", "required", "a and b are revision numbers"))
	}
	c := u.Env.Catalog
	if c == nil {
		return RevisionCompareView{}, domain.New("unavailable.views", "this node serves no app views")
	}
	a, err := c.GetRevision(ctx, app, q.A)
	if err != nil {
		return RevisionCompareView{}, err
	}
	b, err := c.GetRevision(ctx, app, q.B)
	if err != nil {
		return RevisionCompareView{}, err
	}
	out := RevisionCompareView{Env: u.Env.Name, AsOf: u.Env.Clock.Now(), App: app, A: RevisionCompareSide{a.Number, a.ReleaseVersion}, B: RevisionCompareSide{b.Number, b.ReleaseVersion},
		Keys: catalog.ConfigurationChanges(redacted(a.Settings), redacted(b.Settings)), Files: []RevisionCompareFile{}}
	if out.Keys == nil {
		out.Keys = []catalog.ConfigChange{}
	}
	if a.ReleaseVersion != b.ReleaseVersion {
		from := a.ReleaseVersion
		d, err := NewReadReleaseDiffView(c).Do(ctx, ReleaseDiffQuery{App: app, Release: b.ReleaseVersion, From: &from})
		if err != nil {
			return RevisionCompareView{}, err
		}
		for _, f := range d.Files {
			cf := RevisionCompareFile{Path: f.Path, Change: f.Change, Diff: f.Diff}
			for _, line := range strings.Split(f.Diff, "\n") {
				switch {
				case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
				case strings.HasPrefix(line, "+"):
					cf.Plus++
				case strings.HasPrefix(line, "-"):
					cf.Minus++
				}
			}
			out.Files = append(out.Files, cf)
		}
	}
	return out, nil
}

func redacted(s domain.AppSettings) domain.AppSettings { return domain.RedactSettings(s) }
