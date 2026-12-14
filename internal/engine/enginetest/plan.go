package enginetest

import dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"

// PlanNodes is a plan's nodes from root down, a node before its children.
func PlanNodes(root *dbselectv1.PlanNode) []*dbselectv1.PlanNode {
	nodes := []*dbselectv1.PlanNode{root}
	for _, child := range root.GetChildren() {
		nodes = append(nodes, PlanNodes(child)...)
	}
	return nodes
}
