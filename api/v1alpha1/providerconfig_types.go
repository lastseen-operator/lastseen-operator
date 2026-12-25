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

// ProviderType selects the provider.
// +kubebuilder:validation:Enum=postgresql;aws-iam
type ProviderType string

const (
	ProviderTypePostgreSQL ProviderType = "postgresql"
	ProviderTypeAWSIAM     ProviderType = "aws-iam"
)

// PostgresqlEndpoint identifies a read-replica host and port sharing the
// primary's database, sslMode, and read-only audit credential.
// +kubebuilder:validation:XValidation:rule="!self.host.contains('@') && !self.host.contains('/') && !self.host.contains(':')",message="host must be a DNS name or IPv4 address, not a connection string (no '@', '/' or ':'); IPv6 literals are not supported in v1alpha1",reason="FieldValueInvalid"
type PostgresqlEndpoint struct {
	// host is a DNS name or IPv4 address.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Host string `json:"host"`

	// +required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`
}

// PostgresqlConfig holds non-secret PostgreSQL connection details.
// +kubebuilder:validation:XValidation:rule="!self.host.contains('@') && !self.host.contains('/') && !self.host.contains(':')",message="host must be a DNS name or IPv4 address, not a connection string (no '@', '/' or ':'); IPv6 literals are not supported in v1alpha1",reason="FieldValueInvalid"
// +kubebuilder:validation:XValidation:rule="!has(self.trustedPoolerCIDRs) || self.trustedPoolerCIDRs.all(c, isCIDR(c))",message="trustedPoolerCIDRs entries must be valid IPv4 or IPv6 CIDR blocks",reason="FieldValueInvalid"
type PostgresqlConfig struct {
	// host is a DNS name or IPv4 address.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Host string `json:"host"`

	// +required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`

	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_.-]+$`
	Database string `json:"database"`

	// sslMode must encrypt the connection (docs/adr/003).
	// +required
	// +kubebuilder:validation:Enum=require;verify-ca;verify-full
	SSLMode string `json:"sslMode"`

	// readReplicas lists read-replica endpoints sampled alongside the primary on
	// every observation tick. Any unreachable or unprivileged replica fails closed.
	// +optional
	// +kubebuilder:validation:MaxItems=16
	// +listType=atomic
	ReadReplicas []PostgresqlEndpoint `json:"readReplicas,omitempty"`

	// trustedPoolerCIDRs lists CIDR blocks for connection poolers (such as
	// PgBouncer Pods or RDS Proxy ENIs). Sessions from these CIDRs block
	// revocation with LS-POOLED-SESSION-ACTIVE instead of LS-UNATTRIBUTED-CLIENT.
	// +optional
	// +kubebuilder:validation:MaxItems=32
	// +listType=set
	// +kubebuilder:validation:items:MinLength=3
	// +kubebuilder:validation:items:MaxLength=43
	TrustedPoolerCIDRs []string `json:"trustedPoolerCIDRs,omitempty"`
}

// AwsIamConfig holds non-secret AWS IAM details.
type AwsIamConfig struct {
	// region is an AWS region name such as us-east-1.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:Pattern=`^[a-z]{2}(-[a-z]+)+-[0-9]+$`
	Region string `json:"region"`
}

// AdminSecretRef names the Secret that holds the read-only audit credential.
// The Secret lives in the operator's own namespace, read from POD_NAMESPACE
// (docs/adr/003). It has no namespace field. Only names are stored here.
type AdminSecretRef struct {
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Name string `json:"name"`

	// usernameKey is the key holding the user name (or the access key ID for aws-iam).
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[-._a-zA-Z0-9]+$`
	UsernameKey string `json:"usernameKey"`

	// passwordKey is the key holding the password (or the secret access key for aws-iam).
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[-._a-zA-Z0-9]+$`
	PasswordKey string `json:"passwordKey"`
}

// ProviderConfigSpec configures one provider connection.
// +kubebuilder:validation:XValidation:rule="(self.type == 'postgresql' && has(self.postgresql) && !has(self.awsIam)) || (self.type == 'aws-iam' && has(self.awsIam) && !has(self.postgresql))",message="exactly one provider block must be set, and it must match type",reason="FieldValueInvalid"
type ProviderConfigSpec struct {
	// +required
	Type ProviderType `json:"type"`

	// +optional
	Postgresql *PostgresqlConfig `json:"postgresql,omitempty"`

	// +optional
	AwsIam *AwsIamConfig `json:"awsIam,omitempty"`

	// +required
	AdminSecretRef AdminSecretRef `json:"adminSecretRef"`

	// allowedNamespaces limits which namespaces may use this config (confused-deputy guard).
	// The reconciler enforces it; CEL cannot check other objects.
	// +required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=50
	// +listType=set
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	AllowedNamespaces []string `json:"allowedNamespaces"`
}

// ProviderConfigStatus is the observed state.
type ProviderConfigStatus struct {
	// +optional
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster

// ProviderConfig configures how the operator reads usage records from one provider.
type ProviderConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec ProviderConfigSpec `json:"spec"`

	// +optional
	Status ProviderConfigStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ProviderConfigList contains a list of ProviderConfig.
type ProviderConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ProviderConfig `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ProviderConfig{}, &ProviderConfigList{})
}
