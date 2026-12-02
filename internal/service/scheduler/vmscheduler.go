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

// Package scheduler implements scheduling algorithms for Proxmox VMs.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/cluster-api/util"

	infrav1 "github.com/ionos-cloud/cluster-api-provider-proxmox/api/v1alpha2"
	"github.com/ionos-cloud/cluster-api-provider-proxmox/pkg/scope"
)

const (
	// overbookDiscount is the per-unit score of headroom in the overcommit range,
	// relative to 1 point per unit in the physical range.
	overbookDiscount = 0.5
	// saturationExponent shapes the per-resource score as a power curve, so that
	// nodes closer to saturation score disproportionately less than empty nodes.
	saturationExponent = 2.0
)

// nodeQueryTimeout bounds each of the two resource queries the scheduler sends
// to a node (memory, then CPU when CPU scheduling is on). Each query is itself
// several API calls (node status, VMs, containers), so the budget is per query
// rather than per node: a loaded but healthy node answering every call in a
// few seconds still fits, while one whose API hangs (pveproxy stuck, node
// fenced but still listed) is cut off instead of holding every placement in
// its zone for as long as the HTTP client is willing to wait.
// A variable rather than a constant so tests can shorten it.
var nodeQueryTimeout = 15 * time.Second

// InsufficientMemoryError is used when the scheduler cannot assign a VM to a node because it would
// exceed the node's memory limit.
type InsufficientMemoryError struct {
	node      string
	available uint64
	requested uint64
}

func (err InsufficientMemoryError) Error() string {
	return fmt.Sprintf("cannot reserve %dB of memory on node %s: %dB available memory left",
		err.requested, err.node, err.available)
}

// InsufficientCPUError is used when the scheduler cannot assign a VM to a node because it would
// exceed the node's CPU core limit.
type InsufficientCPUError struct {
	node      string
	available int
	requested int
}

func (err InsufficientCPUError) Error() string {
	return fmt.Sprintf("cannot reserve %d CPU cores on node %s: %d available cores left",
		err.requested, err.node, err.available)
}

// NodesUnreachableError is returned when placement could not be decided
// because some allowed nodes did not answer in time: either none answered, or
// the ones that did had no room (Cause then holds the capacity error, and the
// skipped nodes might have had room). It is transient by nature, unlike a
// capacity error: the nodes are asked again on the next attempt.
type NodesUnreachableError struct {
	// Allowed is the number of nodes the decision was made over.
	Allowed int
	// Skipped holds one error per node that did not answer, each naming its node.
	Skipped []error
	// Cause is the capacity error from the nodes that did answer, if any did.
	Cause error
}

func (err NodesUnreachableError) Error() string {
	msgs := make([]string, len(err.Skipped))
	for i, e := range err.Skipped {
		msgs[i] = e.Error()
	}
	skipped := fmt.Sprintf("%d of %d allowed node(s) did not answer: %s",
		len(err.Skipped), err.Allowed, strings.Join(msgs, "; "))
	if err.Cause == nil {
		return skipped
	}
	return err.Cause.Error() + "; " + skipped
}

// Unwrap exposes the capacity error and the per-node errors to errors.Is/As.
func (err NodesUnreachableError) Unwrap() []error {
	errs := make([]error, 0, len(err.Skipped)+1)
	if err.Cause != nil {
		errs = append(errs, err.Cause)
	}
	return append(errs, err.Skipped...)
}

// ScheduleVM decides which node to a ProxmoxMachine should be scheduled on.
// It requires the machine's ProxmoxCluster to have at least 1 allowed node.
func ScheduleVM(ctx context.Context, machineScope *scope.MachineScope) (string, error) {
	client := machineScope.ProxmoxClient()
	schedulerHints := machineScope.SchedulerHints()
	locations := machineScope.InfraCluster.ProxmoxCluster.Status.NodeLocations.Workers
	if util.IsControlPlaneMachine(machineScope.Machine) {
		locations = machineScope.InfraCluster.ProxmoxCluster.Status.NodeLocations.ControlPlane
	}

	locations = locationsInZone(locations, machineScope.Zone())

	allowedNodes := machineScope.AllowedNodes()
	nodeZone := nodeToZone(machineScope.InfraCluster.ProxmoxCluster.Spec.ZoneConfigs, allowedNodes)

	return selectNode(ctx, client, machineScope.ProxmoxMachine, locations, allowedNodes, nodeZone, schedulerHints)
}

// nodeToZone maps each candidate node to the zone that lists it.
//
// Nodes no zone lists are left out of the map rather than mapped to
// themselves. The distinction matters: the balancing below keys off how many
// zones the candidates span, and treating every unzoned node as a zone of its
// own would turn a plain cluster into an all-zones one, putting placement
// counts ahead of the capacity score for everybody.
func nodeToZone(zoneConfigs []infrav1.ZoneConfigSpec, nodes []string) map[string]string {
	if len(zoneConfigs) == 0 {
		return nil
	}

	candidates := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		candidates[n] = struct{}{}
	}

	zoneOf := make(map[string]string, len(nodes))
	for _, zc := range zoneConfigs {
		zone := ptr.Deref(zc.Zone, "")
		if zone == "" {
			continue
		}
		for _, node := range zc.Nodes {
			if _, ok := candidates[node]; ok {
				zoneOf[node] = zone
			}
		}
	}

	return zoneOf
}

// locationsInZone keeps only the placements that belong to the given zone.
//
// Node names are only unique within a single Proxmox cluster, and a zone may be
// backed by its own one. Counting placements by node name alone would therefore
// merge the tallies of same-named nodes living in different zones and skew the
// spread in both.
//
// Entries recorded before zones existed carry no zone and are kept for the
// default zone only, which is where those machines were placed.
func locationsInZone(locations []infrav1.NodeLocation, zone infrav1.Zone) []infrav1.NodeLocation {
	want := ptr.Deref(zone, "")

	inZone := make([]infrav1.NodeLocation, 0, len(locations))
	for _, loc := range locations {
		if ptr.Deref(loc.Zone, "") == want {
			inZone = append(inZone, loc)
		}
	}

	return inZone
}

// selectNode picks a node from the allowed list for a new VM. It always runs
// the same scoring algorithm: each candidate node gets a non-linear score
// based on remaining headroom after hypothetical placement, with the physical
// range worth more than the overcommit range and near-saturation penalized
// quadratically. Tolerance values are inverted into weights: higher tolerance
// for a resource means it contributes less to the decision (= the operator is
// fine saturating it). The node with the highest total score wins.
//
// Existing placements recorded in status.NodeLocations inflate the effective
// usage in the score calculation, so rapid-fire scheduling — Proxmox's
// resource API takes seconds to reflect just-cloned VMs — spreads across
// nodes instead of clumping on the first-chosen winner. The inflation only
// applies to the score, not to the hard-fit check, so already-up-to-date
// availability data is never double-counted.
//
// When cpuAdjustment is 0, CPU information is not fetched, CPU is not used
// as a hard-fit constraint, and CPU does not contribute to the score; the
// algorithm degrades to memory-only scoring with the same curve.
func selectNode(
	ctx context.Context,
	client resourceClient,
	machine *infrav1.ProxmoxMachine,
	locations []infrav1.NodeLocation,
	allowedNodes []string,
	nodeZone map[string]string,
	schedulerHints *infrav1.SchedulerHints,
) (string, error) {
	memoryAdjustment := schedulerHints.GetMemoryAdjustment()
	cpuAdjustment := schedulerHints.GetCPUAdjustment()
	memEnabled := memoryAdjustment > 0
	cpuEnabled := cpuAdjustment > 0

	// A node that cannot be reached in time is left out rather than allowed
	// to fail the whole decision: one broken host must not stop placement on
	// the healthy nodes beside it. Only when no node answers at all is there
	// nothing to decide on. Any other error points at configuration (a node
	// name that does not exist, missing permissions) and fails the decision,
	// so that it is fixed rather than quietly routed around.
	nodes, unreachable, err := probeNodes(ctx, client, allowedNodes, memoryAdjustment, cpuAdjustment, cpuEnabled)
	if err != nil {
		return "", err
	}
	if len(unreachable) > 0 {
		if len(nodes) == 0 {
			return "", NodesUnreachableError{Allowed: len(allowedNodes), Skipped: unreachable}
		}
		logr.FromContextOrDiscard(ctx).Info("Skipping Proxmox nodes that did not answer",
			"skipped", len(unreachable),
			"allowed", len(allowedNodes),
			"errors", errors.Join(unreachable...).Error(),
		)
	}

	requestedMemory := uint64(ptr.Deref(machine.Spec.MemoryMiB, 0)) * 1024 * 1024 // convert to bytes
	// Widen before multiplying: both fields are int32 with no upper bound, and
	// an int32 product wraps. 65536 sockets x 65536 cores lands on exactly 0
	// and 50000 x 50000 on a negative, either of which walks straight past the
	// hard-fit check below — and a negative request then subtracts from the
	// node's usage, pushing its score above 1 so it wins every time.
	requestedCPUs := int64(ptr.Deref(machine.Spec.NumSockets, 0)) * int64(ptr.Deref(machine.Spec.NumCores, 0))

	memoryTolerance := schedulerHints.GetMemoryTolerance()
	cpuTolerance := schedulerHints.GetCPUTolerance()

	type scored struct {
		nodeInfo
		scoreMem   float64
		scoreCPU   float64
		scoreTotal float64
		pending    int
		zone       string
		zoneVMs    int
	}

	wMem := float64(100-memoryTolerance) / 100.0
	wCPU := float64(100-cpuTolerance) / 100.0

	// count the existing placements per node from NodeLocations
	pendingCount := make(map[string]int, len(locations))
	for _, nl := range locations {
		pendingCount[nl.Node]++
	}

	// ...and per zone, keyed by the zone of the node a machine sits on rather
	// than by NodeLocation.Zone. The two differ exactly where this matters:
	// NodeLocation.Zone is the machine's failure domain, and the case that
	// needs balancing is the one where machines carry no failure domain at
	// all, so that field is empty while the nodes themselves are zoned.
	zoneVMs := make(map[string]int, len(nodeZone))
	for _, nl := range locations {
		if zone, ok := nodeZone[nl.Node]; ok {
			zoneVMs[zone]++
		}
	}

	var candidates []scored
	for _, n := range nodes {
		// Hard-fit against the raw availability reported by Proxmox.
		// Pending inflation is applied only to the score below, not here,
		// so up-to-date availability data is never double-counted.
		if requestedMemory > n.AvailableMemory {
			continue
		}
		if cpuEnabled && requestedCPUs > int64(n.AvailableCPUs) {
			continue
		}

		pending := pendingCount[n.Name]

		// With memoryAdjustment at 0 the client reports the node's whole
		// memory as both allocatable and available, which is its way of
		// saying "memory is not a constraint here". Scoring it anyway would
		// hand the decision to node size — a 400GiB host would beat a 100GiB
		// one at 0.990 to 0.960 on a resource the operator switched off — so
		// memory is left out of the score entirely, exactly as CPU is when
		// cpuAdjustment is 0.
		var scoreMem float64
		if memEnabled {
			physMem := float64(n.AllocatableMemory) * 100.0 / float64(memoryAdjustment)
			usedMem := reportedUsage(float64(n.AllocatableMemory)-float64(n.AvailableMemory)) +
				float64(pending)*float64(requestedMemory) + float64(requestedMemory)
			scoreMem = resourceScore(physMem, float64(n.AllocatableMemory), usedMem)
		}

		var scoreCPU float64
		if cpuEnabled {
			physCPU := float64(n.AllocatableCPUs) * 100.0 / float64(cpuAdjustment)
			usedCPU := reportedUsage(float64(n.AllocatableCPUs)-float64(n.AvailableCPUs)) +
				float64(pending)*float64(requestedCPUs) + float64(requestedCPUs)
			scoreCPU = resourceScore(physCPU, float64(n.AllocatableCPUs), usedCPU)
		}

		zone := nodeZone[n.Name]
		candidates = append(candidates, scored{
			nodeInfo:   n,
			scoreMem:   scoreMem,
			scoreCPU:   scoreCPU,
			scoreTotal: wMem*scoreMem + wCPU*scoreCPU,
			pending:    pending,
			zone:       zone,
			zoneVMs:    zoneVMs[zone],
		})
	}

	if len(candidates) == 0 {
		err := buildInsufficientError(nodes, requestedMemory, requestedCPUs)
		if len(unreachable) > 0 {
			// The skipped nodes may well have had room: report it as such, or
			// it reads (and is handled) as "the zone is full" when part of it
			// is down.
			err = NodesUnreachableError{Allowed: len(allowedNodes), Skipped: unreachable, Cause: err}
		}
		return "", err
	}

	// Zones are failure domains, so spreading across them outranks picking the
	// roomiest node -- but only when there is a choice of zone to make. With
	// one zone among the candidates, or none, this is inert and the score
	// decides as before. That covers both a cluster with no zoneConfig and a
	// machine whose failure domain already pinned it to a single zone.
	//
	// It does not replace the score, it precedes it: the hard-fit check above
	// has already dropped every node that cannot take the VM, so the least
	// loaded zone is always one that can, and the score still picks the node
	// within it.
	zonesAmongCandidates := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		zonesAmongCandidates[c.zone] = struct{}{}
	}
	balanceZones := len(zonesAmongCandidates) > 1

	sort.SliceStable(candidates, func(i, j int) bool {
		// Zeroth, when the candidates span zones: the emptier zone wins.
		if balanceZones && candidates[i].zoneVMs != candidates[j].zoneVMs {
			return candidates[i].zoneVMs < candidates[j].zoneVMs
		}

		// Primary: the curve-based score, higher wins.
		if candidates[i].scoreTotal != candidates[j].scoreTotal {
			return candidates[i].scoreTotal > candidates[j].scoreTotal
		}

		// First tie-break: raw memory headroom. Scores tie once every
		// candidate reads as saturated, and there the node with the most room
		// left is still the useful answer — it is real information the score
		// threw away when it clamped at zero.
		if candidates[i].AvailableMemory != candidates[j].AvailableMemory {
			return candidates[i].AvailableMemory > candidates[j].AvailableMemory
		}

		// Last tie-break: fewest placements already sent to the node. This is
		// what is left when the score says nothing and availability says
		// nothing either — identical hardware with both tolerances at 100, or
		// both adjustments at 0. Without it a burst would pick the same node
		// every time, since the availability above is exactly what Proxmox has
		// not caught up with yet.
		return candidates[i].pending < candidates[j].pending
	})

	decision := candidates[0].Name

	if logger := logr.FromContextOrDiscard(ctx); logger.V(4).Enabled() {
		// only construct values when message should actually be logged
		type logEntry struct {
			Node       string  `json:"node"`
			Zone       string  `json:"zone,omitempty"`
			ZoneVMs    int     `json:"zoneVms,omitempty"`
			Mem        uint64  `json:"availMem"`
			CPU        int     `json:"availCpu"`
			Pending    int     `json:"pending"`
			ScoreMem   float64 `json:"scoreMem"`
			ScoreCPU   float64 `json:"scoreCpu"`
			ScoreTotal float64 `json:"scoreTotal"`
		}
		entries := make([]logEntry, len(candidates))
		for i, c := range candidates {
			entries[i] = logEntry{
				Node:       c.Name,
				Zone:       c.zone,
				ZoneVMs:    c.zoneVMs,
				Mem:        c.AvailableMemory,
				CPU:        c.AvailableCPUs,
				Pending:    c.pending,
				ScoreMem:   c.scoreMem,
				ScoreCPU:   c.scoreCPU,
				ScoreTotal: c.scoreTotal,
			}
		}
		data, _ := json.Marshal(entries)
		logger.Info("Scheduler decision",
			"candidates", string(data),
			"requestedMemory", requestedMemory,
			"requestedCPUs", requestedCPUs,
			"memoryTolerance", memoryTolerance,
			"cpuTolerance", cpuTolerance,
			"balancingZones", balanceZones,
			"resultNode", decision,
		)
	}

	return decision, nil
}

// reportedUsage is what Proxmox says is already committed on a node, floored
// at zero: available is clamped at zero by the client, so a wildly overbooked
// node reads the same as a merely full one.
//
// The caller adds one request per placement recorded in status.NodeLocations
// on top of this. Those two quantities overlap once Proxmox has caught up
// with a clone, so a settled machine is charged twice and the overcharge
// grows with the node's history.
//
// This is deliberate, after the alternatives were measured. Taking the larger
// of the two instead of their sum stops the double charge but also stops the
// spreading: reported usage counts every guest on the host, our placements
// only ours, so on any loaded node the reported value dominates and a burst
// clumps onto one node (TestToleranceScoringSpreadsBurstOnUnequalNodes
// guards that). Dividing the score by the placement count instead penalises
// the node for its whole history, which is the same error in another form.
//
// Telling a placement that Proxmox has already reflected from one it has not
// would need a timestamp on NodeLocation, which the API does not carry. Until
// it does, the overcharge is the price of the spreading, and it is uniform
// across candidates so it shifts the scores without reordering them.
func reportedUsage(reported float64) float64 {
	if reported < 0 {
		return 0
	}

	return reported
}

// probeNodes asks every allowed node for its reservable memory and, when CPU
// scheduling is on, CPU, all at once. It returns the nodes that answered, in
// allowedNodes order so that ties keep resolving the same way, and one error
// per node that could not be reached in time (see isUnreachable).
//
// Any other error fails the whole call, as does the caller's context ending
// while the nodes were being asked: the nodes still in flight then did not
// fail, they were interrupted, and deciding on the rest would be deciding on
// partial data.
func probeNodes(
	ctx context.Context,
	client resourceClient,
	allowedNodes []string,
	memoryAdjustment, cpuAdjustment int64,
	cpuEnabled bool,
) ([]nodeInfo, []error, error) {
	type probe struct {
		info nodeInfo
		err  error
	}

	results := make([]probe, len(allowedNodes))
	var wg sync.WaitGroup
	for i, nodeName := range allowedNodes {
		wg.Go(func() {
			info, err := probeNode(ctx, client, nodeName, memoryAdjustment, cpuAdjustment, cpuEnabled)
			results[i] = probe{info: info, err: err}
		})
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	nodes := make([]nodeInfo, 0, len(allowedNodes))
	var unreachable, failed []error
	for _, r := range results {
		switch {
		case r.err == nil:
			nodes = append(nodes, r.info)
		case isUnreachable(r.err):
			unreachable = append(unreachable, r.err)
		default:
			failed = append(failed, r.err)
		}
	}
	if len(failed) > 0 {
		return nil, nil, errors.Join(failed...)
	}

	return nodes, unreachable, nil
}

// probeNode runs the memory query and, when CPU scheduling is on, the CPU
// query against one node, each under its own nodeQueryTimeout. Errors carry
// the node name whatever the client puts in them.
func probeNode(
	ctx context.Context,
	client resourceClient,
	nodeName string,
	memoryAdjustment, cpuAdjustment int64,
	cpuEnabled bool,
) (nodeInfo, error) {
	info := nodeInfo{Name: nodeName}

	err := withQueryTimeout(ctx, func(ctx context.Context) error {
		var err error
		info.AvailableMemory, info.AllocatableMemory, err = client.GetReservableMemoryBytes(ctx, nodeName, memoryAdjustment)
		return err
	})
	if err != nil {
		return nodeInfo{}, fmt.Errorf("node %s: memory query: %w", nodeName, err)
	}

	if cpuEnabled {
		err = withQueryTimeout(ctx, func(ctx context.Context) error {
			var err error
			info.AvailableCPUs, info.AllocatableCPUs, err = client.GetReservableCPUCores(ctx, nodeName, cpuAdjustment)
			return err
		})
		if err != nil {
			return nodeInfo{}, fmt.Errorf("node %s: CPU query: %w", nodeName, err)
		}
	}

	return info, nil
}

func withQueryTimeout(ctx context.Context, query func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, nodeQueryTimeout)
	defer cancel()
	return query(ctx)
}

// isUnreachable reports whether a node's error means it could not be reached
// in time -- our per-query timeout expired, or the connection itself failed --
// as opposed to an answer, such as an unknown node name (Proxmox answers 500
// "hostname lookup failed") or a permission error, that points at
// misconfiguration and should fail placement loudly.
//
// A transport error that is really a misconfiguration (a bad CA, say) also
// matches, but it hits the single API endpoint and so every node alike:
// placement still fails, with "did not answer" for every node.
func isUnreachable(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// resourceScore returns the non-linear headroom score for a single resource.
// A unit of free capacity in the physical range is worth 1 point; a unit in the
// overcommit range is worth overbookDiscount points. The raw ratio is normalised
// by the capacity actually on offer and raised to saturationExponent so that
// nodes close to full are penalised disproportionately more than nodes with room
// to spare.
//
// The score always spans the full [0, 1], whatever the adjustment, so that the
// tolerances stay comparable between memory and CPU. That needs the ratio
// pinned at both ends:
//
//   - The top end: without normalising by an empty node the maximum would be
//     1 + overbookDiscount*(alloc/phys - 1), squared — 1.0 at 100% but 4.0 at
//     300%. Memory and CPU usually run at different adjustments, so summing
//     their weighted scores would silently give the more overcommitted resource
//     several times the intended weight.
//
//   - The bottom end: an adjustment below 100 caps allocation under the
//     physical size, and measuring headroom against the physical size then
//     never reaches 0 — at 50% an exhausted node still scores 0.25, at 25% it
//     scores 0.5625. The resource would vary over a fraction of the range the
//     other one uses and so weigh less than its tolerance says. Capping the
//     reference at the allocatable amount is also what underprovisioning
//     means: the operator reserved that headroom, so a node that has spent its
//     quota is full, whatever the host could still physically take.
func resourceScore(phys, alloc, used float64) float64 {
	// What the operator actually offers in the non-overcommitted range:
	// the physical size, or the lower cap an adjustment below 100 imposes.
	offered := math.Min(phys, alloc)
	if offered <= 0 {
		return 0
	}

	freeOffered := offered - used
	if freeOffered < 0 {
		freeOffered = 0
	}
	freeOver := alloc - math.Max(used, offered)
	if freeOver < 0 {
		freeOver = 0
	}

	maxFreeOver := alloc - offered

	raw := (freeOffered + overbookDiscount*freeOver) / (offered + overbookDiscount*maxFreeOver)

	return math.Pow(raw, saturationExponent)
}

// buildInsufficientError returns the best-fitting error when no candidate fits
// the request: InsufficientMemoryError if no node has enough memory available,
// otherwise InsufficientCPUError pointing at the node with the largest CPU headroom.
func buildInsufficientError(nodes []nodeInfo, requestedMemory uint64, requestedCPUs int64) error {
	// Callers gate on a non-empty allowed-node list, so this is unreachable
	// today; indexing into the empty slice below would panic if that ever
	// stopped holding.
	if len(nodes) == 0 {
		return errors.New("no node to schedule on: the allowed node list is empty")
	}

	byMem := make([]nodeInfo, len(nodes))
	copy(byMem, nodes)
	sort.Sort(sortByAvailableMemory(byMem))
	if requestedMemory > byMem[0].AvailableMemory {
		return InsufficientMemoryError{
			node:      byMem[0].Name,
			available: byMem[0].AvailableMemory,
			requested: requestedMemory,
		}
	}
	bestCPU := nodes[0]
	for _, n := range nodes[1:] {
		if n.AvailableCPUs > bestCPU.AvailableCPUs {
			bestCPU = n
		}
	}
	return InsufficientCPUError{
		node:      bestCPU.Name,
		available: bestCPU.AvailableCPUs,
		requested: int(requestedCPUs),
	}
}

type resourceClient interface {
	GetReservableMemoryBytes(context.Context, string, int64) (available uint64, allocatable uint64, err error)
	GetReservableCPUCores(context.Context, string, int64) (available int, allocatable int, err error)
}

type nodeInfo struct {
	Name              string `json:"node"`
	AvailableMemory   uint64 `json:"mem"`
	AllocatableMemory uint64 `json:"allocMem"`
	AvailableCPUs     int    `json:"cpu"`
	AllocatableCPUs   int    `json:"allocCpu"`
}

type sortByAvailableMemory []nodeInfo

func (a sortByAvailableMemory) Len() int      { return len(a) }
func (a sortByAvailableMemory) Swap(i, j int) { a[i], a[j] = a[j], a[i] }
func (a sortByAvailableMemory) Less(i, j int) bool {
	// more available memory = lower index
	return a[i].AvailableMemory > a[j].AvailableMemory
}

func (a sortByAvailableMemory) String() string {
	o, _ := json.Marshal(a)
	return string(o)
}
