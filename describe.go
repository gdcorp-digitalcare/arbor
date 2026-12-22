package arbor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"runtime/debug"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Commit and BuiltAt describe the build beside Version; a release build
// sets all three with -ldflags "-X github.com/loaapp/arbor.Commit=..."
// (make build does). Empty falls back to the VCS stamp Go embeds.
var (
	Commit  = ""
	BuiltAt = ""
)

// Describer says what this node runs (domain.NodeVersion): its build and
// the platform it was deployed on. It is called once at Build and stamped
// on every fleet reflection. WithDescriber replaces it.
type Describer func(ctx context.Context) domain.NodeVersion

// ecsMetadataTimeout bounds the one call to the ECS task metadata endpoint.
const ecsMetadataTimeout = time.Second

// DefaultDescriber reads the process environment and, on ECS, the
// container metadata endpoint.
func DefaultDescriber() Describer { return NewDescriber(os.Getenv, http.DefaultClient) }

// NewDescriber describes the node from the build (ldflags, then
// debug.ReadBuildInfo) and the first platform that answers, in order:
//
//   - ECS: ECS_CONTAINER_METADATA_URI_V4 set. The container metadata is read
//     (1s timeout) for the image and the task's ARN, family, revision and
//     cluster; unreachable, it is still "ecs" with what the environment says.
//   - Kubernetes: KUBERNETES_SERVICE_HOST set. The pod is HOSTNAME; the
//     namespace and node come from POD_NAMESPACE and NODE_NAME (the
//     downward API), the image from ARBOR_IMAGE.
//   - env: ARBOR_IMAGE.
//
// ARBOR_VERSION, when set, names the version over a build left at "dev".
func NewDescriber(getenv func(string) string, client *http.Client) Describer {
	return func(ctx context.Context) domain.NodeVersion {
		v := buildVersion(getenv)
		meta := map[string]string{}
		switch {
		case getenv("ECS_CONTAINER_METADATA_URI_V4") != "":
			v.Provider = "ecs"
			describeECS(ctx, client, getenv("ECS_CONTAINER_METADATA_URI_V4"), &v, meta)
		case getenv("KUBERNETES_SERVICE_HOST") != "":
			v.Provider = "k8s"
			put(meta, "pod", getenv("HOSTNAME"))
			put(meta, "namespace", getenv("POD_NAMESPACE"))
			put(meta, "node", getenv("NODE_NAME"))
		default:
			v.Provider = "env"
		}
		if v.Image == "" {
			v.Image = getenv("ARBOR_IMAGE")
		}
		if len(meta) > 0 {
			v.Metadata = meta
		}
		return v
	}
}

func put(m map[string]string, k, v string) {
	if v != "" {
		m[k] = v
	}
}

// buildVersion is the binary's own account: ldflags first, then the VCS
// stamp of debug.ReadBuildInfo.
func buildVersion(getenv func(string) string) domain.NodeVersion {
	v := domain.NodeVersion{Version: Version, Commit: Commit, BuiltAt: BuiltAt}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if (v.Version == "" || v.Version == "dev") && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			v.Version = bi.Main.Version
		}
		var rev, at string
		dirty := false
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.time":
				at = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
		if v.Commit == "" && rev != "" {
			v.Commit = rev
			if dirty {
				v.Commit += "-dirty"
			}
		}
		if v.BuiltAt == "" {
			v.BuiltAt = at
		}
	}
	if ev := getenv("ARBOR_VERSION"); ev != "" && (v.Version == "" || v.Version == "dev") {
		v.Version = ev
	}
	if v.Version == "" {
		v.Version = "dev"
	}
	return v
}

// ecsContainer is the part of the ECS container metadata (v4) the node
// reports.
type ecsContainer struct {
	Name    string            `json:"Name"`
	Image   string            `json:"Image"`
	ImageID string            `json:"ImageID"`
	Labels  map[string]string `json:"Labels"`
}

func describeECS(ctx context.Context, client *http.Client, uri string, v *domain.NodeVersion, meta map[string]string) {
	ctx, cancel := context.WithTimeout(ctx, ecsMetadataTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return
	}
	var c ecsContainer
	if json.Unmarshal(raw, &c) != nil {
		return
	}
	v.Image = c.Image
	put(meta, "container", c.Name)
	put(meta, "image_id", c.ImageID)
	put(meta, "task_arn", c.Labels["com.amazonaws.ecs.task-arn"])
	put(meta, "task_family", c.Labels["com.amazonaws.ecs.task-definition-family"])
	put(meta, "task_revision", c.Labels["com.amazonaws.ecs.task-definition-version"])
	put(meta, "cluster", c.Labels["com.amazonaws.ecs.cluster"])
}
