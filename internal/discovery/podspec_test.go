package discovery

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

const secret = "db-creds"

func ptr[T any](v T) *T { return &v }

func secretKeyEnv(name, secretName, key string, optional *bool) corev1.EnvVar {
	return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: secretName}, Key: key, Optional: optional,
	}}}
}

func envFromSecret(secretName string, optional *bool) corev1.EnvFromSource {
	return corev1.EnvFromSource{SecretRef: &corev1.SecretEnvSource{
		LocalObjectReference: corev1.LocalObjectReference{Name: secretName}, Optional: optional,
	}}
}

func app(env []corev1.EnvVar, envFrom []corev1.EnvFromSource, mounts ...corev1.VolumeMount) corev1.Container {
	return corev1.Container{Name: "app", Image: "registry.example/app:1", Env: env, EnvFrom: envFrom, VolumeMounts: mounts}
}

func secretVolume(name, secretName string, items []corev1.KeyToPath, optional *bool) corev1.Volume {
	return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
		SecretName: secretName, Items: items, Optional: optional,
	}}}
}

func mount(volume string) corev1.VolumeMount {
	return corev1.VolumeMount{Name: volume, MountPath: "/etc/" + volume}
}

func tpl(spec corev1.PodSpec) *corev1.PodTemplateSpec { return &corev1.PodTemplateSpec{Spec: spec} }

func TestInspectPodTemplate(t *testing.T) {
	cases := []struct {
		name string
		spec corev1.PodSpec
		want Match
	}{
		{
			name: "container env secretKeyRef",
			spec: corev1.PodSpec{Containers: []corev1.Container{app([]corev1.EnvVar{secretKeyEnv("PW", secret, "password", nil)}, nil)}},
			want: Match{Matched: true, Keys: []string{"password"}, Refs: []Reference{
				{Kind: RefEnv, Container: "app", Keys: []string{"password"}},
			}},
		},
		{
			name: "init container secretKeyRef",
			spec: corev1.PodSpec{
				InitContainers: []corev1.Container{{Name: "migrate", Env: []corev1.EnvVar{secretKeyEnv("PW", secret, "password", nil)}}},
				Containers:     []corev1.Container{app(nil, nil)},
			},
			want: Match{Matched: true, Keys: []string{"password"}, Refs: []Reference{
				{Kind: RefEnv, Container: "migrate", Keys: []string{"password"}},
			}},
		},
		{
			name: "envFrom reads every key",
			spec: corev1.PodSpec{Containers: []corev1.Container{app(nil, []corev1.EnvFromSource{envFromSecret(secret, nil)})}},
			want: Match{Matched: true, AllKeys: true, Refs: []Reference{
				{Kind: RefEnvFrom, Container: "app", AllKeys: true},
			}},
		},
		{
			name: "whole-secret volume",
			spec: corev1.PodSpec{
				Volumes:    []corev1.Volume{secretVolume("creds", secret, nil, nil)},
				Containers: []corev1.Container{app(nil, nil, mount("creds"))},
			},
			want: Match{Matched: true, AllKeys: true, Refs: []Reference{
				{Kind: RefVolume, Container: "app", AllKeys: true},
			}},
		},
		{
			name: "volume with an empty items list reads every key",
			spec: corev1.PodSpec{
				Volumes:    []corev1.Volume{secretVolume("creds", secret, []corev1.KeyToPath{}, nil)},
				Containers: []corev1.Container{app(nil, nil, mount("creds"))},
			},
			want: Match{Matched: true, AllKeys: true, Refs: []Reference{
				{Kind: RefVolume, Container: "app", AllKeys: true},
			}},
		},
		{
			name: "volume items filter lists only some keys",
			spec: corev1.PodSpec{
				Volumes:    []corev1.Volume{secretVolume("creds", secret, []corev1.KeyToPath{{Key: "username", Path: "u"}, {Key: "password", Path: "p"}}, nil)},
				Containers: []corev1.Container{app(nil, nil, mount("creds"))},
			},
			want: Match{Matched: true, Keys: []string{"password", "username"}, Refs: []Reference{
				{Kind: RefVolume, Container: "app", Keys: []string{"password", "username"}},
			}},
		},
		{
			name: "projected volume with an items filter",
			spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{Name: "bundle", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
					Sources: []corev1.VolumeProjection{
						{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "unrelated"}}},
						{Secret: &corev1.SecretProjection{
							LocalObjectReference: corev1.LocalObjectReference{Name: secret},
							Items:                []corev1.KeyToPath{{Key: "username", Path: "u"}},
						}},
						{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: secret}}},
					},
				}}}},
				Containers: []corev1.Container{app(nil, nil, mount("bundle"))},
			},
			want: Match{Matched: true, Keys: []string{"username"}, Refs: []Reference{
				{Kind: RefProjected, Container: "app", Keys: []string{"username"}},
			}},
		},
		{
			name: "csi nodePublishSecretRef",
			spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{CSI: &corev1.CSIVolumeSource{
					Driver:               "driver.example.com",
					NodePublishSecretRef: &corev1.LocalObjectReference{Name: secret},
				}}}},
				Containers: []corev1.Container{app(nil, nil, mount("data"))},
			},
			want: Match{Matched: true, AllKeys: true, Refs: []Reference{
				{Kind: RefCSI, Container: "app", AllKeys: true},
			}},
		},
		{
			name: "image pull secret",
			spec: corev1.PodSpec{
				ImagePullSecrets: []corev1.LocalObjectReference{{Name: secret}},
				Containers:       []corev1.Container{app(nil, nil)},
			},
			want: Match{Matched: true, AllKeys: true, Refs: []Reference{{Kind: RefImagePullSecret, AllKeys: true}}},
		},
		{
			name: "optional reference",
			spec: corev1.PodSpec{Containers: []corev1.Container{app([]corev1.EnvVar{secretKeyEnv("PW", secret, "password", ptr(true))}, nil)}},
			want: Match{Matched: true, Optional: true, Keys: []string{"password"}, Refs: []Reference{
				{Kind: RefEnv, Container: "app", Keys: []string{"password"}, Optional: true},
			}},
		},
		{
			name: "one required reference makes the match required",
			spec: corev1.PodSpec{Containers: []corev1.Container{app(
				[]corev1.EnvVar{secretKeyEnv("A", secret, "a", ptr(true)), secretKeyEnv("B", secret, "b", nil)}, nil)}},
			want: Match{Matched: true, Keys: []string{"a", "b"}, Refs: []Reference{
				{Kind: RefEnv, Container: "app", Keys: []string{"a"}, Optional: true},
				{Kind: RefEnv, Container: "app", Keys: []string{"b"}},
			}},
		},
		{
			name: "subPath mount is flagged",
			spec: corev1.PodSpec{
				Volumes: []corev1.Volume{secretVolume("creds", secret, nil, nil)},
				Containers: []corev1.Container{app(nil, nil,
					corev1.VolumeMount{Name: "creds", MountPath: "/etc/pw", SubPath: "password"})},
			},
			want: Match{Matched: true, AllKeys: true, Refs: []Reference{
				{Kind: RefVolume, Container: "app", AllKeys: true, SubPath: true},
			}},
		},
		{
			name: "declared but unmounted volume still counts",
			spec: corev1.PodSpec{
				Volumes:    []corev1.Volume{secretVolume("creds", secret, nil, nil)},
				Containers: []corev1.Container{app(nil, nil)},
			},
			want: Match{Matched: true, AllKeys: true, Refs: []Reference{{Kind: RefVolume, AllKeys: true}}},
		},
		{
			name: "references of several kinds merge their keys",
			spec: corev1.PodSpec{
				Volumes: []corev1.Volume{secretVolume("creds", secret, []corev1.KeyToPath{{Key: "b", Path: "b"}}, nil)},
				Containers: []corev1.Container{app(
					[]corev1.EnvVar{secretKeyEnv("A", secret, "a", nil)}, nil, mount("creds"))},
			},
			want: Match{Matched: true, Keys: []string{"a", "b"}, Refs: []Reference{
				{Kind: RefEnv, Container: "app", Keys: []string{"a"}},
				{Kind: RefVolume, Container: "app", Keys: []string{"b"}},
			}},
		},
		{
			name: "an unrelated secret in the same pod does not match",
			spec: corev1.PodSpec{
				ImagePullSecrets: []corev1.LocalObjectReference{{Name: "registry"}},
				Volumes:          []corev1.Volume{secretVolume("other", "other-secret", nil, nil)},
				Containers: []corev1.Container{app(
					[]corev1.EnvVar{secretKeyEnv("PW", "other-secret", "password", nil)},
					[]corev1.EnvFromSource{envFromSecret("other-secret", nil)}, mount("other"))},
			},
			want: Match{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := InspectPodTemplate(tpl(tc.spec), secret)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("\n got: %+v\nwant: %+v", got, tc.want)
			}
		})
	}
}

// Single-fault check (R7): the baseline matches, and changing only the Secret name does not.
func TestAnUnrelatedSecretNameDoesNotMatch(t *testing.T) {
	baseline := corev1.PodSpec{Containers: []corev1.Container{app(
		[]corev1.EnvVar{secretKeyEnv("PW", secret, "password", nil)}, nil)}}
	if !InspectPodTemplate(tpl(baseline), secret).Matched {
		t.Fatal("the baseline must match")
	}
	faulty := corev1.PodSpec{Containers: []corev1.Container{app(
		[]corev1.EnvVar{secretKeyEnv("PW", "other-secret", "password", nil)}, nil)}}
	if InspectPodTemplate(tpl(faulty), secret).Matched {
		t.Fatal("a reference to a different Secret must not match")
	}
}

func TestUsesKey(t *testing.T) {
	filtered := InspectPodTemplate(tpl(corev1.PodSpec{
		Volumes:    []corev1.Volume{secretVolume("creds", secret, []corev1.KeyToPath{{Key: "password", Path: "p"}}, nil)},
		Containers: []corev1.Container{app(nil, nil, mount("creds"))},
	}), secret)
	whole := InspectPodTemplate(tpl(corev1.PodSpec{
		Containers: []corev1.Container{app(nil, []corev1.EnvFromSource{envFromSecret(secret, nil)})},
	}), secret)

	cases := []struct {
		name  string
		match Match
		key   string
		want  bool
	}{
		{"filter lists the key", filtered, "password", true},
		{"filter misses the key", filtered, "username", false},
		{"filter, empty key means any reference", filtered, "", true},
		{"whole secret, any key", whole, "anything", true},
		{"whole secret, empty key", whole, "", true},
		{"not matched, a key", Match{}, "password", false},
		{"not matched, empty key", Match{}, "", false},
	}
	for _, tc := range cases {
		if got := tc.match.UsesKey(tc.key); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if !filtered.Matched || filtered.UsesKey("username") {
		t.Error("a filter that omits the key must give Matched true and UsesKey false")
	}
}

func TestEphemeralContainers(t *testing.T) {
	env := []corev1.EnvVar{secretKeyEnv("PW", secret, "password", nil)}
	// Baseline: a regular container with the reference is found by both functions.
	regular := corev1.PodSpec{Containers: []corev1.Container{app(env, nil)}}
	if !InspectPodTemplate(tpl(regular), secret).Matched || !InspectPodSpec(&regular, secret).Matched {
		t.Fatal("the baseline must match in both")
	}
	// Fault: the same reference only in an ephemeral container.
	ephemeral := corev1.PodSpec{
		Containers: []corev1.Container{app(nil, nil)},
		EphemeralContainers: []corev1.EphemeralContainer{{
			EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debug", Env: env},
		}},
	}
	if InspectPodTemplate(tpl(ephemeral), secret).Matched {
		t.Error("templates must not inspect ephemeral containers")
	}
	got := InspectPodSpec(&ephemeral, secret)
	if !got.Matched || got.Refs[0].Container != "debug" {
		t.Errorf("live pods must include ephemeral containers: %+v", got)
	}
}

func TestEmptyInputsMatchNothing(t *testing.T) {
	withRef := corev1.PodSpec{Containers: []corev1.Container{app(
		[]corev1.EnvVar{secretKeyEnv("PW", secret, "password", nil)}, nil)}}
	if !InspectPodTemplate(tpl(withRef), secret).Matched {
		t.Fatal("the baseline must match")
	}
	if got := InspectPodTemplate(nil, secret); !reflect.DeepEqual(got, Match{}) {
		t.Errorf("a nil template must give the zero Match: %+v", got)
	}
	if got := InspectPodSpec(nil, secret); !reflect.DeepEqual(got, Match{}) {
		t.Errorf("a nil pod spec must give the zero Match: %+v", got)
	}
	if got := InspectPodTemplate(tpl(withRef), ""); !reflect.DeepEqual(got, Match{}) {
		t.Errorf("an empty Secret name must match nothing: %+v", got)
	}
}

func TestInspectionIsDeterministic(t *testing.T) {
	spec := corev1.PodSpec{
		Volumes: []corev1.Volume{secretVolume("creds", secret, []corev1.KeyToPath{{Key: "b", Path: "b"}, {Key: "a", Path: "a"}}, nil)},
		Containers: []corev1.Container{
			app([]corev1.EnvVar{secretKeyEnv("Z", secret, "z", nil)}, []corev1.EnvFromSource{envFromSecret(secret, nil)}, mount("creds")),
		},
	}
	first := InspectPodTemplate(tpl(spec), secret)
	for i := 0; i < 5; i++ {
		if again := InspectPodTemplate(tpl(spec), secret); !reflect.DeepEqual(first, again) {
			t.Fatal("two inspections of the same spec gave different results")
		}
	}
}

func TestMatchClassify(t *testing.T) {
	keys := KeyNames{OldKeyField: "OLD_PASSWORD", NewKeyField: "NEW_PASSWORD"}

	t.Run("exact old key reference sets ReferencesOldKey", func(t *testing.T) {
		spec := corev1.PodSpec{Containers: []corev1.Container{
			app([]corev1.EnvVar{secretKeyEnv("PW", secret, "OLD_PASSWORD", nil)}, nil),
		}}
		got := InspectPodSpec(&spec, secret).Classify(keys)
		if !got.ReferencesOldKey || got.ReferencesNewKey || got.UnobservableKeyUsage {
			t.Fatalf("unexpected flags: %+v", got)
		}
	})

	t.Run("exact new key reference sets ReferencesNewKey only", func(t *testing.T) {
		spec := corev1.PodSpec{Containers: []corev1.Container{
			app([]corev1.EnvVar{secretKeyEnv("PW", secret, "NEW_PASSWORD", nil)}, nil),
		}}
		got := InspectPodSpec(&spec, secret).Classify(keys)
		if got.ReferencesOldKey || !got.ReferencesNewKey || got.UnobservableKeyUsage {
			t.Fatalf("unexpected flags: %+v", got)
		}
	})

	t.Run("envFrom sets UnobservableKeyUsage", func(t *testing.T) {
		spec := corev1.PodSpec{Containers: []corev1.Container{
			app(nil, []corev1.EnvFromSource{envFromSecret(secret, nil)}),
		}}
		got := InspectPodSpec(&spec, secret).Classify(keys)
		if got.ReferencesOldKey || got.ReferencesNewKey || !got.UnobservableKeyUsage {
			t.Fatalf("unexpected flags: %+v", got)
		}
	})

	t.Run("new-key-only mapping treats unknown key as UnobservableKeyUsage", func(t *testing.T) {
		newOnly := KeyNames{NewKeyField: "NEW_PASSWORD"}
		spec := corev1.PodSpec{Containers: []corev1.Container{
			app([]corev1.EnvVar{secretKeyEnv("PW", secret, "LEGACY_KEY", nil)}, nil),
		}}
		got := InspectPodSpec(&spec, secret).Classify(newOnly)
		if !got.UnobservableKeyUsage || got.ReferencesNewKey {
			t.Fatalf("unexpected flags: %+v", got)
		}
	})
}
