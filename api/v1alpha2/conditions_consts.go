/*
Copyright 2023-2026 IONOS Cloud.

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

package v1alpha2

// Conditions and Reasons for ProxmoxCluster.
//
// The Ready condition is a summary condition that is set by the controller using
// conditions.SetSummaryCondition and aggregates the following conditions:
// - ProxmoxAvailable
// - Paused (managed by CAPI).
const (
	// ProxmoxClusterProxmoxAvailableCondition documents the availability of the
	// underlying Proxmox infrastructure used by the ProxmoxCluster.
	ProxmoxClusterProxmoxAvailableCondition = "ProxmoxAvailable"

	// ProxmoxClusterProxmoxAvailableProxmoxUnreachableReason documents a controller
	// detecting issues with Proxmox reachability.
	ProxmoxClusterProxmoxAvailableProxmoxUnreachableReason = "ProxmoxUnreachable"

	// ProxmoxClusterProxmoxAvailableCredentialsNotFoundReason documents a controller
	// detecting that credentials are unavailable because spec.credentialsRef is
	// not set or the referenced credentials secret was not found.
	ProxmoxClusterProxmoxAvailableCredentialsNotFoundReason = "CredentialsNotFound"

	// ProxmoxClusterProxmoxAvailableMissingControlPlaneEndpointReason documents a
	// missing Control Plane endpoint when the cluster uses an externally managed
	// control plane.
	ProxmoxClusterProxmoxAvailableMissingControlPlaneEndpointReason = "MissingControlPlaneEndpoint"

	// ProxmoxClusterProxmoxAvailableDeletingReason documents a ProxmoxCluster being deleted.
	ProxmoxClusterProxmoxAvailableDeletingReason = "Deleting"

	// ProxmoxClusterZonesAvailableCondition documents the reachability of the
	// per-zone Proxmox endpoints (zones with their own credentialsRef).
	// Deliberately not part of the Ready summary: a single datacenter outage
	// must not flip cluster readiness or block reconciliation of the
	// remaining zones.
	ProxmoxClusterZonesAvailableCondition = "ZonesAvailable"

	// ProxmoxClusterZonesAvailableReason documents that every credentialed
	// zone endpoint is reachable.
	ProxmoxClusterZonesAvailableReason = "ZonesAvailable"

	// ProxmoxClusterZonesAvailableZoneUnreachableReason documents at least one
	// zone whose Proxmox endpoint client could not be resolved.
	ProxmoxClusterZonesAvailableZoneUnreachableReason = "ZoneUnreachable"
)

// Conditions and Reasons for ProxmoxMachine.
//
// The Ready condition is a summary condition that is set by the controller using
// conditions.SetSummaryCondition and aggregates the following conditions:
// - VirtualMachineProvisioned
// - Paused (managed by CAPI).
const (
	// ProxmoxMachineVirtualMachineProvisionedCondition documents the status of the
	// provisioning of a ProxmoxMachine and its underlying virtual machine.
	ProxmoxMachineVirtualMachineProvisionedCondition = "VirtualMachineProvisioned"

	// ProxmoxMachineVirtualMachineProvisionedCloningReason documents a ProxmoxMachine
	// currently executing the clone operation.
	ProxmoxMachineVirtualMachineProvisionedCloningReason = "Cloning"

	// ProxmoxMachineVirtualMachineProvisionedCloningFailedReason documents a ProxmoxMachine
	// controller detecting an error while cloning; these errors are usually transient
	// and the controller automatically retries.
	ProxmoxMachineVirtualMachineProvisionedCloningFailedReason = "CloningFailed"

	// ProxmoxMachineVirtualMachineProvisionedWaitingForDiskReconciliationReason documents
	// a ProxmoxMachine waiting for the disks to be resized.
	ProxmoxMachineVirtualMachineProvisionedWaitingForDiskReconciliationReason = "WaitingForDiskReconciliation"

	// ProxmoxMachineVirtualMachineProvisionedWaitingForStaticIPAllocationReason documents
	// a ProxmoxMachine waiting for the allocation of a static IP address.
	ProxmoxMachineVirtualMachineProvisionedWaitingForStaticIPAllocationReason = "WaitingForStaticIPAllocation"

	// ProxmoxMachineVirtualMachineProvisionedWaitingForBootstrapDataReconciliationReason
	// documents a ProxmoxMachine waiting for the reconciliation of bootstrap data
	// for cloud-init/ignition.
	ProxmoxMachineVirtualMachineProvisionedWaitingForBootstrapDataReconciliationReason = "WaitingForBootstrapDataReconciliation"

	// ProxmoxMachineVirtualMachineProvisionedWaitingForVMPowerUpReason documents a
	// ProxmoxMachine waiting for Proxmox to power it on.
	ProxmoxMachineVirtualMachineProvisionedWaitingForVMPowerUpReason = "WaitingForVMPowerUp"

	// ProxmoxMachineVirtualMachineProvisionedPoweringOnFailedReason documents a
	// ProxmoxMachine controller detecting an error while powering on; these errors
	// are usually transient and the controller automatically retries.
	ProxmoxMachineVirtualMachineProvisionedPoweringOnFailedReason = "PoweringOnFailed"

	// ProxmoxMachineVirtualMachineProvisionedWaitingForCloudInitReason documents a
	// ProxmoxMachine waiting for cloud-init to complete.
	ProxmoxMachineVirtualMachineProvisionedWaitingForCloudInitReason = "WaitingForCloudInit"

	// ProxmoxMachineVirtualMachineProvisionedWaitingForBootstrapReadyReason documents
	// a ProxmoxMachine waiting for the bootstrap process to complete.
	ProxmoxMachineVirtualMachineProvisionedWaitingForBootstrapReadyReason = "WaitingForBootstrapReady"

	// ProxmoxMachineVirtualMachineProvisionedWaitingForClusterAPIMachineAddressesReason
	// documents a ProxmoxMachine assigning host addresses for Cluster API.
	ProxmoxMachineVirtualMachineProvisionedWaitingForClusterAPIMachineAddressesReason = "WaitingForClusterAPIMachineAddresses"

	// ProxmoxMachineVirtualMachineProvisionedFailureDomainNotReadyReason documents
	// a ProxmoxMachine waiting for its failure domain (zone) to be configured
	// in the ProxmoxCluster. This is a transient condition that resolves when
	// the zone is added to spec.zoneConfig.
	ProxmoxMachineVirtualMachineProvisionedFailureDomainNotReadyReason = "FailureDomainNotReady"

	// ProxmoxMachineVirtualMachineProvisionedZoneClientUnavailableReason documents
	// a ProxmoxMachine whose zone-specific Proxmox API client could not be
	// resolved, e.g. because the zone credentials secret is missing or the
	// endpoint is unreachable. The machine is never reconciled through
	// another zone's client.
	ProxmoxMachineVirtualMachineProvisionedZoneClientUnavailableReason = "ZoneClientUnavailable"

	// ProxmoxMachineVirtualMachineProvisionedNodesUnreachableReason documents a
	// ProxmoxMachine that could not be placed because some allowed Proxmox nodes
	// did not answer the scheduler in time, and the nodes that did had no room
	// (or none answered). Unlike VMProvisionFailed this is not terminal: the
	// controller retries and asks every node again.
	ProxmoxMachineVirtualMachineProvisionedNodesUnreachableReason = "NodesUnreachable"

	// ProxmoxMachineVirtualMachineProvisionedVMProvisionFailedReason documents a failure
	// during virtual machine provisioning.
	ProxmoxMachineVirtualMachineProvisionedVMProvisionFailedReason = "VMProvisionFailed"

	// ProxmoxMachineVirtualMachineProvisionedTaskFailedReason documents a Proxmox task
	// failure; the controller will automatically retry, but user intervention might
	// be required.
	ProxmoxMachineVirtualMachineProvisionedTaskFailedReason = "TaskFailed"

	// ProxmoxMachineVirtualMachineProvisionedDeletingReason documents a ProxmoxMachine
	// being deleted.
	ProxmoxMachineVirtualMachineProvisionedDeletingReason = "Deleting"

	// ProxmoxMachineVirtualMachineProvisionedDeletionFailedReason documents a failure
	// during virtual machine deletion.
	ProxmoxMachineVirtualMachineProvisionedDeletionFailedReason = "DeletionFailed"
)
