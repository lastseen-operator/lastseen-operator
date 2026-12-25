/*
Copyright 2026 The Lastseen Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RotationPhase is the observed stage of a credential rotation.
// Revocable and Revoked exist in the API but are unreachable in v0.x (docs/adr/001).
// +kubebuilder:validation:Enum=Staged;Distributed;Rolled;Observing;Revocable;Revoked;RolledBack;Failed
type RotationPhase string

const (
	PhaseStaged      RotationPhase = "Staged"
	PhaseDistributed RotationPhase = "Distributed"
	PhaseRolled      RotationPhase = "Rolled"
	PhaseObserving   RotationPhase = "Observing"
	PhaseRevocable   RotationPhase = "Revocable"
	PhaseRevoked     RotationPhase = "Revoked"
	PhaseRolledBack  RotationPhase = "RolledBack"
	PhaseFailed      RotationPhase = "Failed"
)

// SecretNameRef names a Secret in the same namespace as the CredentialRotation.
// It deliberately has no namespace field. Only the name is stored, never a value.
type SecretNameRef struct {
	// name is the Secret name (a DNS subdomain).
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Name string `json:"name"`
}

// ProviderRef names a cluster-scoped ProviderConfig.
type ProviderRef struct {
	// name is the ProviderConfig name (a DNS subdomain).
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Name string `json:"name"`
}

// KeyMapping names the non-secret Secret keys that hold the old and new credential.
// The operator matches these names against secretKeyRef.key and volume items in
// workload specs. It never reads the values. See docs/adr/002.
// +kubebuilder:validation:XValidation:rule="!has(self.oldKeyField) || !has(self.newKeyField) || self.oldKeyField != self.newKeyField",message="keyMapping.oldKeyField and keyMapping.newKeyField must differ",reason="FieldValueInvalid"
type KeyMapping struct {
	// oldKeyField is the key holding the credential being replaced.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[-._a-zA-Z0-9]+$`
	OldKeyField string `json:"oldKeyField,omitempty"`

	// newKeyField is the key holding the replacement credential.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[-._a-zA-Z0-9]+$`
	NewKeyField string `json:"newKeyField,omitempty"`
}

// Target is the non-secret identity at the provider whose credential is rotated.
type Target struct {
	// identity is a database role or cloud user name. It is never a secret.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_+=,.@-]+$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="target.identity is immutable after creation",reason="FieldValueForbidden"
	Identity string `json:"identity"`
}

// RevocationPolicy tunes how long the operator observes before it advises.
type RevocationPolicy struct {
	// minObservationWindow is how long the old credential must show no use. Minimum 1m.
	// +optional
	// +kubebuilder:default="10m"
	// +kubebuilder:validation:MinLength=2
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('1m')",message="minObservationWindow must be at least 1m",reason="FieldValueInvalid"
	MinObservationWindow string `json:"minObservationWindow,omitempty"`

	// scheduleSlackPercent widens the wait for scheduled consumers (CronJobs), in percent.
	// +optional
	// +kubebuilder:default=150
	// +kubebuilder:validation:Minimum=100
	// +kubebuilder:validation:Maximum=500
	ScheduleSlackPercent int32 `json:"scheduleSlackPercent,omitempty"`
}

// CredentialRotationSpec describes one rotation of one credential. One object is one rotation.
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.distributedAt) || has(self.distributedAt)",message="spec.distributedAt cannot be removed once set",reason="FieldValueForbidden"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.distributedAt) || ((!has(oldSelf.revocationPolicy) && !has(self.revocationPolicy)) || (has(oldSelf.revocationPolicy) && has(self.revocationPolicy) && self.revocationPolicy == oldSelf.revocationPolicy))",message="spec.revocationPolicy cannot be changed once spec.distributedAt is set",reason="FieldValueForbidden"
type CredentialRotationSpec struct {
	// targetSecretRef names the Secret (same namespace) that holds the credential keys.
	// +required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="targetSecretRef is immutable after creation",reason="FieldValueForbidden"
	TargetSecretRef SecretNameRef `json:"targetSecretRef"`

	// keyMapping names the old and new key. Optional because workloads that use
	// envFrom or mount a whole Secret expose no key names.
	// +optional
	// +kubebuilder:default={}
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="keyMapping is immutable after creation",reason="FieldValueForbidden"
	KeyMapping *KeyMapping `json:"keyMapping,omitempty"`

	// providerRef names the ProviderConfig used to read usage records.
	// +required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="providerRef is immutable after creation",reason="FieldValueForbidden"
	ProviderRef ProviderRef `json:"providerRef"`

	// target is the non-secret identity at the provider.
	// +required
	Target Target `json:"target"`

	// revocationPolicy tunes the observation window.
	// +optional
	// +kubebuilder:default={}
	RevocationPolicy *RevocationPolicy `json:"revocationPolicy,omitempty"`

	// distributedAt is the time the user asserts the new credential was made available.
	// It may be set once. A restart alone never sets distribution (docs/adr/002).
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.distributedAt cannot change once set",reason="FieldValueForbidden"
	DistributedAt *metav1.Time `json:"distributedAt,omitempty"`
}

// ConsumerKind is the workload kind of a discovered consumer.
// +kubebuilder:validation:Enum=Deployment;StatefulSet;DaemonSet;Job;CronJob;Pod
type ConsumerKind string

// ConsumerEdge says how the link to the Secret was established.
// +kubebuilder:validation:Enum=observed;inferred
type ConsumerEdge string

// ReferenceKind is the way a workload references a Secret.
// +kubebuilder:validation:Enum=env;envFrom;volume;projected;csi;imagePullSecret
type ReferenceKind string

// DiscoveredConsumer is a workload that references the target Secret. It never holds pod IPs.
// +kubebuilder:validation:XValidation:rule="!has(self.schedule) || self.kind == 'CronJob'",message="schedule is only valid for kind CronJob",reason="FieldValueInvalid"
type DiscoveredConsumer struct {
	// +required
	Kind ConsumerKind `json:"kind"`

	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Name string `json:"name"`

	// schedule is the cron schedule, only for CronJob consumers.
	// +optional
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[-A-Za-z0-9*/,?@ ]+$`
	Schedule string `json:"schedule,omitempty"`

	// +required
	Edge ConsumerEdge `json:"edge"`

	// rolledToNewCredential is true when the consumer started after distribution.
	// +required
	RolledToNewCredential bool `json:"rolledToNewCredential"`

	// +optional
	// +kubebuilder:validation:MaxItems=8
	// +listType=set
	ReferenceKinds []ReferenceKind `json:"referenceKinds,omitempty"`
}

// EvidenceText is a bounded line of evidence text. It is written only from fixed
// templates in the operator and never contains provider output or secret values.
// +kubebuilder:validation:MaxLength=256
type EvidenceText string

// EvidenceSummary lists a bounded number of evidence lines.
type EvidenceSummary struct {
	// +optional
	// +kubebuilder:validation:MaxItems=50
	// +listType=atomic
	Items []EvidenceText `json:"items,omitempty"`
}

// GateReason is a machine-readable code with a human message.
type GateReason struct {
	// code is a CamelCase identifier, for example OldCredentialStillSeen.
	// +required
	// +kubebuilder:validation:MinLength=2
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Z][A-Za-z0-9]+$`
	Code string `json:"code"`

	// message is filled from fixed templates, never from provider output.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Message string `json:"message"`
}

// GateDecision is the advisory outcome.
// +kubebuilder:validation:Enum=Blocked;SafeToRevoke
type GateDecision string

// GateConfidence is how complete the evidence is.
// +kubebuilder:validation:Enum=High;Medium;Low
type GateConfidence string

// GateVerdict is advice only. The operator never acts on it in v0.x.
type GateVerdict struct {
	// +required
	Decision GateDecision `json:"decision"`

	// +required
	Confidence GateConfidence `json:"confidence"`

	// +optional
	// +kubebuilder:validation:MaxItems=20
	// +listType=map
	// +listMapKey=code
	Reasons []GateReason `json:"reasons,omitempty"`

	// +optional
	// +kubebuilder:validation:MaxItems=20
	// +listType=map
	// +listMapKey=code
	Assumptions []GateReason `json:"assumptions,omitempty"`

	// +optional
	EvaluatedAt *metav1.Time `json:"evaluatedAt,omitempty"`
}

// CredentialRotationStatus is the observed state.
type CredentialRotationStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +optional
	Phase RotationPhase `json:"phase,omitempty"`

	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// +optional
	DistributedAt *metav1.Time `json:"distributedAt,omitempty"`

	// rolledAt is when every discovered consumer first held the new credential.
	// The observation window starts here.
	// +optional
	RolledAt *metav1.Time `json:"rolledAt,omitempty"`

	// firstEligibleAt is when the current unbroken run of SafeToRevoke verdicts
	// began. It is cleared on any Blocked verdict. Advisory only.
	// +optional
	FirstEligibleAt *metav1.Time `json:"firstEligibleAt,omitempty"`

	// +optional
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// +optional
	// +kubebuilder:validation:MaxItems=50
	// +listType=atomic
	DiscoveredConsumers []DiscoveredConsumer `json:"discoveredConsumers,omitempty"`

	// +optional
	ConsumerCount int32 `json:"consumerCount,omitempty"`

	// +optional
	ConsumersTruncated bool `json:"consumersTruncated,omitempty"`

	// +optional
	EvidenceSummary *EvidenceSummary `json:"evidenceSummary,omitempty"`

	// +optional
	GateVerdict *GateVerdict `json:"gateVerdict,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Verdict",type=string,JSONPath=`.status.gateVerdict.decision`
// +kubebuilder:printcolumn:name="Confidence",type=string,JSONPath=`.status.gateVerdict.confidence`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// CredentialRotation tracks one credential rotation and the advice about revoking the old credential.
type CredentialRotation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec CredentialRotationSpec `json:"spec"`

	// +optional
	Status CredentialRotationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// CredentialRotationList contains a list of CredentialRotation.
type CredentialRotationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []CredentialRotation `json:"items"`
}

func init() {
	SchemeBuilder.Register(&CredentialRotation{}, &CredentialRotationList{})
}
