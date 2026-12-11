// Package cli implements the read-only kubectl-lastseen command.
//
// The package never calls a mutating Kubernetes verb and never reads Secret
// values. Its only Kubernetes access goes through ReadOnlyNamespaceClient.
package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
)

const (
	defaultQPS     float32 = 50
	defaultBurst           = 100
	defaultTimeout         = 15 * time.Second
)

// Errors returned when a request is refused before it reaches the API server.
var (
	ErrNamespaceNotAllowed  = errors.New("cli: the request is outside the allowed namespace")
	ErrSecretGetNotAllowed  = errors.New("cli: reading this Secret is not allowed")
	ErrSecretListNotAllowed = errors.New("cli: listing Secrets is never allowed")
)

// ReadOnlyNamespaceClient is a concrete read-only wrapper. It deliberately does
// not embed client.Client, so callers cannot reach or type-assert any write method.
type ReadOnlyNamespaceClient struct {
	reader            client.Reader
	allowedNamespace  string
	allowSecretGet    bool
	allowedSecretName string
}

// NewReadOnlyNamespaceClient wraps reader. Every call is limited to namespace.
// A Secret GET is allowed only when allowSecretGet is true and the name matches
// secretName. Listing Secrets is never allowed.
func NewReadOnlyNamespaceClient(reader client.Reader, namespace, secretName string, allowSecretGet bool) (*ReadOnlyNamespaceClient, error) {
	if reader == nil {
		return nil, errors.New("cli: a reader is required")
	}
	if namespace == "" {
		return nil, errors.New("cli: a namespace is required")
	}
	if allowSecretGet && secretName == "" {
		return nil, errors.New("cli: a Secret name is required when Secret GET is allowed")
	}
	return &ReadOnlyNamespaceClient{
		reader:            reader,
		allowedNamespace:  namespace,
		allowSecretGet:    allowSecretGet,
		allowedSecretName: secretName,
	}, nil
}

func isSecretObject(obj runtime.Object) bool {
	if obj == nil {
		return true // fail closed
	}
	switch obj.(type) {
	case *corev1.Secret, *corev1.SecretList:
		return true
	}
	kind := obj.GetObjectKind().GroupVersionKind().Kind
	return kind == "Secret" || kind == "SecretList"
}

// Get reads one object inside the allowed namespace.
func (c *ReadOnlyNamespaceClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if key.Namespace != c.allowedNamespace {
		return fmt.Errorf("%w: requested %q, allowed %q", ErrNamespaceNotAllowed, key.Namespace, c.allowedNamespace)
	}
	if isSecretObject(obj) && (!c.allowSecretGet || key.Name != c.allowedSecretName) {
		return ErrSecretGetNotAllowed
	}
	return c.reader.Get(ctx, key, obj, opts...)
}

// List reads a list inside the allowed namespace. It refuses Secret lists
// unconditionally and requires client.InNamespace(allowedNamespace).
func (c *ReadOnlyNamespaceClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if isSecretObject(list) {
		return ErrSecretListNotAllowed
	}
	lo := &client.ListOptions{}
	lo.ApplyOptions(opts)
	if lo.Namespace != c.allowedNamespace {
		return fmt.Errorf("%w: requested %q, allowed %q", ErrNamespaceNotAllowed, lo.Namespace, c.allowedNamespace)
	}
	return c.reader.List(ctx, list, opts...)
}

// NewConfigFromFlags loads a rest.Config with the standard kubeconfig rules.
// Empty arguments mean "use the defaults". It never falls back to in-cluster config.
func NewConfigFromFlags(kubeconfigPath, contextName string) (*rest.Config, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfigPath != "" {
		rules.ExplicitPath = kubeconfigPath
	}
	overrides := &clientcmd.ConfigOverrides{}
	if contextName != "" {
		overrides.CurrentContext = contextName
	}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("loading kubeconfig: %w", err)
	}
	cfg.QPS = defaultQPS
	cfg.Burst = defaultBurst
	cfg.Timeout = defaultTimeout
	return cfg, nil
}

// NewAPIReader builds an uncached reader that talks to the API server directly.
// The built-in client-go types and the Lastseen API are registered. Wrap the
// result in ReadOnlyNamespaceClient before use.
func NewAPIReader(cfg *rest.Config) (client.Reader, error) {
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		return nil, fmt.Errorf("registering built-in types: %w", err)
	}
	if err := securityv1alpha1.AddToScheme(s); err != nil {
		return nil, fmt.Errorf("registering Lastseen types: %w", err)
	}
	c, err := client.New(cfg, client.Options{Scheme: s})
	if err != nil {
		return nil, fmt.Errorf("building API client: %w", err)
	}
	return c, nil
}
