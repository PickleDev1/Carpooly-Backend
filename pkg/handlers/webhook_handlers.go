package handlers

import (
	"car-backend/pkg/repository"
	"encoding/json"
	"log"
	"net/http"
)

type WebhookHandler struct {
	userRepo *repository.UserRepository
}

func NewWebhookHandler(repo *repository.UserRepository) *WebhookHandler {
	return &WebhookHandler{
		userRepo: repo,
	}
}

type ClerkWebhookEvent struct {
	Data struct {
		ID string `json:"id"`
	} `json:"data"`
	Type string `json:"type"`
}

func (h *WebhookHandler) HandleClerkWebhook(w http.ResponseWriter, r *http.Request) {
	log.Printf("{\"severity\":\"INFO\",\"message\":\"Received Clerk webhook\"}")

	var event ClerkWebhookEvent
	if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to decode webhook\",\"error\":\"%v\"}", err)
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Webhook event\",\"type\":\"%s\",\"user_id\":\"%s\"}",
		event.Type, event.Data.ID)

	// Requests here may not really come from Clerk, so only the ID is used, and
	// only to ask Clerk for the actual account.
	if (event.Type == "user.created" || event.Type == "user.updated") && event.Data.ID != "" {
		profile, err := LookupClerkUser(r.Context(), event.Data.ID)
		if err == nil {
			_, err = h.userRepo.SyncUser(r.Context(), profile)
		}
		if err != nil {
			log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to sync user from webhook\",\"error\":%q}", err.Error())
			http.Error(w, "Failed to sync user", http.StatusInternalServerError)
			return
		}
	}

	w.WriteHeader(http.StatusOK)
}
