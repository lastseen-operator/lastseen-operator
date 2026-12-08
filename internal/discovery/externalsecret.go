package discovery

import (
	"context"
	"errors"
	"fmt"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sdiscovery "k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// ExternalSecretGroup is the API group served by External Secrets Operator.
	ExternalSecretGroup = "external-secrets.io"
	// ExternalSecretKind is the ESO kind that writes a Kubernetes Secret.
	ExternalSecretKind = "ExternalSecret"
)

// ExternalSecretProducer identifies an ExternalSecret that WRITES the target
// Secret. It is a producer, not a consumer: callers surface
// SecretExternallyManaged=True and LS-EXTERNALLY-MANAGED, because External
// Secrets Operator may overwrite a rotated Secret.
type ExternalSecretProducer struct {
	Name         string
	APIVersion   string
	TargetSecret string
}

// FindExternalSecretProducers returns every ExternalSecret in namespace whose
// target Secret (spec.target.name, else metadata.name) equals secretName.
// Served versions are resolved dynamically through the RESTMapper. If the
// ExternalSecret API is not served, it returns (nil, nil): ESO is optional.
// Secret objects are never read.
func FindExternalSecretProducers(
	ctx context.Context,
	reader client.Reader,
	mapper meta.RESTMapper,
	namespace, secretName string,
) ([]ExternalSecretProducer, error) {
	log := logr.FromContextOrDiscard(ctx).V(1)
	gk := schema.GroupKind{Group: ExternalSecretGroup, Kind: ExternalSecretKind}

	mappings, err := mapper.RESTMappings(gk)
	if err != nil {
		if isOptionalCRDAbsent(err) {
			log.Info("ExternalSecret API not served; skipping producer discovery", "groupKind", gk.String())
			return nil, nil
		}
		return nil, fmt.Errorf("resolving REST mappings for %s: %w", gk.String(), err)
	}

	for _, m := range mappings {
		gvk := m.GroupVersionKind
		producers, listErr := listExternalSecretProducers(ctx, reader, gvk, namespace, secretName)
		if listErr == nil {
			return producers, nil
		}
		if isOptionalCRDAbsent(listErr) {
			log.Info("ExternalSecret version not served; trying next", "version", gvk.Version)
			continue
		}
		return nil, fmt.Errorf("listing %s in namespace %q: %w", gvk.String(), namespace, listErr)
	}
	log.Info("no served ExternalSecret version could be listed", "groupKind", gk.String())
	return nil, nil
}

func listExternalSecretProducers(
	ctx context.Context,
	reader client.Reader,
	gvk schema.GroupVersionKind,
	namespace, secretName string,
) ([]ExternalSecretProducer, error) {
	listGVK := gvk.GroupVersion().WithKind(gvk.Kind + "List")
	apiVersion := gvk.GroupVersion().String()
	var out []ExternalSecretProducer
	err := listAllPages(ctx, reader, namespace,
		func() *unstructured.UnstructuredList {
			l := &unstructured.UnstructuredList{}
			l.SetGroupVersionKind(listGVK)
			return l
		},
		func(l *unstructured.UnstructuredList) {
			for i := range l.Items {
				item := &l.Items[i]
				target := externalSecretTarget(item)
				if target != secretName {
					continue
				}
				out = append(out, ExternalSecretProducer{
					Name:         item.GetName(),
					APIVersion:   apiVersion,
					TargetSecret: target,
				})
			}
		})
	return out, err
}

// externalSecretTarget returns spec.target.name when it is a non-empty string,
// otherwise metadata.name (ESO's default target naming).
func externalSecretTarget(obj *unstructured.Unstructured) string {
	name, found, err := unstructured.NestedString(obj.Object, "spec", "target", "name")
	if err != nil || !found || name == "" {
		return obj.GetName()
	}
	return name
}

// isOptionalCRDAbsent reports whether err means the optional API is not served.
func isOptionalCRDAbsent(err error) bool {
	if meta.IsNoMatchError(err) {
		return true
	}
	var groupErr *k8sdiscovery.ErrGroupDiscoveryFailed
	if !errors.As(err, &groupErr) {
		return false
	}
	for gv := range groupErr.Groups {
		if gv.Group == ExternalSecretGroup {
			return true
		}
	}
	return false
}
