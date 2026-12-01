package env

import (
	"context"
	"sort"
	"strings"

	commonv1 "buf.build/gen/go/admiral/common/protocolbuffers/go/admiral/common/v1"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/structpb"

	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/output"
	agentv1 "go.admiral.io/sdk/proto/admiral/api/agent/v1"
	changesetv1 "go.admiral.io/sdk/proto/admiral/api/changeset/v1"
	environmentv1 "go.admiral.io/sdk/proto/admiral/api/environment/v1"
	registryv1 "go.admiral.io/sdk/proto/admiral/api/registry/v1"
)

var engines = map[string]registryv1.InfraEngineVersion_Engine{
	"terraform": registryv1.InfraEngineVersion_TERRAFORM,
	"opentofu":  registryv1.InfraEngineVersion_OPENTOFU,
}

// infraFlags are where an environment's Terraform components keep their
// state and which engine runs them.
type infraFlags struct {
	engine        string
	backend       string
	backendConfig []string
}

func (f *infraFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.engine, "engine", "", "the engine and exact version Terraform components run, as terraform@1.10.6 or opentofu@1.10.6")
	cmd.Flags().StringVar(&f.backend, "backend", "", "where Terraform components keep state, as Terraform names the backend: gcs, s3, azurerm, http")
	cmd.Flags().StringArrayVar(&f.backendConfig, "backend-config", nil,
		"a backend argument, key=value (repeatable); Admiral sets the key or prefix per component")
}

func (f *infraFlags) changed(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("engine") || cmd.Flags().Changed("backend") || cmd.Flags().Changed("backend-config")
}

// apply sets what the flags name on the environment's infra agent
// assignment and returns the update mask path. --backend-config replaces the
// backend's arguments and needs --backend.
func (f *infraFlags) apply(ctx context.Context, cmd *cobra.Command, agents agentv1.AgentAPIClient, e *environmentv1.Environment) ([]string, error) {
	if !f.changed(cmd) {
		return nil, nil
	}

	var (
		engine  *registryv1.InfraEngineVersion
		backend *changesetv1.InfraBackend
		err     error
	)

	if cmd.Flags().Changed("engine") {
		if engine, err = parseEngine(f.engine); err != nil {
			return nil, err
		}
	}

	if cmd.Flags().Changed("backend-config") && !cmd.Flags().Changed("backend") {
		return nil, cmderr.Usage("--backend-config needs --backend, which it configures")
	}

	if cmd.Flags().Changed("backend") {
		if backend, err = parseBackend(f.backend, f.backendConfig); err != nil {
			return nil, err
		}
	}

	a, err := infraAssignment(ctx, agents, e)
	if err != nil {
		return nil, err
	}

	s := a.GetSettings().GetInfra()
	if s == nil {
		s = &environmentv1.InfraAssignmentSettings{}
		a.Settings = &environmentv1.AssignmentSettings{Kind: &environmentv1.AssignmentSettings_Infra{Infra: s}}
	}

	if engine != nil {
		s.Engine = engine
	}

	if cmd.Flags().Changed("backend") {
		s.Backend = backend
	}

	return []string{"agents"}, nil
}

// infraAssignment is the environment's one infra agent. An assignment the
// server has not seen yet carries no kind, so its agent is read for it.
func infraAssignment(ctx context.Context, agents agentv1.AgentAPIClient, e *environmentv1.Environment) (*environmentv1.AgentAssignment, error) {
	for _, a := range e.GetAgents() {
		kind := a.GetKind()
		if kind == commonv1.AgentKind_AGENT_KIND_UNSPECIFIED && agents != nil {
			resp, err := agents.GetAgent(ctx, &agentv1.GetAgentRequest{ResourceName: "agents/" + a.GetAgentId()})
			if err != nil {
				return nil, err
			}

			kind = resp.GetAgent().GetKind()
		}

		if kind == commonv1.AgentKind_INFRA {
			return a, nil
		}
	}

	return nil, cmderr.Usage("--engine and --backend configure the environment's infra agent, and it has none; assign one with --agent")
}

// infraSettings is the infra agent's engine and backend, or nil.
func infraSettings(e *environmentv1.Environment) *environmentv1.InfraAssignmentSettings {
	for _, a := range e.GetAgents() {
		if s := a.GetSettings().GetInfra(); s != nil {
			return s
		}
	}

	return nil
}

func parseEngine(s string) (*registryv1.InfraEngineVersion, error) {
	name, version, ok := strings.Cut(s, "@")

	engine, known := engines[name]
	if !ok || !known || version == "" {
		return nil, cmderr.Usage("--engine %q is not terraform@<version> or opentofu@<version>", s)
	}

	return &registryv1.InfraEngineVersion{Engine: engine, Version: version}, nil
}

func parseBackend(kind string, args []string) (*changesetv1.InfraBackend, error) {
	if kind == "" {
		return nil, cmderr.Usage("--backend names the backend type, such as gcs")
	}

	cfg := make(map[string]any, len(args))
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if !ok || k == "" {
			return nil, cmderr.Usage("--backend-config %q is not key=value", a)
		}

		cfg[k] = v
	}

	s, err := structpb.NewStruct(cfg)
	if err != nil {
		return nil, err
	}

	return &changesetv1.InfraBackend{Type: kind, Config: s}, nil
}

func engineName(v *registryv1.InfraEngineVersion) string {
	if v == nil {
		return ""
	}

	return output.FormatEnumKebab(v.GetEngine()) + "@" + v.GetVersion()
}

// backendName is the backend's type and its arguments, key=value, sorted.
// Absent is hosted state.
func backendName(b *changesetv1.InfraBackend) string {
	if b == nil {
		return "hosted"
	}

	fields := b.GetConfig().GetFields()

	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	parts := []string{b.GetType()}
	for _, k := range keys {
		parts = append(parts, k+"="+fields[k].GetStringValue())
	}

	return strings.Join(parts, " ")
}
