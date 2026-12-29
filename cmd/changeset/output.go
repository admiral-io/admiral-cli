package changeset

import (
	"strconv"

	"go.admiral.io/cli/internal/names"
	"go.admiral.io/cli/internal/output"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
)

// changeSetTable is the narrow row shared by list, get and the echo after
// create. The style guide's ENTRIES column waits on the API: a ChangeSet
// carries no entry count.
var changeSetTable = output.Table[*changesetv1.ChangeSet]{
	{Header: "ID", Cell: func(c *changesetv1.ChangeSet) string { return c.GetId() }},
	{Header: "TITLE", Truncate: 40, Cell: func(c *changesetv1.ChangeSet) string { return c.Title }},
	{Header: "STATUS", Cell: func(c *changesetv1.ChangeSet) string { return statusWord(c) }},
	{Header: "REVISION", Cell: func(c *changesetv1.ChangeSet) string { return output.OrEmpty(c.LatestRevisionId) }},
	{Header: "AGE", Cell: func(c *changesetv1.ChangeSet) string { return output.FormatAge(c.CreatedAt) }},
	{Header: "ENVIRONMENT", Wide: true, Cell: func(c *changesetv1.ChangeSet) string { return output.OrEmpty(names.EnvPath(c.GetResourceName())) }},
	{Header: "CREATED-BY", Wide: true, Cell: func(c *changesetv1.ChangeSet) string { return output.FormatActor(c.CreatedBy) }},
	{Header: "BEHIND", Wide: true, Cell: func(c *changesetv1.ChangeSet) string { return strconv.FormatBool(c.Behind) }},
	{Header: "LATEST-RUN", Wide: true, Cell: func(c *changesetv1.ChangeSet) string { return output.OrEmpty(c.LatestRunId) }},
	{Header: "UPDATED", Wide: true, Cell: func(c *changesetv1.ChangeSet) string { return output.FormatAge(c.UpdatedAt) }},
}

// statusWord is a changeset's status in one word: how a closed one ended, or
// open. It is the word --status takes.
func statusWord(c *changesetv1.ChangeSet) string {
	if c.GetOutcome() != changesetv1.ChangeSet_OUTCOME_UNSPECIFIED {
		return output.FormatEnumKebab(c.GetOutcome())
	}

	return output.FormatEnumKebab(c.GetStatus())
}

// revisionTable is what every edit answers with.
var revisionTable = output.Table[*changesetv1.Revision]{
	{Header: "REVISION", Cell: func(r *changesetv1.Revision) string { return strconv.Itoa(int(r.Number)) }},
	{Header: "ENTRIES", Cell: func(r *changesetv1.Revision) string { return strconv.Itoa(len(r.Entries)) }},
	{Header: "VIOLATIONS", Cell: func(r *changesetv1.Revision) string { return strconv.Itoa(len(r.Violations)) }},
	{Header: "AGE", Cell: func(r *changesetv1.Revision) string { return output.FormatAge(r.CreatedAt) }},
	{Header: "TRIGGER", Wide: true, Cell: func(r *changesetv1.Revision) string { return output.FormatEnumKebab(r.Trigger) }},
	{Header: "ENVIRONMENT-GENERATION", Wide: true, Cell: func(r *changesetv1.Revision) string { return strconv.FormatInt(r.EnvironmentGeneration, 10) }},
	{Header: "CREATED-BY", Wide: true, Cell: func(r *changesetv1.Revision) string { return output.FormatActor(r.CreatedBy) }},
}
