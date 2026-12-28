package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"car-backend/pkg/handlers"
	"car-backend/pkg/models"
	"car-backend/pkg/repository"
	"car-backend/pkg/services"

	"github.com/clerk/clerk-sdk-go/v2"
	"github.com/google/uuid"
)

// These tests need a throwaway Postgres with every migration applied:
//
//	TEST_DATABASE_URL=postgres://postgres@localhost:5432/carpool_test go test .
//
// They create their own users and never touch rows they did not make.
func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	// Stand-in for Clerk: the bearer token is the caller's Clerk ID.
	original := sessionAuth
	t.Cleanup(func() { sessionAuth = original })
	sessionAuth = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if id := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); id != "" {
				claims := &clerk.SessionClaims{RegisteredClaims: clerk.RegisteredClaims{Subject: id}}
				r = r.WithContext(clerk.ContextWithSessionClaims(r.Context(), claims))
			}
			next.ServeHTTP(w, r)
		})
	}

	// Stand-in for Clerk's user API
	originalLookup := handlers.LookupClerkUser
	t.Cleanup(func() { handlers.LookupClerkUser = originalLookup })
	handlers.LookupClerkUser = func(_ context.Context, id string) (*models.User, error) {
		return &models.User{ClerkID: id, Email: strings.ToLower(id) + "@example.com", Name: "Test Person", DisplayName: sql.NullString{String: "Test", Valid: true}}, nil
	}

	users := repository.NewUserRepository(db)
	carpools := repository.NewCarPoolRepository(db)
	invites := repository.NewInviteRepository(db)
	rides := repository.NewCarPoolRideRepository(db)
	schedules := repository.NewCarpoolScheduleRepository(db)
	locations := repository.NewLocationRepository(db)
	links := repository.NewInviteLinkRepository(db)
	matching := repository.NewMatchingRepository(db)

	srv := httptest.NewServer(setupRouter(db,
		handlers.NewAccessControl(users, carpools, rides, schedules),
		handlers.NewUserHandler(users),
		handlers.NewCarPoolHandler(carpools, users, schedules),
		handlers.NewInviteHandler(invites, users, carpools),
		handlers.NewCarPoolRideHandler(rides, users, carpools),
		handlers.NewWebhookHandler(users),
		handlers.NewCarpoolScheduleHandler(schedules, carpools, rides, users),
		handlers.NewLocationHandler(locations, users),
		handlers.NewInviteLinkHandler(links, users, carpools),
		handlers.NewMatchingHandler(matching, users, carpools, schedules, rides, nil, services.NewEnhancedMatchingService(nil)),
	))
	t.Cleanup(srv.Close)
	t.Setenv("CARPOOLY_API_URL", srv.URL) // accepting an invite calls back into the API
	return srv
}

func TestUserJourneyAndAccessControl(t *testing.T) {
	srv := newTestServer(t)

	call := func(as, method, path string, body any, want int) []byte {
		t.Helper()
		var payload io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			payload = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, payload)
		if as != "" {
			req.Header.Set("Authorization", "Bearer "+as)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Errorf("%s %s: got %d, want %d (%s)", method, path, res.StatusCode, want, strings.TrimSpace(string(out)))
		}
		return out
	}
	id := func(raw []byte) string {
		t.Helper()
		var v struct{ ID string }
		if err := json.Unmarshal(raw, &v); err != nil || v.ID == "" {
			t.Fatalf("no id in %s", raw)
		}
		return v.ID
	}

	run := strings.ReplaceAll(uuid.NewString(), "-", "")
	owner, rider, stranger, linker := "user_owner"+run, "user_rider"+run, "user_stranger"+run, "user_linker"+run
	email := func(u string) string { return u + "@example.com" }

	// Sign-up, onboarding
	for _, u := range []string{owner, rider, stranger, linker} {
		call(u, "GET", "/api/users/"+u, nil, 404)
		call(u, "POST", "/api/users", map[string]any{"clerk_id": u, "email": email(u), "name": "Test", "display_name": "Test"}, 201)
		call(u, "PUT", "/api/profile", map[string]any{"home_latitude": 40.69, "home_longitude": -73.98, "location_sharing_enabled": true}, 200)
		call(u, "GET", "/api/users/"+u, nil, 200)
	}

	// Signing up again keeps the saved home, and nobody can claim another email
	call(stranger, "POST", "/api/users", map[string]any{"clerk_id": owner, "email": email(owner), "name": "Attacker"}, 201)
	call("", "POST", "/webhook", map[string]any{"type": "user.created", "data": map[string]any{"id": stranger, "email_addresses": []map[string]any{{"email_address": email(owner)}}}}, 200)
	call(owner, "POST", "/api/users", nil, 201)
	call(owner, "PUT", "/api/users/"+owner, nil, 200)
	var profile struct {
		ClerkID string  `json:"clerk_id"`
		Email   string  `json:"email"`
		HomeLat float64 `json:"home_latitude"`
	}
	json.Unmarshal(call(owner, "GET", "/api/users/"+owner, nil, 200), &profile)
	if profile.ClerkID != owner || profile.Email != email(owner) || profile.HomeLat == 0 {
		t.Errorf("owner's account changed: %+v", profile)
	}
	json.Unmarshal(call(stranger, "GET", "/api/users/"+stranger, nil, 200), &profile)
	if profile.Email != email(stranger) {
		t.Errorf("stranger claimed %s", profile.Email)
	}

	// Create a carpool with a daily schedule, which generates rides
	pool := id(call(owner, "POST", "/api/carpools", map[string]any{"carpool_name": "School", "available_seats": 4, "recurring_option": "DAILY", "destination_address": "6 MetroTech"}, 200))
	start := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 1)
	schedule := map[string]any{"carpool_id": pool, "schedule_type": "daily", "start_date": start, "end_date": start.AddDate(0, 0, 3), "start_time": start.Add(15 * time.Hour)}
	schedulePath := "/carpools/" + pool + "/schedules"
	call("", "POST", schedulePath, schedule, 401)
	call(stranger, "POST", schedulePath, schedule, 403)
	scheduleID := id(call(owner, "POST", schedulePath, schedule, 201))

	// The URL is what access is checked against, so the body cannot name another carpool
	other := id(call(stranger, "POST", "/api/carpools", map[string]any{"carpool_name": "Other", "available_seats": 2}, 200))
	call(stranger, "POST", "/carpools/"+other+"/schedules", schedule, 400)

	var rides []struct{ ID string }
	raw := call(owner, "GET", "/api/carpools/"+pool+"/rides", nil, 200)
	if err := json.Unmarshal(raw, &rides); err != nil || len(rides) == 0 {
		t.Fatalf("expected generated rides, got %s", raw)
	}
	if len(rides) != 4 {
		t.Errorf("got %d rides for a 4-day schedule", len(rides))
	}
	// Creating a ride that already exists returns it instead of adding a duplicate
	call(owner, "POST", "/api/carpools/"+pool+"/rides", map[string]any{"start_time": start.Add(15 * time.Hour)}, 201)
	json.Unmarshal(call(owner, "GET", "/api/carpools/"+pool+"/rides", nil, 200), &rides)
	if len(rides) != 4 {
		t.Errorf("got %d rides after repeating one", len(rides))
	}
	ride := rides[0].ID
	ownerID := id(call(owner, "GET", "/api/users/"+owner, nil, 200))

	// Email invite: only the recipient can accept, and accepting joins the carpool
	call(stranger, "POST", "/api/invites", map[string]any{"carpool_id": pool, "email": email(stranger)}, 403)
	invite := id(call(owner, "POST", "/api/invites", map[string]any{"carpool_id": pool, "email": email(rider)}, 201))
	riderID := id(call(rider, "GET", "/api/users/"+rider, nil, 200))
	call(rider, "POST", "/api/carpools/"+pool+"/members", map[string]any{"user_id": riderID}, 403) // not accepted yet
	call(stranger, "GET", "/api/invites/"+invite, nil, 403)
	call(stranger, "DELETE", "/api/invites/"+invite, nil, 403)
	call(stranger, "PUT", "/api/invites/"+invite+"/updateStatus", map[string]any{"status": 1}, 403)
	call(rider, "GET", "/api/userinvites/"+rider, nil, 200)
	call(rider, "PUT", "/api/invites/"+invite+"/updateStatus", map[string]any{"status": 1}, 200)

	// Invite link
	var link struct {
		InviteCode string `json:"invite_code"`
	}
	raw = call(owner, "POST", "/api/carpools/"+pool+"/invite-link", map[string]any{}, 201)
	if err := json.Unmarshal(raw, &link); err != nil || link.InviteCode == "" {
		t.Fatalf("no invite code in %s", raw)
	}
	call("", "GET", "/api/invite/"+link.InviteCode, nil, 200)
	call(linker, "POST", "/api/invite/"+link.InviteCode+"/join", nil, 200)

	// Everything a member may do, a stranger may not and a signed-out caller may not
	for _, c := range []struct {
		method, path string
		body         any
		ok           int
	}{
		{"GET", schedulePath, nil, 200},
		{"GET", "/schedules/" + scheduleID, nil, 200},
		{"GET", "/api/carpools/" + pool + "/members", nil, 200},
		{"GET", "/api/carpools/" + pool + "/rides", nil, 200},
		{"GET", "/api/carpools/" + pool + "/rides/" + start.Format("2006-01-02"), nil, 200},
		{"PUT", "/carpools/rides/" + ride + "/driver", map[string]any{"driver_id": ownerID}, 200},
		{"POST", "/api/location/update/" + ride, map[string]any{"latitude": 40.7, "longitude": -73.9}, 200},
		{"GET", "/api/location/latest/" + ride, nil, 200},
		{"PUT", "/api/carpools/rides/" + ride + "/updateStatus", map[string]any{"status": 1}, 200},
	} {
		call("", c.method, c.path, c.body, 401)
		call(stranger, c.method, c.path, c.body, 403)
		call(rider, c.method, c.path, c.body, c.ok)
		call(linker, c.method, c.path, c.body, c.ok)
	}
	call(rider, "PUT", schedulePath, schedule, 403) // members cannot reschedule
	call(owner, "PUT", schedulePath, schedule, 200)
	call(rider, "DELETE", fmt.Sprintf("/api/carpools/%s/rides/%s", pool, ride), nil, 403)

	// Accounts are private and can only be deleted by their owner
	call(stranger, "GET", "/api/users/"+owner, nil, 403)
	call(stranger, "DELETE", "/api/users/"+owner, nil, 403)
	call(stranger, "DELETE", "/api/users/"+ownerID, nil, 403)
	call(stranger, "GET", "/api/carpools/users/"+owner, nil, 403)
	call(owner, "GET", "/api/carpools/users/"+owner, nil, 200)
	call(owner, "GET", "/users/"+owner+"/rides/total", nil, 200)
	call(linker, "DELETE", "/api/users/"+linker, nil, 200)
	call(owner, "GET", "/api/rides/next", nil, 200)
	call(owner, "GET", "/api/rides/completed", nil, 200)
	call(owner, "GET", "/api/activity", nil, 200)
	call(owner, "POST", "/api/matching/find-matches", map[string]any{}, 200) // no preferences yet
}
