package env

import (
	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
)

// envTable is the single column definition shared by list, get and the
// create/update echo.
var envTable = output.Table[*environmentv1.Environment]{
	{Header: "NAME", Cell: func(e *environmentv1.Environment) string { return names.Last(e.GetName()) }},
	{Header: "DESCRIPTION", Truncate: 40, Cell: func(e *environmentv1.Environment) string { return e.Description }},
	{Header: "LABELS", Cell: func(e *environmentv1.Environment) string { return output.FormatLabels(e.Labels) }},
	{Header: "AGE", Cell: func(e *environmentv1.Environment) string { return output.FormatAge(e.CreatedAt) }},
	{Header: "AGENTS", Wide: true, Cell: agentIDs},
	{Header: "NAMESPACE", Wide: true, Cell: namespaces},
	{Header: "APPROVALS", Wide: true, Cell: approvals},
	{Header: "TRACKING", Wide: true, Cell: func(e *environmentv1.Environment) string { return trackingName(e.GetTracking()) }},
	{Header: "HELD-BY", Wide: true, Cell: func(e *environmentv1.Environment) string { return e.GetHold().GetChangeSetId() }},
	{Header: "ID", Wide: true, Cell: func(e *environmentv1.Environment) string { return e.GetUid() }},
	{Header: "CREATED BY", Wide: true, Cell: func(e *environmentv1.Environment) string { return output.FormatActor(e.CreatedBy) }},
}
