package discovery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sdiscovery "k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// day4ErrMapper returns a fixed error from RESTMappings. Other RESTMapper
// methods are never called by FindExternalSecretProducers.
type day4ErrMapper struct {
	meta.RESTMapper
	err error
}

func (m day4ErrMapper) RESTMappings(_ schema.GroupKind, _ ...string) ([]*meta.RESTMapping, error) {
	return nil, m.err
}

func day4ESOGV(version string) schema.GroupVersion {
	return schema.GroupVersion{Group: ExternalSecretGroup, Version: version}
}

func day4ESOEnv(t *testing.T, versions []string, objs ...client.Object) (client.Client, meta.RESTMapper) {
	t.Helper()
	s := runtime.NewScheme()
	gvs := make([]schema.GroupVersion, 0, len(versions))
	for _, v := range versions {
		gvs = append(gvs, day4ESOGV(v))
	}
	m := meta.NewDefaultRESTMapper(gvs)
	for _, gv := range gvs {
		s.AddKnownTypeWithName(gv.WithKind(ExternalSecretKind), &unstructured.Unstructured{})
		s.AddKnownTypeWithName(gv.WithKind(ExternalSecretKind+"List"), &unstructured.UnstructuredList{})
		m.Add(gv.WithKind(ExternalSecretKind), meta.RESTScopeNamespace)
	}
	c := fake.NewClientBuilder().WithScheme(s).WithRESTMapper(m).WithObjects(objs...).Build()
	return c, m
}

func day4ExternalSecret(t *testing.T, version, ns, name string, target *string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(day4ESOGV(version).WithKind(ExternalSecretKind))
	u.SetNamespace(ns)
	u.SetName(name)
	if target != nil {
		if err := unstructured.SetNestedField(u.Object, *target, "spec", "target", "name"); err != nil {
			t.Fatalf("setting spec.target.name: %v", err)
		}
	}
	return u
}

func TestFindExternalSecretProducersOptionalAbsence(t *testing.T) {
	esoFailed := &k8sdiscovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{
		day4ESOGV("v1"): errors.New("the server is currently unable to handle the request"),
	}}
	metricsFailed := &k8sdiscovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{
		{Group: "metrics.k8s.io", Version: "v1beta1"}: errors.New("service unavailable"),
	}}
	noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: ExternalSecretGroup, Kind: ExternalSecretKind}}

	cases := []struct {
		name    string
		mapper  meta.RESTMapper
		wantErr bool
	}{
		{"CRD not installed (NoKindMatchError)", meta.NewDefaultRESTMapper(nil), false},
		{"wrapped NoKindMatchError", day4ErrMapper{err: fmt.Errorf("mapping: %w", noMatch)}, false},
		{"group discovery failed for external-secrets.io", day4ErrMapper{err: esoFailed}, false},
		{"unrelated group discovery failed (metrics.k8s.io) fails closed", day4ErrMapper{err: metricsFailed}, true},
		{"arbitrary mapper error fails closed", day4ErrMapper{err: errors.New("boom")}, true},
	}
	reader := fake.NewClientBuilder().Build()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FindExternalSecretProducers(context.Background(), reader, tc.mapper, day4NS, day4Secret)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got producers=%v", got)
				}
				return
			}
			if err != nil || got != nil {
				t.Fatalf("got (%v, %v), want (nil, nil)", got, err)
			}
		})
	}
}

func TestFindExternalSecretProducersServed(t *testing.T) {
	target := day4Secret
	empty := ""
	other := "unrelated"
	versions := []string{"v1", "v1beta1"}

	// The same objects are stored under both served versions, so the result
	// does not depend on which mapping the RESTMapper returns first.
	objs := make([]client.Object, 0, 8)
	for _, v := range versions {
		objs = append(objs,
			day4ExternalSecret(t, v, day4NS, "es-explicit", &target),
			day4ExternalSecret(t, v, day4NS, day4Secret, &empty),
			day4ExternalSecret(t, v, day4NS, "es-unrelated", &other),
			day4ExternalSecret(t, v, day4OtherNS, "es-other-ns", &target),
		)
	}
	c, m := day4ESOEnv(t, versions, objs...)

	got, err := FindExternalSecretProducers(context.Background(), c, m, day4NS, day4Secret)
	if err != nil {
		t.Fatalf("FindExternalSecretProducers: %v", err)
	}
	names := make([]string, 0, len(got))
	for _, p := range got {
		names = append(names, p.Name)
		if p.TargetSecret != day4Secret {
			t.Errorf("producer %s TargetSecret = %q, want %q", p.Name, p.TargetSecret, day4Secret)
		}
		if !strings.HasPrefix(p.APIVersion, ExternalSecretGroup+"/") {
			t.Errorf("producer %s APIVersion = %q, want group %s", p.Name, p.APIVersion, ExternalSecretGroup)
		}
	}
	slices.Sort(names)
	want := []string{day4Secret, "es-explicit"}
	if !slices.Equal(names, want) {
		t.Fatalf("producers = %v, want %v (explicit target + metadata.name fallback only)", names, want)
	}
}

func TestFindExternalSecretProducersOnlyV1beta1Served(t *testing.T) {
	empty := ""
	c, m := day4ESOEnv(t, []string{"v1beta1"},
		day4ExternalSecret(t, "v1beta1", day4NS, day4Secret, &empty))

	got, err := FindExternalSecretProducers(context.Background(), c, m, day4NS, day4Secret)
	if err != nil {
		t.Fatalf("FindExternalSecretProducers: %v", err)
	}
	if len(got) != 1 || got[0].APIVersion != ExternalSecretGroup+"/v1beta1" {
		t.Fatalf("got %+v, want one producer at %s/v1beta1", got, ExternalSecretGroup)
	}
}
