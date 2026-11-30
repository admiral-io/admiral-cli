package resolve

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.admiral.io/cli/internal/cmderr"
	"go.admiral.io/cli/internal/names"
	apikeyv1 "go.admiral.io/sdk/proto/admiral/api/apikey/v1"
	sourcev1 "go.admiral.io/sdk/proto/admiral/api/source/v1"
)

// Source reads a source by name, src- uid or resource name. A miss names the
// ones that exist, so a mistyped name is corrected in one step.
func Source(ctx context.Context, c sourcev1.SourceAPIClient, ref string) (*sourcev1.Source, error) {
	list := func(ctx context.Context, f string) ([]*sourcev1.Source, error) {
		resp, err := c.ListSources(ctx, &sourcev1.ListSourcesRequest{Filter: f})
		return resp.GetSources(), err
	}

	name, err := byRef(ctx, kind{"source", "src", "sources/", ""}, ref, "", list,
		func(s *sourcev1.Source) string { return s.GetName() },
		func(s string) string { return "sources/" + s },
	)
	if err == nil {
		var resp *sourcev1.GetSourceResponse

		resp, err = c.GetSource(ctx, &sourcev1.GetSourceRequest{Name: name})
		if err == nil {
			return resp.GetSource(), nil
		}

		if status.Code(err) != codes.NotFound {
			return nil, fmt.Errorf("looking up source %q: %w", ref, err)
		}

		err = &NotFoundError{Kind: "source", Name: ref}
	}

	var notFound *NotFoundError
	if !errors.As(err, &notFound) {
		return nil, err
	}

	all, lerr := list(ctx, "")
	if lerr != nil || len(all) == 0 {
		return nil, err
	}

	shortNames := make([]string, 0, len(all))
	for _, s := range all {
		shortNames = append(shortNames, names.Last(s.GetName()))
	}

	return nil, cmderr.WithHint(err, fmt.Sprintf("Sources: %s", strings.Join(shortNames, ", ")))
}

// ApiKey resolves an API key name or key- uid under parent, users/{uid}, to
// its name.
func ApiKey(ctx context.Context, c apikeyv1.ApiKeyAPIClient, parent, ref string) (string, error) {
	return byRef(ctx, kind{"API key", "key", parent + "/apiKeys/", "apikey list"}, ref, "",
		func(ctx context.Context, f string) ([]*apikeyv1.ApiKey, error) {
			resp, err := c.ListApiKeys(ctx, &apikeyv1.ListApiKeysRequest{Parent: parent, Filter: f})
			return resp.GetApiKeys(), err
		},
		func(k *apikeyv1.ApiKey) string { return k.GetName() },
		func(s string) string { return parent + "/apiKeys/" + s },
	)
}
