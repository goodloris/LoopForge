// Package servicecred hands out a user's service credentials for binding into
// MCP headers, refreshing OAuth access tokens that are about to expire.
package servicecred

import (
	"context"
	"log"
	"sync"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/knowledge"
)

// Store is the part of repo.UsersRepo this package needs.
type Store interface {
	ServiceCredentialSecrets(userID int64) map[string]domain.ServiceCredential
	SaveServiceCredentialOAuth(userID int64, credential domain.ServiceCredential) error
}

// refreshBefore is how long before expiry an access token is renewed, so a
// call (or an execution machine task) started now does not run into expiry.
const refreshBefore = 5 * time.Minute

// Refresh is replaced in tests.
var Refresh = knowledge.RefreshMCPOAuthToken

// userLocks serializes refreshes per user: providers that rotate refresh
// tokens invalidate the old one, so two concurrent refreshes would fail one.
// ponytail: process-local; replicas refreshing the same user at the same
// moment can still race. Upgrade to a database lock if that shows up.
var userLocks sync.Map

// Fresh returns the user's service credentials. An OAuth credential that
// expires within refreshBefore is refreshed and saved first; when that fails
// its access token is cleared, so binding reports "reconnect" instead of
// sending an expired token.
func Fresh(ctx context.Context, store Store, userID int64) map[string]domain.ServiceCredential {
	if store == nil || userID <= 0 {
		return nil
	}
	all := store.ServiceCredentialSecrets(userID)
	if !needsRefresh(all, time.Now()) {
		return all
	}
	lock, _ := userLocks.LoadOrStore(userID, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	all = store.ServiceCredentialSecrets(userID) // another call may have refreshed already
	now := time.Now()
	for kind, credential := range all {
		if !expiring(credential, now) {
			continue
		}
		if credential.OAuth == nil || credential.OAuth.RefreshToken == "" {
			credential.Secret = ""
			all[kind] = credential
			continue
		}
		token, err := Refresh(ctx, credential.OAuth.Client, credential.OAuth.RefreshToken)
		if err != nil || token.AccessToken == "" {
			log.Printf("service credential %s of user %d: OAuth refresh failed: %v", kind, userID, err)
			credential.Secret = ""
			all[kind] = credential
			continue
		}
		credential.Secret, credential.ExpiresAt = token.AccessToken, token.ExpiresAt
		credential.OAuth.RefreshToken = token.RefreshToken
		if err := store.SaveServiceCredentialOAuth(userID, credential); err != nil {
			log.Printf("service credential %s of user %d: save refreshed token: %v", kind, userID, err)
		}
		all[kind] = credential
	}
	return all
}

func needsRefresh(all map[string]domain.ServiceCredential, now time.Time) bool {
	for _, credential := range all {
		if expiring(credential, now) {
			return true
		}
	}
	return false
}

func expiring(c domain.ServiceCredential, now time.Time) bool {
	return c.Format == domain.ServiceCredentialFormatOAuth && c.ExpiresAt != nil && now.Add(refreshBefore).After(*c.ExpiresAt)
}
