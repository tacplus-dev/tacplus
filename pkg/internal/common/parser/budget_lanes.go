// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	spec "github.com/tacplus-dev/tacplus/target/proto/spec/sys"
)

// Budget lanes (tacplus#1228): a service splits what it spends through its S2S
// dependencies into lanes of its own, each with a daily limit on its Config,
// and tacplus generates the meter. The plan is read here, once, from the
// descriptors, so Go, Java and Rust meter the same lanes, limits and calls.

// BudgetLanesPlan is a service's (spec.budget_lanes), resolved.
type BudgetLanesPlan struct {
	File     string       // the declaring proto file's path
	Package  string       // its proto package, the service's own
	LaneEnum string       // the lanes enum, a top-level enum of File
	Lanes    []BudgetLane // its values but the zero value, in number order
	Config   string       // the (spec.grpc_config) message holding the limits, a top-level message of File
	Metered  []MeteredRpc // in declaration order
}

// BudgetLane is one lane and the Config field of its daily limit.
type BudgetLane struct {
	Value      string // the enum value, e.g. "SPEND_LANE_DAY_JOB"
	Number     int32
	LimitField string // the Config field, e.g. "day_job_micro_usd_per_day"
}

// MeteredRpc is one metered rpc of an S2S dependency.
type MeteredRpc struct {
	File    string   // the dependency's proto file
	Package string   // the dependency's proto package, e.g. "llmproxy"
	Service string   // its proto service, e.g. "LlmProxy"
	Method  string   // the rpc, e.g. "GenerateSessionTurn"
	Input   string   // its request message, a top-level message of Package
	Output  string   // its response message, likewise
	Cost    []string // the field path from the response to the int64 cost
}

// BudgetLanes returns the budget lanes of the service whose proto package is
// selfPackage, nil when it declares none, or why its declaration is refused.
// A (spec.budget_lane_limit) in a file that declares no lanes is refused too,
// so a limit cannot sit unread.
func (p *DescriptorParser) BudgetLanes(selfPackage string) (*BudgetLanesPlan, error) {
	paths := make([]string, 0, len(p.descriptors))
	for path := range p.descriptors {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	var plan *BudgetLanesPlan
	var declaring []string
	limits := map[string][]protoreflect.FieldDescriptor{} // by file path
	declared := map[string]bool{}                         // the files declaring lanes, of any service
	for _, path := range paths {
		fd, err := p.files.FindFileByPath(path)
		if err != nil {
			continue
		}
		for _, f := range budgetLaneLimitFields(fd.Messages()) {
			limits[path] = append(limits[path], f)
		}
		opts, _ := fd.Options().(*descriptorpb.FileOptions)
		if opts == nil || !proto.HasExtension(opts, spec.E_BudgetLanes) {
			continue
		}
		declared[path] = true
		decl, _ := proto.GetExtension(opts, spec.E_BudgetLanes).(*spec.BudgetLanes)
		if string(fd.Package()) != selfPackage {
			continue
		}
		declaring = append(declaring, path)
		if len(declaring) > 1 {
			return nil, fmt.Errorf("budget lanes: %s and %s both declare (spec.budget_lanes); a service declares its lanes once", declaring[0], path)
		}
		plan, err = p.resolveBudgetLanes(fd, decl)
		if err != nil {
			return nil, fmt.Errorf("budget lanes: %s: %w", path, err)
		}
	}
	for _, path := range paths {
		for _, f := range limits[path] {
			if !declared[path] {
				return nil, fmt.Errorf("budget lanes: %s: %s carries (spec.budget_lane_limit) but its file declares no (spec.budget_lanes)", path, f.FullName())
			}
		}
	}
	return plan, nil
}

// budgetLaneLimitFields is every field of msgs, nested messages included,
// that carries (spec.budget_lane_limit).
func budgetLaneLimitFields(msgs protoreflect.MessageDescriptors) []protoreflect.FieldDescriptor {
	var out []protoreflect.FieldDescriptor
	for i := 0; i < msgs.Len(); i++ {
		md := msgs.Get(i)
		for j := 0; j < md.Fields().Len(); j++ {
			if budgetLaneLimit(md.Fields().Get(j)) != "" {
				out = append(out, md.Fields().Get(j))
			}
		}
		out = append(out, budgetLaneLimitFields(md.Messages())...)
	}
	return out
}

func budgetLaneLimit(f protoreflect.FieldDescriptor) string {
	opts, _ := f.Options().(*descriptorpb.FieldOptions)
	if opts == nil || !proto.HasExtension(opts, spec.E_BudgetLaneLimit) {
		return ""
	}
	lane, _ := proto.GetExtension(opts, spec.E_BudgetLaneLimit).(string)
	if lane == "" {
		// Declared but empty still names no lane: refuse it below, as a
		// field that limits nothing.
		return "\x00"
	}
	return lane
}

func (p *DescriptorParser) resolveBudgetLanes(fd protoreflect.FileDescriptor, decl *spec.BudgetLanes) (*BudgetLanesPlan, error) {
	plan := &BudgetLanesPlan{File: fd.Path(), Package: string(fd.Package())}

	// The lanes: a top-level enum of this file. Its zero value is no lane.
	ed := fd.Enums().ByName(protoreflect.Name(decl.GetLanes()))
	if ed == nil {
		return nil, fmt.Errorf("(spec.budget_lanes).lanes %q is no top-level enum of this file", decl.GetLanes())
	}
	plan.LaneEnum = string(ed.Name())
	lanes := map[string]int{}
	for i := 0; i < ed.Values().Len(); i++ {
		v := ed.Values().Get(i)
		if v.Number() == 0 {
			continue
		}
		plan.Lanes = append(plan.Lanes, BudgetLane{Value: string(v.Name()), Number: int32(v.Number())})
	}
	if len(plan.Lanes) == 0 {
		return nil, fmt.Errorf("enum %s has no lane: every value but its zero value is one", ed.Name())
	}
	sort.SliceStable(plan.Lanes, func(i, j int) bool { return plan.Lanes[i].Number < plan.Lanes[j].Number })
	for i, l := range plan.Lanes {
		lanes[l.Value] = i
	}

	// The limits: int64 fields of the (spec.grpc_config) Config, one a lane.
	for _, f := range budgetLaneLimitFields(fd.Messages()) {
		lane := budgetLaneLimit(f)
		md, _ := f.Parent().(protoreflect.MessageDescriptor)
		mopts, _ := md.Options().(*descriptorpb.MessageOptions)
		if !topLevelOf(md, fd.Path()) || mopts == nil || !proto.HasExtension(mopts, spec.E_GrpcConfig) {
			return nil, fmt.Errorf("%s carries (spec.budget_lane_limit), but a lane's limit is a field of the service's top-level (spec.grpc_config) Config", f.FullName())
		}
		if plan.Config != "" && plan.Config != string(md.Name()) {
			return nil, fmt.Errorf("the lanes' limits are on %s and %s: they are fields of one Config", plan.Config, md.Name())
		}
		plan.Config = string(md.Name())
		if f.Kind() != protoreflect.Int64Kind || f.Cardinality() == protoreflect.Repeated || f.ContainingOneof() != nil {
			return nil, fmt.Errorf("%s carries (spec.budget_lane_limit): a lane's limit is a plain singular int64 (not optional, not in a oneof) of micro-USD a day", f.FullName())
		}
		i, ok := lanes[lane]
		if !ok {
			if lane == "\x00" {
				lane = ""
			}
			return nil, fmt.Errorf("%s: (spec.budget_lane_limit) %q is no lane of %s", f.FullName(), lane, ed.Name())
		}
		if prev := plan.Lanes[i].LimitField; prev != "" {
			return nil, fmt.Errorf("lane %s has two limits, %s and %s", lane, prev, f.Name())
		}
		plan.Lanes[i].LimitField = string(f.Name())
	}
	for _, l := range plan.Lanes {
		if l.LimitField == "" {
			return nil, fmt.Errorf("lane %s has no limit: give it a field of the service's (spec.grpc_config) Config with (spec.budget_lane_limit) = %q", l.Value, l.Value)
		}
	}

	// The metered rpcs: unary rpcs of this file's S2S clients.
	if len(decl.GetMetered()) == 0 {
		return nil, fmt.Errorf("(spec.budget_lanes) meters no rpc: name at least one in metered")
	}
	clients := map[string]bool{}
	desc := p.descriptors[fd.Path()]
	if desc != nil {
		for _, c := range desc.GrpcS2SClients {
			clients[c] = true
		}
	}
	seen := map[string]bool{}
	for _, m := range decl.GetMetered() {
		rpc, err := p.resolveMeteredRpc(m, clients, desc != nil && desc.AllGrpcS2SClients)
		if err != nil {
			return nil, err
		}
		key := rpc.Package + "." + rpc.Service + "." + rpc.Method
		if seen[key] {
			return nil, fmt.Errorf("(spec.budget_lanes) meters %s twice", key)
		}
		seen[key] = true
		plan.Metered = append(plan.Metered, rpc)
	}
	return plan, nil
}

func (p *DescriptorParser) resolveMeteredRpc(m *spec.MeteredRpc, clients map[string]bool, allClients bool) (MeteredRpc, error) {
	name := m.GetRpc()
	i := strings.LastIndex(name, ".")
	if i <= 0 {
		return MeteredRpc{}, fmt.Errorf("metered rpc %q is not <package>.<Service>.<Method>", name)
	}
	svcName, method := name[:i], name[i+1:]
	d, err := p.files.FindDescriptorByName(protoreflect.FullName(svcName))
	sd, ok := d.(protoreflect.ServiceDescriptor)
	if err != nil || !ok {
		return MeteredRpc{}, fmt.Errorf("metered rpc %q: %s is no service of the proto set", name, svcName)
	}
	if !clients[svcName] && !allClients {
		return MeteredRpc{}, fmt.Errorf("metered rpc %q: this file declares no S2S client to %s; add option (spec.grpc_s2s_client) = {service: %q}", name, svcName, svcName)
	}
	md := sd.Methods().ByName(protoreflect.Name(method))
	if md == nil {
		return MeteredRpc{}, fmt.Errorf("metered rpc %q: %s has no rpc %s", name, svcName, method)
	}
	if md.IsStreamingClient() || md.IsStreamingServer() {
		return MeteredRpc{}, fmt.Errorf("metered rpc %q streams: a metered rpc is unary, one response reporting its spend", name)
	}
	pkg := sd.ParentFile().Package()
	for _, msg := range []protoreflect.MessageDescriptor{md.Input(), md.Output()} {
		if !topLevelOf(msg, msg.ParentFile().Path()) || msg.ParentFile().Package() != pkg {
			return MeteredRpc{}, fmt.Errorf("metered rpc %q: %s is not a top-level message of %s", name, msg.FullName(), pkg)
		}
	}
	rpc := MeteredRpc{
		File:    sd.ParentFile().Path(),
		Package: string(pkg),
		Service: string(sd.Name()),
		Method:  string(md.Name()),
		Input:   string(md.Input().Name()),
		Output:  string(md.Output().Name()),
	}
	msg := md.Output()
	parts := strings.Split(m.GetCost(), ".")
	for j, part := range parts {
		f := msg.Fields().ByName(protoreflect.Name(part))
		if f == nil {
			return MeteredRpc{}, fmt.Errorf("metered rpc %q: cost %q: %s has no field %q", name, m.GetCost(), msg.FullName(), part)
		}
		if f.Cardinality() == protoreflect.Repeated || f.ContainingOneof() != nil {
			return MeteredRpc{}, fmt.Errorf("metered rpc %q: cost %q: %s is repeated, optional or in a oneof; the path is plain singular fields", name, m.GetCost(), f.FullName())
		}
		rpc.Cost = append(rpc.Cost, part)
		if j == len(parts)-1 {
			if f.Kind() != protoreflect.Int64Kind {
				return MeteredRpc{}, fmt.Errorf("metered rpc %q: cost %q: %s is not an int64 of micro-USD", name, m.GetCost(), f.FullName())
			}
			break
		}
		if f.Kind() != protoreflect.MessageKind {
			return MeteredRpc{}, fmt.Errorf("metered rpc %q: cost %q: %s is not a message, and the path goes on", name, m.GetCost(), f.FullName())
		}
		msg = f.Message()
	}
	return rpc, nil
}

// topLevelOf reports whether md is a top-level message of the file at path.
func topLevelOf(md protoreflect.MessageDescriptor, path string) bool {
	_, top := md.Parent().(protoreflect.FileDescriptor)
	return top && md.ParentFile().Path() == path
}

// budgetLanesLanguages are the languages that generate the meter: the
// full-service ones. A client-only target has no service to meter.
var budgetLanesLanguages = map[string]bool{"go": true, "java": true, "rust": true}

// ValidateBudgetLanes refuses a (spec.budget_lanes) of the service being
// generated that does not resolve, or that a language cannot generate.
func ValidateBudgetLanes(dp *DescriptorParser, selfPackage, language string) error {
	plan, err := dp.BudgetLanes(selfPackage)
	if err != nil {
		return err
	}
	if plan != nil && !budgetLanesLanguages[language] {
		return fmt.Errorf("budget lanes: %s declares (spec.budget_lanes), and %s is a client-only target: the meter is generated in a service (go, java, rust)", plan.File, language)
	}
	return nil
}
