package handlers

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"car-backend/pkg/models"

	"github.com/clerk/clerk-sdk-go/v2/user"
)

var errNoVerifiedEmail = errors.New("account has no verified email address")

// LookupClerkUser loads an account from Clerk. Names and email addresses always
// come from here, never from a request body: carpool invites and existing
// accounts are matched by email, so a caller who could choose their own email
// could take over someone else's account. Tests replace it.
var LookupClerkUser = func(ctx context.Context, clerkID string) (*models.User, error) {
	account, err := user.Get(ctx, clerkID)
	if err != nil {
		return nil, err
	}

	var email string
	for _, address := range account.EmailAddresses {
		if address.Verification == nil || address.Verification.Status != "verified" {
			continue
		}
		isPrimary := account.PrimaryEmailAddressID != nil && *account.PrimaryEmailAddressID == address.ID
		if email == "" || isPrimary {
			email = address.EmailAddress
		}
	}
	if email == "" {
		return nil, errNoVerifiedEmail
	}

	text := func(s *string) string {
		if s == nil {
			return ""
		}
		return strings.TrimSpace(*s)
	}
	beforeAt, _, _ := strings.Cut(email, "@")
	name := strings.TrimSpace(text(account.FirstName) + " " + text(account.LastName))
	if name == "" {
		name = beforeAt
	}
	displayName := beforeAt
	for _, candidate := range []string{text(account.Username), text(account.FirstName)} {
		if candidate != "" {
			displayName = candidate
			break
		}
	}
	return &models.User{
		ClerkID:     clerkID,
		Email:       strings.ToLower(email),
		Name:        name,
		DisplayName: sql.NullString{String: displayName, Valid: true},
	}, nil
}
