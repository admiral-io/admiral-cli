package apikey

import (
	"context"

	sdkclient "go.admiral.io/sdk/client"
	userv1 "go.admiral.io/sdk/proto/admiral/api/user/v1"
)

// ownKeys is the parent of the caller's own keys, users/{id}. List and
// Create take no `-` there, so the id is read from users/me.
func ownKeys(ctx context.Context, c sdkclient.AdmiralClient) (string, error) {
	resp, err := c.User().GetUser(ctx, &userv1.GetUserRequest{ResourceName: "users/me"})
	if err != nil {
		return "", err
	}

	return resp.GetUser().GetResourceName(), nil
}
