package discovery

import (
	"os"
	"sync"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// envtest runs an API server and etcd but no controllers: nothing creates Pods for
// Deployments or Jobs, and nothing garbage-collects owned objects.
var (
	envOnce   sync.Once
	envHandle *envtest.Environment
	envClient client.Client
	envErr    error
)

func testClient(t *testing.T) client.Client {
	t.Helper()
	envOnce.Do(func() {
		envHandle = &envtest.Environment{}
		cfg, err := envHandle.Start()
		if err != nil {
			envErr = err
			return
		}
		envClient, envErr = client.New(cfg, client.Options{})
	})
	if envErr != nil {
		t.Fatalf("cannot start the test API server (run through `make test`, or set KUBEBUILDER_ASSETS): %v", envErr)
	}
	return envClient
}

func TestMain(m *testing.M) {
	code := m.Run()
	if envHandle != nil {
		_ = envHandle.Stop()
	}
	os.Exit(code)
}
