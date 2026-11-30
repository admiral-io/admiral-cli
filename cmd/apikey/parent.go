package apikey

import (
	"context"

	sdkclient "go.admiral.io/sdk/client"
	userv1 "go.admiral.io/sdk/proto/admiral/api/user/v1"
)

// ownKeys is the parent of the caller's own keys, users/{uid}. List and
// Create take no `-` there, so the uid is read from GetMe.
func ownKeys(ctx context.Context, c sdkclient.AdmiralClient) (string, error) {
	resp, err := c.User().GetMe(ctx, &userv1.GetMeRequest{})
	if err != nil {
		return "", err
	}

	return resp.GetUser().GetResourceName(), nil
}
