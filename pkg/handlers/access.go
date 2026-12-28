package handlers

import (
	"log"
	"net/http"
	"strings"

	"car-backend/middleware"
	"car-backend/pkg/repository"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// AccessControl wraps handlers with "is this caller allowed to touch this
// resource?" checks. Being signed in (middleware.AuthMiddleware) is not enough:
// without these, any account could read or change any other user's data.
type AccessControl struct {
	userRepo     *repository.UserRepository
	carpoolRepo  *repository.CarPoolRepository
	rideRepo     *repository.CarPoolRideRepository
	scheduleRepo *repository.CarpoolScheduleRepository
}

func NewAccessControl(userRepo *repository.UserRepository, carpoolRepo *repository.CarPoolRepository, rideRepo *repository.CarPoolRideRepository, scheduleRepo *repository.CarpoolScheduleRepository) *AccessControl {
	return &AccessControl{userRepo: userRepo, carpoolRepo: carpoolRepo, rideRepo: rideRepo, scheduleRepo: scheduleRepo}
}

// Self allows the request only when the {id} or {userID} path variable is the
// caller, given as either a Clerk ID (with or without "user_") or a user UUID.
func (a *AccessControl) Self(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		clerkID, ok := middleware.GetClerkIDFromContext(r.Context())
		if !ok || clerkID == "" {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		target := pathVar(r, "id", "userID")
		if targetID, err := uuid.Parse(target); err == nil {
			callerID, err := a.userRepo.GetUserIDByClerkID(r.Context(), clerkID)
			if err != nil || callerID != targetID {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
		} else if strings.TrimPrefix(target, "user_") != strings.TrimPrefix(clerkID, "user_") {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// CarpoolMember allows the creator and members of the {carpoolID} or {id} carpool.
func (a *AccessControl) CarpoolMember(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		carpoolID, err := uuid.Parse(pathVar(r, "carpoolID", "id"))
		if err != nil {
			http.Error(w, "Invalid carpool ID", http.StatusBadRequest)
			return
		}
		if a.allowCarpool(w, r, carpoolID, false) {
			next(w, r)
		}
	}
}

// CarpoolCreator allows only the creator of the {carpoolID} or {id} carpool.
func (a *AccessControl) CarpoolCreator(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		carpoolID, err := uuid.Parse(pathVar(r, "carpoolID", "id"))
		if err != nil {
			http.Error(w, "Invalid carpool ID", http.StatusBadRequest)
			return
		}
		if a.allowCarpool(w, r, carpoolID, true) {
			next(w, r)
		}
	}
}

// RideMember allows members of the carpool that the {rideID} ride belongs to.
func (a *AccessControl) RideMember(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rideID, err := uuid.Parse(mux.Vars(r)["rideID"])
		if err != nil {
			http.Error(w, "Invalid ride ID", http.StatusBadRequest)
			return
		}
		ride, err := a.rideRepo.GetCarpoolRide(r.Context(), rideID)
		if err != nil {
			http.Error(w, "Failed to verify access", http.StatusInternalServerError)
			return
		}
		if ride == nil {
			http.Error(w, "Carpool ride not found", http.StatusNotFound)
			return
		}
		if a.allowCarpool(w, r, ride.CarpoolID, false) {
			next(w, r)
		}
	}
}

// ScheduleMember allows members of the carpool that the {scheduleID} schedule belongs to.
func (a *AccessControl) ScheduleMember(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheduleID, err := uuid.Parse(mux.Vars(r)["scheduleID"])
		if err != nil {
			http.Error(w, "Invalid schedule ID", http.StatusBadRequest)
			return
		}
		schedule, err := a.scheduleRepo.GetScheduleByID(r.Context(), scheduleID)
		if err != nil {
			http.Error(w, "Failed to verify access", http.StatusInternalServerError)
			return
		}
		if schedule == nil {
			http.Error(w, "Schedule not found", http.StatusNotFound)
			return
		}
		if a.allowCarpool(w, r, schedule.CarpoolID, false) {
			next(w, r)
		}
	}
}

// allowCarpool reports whether the caller may proceed, and writes the error
// response itself when they may not.
func (a *AccessControl) allowCarpool(w http.ResponseWriter, r *http.Request, carpoolID uuid.UUID, creatorOnly bool) bool {
	clerkID, ok := middleware.GetClerkIDFromContext(r.Context())
	if !ok || clerkID == "" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}
	callerID, err := a.userRepo.GetUserIDByClerkID(r.Context(), clerkID)
	if err != nil {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return false
	}
	carpool, err := a.carpoolRepo.GetCarPool(r.Context(), carpoolID)
	if err != nil {
		http.Error(w, "Failed to verify access", http.StatusInternalServerError)
		return false
	}
	if carpool == nil {
		http.Error(w, "Carpool not found", http.StatusNotFound)
		return false
	}
	if carpool.CreatorID == callerID {
		return true
	}
	if !creatorOnly {
		isMember, err := a.carpoolRepo.IsUserMemberOfCarpool(r.Context(), carpoolID, callerID)
		if err != nil {
			http.Error(w, "Failed to verify access", http.StatusInternalServerError)
			return false
		}
		if isMember {
			return true
		}
	}
	log.Printf("{\"severity\":\"WARNING\",\"message\":\"Access denied\",\"carpool_id\":\"%s\",\"user_id\":\"%s\",\"method\":\"%s\"}", carpoolID, callerID, r.Method)
	http.Error(w, "Forbidden", http.StatusForbidden)
	return false
}

func pathVar(r *http.Request, names ...string) string {
	vars := mux.Vars(r)
	for _, name := range names {
		if v := vars[name]; v != "" {
			return v
		}
	}
	return ""
}
