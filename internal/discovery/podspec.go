// Package discovery finds the workloads in a namespace that reference a named
// Secret, by reading pod templates. It is pure inspection: it never reads a
// Secret and never changes anything.
//
// What it cannot see is listed in docs/THREAT_MODEL.md: applications that read
// Secrets through the Kubernetes API, clients outside the cluster, bare Pods,
// custom workload kinds and several legacy volume types.
package discovery

import (
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Reference kinds. They match the referenceKinds values of the API.
const (
	RefEnv             = "env"
	RefEnvFrom         = "envFrom"
	RefVolume          = "volume"
	RefProjected       = "projected"
	RefCSI             = "csi"
	RefImagePullSecret = "imagePullSecret"
)

// Reference is one place where a pod spec names the Secret.
type Reference struct {
	Kind      string
	Container string   // empty when the reference is not tied to one container
	Keys      []string // sorted; empty when AllKeys is true
	AllKeys   bool
	// SubPath is true when the container mounts the volume with subPath or
	// subPathExpr. The kubelet does not update such mounts when the Secret changes.
	SubPath  bool
	Optional bool // the pod starts even if the Secret or key is missing
}

// KeyNames holds the non-secret Secret key names of spec.keyMapping. The zero
// value means no key mapping is configured.
type KeyNames struct {
	OldKeyField string
	NewKeyField string
}

// Configured reports whether at least one key name is set.
func (k KeyNames) Configured() bool {
	return k.OldKeyField != "" || k.NewKeyField != ""
}

// Match is the result of inspecting one pod spec for one Secret name.
type Match struct {
	Matched bool
	// AllKeys is true if any reference can read every key (envFrom, a whole-Secret
	// volume, a csi reference, an image pull secret).
	AllKeys bool
	// Keys lists the keys named by references that name specific keys, sorted.
	Keys []string
	// Optional is true when Matched and every reference is optional.
	Optional bool
	Refs     []Reference

	// ReferencesOldKey is true when a reference names the old key explicitly.
	ReferencesOldKey bool
	// ReferencesNewKey is true when a reference names the new key explicitly.
	ReferencesNewKey bool
	// UnobservableKeyUsage is true when which key is used cannot be told from
	// the pod spec.
	UnobservableKeyUsage bool
}

// Classify returns a copy of the match with the key usage flags set.
func (m Match) Classify(k KeyNames) Match {
	m.ReferencesOldKey, m.ReferencesNewKey, m.UnobservableKeyUsage = false, false, false
	if !m.Matched || !k.Configured() {
		return m
	}
	for _, r := range m.Refs {
		if r.AllKeys {
			m.UnobservableKeyUsage = true
			continue
		}
		for _, key := range r.Keys {
			switch {
			case k.OldKeyField != "" && key == k.OldKeyField:
				m.ReferencesOldKey = true
			case k.NewKeyField != "" && key == k.NewKeyField:
				m.ReferencesNewKey = true
			case k.OldKeyField == "":
				m.UnobservableKeyUsage = true
			}
		}
	}
	return m
}

// UsesKey reports whether the pod spec can read the given key of the Secret.
// An empty key means "any reference". A Secret that is referenced only through
// a volume items filter that does not list the key gives Matched true and
// UsesKey false.
func (m Match) UsesKey(key string) bool {
	if !m.Matched {
		return false
	}
	if key == "" || m.AllKeys {
		return true
	}
	return slices.Contains(m.Keys, key)
}

// InspectPodTemplate inspects the pod template of a workload (Deployment,
// StatefulSet, DaemonSet, Job or CronJob). It does not inspect ephemeral
// containers: the API does not allow them when pods are created, so a template
// cannot run them (see docs/VERIFICATION_RESULTS.md, row 1g).
func InspectPodTemplate(tpl *corev1.PodTemplateSpec, secretName string) Match {
	if tpl == nil {
		return Match{}
	}
	return inspect(&tpl.Spec, secretName, false)
}

// InspectPodSpec inspects a pod spec, including ephemeral containers. Use it for
// live Pods, where ephemeral containers can exist.
func InspectPodSpec(spec *corev1.PodSpec, secretName string) Match {
	if spec == nil {
		return Match{}
	}
	return inspect(spec, secretName, true)
}

type containerView struct {
	name    string
	env     []corev1.EnvVar
	envFrom []corev1.EnvFromSource
	mounts  []corev1.VolumeMount
}

func containerViews(spec *corev1.PodSpec, includeEphemeral bool) []containerView {
	var out []containerView
	add := func(c corev1.Container) {
		out = append(out, containerView{name: c.Name, env: c.Env, envFrom: c.EnvFrom, mounts: c.VolumeMounts})
	}
	for _, c := range spec.InitContainers {
		add(c)
	}
	for _, c := range spec.Containers {
		add(c)
	}
	if includeEphemeral {
		for _, ec := range spec.EphemeralContainers {
			add(corev1.Container(ec.EphemeralContainerCommon))
		}
	}
	return out
}

func inspect(spec *corev1.PodSpec, secretName string, includeEphemeral bool) Match {
	if secretName == "" {
		return Match{}
	}
	containers := containerViews(spec, includeEphemeral)
	var refs []Reference

	for _, c := range containers {
		for _, e := range c.env {
			if e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil {
				continue
			}
			sel := e.ValueFrom.SecretKeyRef
			if sel.Name != secretName {
				continue
			}
			refs = append(refs, Reference{
				Kind: RefEnv, Container: c.name, Keys: []string{sel.Key}, Optional: boolValue(sel.Optional),
			})
		}
		for _, ef := range c.envFrom {
			if ef.SecretRef == nil || ef.SecretRef.Name != secretName {
				continue
			}
			refs = append(refs, Reference{
				Kind: RefEnvFrom, Container: c.name, AllKeys: true, Optional: boolValue(ef.SecretRef.Optional),
			})
		}
	}

	for _, v := range spec.Volumes {
		switch {
		case v.Secret != nil && v.Secret.SecretName == secretName:
			keys, all := itemKeys(v.Secret.Items)
			refs = append(refs, volumeRefs(RefVolume, v.Name, containers, keys, all, boolValue(v.Secret.Optional))...)
		case v.Projected != nil:
			for _, src := range v.Projected.Sources {
				if src.Secret == nil || src.Secret.Name != secretName {
					continue
				}
				keys, all := itemKeys(src.Secret.Items)
				refs = append(refs, volumeRefs(RefProjected, v.Name, containers, keys, all, boolValue(src.Secret.Optional))...)
			}
		case v.CSI != nil && v.CSI.NodePublishSecretRef != nil && v.CSI.NodePublishSecretRef.Name == secretName:
			// The driver decides which keys it reads, so every key counts.
			refs = append(refs, volumeRefs(RefCSI, v.Name, containers, nil, true, false)...)
		}
	}

	for _, ips := range spec.ImagePullSecrets {
		if ips.Name == secretName {
			refs = append(refs, Reference{Kind: RefImagePullSecret, AllKeys: true})
		}
	}

	if len(refs) == 0 {
		return Match{}
	}
	slices.SortStableFunc(refs, compareRefs)

	m := Match{Matched: true, Optional: true, Refs: refs}
	var keys []string
	for _, r := range refs {
		if r.AllKeys {
			m.AllKeys = true
		}
		if !r.Optional {
			m.Optional = false
		}
		keys = append(keys, r.Keys...)
	}
	m.Keys = normalizeKeys(keys)
	return m
}

// volumeRefs returns one reference per container that mounts the volume. A volume
// that no container mounts still counts: the kubelet fetches the Secret anyway.
func volumeRefs(kind, volume string, containers []containerView, keys []string, all, optional bool) []Reference {
	var out []Reference
	for _, c := range containers {
		mounted, subPath := false, false
		for _, m := range c.mounts {
			if m.Name != volume {
				continue
			}
			mounted = true
			if m.SubPath != "" || m.SubPathExpr != "" {
				subPath = true
			}
		}
		if mounted {
			out = append(out, Reference{
				Kind: kind, Container: c.name, Keys: keys, AllKeys: all, SubPath: subPath, Optional: optional,
			})
		}
	}
	if len(out) == 0 {
		out = append(out, Reference{Kind: kind, Keys: keys, AllKeys: all, Optional: optional})
	}
	return out
}

// itemKeys returns the keys of a volume's items filter. No items means every key.
func itemKeys(items []corev1.KeyToPath) (keys []string, all bool) {
	if len(items) == 0 {
		return nil, true
	}
	for _, it := range items {
		keys = append(keys, it.Key)
	}
	return normalizeKeys(keys), false
}

func normalizeKeys(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	out := slices.Clone(keys)
	slices.Sort(out)
	return slices.Compact(out)
}

func compareRefs(a, b Reference) int {
	if c := strings.Compare(a.Kind, b.Kind); c != 0 {
		return c
	}
	if c := strings.Compare(a.Container, b.Container); c != 0 {
		return c
	}
	return strings.Compare(strings.Join(a.Keys, ","), strings.Join(b.Keys, ","))
}

func boolValue(p *bool) bool { return p != nil && *p }
