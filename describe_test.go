package arbor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// On ECS the container metadata names the image and the task.
func TestDescriberReadsECSMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Name":"arbor","Image":"123.dkr.ecr/arbor:v7","ImageID":"sha256:abc",
			"Labels":{"com.amazonaws.ecs.task-arn":"arn:aws:ecs:us-west-2:1:task/c/t1","com.amazonaws.ecs.task-definition-family":"arbor-node",
			"com.amazonaws.ecs.task-definition-version":"42","com.amazonaws.ecs.cluster":"prod"}}`))
	}))
	defer srv.Close()
	v := arbor.NewDescriber(envOf(map[string]string{"ECS_CONTAINER_METADATA_URI_V4": srv.URL, "ARBOR_VERSION": "v7"}), srv.Client())(context.Background())
	assert.Equal(t, "ecs", v.Provider)
	assert.Equal(t, "123.dkr.ecr/arbor:v7", v.Image)
	assert.Equal(t, "v7", v.Version, "ARBOR_VERSION names a build left at dev")
	assert.Equal(t, map[string]string{"container": "arbor", "image_id": "sha256:abc", "task_arn": "arn:aws:ecs:us-west-2:1:task/c/t1",
		"task_family": "arbor-node", "task_revision": "42", "cluster": "prod"}, v.Metadata)
}

// An unreachable metadata endpoint still says ECS, with what the
// environment gives.
func TestDescriberECSUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer srv.Close()
	v := arbor.NewDescriber(envOf(map[string]string{"ECS_CONTAINER_METADATA_URI_V4": srv.URL, "ARBOR_IMAGE": "arbor:local"}), srv.Client())(context.Background())
	assert.Equal(t, "ecs", v.Provider)
	assert.Equal(t, "arbor:local", v.Image)
	assert.Nil(t, v.Metadata)
}

func TestDescriberKubernetesAndEnv(t *testing.T) {
	v := arbor.NewDescriber(envOf(map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1", "HOSTNAME": "arbor-5d9f", "POD_NAMESPACE": "agents", "ARBOR_IMAGE": "arbor:v8"}), http.DefaultClient)(context.Background())
	assert.Equal(t, "k8s", v.Provider)
	assert.Equal(t, "arbor:v8", v.Image)
	assert.Equal(t, map[string]string{"pod": "arbor-5d9f", "namespace": "agents"}, v.Metadata)
	assert.NotEmpty(t, v.Version)

	v = arbor.NewDescriber(envOf(map[string]string{"ARBOR_IMAGE": "arbor:v9"}), http.DefaultClient)(context.Background())
	assert.Equal(t, "env", v.Provider)
	assert.Equal(t, "arbor:v9", v.Image)
}
