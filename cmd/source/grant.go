package source

import (
	"context"

	"go.admiral.io/cli/internal/resolve"
	credentialv1 "go.admiral.io/sdk/proto/admiral/api/credential/v1"
)

// credentialUID is the uid a source's credential_id holds, for a credential
// named by name or uid.
func credentialUID(ctx context.Context, c credentialv1.CredentialAPIClient, ref string) (string, error) {
	if resolve.IsID("cred", ref) {
		return ref, nil
	}

	name, err := resolve.Credential(ctx, c, ref)
	if err != nil {
		return "", err
	}

	resp, err := c.GetCredential(ctx, &credentialv1.GetCredentialRequest{ResourceName: name})
	if err != nil {
		return "", err
	}

	return resp.GetCredential().GetUid(), nil
}
