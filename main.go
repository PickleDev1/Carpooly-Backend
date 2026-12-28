package main

import (
	"car-backend/pkg/handlers"
	"car-backend/pkg/repository"
	"car-backend/pkg/services"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"
	_ "time/tzdata" // the container may not ship time zone data

	"car-backend/middleware"

	_ "github.com/GoogleCloudPlatform/cloudsql-proxy/proxy/dialers/postgres"
	"github.com/clerk/clerk-sdk-go/v2"
	clerkhttp "github.com/clerk/clerk-sdk-go/v2/http"
	"github.com/gorilla/mux"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/joho/godotenv"
	"github.com/rs/cors"
)

var debugMode bool

// sessionAuth verifies the Clerk session token. It is a variable so tests can
// substitute an identity without calling Clerk.
var sessionAuth = clerkhttp.WithHeaderAuthorization()

func debugLog(format string, v ...interface{}) {
	if debugMode {
		log.Printf("{\"severity\":\"DEBUG\",\"message\":\""+format+"\"}", v...)
	}
}

func setupLogging() {
	// Configure logging to write to stdout and include timestamp
	log.SetOutput(os.Stdout)
	log.SetFlags(0) // Remove timestamp prefix as we're using structured logging
}

func checkEnvironment() {
	var requiredEnvVars []string

	if os.Getenv("ENV") == "local" {
		requiredEnvVars = []string{
			"DB_USER",
			"DB_PASSWORD",
			"DB_NAME",
			"CLERK_SECRET_KEY",
		}
	} else {
		requiredEnvVars = []string{
			"INSTANCE_CONNECTION_NAME",
			"DB_USER",
			"DB_PASSWORD",
			"DB_NAME",
			"CLERK_SECRET_KEY",
		}
	}

	log.Printf("{\"severity\":\"INFO\",\"message\":\"Checking required environment variables\"}")

	for _, envVar := range requiredEnvVars {
		value := os.Getenv(envVar)
		if value == "" {
			log.Printf("{\"severity\":\"ERROR\",\"message\":\"Missing required environment variable: %s\"}", envVar)
			os.Exit(1)
		}
		if envVar != "DB_PASSWORD" && envVar != "CLERK_SECRET_KEY" {
			log.Printf("{\"severity\":\"INFO\",\"message\":\"Found environment variable %s: %s\"}", envVar, value)
		} else {
			log.Printf("{\"severity\":\"INFO\",\"message\":\"Found environment variable %s: [REDACTED]\"}", envVar)
		}
	}
}

func setupDatabase() *sql.DB {
	var db *sql.DB
	var err error

	if os.Getenv("ENV") == "local" {
		// Local development connecting to Cloud SQL
		dbURI := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
			os.Getenv("DB_HOST"),
			os.Getenv("DB_PORT"),
			os.Getenv("DB_USER"),
			os.Getenv("DB_PASSWORD"),
			os.Getenv("DB_NAME"),
		)
		db, err = sql.Open("pgx", dbURI)
	} else {
		// Cloud SQL connection using unix socket
		dbURI := fmt.Sprintf("host=/cloudsql/%s user=%s password=%s dbname=%s",
			os.Getenv("INSTANCE_CONNECTION_NAME"),
			os.Getenv("DB_USER"),
			os.Getenv("DB_PASSWORD"),
			os.Getenv("DB_NAME"),
		)

		debugLog("Attempting to connect to Cloud SQL with connection name: %s", dbURI)
		db, err = sql.Open("pgx", dbURI)
	}

	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Database connection failed: %v\"}", err)
		os.Exit(1)
	} else {
		log.Printf("{\"severity\":\"INFO\",\"message\":\"Database connection successful\"}")
	}

	// Test the connection
	if err := db.PingContext(context.Background()); err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Database ping failed: %v\"}", err)
		os.Exit(1)
	} else {
		log.Printf("{\"severity\":\"INFO\",\"message\":\"Database ping successful\"}")
	}

	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(5 * time.Minute)

	if err := db.Ping(); err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to ping database\",\"error\":\"%v\"}", err)
		os.Exit(1)
	}
	log.Printf("{\"severity\":\"INFO\",\"message\":\"Successfully connected to database\"}")

	return db
}

func setupClerk() {
	clerkSecretKey := os.Getenv("CLERK_SECRET_KEY")
	if clerkSecretKey == "" {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"CLERK_SECRET_KEY is required\"}")
		os.Exit(1)
	}
	clerk.SetKey(clerkSecretKey)
}

func setupRouter(db *sql.DB, access *handlers.AccessControl, userHandler *handlers.UserHandler, carpoolHandler *handlers.CarPoolHandler, inviteHandler *handlers.InviteHandler, carpoolRideHandler *handlers.CarPoolRideHandler, webhookHandler *handlers.WebhookHandler, scheduleHandler *handlers.CarpoolScheduleHandler, locationHandler *handlers.LocationHandler, inviteLinkHandler *handlers.InviteLinkHandler, matchingHandler *handlers.MatchingHandler) *mux.Router {
	log.Printf("{\"severity\":\"INFO\",\"message\":\"Setting up router\"}")

	r := mux.NewRouter()

	// Health check endpoint (public)
	r.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]string{"status": "healthy"})
	}).Methods("GET")

	// Welcome endpoint (public)
	r.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]string{
			"message": "Welcome to Car Backend API!",
		})
	}).Methods("GET")

	// Create separate subrouter for webhook endpoint
	webhookRouter := r.PathPrefix("/api").Subrouter()
	webhookRouter.Use(middleware.WebhookAuthMiddleware)

	// Add Clerk webhook endpoint to the same webhookRouter
	webhookRouter.HandleFunc("/webhooks/clerk", webhookHandler.HandleClerkWebhook).Methods("POST")

	// Unprotected routes
	r.HandleFunc("/webhook", webhookHandler.HandleClerkWebhook).Methods("POST")
	r.HandleFunc("/api/invite/{code}", inviteLinkHandler.GetInviteLink).Methods("GET")

	// Protected routes that live outside /api. The paths are kept because the
	// deployed frontend calls them; it already sends its session token.
	legacy := r.NewRoute().Subrouter()
	legacy.Use(sessionAuth)
	legacy.Use(middleware.AuthMiddleware(db))
	legacy.HandleFunc("/carpools/{carpoolID}/schedules", access.CarpoolCreator(scheduleHandler.CreateSchedule)).Methods("POST")
	legacy.HandleFunc("/carpools/{carpoolID}/schedules", access.CarpoolMember(scheduleHandler.GetCarpoolSchedules)).Methods("GET")
	legacy.HandleFunc("/carpools/{carpoolID}/schedules", access.CarpoolCreator(scheduleHandler.UpdateSchedule)).Methods("PUT")
	legacy.HandleFunc("/schedules/{scheduleID}", access.ScheduleMember(scheduleHandler.GetScheduleByID)).Methods("GET")
	legacy.HandleFunc("/carpools/rides/{rideID}/driver", access.RideMember(carpoolRideHandler.UpdateCarpoolRideDriver)).Methods("PUT")
	legacy.HandleFunc("/users/{userID}/rides/total", access.Self(carpoolRideHandler.GetUserTotalRides)).Methods("GET")

	// Protected routes
	protected := r.PathPrefix("/api").Subrouter()
	// Clerk middleware validates JWT tokens from Authorization header
	protected.Use(sessionAuth)
	protected.Use(middleware.AuthMiddleware(db))

	protected.HandleFunc("/users", userHandler.CreateUser).Methods("POST")

	protected.HandleFunc("/profile", userHandler.GetProfile).Methods("GET")
	protected.HandleFunc("/profile", userHandler.UpdateProfile).Methods("PUT")

	// Make these carpool endpoints public for testing
	//r.HandleFunc("/api/carpools", carpoolHandler.CreateCarPool).Methods("POST")
	//r.HandleFunc("/api/carpools/{id}", carpoolHandler.GetCarPool).Methods("GET")

	protected.HandleFunc("/carpools", carpoolHandler.CreateCarPool).Methods("POST")
	protected.HandleFunc("/carpools/{id}", carpoolHandler.GetCarPool).Methods("GET")
	protected.HandleFunc("/carpools/{id}/creator", carpoolHandler.GetCarpoolCreator).Methods("GET")
	protected.HandleFunc("/carpools/{carpoolID}/members", access.CarpoolMember(carpoolHandler.GetCarpoolMembers)).Methods("GET", "OPTIONS")
	protected.HandleFunc("/carpools/{id}", carpoolHandler.UpdateCarPool).Methods("PUT")
	protected.HandleFunc("/carpools/{id}", carpoolHandler.DeleteCarPool).Methods("DELETE")
	protected.HandleFunc("/carpools/search", carpoolHandler.SearchCarPools).Methods("POST")

	protected.HandleFunc("/rides/active", carpoolRideHandler.GetActiveRides).Methods("GET")
	protected.HandleFunc("/rides/next", carpoolRideHandler.GetUserNextRide).Methods("GET")
	protected.HandleFunc("/rides/completed", carpoolRideHandler.GetUserCompletedRides).Methods("GET")
	protected.HandleFunc("/carpools/{id}/rides", access.CarpoolMember(carpoolRideHandler.CreateCarpoolRide)).Methods("POST")
	protected.HandleFunc("/carpools/rides/{rideID}/updateStatus", access.RideMember(carpoolRideHandler.UpdateCarpoolRideStatus)).Methods("PUT")
	// Commented out to avoid route conflict - using date-based route instead
	// protected.HandleFunc("/carpools/{id}/rides/{rideID}", carpoolRideHandler.GetCarpoolRide).Methods("GET")
	protected.HandleFunc("/carpools/{id}/rides/{date}", access.CarpoolMember(carpoolRideHandler.GetCarpoolRidesByDate)).Methods("GET", "OPTIONS")
	protected.HandleFunc("/carpools/creator/{creatorID}", carpoolHandler.GetCreatorCarpools).Methods("GET")
	protected.HandleFunc("/carpools/users/{userID}", access.Self(carpoolHandler.GetUserCarpools)).Methods("GET")
	protected.HandleFunc("/carpools/{carpoolID}/rides/{rideID}", access.CarpoolCreator(carpoolRideHandler.DeleteCarpoolRide)).Methods("DELETE")
	protected.HandleFunc("/carpools/rides/{rideID}/participants/{userID}", access.RideMember(carpoolRideHandler.RemoveParticipant)).Methods("DELETE", "OPTIONS")
	protected.HandleFunc("/carpools/rides/{rideID}/participants/{userID}", access.RideMember(carpoolRideHandler.AddParticipantToRide)).Methods("POST")
	protected.HandleFunc("/carpools/{id}/rides", access.CarpoolMember(carpoolRideHandler.GetAllRidesForCarpool)).Methods("GET")

	protected.HandleFunc("/invites", inviteHandler.CreateInvite).Methods("POST")
	protected.HandleFunc("/invites/accepted", inviteHandler.GetAcceptedInvitesSentByUser).Methods("GET")
	protected.HandleFunc("/invites/{id}/updateStatus", inviteHandler.UpdateInviteStatus).Methods("PUT")
	protected.HandleFunc("/invites/{id}", inviteHandler.GetInvite).Methods("GET")
	protected.HandleFunc("/userinvites/{userID}", access.Self(inviteHandler.GetUserInvites)).Methods("GET")
	protected.HandleFunc("/invites/{id}", inviteHandler.DeleteInvite).Methods("DELETE")
	protected.HandleFunc("/invite/{code}/join", inviteLinkHandler.JoinViaInviteLink).Methods("POST")

	// Webhook endpoints
	webhookRouter = r.PathPrefix("/api/webhooks").Subrouter()
	webhookRouter.Use(middleware.WebhookAuthMiddleware)
	webhookRouter.HandleFunc("/clerk", webhookHandler.HandleClerkWebhook).Methods("POST")

	//api := r.PathPrefix("/api").Subrouter()
	//users := api.PathPrefix("/users").Subrouter()
	protected.HandleFunc("/users/me", userHandler.GetCurrentUser).Methods("GET", "OPTIONS")
	protected.HandleFunc("/active-ride/user_{userID}", access.Self(carpoolRideHandler.GetUserActiveRides)).Methods("GET", "OPTIONS")

	protected.HandleFunc("/carpools/{carpoolID}/members", carpoolHandler.AddCarpoolMemberAPI).Methods("POST")
	protected.HandleFunc("/carpools/{carpoolID}/add-to-future-rides", carpoolHandler.AddUserToFutureRidesAPI).Methods("POST")
	protected.HandleFunc("/carpools/{carpoolID}/invite-link", inviteLinkHandler.CreateInviteLink).Methods("POST")

	protected.HandleFunc("/location/update/{rideID}", access.RideMember(locationHandler.UpdateLocation)).Methods("POST")
	protected.HandleFunc("/location/latest/{userID}/{rideID}", access.RideMember(locationHandler.GetLatestLocation)).Methods("GET")
	protected.HandleFunc("/location/history/{userID}/{rideID}", access.RideMember(locationHandler.GetLocationHistory)).Methods("GET")
	protected.HandleFunc("/location/settings", locationHandler.UpdateLocationSettings).Methods("PUT")
	protected.HandleFunc("/location/settings", locationHandler.GetLocationSettings).Methods("GET")
	protected.HandleFunc("/location/latest/{rideID}", access.RideMember(locationHandler.GetAllLatestLocations)).Methods("GET")

	protected.HandleFunc("/users/{id}", access.Self(userHandler.GetUserByID)).Methods("GET")
	protected.HandleFunc("/users/{id}", access.Self(userHandler.SyncUser)).Methods("PUT")
	protected.HandleFunc("/users/{id}", access.Self(userHandler.DeleteUser)).Methods("DELETE")

	protected.HandleFunc("/activity", userHandler.GetUserActivities).Methods("GET")
	protected.HandleFunc("/carpools/{carpoolID}/days/{date}/participants", access.CarpoolMember(carpoolRideHandler.GetRideByCarpoolAndDateParticipants)).Methods("GET")

	// Matching routes
	protected.HandleFunc("/matching/preferences", matchingHandler.GetUserMatchingPreferences).Methods("GET", "OPTIONS")
	protected.HandleFunc("/matching/preferences", matchingHandler.UpdateUserMatchingPreferences).Methods("PUT", "OPTIONS")
	protected.HandleFunc("/matching/requests", matchingHandler.GetMatchRequests).Methods("GET", "OPTIONS")
	protected.HandleFunc("/matching/request", matchingHandler.CreateMatchRequest).Methods("POST", "OPTIONS")
	protected.HandleFunc("/matching/request/{requestId}", matchingHandler.UpdateMatchRequest).Methods("PUT", "OPTIONS")
	protected.HandleFunc("/matching/requests/{requestId}", matchingHandler.UpdateMatchRequest).Methods("PUT", "OPTIONS")
	protected.HandleFunc("/matching/potential-matches", matchingHandler.GetPotentialMatches).Methods("GET", "OPTIONS")
	protected.HandleFunc("/matching/find-matches", matchingHandler.FindMatches).Methods("POST", "OPTIONS")
	protected.HandleFunc("/matching/stats", matchingHandler.GetMatchingStats).Methods("GET", "OPTIONS")
	protected.HandleFunc("/matching/session", matchingHandler.GetMatchingSession).Methods("GET", "OPTIONS")

	return r
}

func main() {

	setupLogging()

	log.Printf("{\"severity\":\"INFO\",\"message\":\"Starting application\"}")

	// Load .env file before any other setup
	if err := godotenv.Load(); err != nil {
		log.Printf("{\"severity\":\"WARNING\",\"message\":\"Error loading .env file: %v\"}", err)
	} else {
		log.Printf("{\"severity\":\"INFO\",\"message\":\"Successfully loaded .env file\"}")
	}

	// Initialize debug mode
	debugMode = os.Getenv("DEBUG") == "true"
	debugLog("Debug mode enabled")
	debugLog("Environment: %s", os.Getenv("ENV"))
	debugLog("DB_USER: %s", os.Getenv("DB_USER"))

	// CORS middleware configuration
	corsMiddleware := cors.New(cors.Options{
		AllowedOrigins: []string{
			"https://carpooly-web.vercel.app",
			"https://www.carpooly.app",
			"https://carpooly.app",
			"http://localhost:3000",
			"http://localhost:3001",
			"http://localhost:8080",
			"https://car-backend-latest-884945568547.us-west1.run.app",
			"https://carpooly-web-git-development-nikhils-projects-cc1fa59f.vercel.app",
		},
		AllowedMethods: []string{"GET", "POST", "PUT", "DELETE", "OPTIONS", "PATCH"},
		AllowedHeaders: []string{
			"Content-Type",
			"Accept",
			"Authorization",
			"X-Requested-With",
			"Origin",
			"Access-Control-Request-Method",
			"Access-Control-Request-Headers",
			"X-User-Timezone",
		},
		ExposedHeaders:       []string{"Content-Length", "Content-Type"},
		AllowCredentials:     true,
		Debug:                true,
		MaxAge:               300,           // Maximum cache time for preflight requests
		OptionsPassthrough:   false,         // Don't pass through OPTIONS to handler
		OptionsSuccessStatus: http.StatusOK, // Success status for OPTIONS
		AllowOriginFunc:      nil,           // Use AllowedOrigins list
	})

	// Add debug logging
	log.Printf("{\"severity\":\"INFO\",\"message\":\"CORS configuration applied with origins: %v\"}", corsMiddleware)

	checkEnvironment()
	setupClerk()

	db := setupDatabase()
	defer db.Close()

	// Initialize repositories
	userRepo := repository.NewUserRepository(db)
	carpoolRepo := repository.NewCarPoolRepository(db)
	inviteRepo := repository.NewInviteRepository(db)
	carpoolRideRepo := repository.NewCarPoolRideRepository(db)
	scheduleRepo := repository.NewCarpoolScheduleRepository(db)
	locationRepo := repository.NewLocationRepository(db)
	inviteLinkRepo := repository.NewInviteLinkRepository(db)
	matchingRepo := repository.NewMatchingRepository(db)

	// Initialize services for matching
	// Note: EnhancedMatchingService can work without Google Maps API (uses haversine fallback)
	var routeService *services.RouteService
	googleMapsAPIKey := os.Getenv("GOOGLE_MAPS_API_KEY")
	if googleMapsAPIKey != "" {
		var err error
		routeService, err = services.NewRouteService(googleMapsAPIKey)
		if err != nil {
			log.Printf("{\"severity\":\"WARNING\",\"message\":\"Failed to initialize RouteService: %v, using fallback calculations\"}", err)
		} else {
			log.Printf("{\"severity\":\"INFO\",\"message\":\"RouteService initialized with Google Maps API\"}")
		}
	} else {
		log.Printf("{\"severity\":\"INFO\",\"message\":\"GOOGLE_MAPS_API_KEY not set, using haversine distance calculations (no API calls)\"}")
	}
	// Always create enhanced matching service - it has fallbacks built in
	enhancedMatchingService := services.NewEnhancedMatchingService(routeService)
	log.Printf("{\"severity\":\"INFO\",\"message\":\"EnhancedMatchingService initialized (routeService: %v)\"}", routeService != nil)

	// Initialize handlers
	userHandler := handlers.NewUserHandler(userRepo)
	carpoolHandler := handlers.NewCarPoolHandler(carpoolRepo, userRepo, scheduleRepo)
	inviteHandler := handlers.NewInviteHandler(inviteRepo, userRepo, carpoolRepo)
	carpoolRideHandler := handlers.NewCarPoolRideHandler(carpoolRideRepo, userRepo, carpoolRepo)
	webhookHandler := handlers.NewWebhookHandler(userRepo)
	scheduleHandler := handlers.NewCarpoolScheduleHandler(scheduleRepo, carpoolRepo, carpoolRideRepo, userRepo)
	locationHandler := handlers.NewLocationHandler(locationRepo, userRepo)
	inviteLinkHandler := handlers.NewInviteLinkHandler(inviteLinkRepo, userRepo, carpoolRepo)
	matchingHandler := handlers.NewMatchingHandler(matchingRepo, userRepo, carpoolRepo, scheduleRepo, carpoolRideRepo, routeService, enhancedMatchingService)

	access := handlers.NewAccessControl(userRepo, carpoolRepo, carpoolRideRepo, scheduleRepo)
	router := setupRouter(db, access, userHandler, carpoolHandler, inviteHandler, carpoolRideHandler, webhookHandler, scheduleHandler, locationHandler, inviteLinkHandler, matchingHandler)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// Create the server with CORS-enabled handler
	server := &http.Server{
		Addr:         ":" + port,
		Handler:      corsMiddleware.Handler(router),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Graceful shutdown setup
	idleConnsClosed := make(chan struct{})
	go func() {
		sigint := make(chan os.Signal, 1)
		signal.Notify(sigint, os.Interrupt)
		<-sigint

		if err := server.Shutdown(context.Background()); err != nil {
			log.Printf("{\"severity\":\"ERROR\",\"message\":\"HTTP server Shutdown: %v\"}", err)
		}
		close(idleConnsClosed)
	}()

	log.Printf("{\"severity\":\"INFO\",\"message\":\"Server starting on port %s\"}", port)
	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"HTTP server ListenAndServe: %v\"}", err)
		os.Exit(1)
	}

	<-idleConnsClosed
}
