package repository

import (
	"car-backend/pkg/models"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/google/uuid"
)

type CarPoolRepository struct {
	db *sql.DB
}

func NewCarPoolRepository(db *sql.DB) *CarPoolRepository {
	return &CarPoolRepository{db: db}
}

func (r *CarPoolRepository) CreateCarPool(ctx context.Context, carpool *models.Carpool) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %v", err)
	}
	defer tx.Rollback()

	// Insert main carpool record
	query := `
            INSERT INTO carpools (
                creator_id, carpool_name, status, recurring_option,
                available_seats, destination_address, seats
            ) VALUES ($1, $2, $3, $4, $5, $6, $7)
            RETURNING id, created_at, updated_at`

	err = tx.QueryRowContext(
		ctx, query,
		carpool.CreatorID, carpool.CarpoolName, carpool.Status,
		carpool.RecurringOption, carpool.AvailableSeats, carpool.DestinationAddress, carpool.Seats,
	).Scan(&carpool.ID, &carpool.CreatedAt, &carpool.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to insert carpool: %v", err)
	}

	// Insert carpool member (creator)
	memberQuery := `
        INSERT INTO carpool_members (carpool_id, user_id)
        VALUES ($1, $2)
    `

	_, err = tx.ExecContext(ctx, memberQuery, carpool.ID, carpool.CreatorID)
	if err != nil {
		return fmt.Errorf("failed to insert carpool member: %v", err)
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %v", err)
	}

	return nil
}

func (r *CarPoolRepository) GetCarPool(ctx context.Context, carpoolID uuid.UUID) (*models.Carpool, error) {
	// Create a new Carpool struct to store the retrieved data
	carpool := &models.Carpool{}

	// Begin transaction
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %v", err)
	}
	defer tx.Rollback()

	// Get carpool details
	carpoolQuery := `
        SELECT id, creator_id, carpool_name, status, recurring_option,
               available_seats, destination_address, seats, created_at, updated_at
        FROM carpools
        WHERE id = $1`

	err = tx.QueryRowContext(ctx, carpoolQuery, carpoolID).Scan(
		&carpool.ID,
		&carpool.CreatorID,
		&carpool.CarpoolName,
		&carpool.Status,
		&carpool.RecurringOption,
		&carpool.AvailableSeats,
		&carpool.DestinationAddress,
		&carpool.Seats,
		&carpool.CreatedAt,
		&carpool.UpdatedAt,
	)

	// No need to set legacy Seats field

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get carpool: %v", err)
	}

	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %v", err)
	}

	return carpool, nil
}

func (r *CarPoolRepository) DeleteCarPool(ctx context.Context, carpoolID uuid.UUID) error {
	log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Starting carpool deletion transaction\",\"carpool_id\":\"%s\"}", carpoolID)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to begin transaction\",\"carpool_id\":\"%s\",\"error\":\"%v\"}",
			carpoolID, err)
		return fmt.Errorf("failed to begin transaction: %v", err)
	}
	defer tx.Rollback()

	// First delete all associated rides
	deleteRidesQuery := `DELETE FROM carpool_rides WHERE carpool_id = $1`
	log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Deleting associated rides\",\"carpool_id\":\"%s\"}", carpoolID)

	_, err = tx.ExecContext(ctx, deleteRidesQuery, carpoolID)
	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to delete associated rides\",\"carpool_id\":\"%s\",\"error\":\"%v\"}",
			carpoolID, err)
		return fmt.Errorf("failed to delete associated rides: %v", err)
	}

	// Delete all carpool members
	deleteMembersQuery := `DELETE FROM carpool_members WHERE carpool_id = $1`
	log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Deleting carpool members\",\"carpool_id\":\"%s\"}", carpoolID)

	_, err = tx.ExecContext(ctx, deleteMembersQuery, carpoolID)
	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to delete carpool members\",\"carpool_id\":\"%s\",\"error\":\"%v\"}",
			carpoolID, err)
		return fmt.Errorf("failed to delete carpool members: %v", err)
	}

	// Delete all invites
	deleteInvitesQuery := `DELETE FROM invites WHERE carpool_id = $1`
	log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Deleting carpool invites\",\"carpool_id\":\"%s\"}", carpoolID)

	_, err = tx.ExecContext(ctx, deleteInvitesQuery, carpoolID)
	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to delete carpool invites\",\"carpool_id\":\"%s\",\"error\":\"%v\"}",
			carpoolID, err)
		return fmt.Errorf("failed to delete carpool invites: %v", err)
	}

	// Finally delete the carpool
	deleteCarpoolQuery := `DELETE FROM carpools WHERE id = $1`
	log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Deleting carpool\",\"carpool_id\":\"%s\"}", carpoolID)

	result, err := tx.ExecContext(ctx, deleteCarpoolQuery, carpoolID)
	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to delete carpool\",\"carpool_id\":\"%s\",\"error\":\"%v\"}",
			carpoolID, err)
		return fmt.Errorf("failed to delete carpool: %v", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to get rows affected\",\"carpool_id\":\"%s\",\"error\":\"%v\"}",
			carpoolID, err)
		return fmt.Errorf("failed to get rows affected: %v", err)
	}

	if rowsAffected == 0 {
		log.Printf("{\"severity\":\"INFO\",\"message\":\"No carpool found to delete\",\"carpool_id\":\"%s\"}", carpoolID)
		return sql.ErrNoRows
	}

	if err = tx.Commit(); err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to commit transaction\",\"carpool_id\":\"%s\",\"error\":\"%v\"}",
			carpoolID, err)
		return fmt.Errorf("failed to commit transaction: %v", err)
	}

	log.Printf("{\"severity\":\"INFO\",\"message\":\"Successfully deleted carpool and all associated data\",\"carpool_id\":\"%s\"}", carpoolID)
	return nil
}

func (r *CarPoolRepository) GetCarpoolsByCreatorID(ctx context.Context, creatorID string) ([]models.Carpool, error) {
	var carpools []models.Carpool

	query := `
        SELECT id, creator_id, carpool_name, status, recurring_option,
               available_seats, destination_address, seats, created_at, updated_at
        FROM carpools
        WHERE creator_id = $1
    `

	rows, err := r.db.QueryContext(ctx, query, creatorID)
	if err != nil {
		return nil, fmt.Errorf("failed to query carpools: %v", err)
	}
	defer rows.Close()

	for rows.Next() {
		var carpool models.Carpool
		err := rows.Scan(
			&carpool.ID,
			&carpool.CreatorID,
			&carpool.CarpoolName,
			&carpool.Status,
			&carpool.RecurringOption,
			&carpool.AvailableSeats,
			&carpool.DestinationAddress,
			&carpool.Seats,
			&carpool.CreatedAt,
			&carpool.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan carpool: %v", err)
		}
		// No need to set legacy Seats field
		carpools = append(carpools, carpool)
	}

	return carpools, nil
}

func (r *CarPoolRepository) GetUserCarpools(ctx context.Context, userID uuid.UUID) ([]models.Carpool, error) {
	log.Printf("[GetUserCarpools-Repo] Called for userID: %s", userID)
	var carpools []models.Carpool

	// Join carpools and carpool_members tables to get carpools where the user is a member
	// Explicitly list columns to avoid issues with additional columns
	query := `
           SELECT DISTINCT c.id, c.creator_id, c.carpool_name, c.status, c.recurring_option, 
                  c.available_seats, c.destination_address, c.seats, c.created_at, c.updated_at
                FROM carpools c
                JOIN carpool_members cm ON c.id = cm.carpool_id
                WHERE cm.user_id = $1
    `

	log.Printf("[GetUserCarpools-Repo] Executing query: %s with userID: %s", query, userID)
	rows, err := r.db.QueryContext(ctx, query, userID)
	if err != nil {
		log.Printf("[GetUserCarpools-Repo] ERROR: Query failed for userID %s: %v", userID, err)
		return nil, fmt.Errorf("failed to get user carpools: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var carpool models.Carpool
		err := rows.Scan(
			&carpool.ID,
			&carpool.CreatorID,
			&carpool.CarpoolName,
			&carpool.Status,
			&carpool.RecurringOption,
			&carpool.AvailableSeats,
			&carpool.DestinationAddress,
			&carpool.Seats,
			&carpool.CreatedAt,
			&carpool.UpdatedAt,
		)
		if err != nil {
			log.Printf("[GetUserCarpools-Repo] ERROR: Failed to scan carpool row for userID %s: %v", userID, err)
			return nil, fmt.Errorf("failed to scan carpool: %w", err)
		}
		log.Printf("[GetUserCarpools-Repo] Scanned carpool: %+v", carpool)
		carpools = append(carpools, carpool)
	}

	if err := rows.Err(); err != nil {
		log.Printf("[GetUserCarpools-Repo] ERROR: Rows iteration error for userID %s: %v", userID, err)
		return nil, fmt.Errorf("failed to iterate over carpool rows: %w", err)
	}

	log.Printf("[GetUserCarpools-Repo] Returning %d carpools for userID: %s", len(carpools), userID)
	return carpools, nil
}

func (r *CarPoolRepository) GetCarpoolMembers(ctx context.Context, carpoolID uuid.UUID) ([]models.User, error) {
	query := `
        SELECT u.id, u.clerk_id, u.email, u.name, u.display_name, 
               u.city, u.state, u.created_at, u.updated_at
        FROM users u
        JOIN carpool_members cm ON u.id = cm.user_id
        WHERE cm.carpool_id = $1
        ORDER BY u.created_at DESC
    `

	rows, err := r.db.QueryContext(ctx, query, carpoolID)
	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to query carpool members\",\"error\":\"%v\"}", err)
		return nil, fmt.Errorf("failed to query carpool members: %v", err)
	}
	defer rows.Close()

	var members []models.User
	for rows.Next() {
		var member models.User
		err := rows.Scan(
			&member.ID,
			&member.ClerkID,
			&member.Email,
			&member.Name,
			&member.DisplayName,
			&member.City,
			&member.State,
			&member.CreatedAt,
			&member.UpdatedAt,
		)
		if err != nil {
			log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to scan member\",\"error\":\"%v\"}", err)
			return nil, fmt.Errorf("failed to scan member: %v", err)
		}
		members = append(members, member)
	}

	return members, nil
}

// AddCarpoolMemberByAPI adds a user to carpool_members and decrements available seats
func (r *CarPoolRepository) AddCarpoolMemberByAPI(ctx context.Context, carpoolID, userID uuid.UUID) error {
	// Start a transaction to ensure both operations succeed or fail together
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %v", err)
	}
	defer tx.Rollback() // Will be ignored if tx.Commit() is called

	// First, add the user to carpool_members
	_, err = tx.ExecContext(ctx, `
        INSERT INTO carpool_members (carpool_id, user_id, created_at, updated_at)
        VALUES ($1, $2, NOW(), NOW())
        ON CONFLICT (carpool_id, user_id) DO NOTHING
    `, carpoolID, userID)
	if err != nil {
		return fmt.Errorf("failed to add carpool member: %v", err)
	}

	// Then, decrement available seats (but not below 0)
	_, err = tx.ExecContext(ctx, `
        UPDATE carpools 
        SET available_seats = GREATEST(available_seats - 1, 0), updated_at = NOW()
        WHERE id = $1
    `, carpoolID)
	if err != nil {
		return fmt.Errorf("failed to update available seats: %v", err)
	}

	// Commit the transaction
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %v", err)
	}

	log.Printf("{\"severity\":\"INFO\",\"message\":\"Successfully added carpool member and updated seats\",\"carpool_id\":\"%s\",\"user_id\":\"%s\"}", carpoolID, userID)
	return nil
}

// AddUserToAllRides adds a user to all rides' participants (past and future)
func (r *CarPoolRepository) AddUserToFutureRides(ctx context.Context, carpoolID, userID uuid.UUID) error {
	log.Printf("{\"severity\":\"INFO\",\"message\":\"AddUserToFutureRides started\",\"carpool_id\":\"%s\",\"user_id\":\"%s\"}", carpoolID, userID)

	// Get user details
	var user models.User
	err := r.db.QueryRowContext(ctx, `
        SELECT id, clerk_id, email, name, display_name, city, state, created_at, updated_at
        FROM users WHERE id = $1
    `, userID).Scan(
		&user.ID, &user.ClerkID, &user.Email, &user.Name, &user.DisplayName, &user.City, &user.State, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to get user details\",\"user_id\":\"%s\",\"error\":\"%v\"}", userID, err)
		return err
	}
	log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Retrieved user details\",\"user_id\":\"%s\",\"email\":\"%s\",\"name\":\"%s\"}", user.ID, user.Email, user.DisplayName.String)

	// Get all rides (past and future)
	rows, err := r.db.QueryContext(ctx, `SELECT id, participants, start_time FROM carpool_rides WHERE carpool_id = $1 ORDER BY start_time ASC`, carpoolID)
	if err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to query carpool rides\",\"carpool_id\":\"%s\",\"error\":\"%v\"}", carpoolID, err)
		return err
	}
	defer rows.Close()

	rideCount := 0
	addedToRides := 0
	alreadyInRides := 0
	errorCount := 0

	for rows.Next() {
		rideCount++
		var rideID uuid.UUID
		var participantsJSON []byte
		var startTime time.Time
		if err := rows.Scan(&rideID, &participantsJSON, &startTime); err != nil {
			log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to scan ride row\",\"ride_count\":%d,\"ride_id\":\"%s\",\"error\":\"%v\"}", rideCount, rideID, err)
			errorCount++
			continue
		}

		log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Processing ride\",\"ride_count\":%d,\"ride_id\":\"%s\",\"start_time\":\"%s\",\"carpool_id\":\"%s\",\"user_id\":\"%s\"}",
			rideCount, rideID, startTime.Format("2006-01-02 15:04:05"), carpoolID, userID)

		// Remove the time check - add to ALL rides, not just future ones
		var participants []models.User
		if len(participantsJSON) > 0 {
			if err := json.Unmarshal(participantsJSON, &participants); err != nil {
				log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to unmarshal participants JSON\",\"ride_id\":\"%s\",\"error\":\"%v\",\"json_length\":%d}", rideID, err, len(participantsJSON))
				errorCount++
				continue
			}
		}

		log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Current participants in ride\",\"ride_id\":\"%s\",\"participant_count\":%d}", rideID, len(participants))

		alreadyIn := false
		for _, p := range participants {
			if p.ID == user.ID {
				alreadyIn = true
				break
			}
		}

		if !alreadyIn {
			log.Printf("{\"severity\":\"DEBUG\",\"message\":\"Adding user to ride participants\",\"ride_id\":\"%s\",\"user_id\":\"%s\",\"before_count\":%d}", rideID, userID, len(participants))
			participants = append(participants, user)
			updatedJSON, err := json.Marshal(participants)
			if err != nil {
				log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to marshal updated participants\",\"ride_id\":\"%s\",\"error\":\"%v\"}", rideID, err)
				errorCount++
				continue
			}

			_, err = r.db.ExecContext(ctx, `UPDATE carpool_rides SET participants = $1, updated_at = NOW() WHERE id = $2`, updatedJSON, rideID)
			if err != nil {
				log.Printf("{\"severity\":\"ERROR\",\"message\":\"Failed to update ride participants in DB\",\"ride_id\":\"%s\",\"error\":\"%v\"}", rideID, err)
				errorCount++
				continue
			}

			addedToRides++
			log.Printf("{\"severity\":\"INFO\",\"message\":\"Successfully added user to ride\",\"ride_id\":\"%s\",\"user_id\":\"%s\",\"after_count\":%d}", rideID, userID, len(participants))
		} else {
			alreadyInRides++
			log.Printf("{\"severity\":\"DEBUG\",\"message\":\"User already in ride participants\",\"ride_id\":\"%s\",\"user_id\":\"%s\"}", rideID, userID)
		}
	}

	if err = rows.Err(); err != nil {
		log.Printf("{\"severity\":\"ERROR\",\"message\":\"Error during rows iteration\",\"carpool_id\":\"%s\",\"error\":\"%v\"}", carpoolID, err)
		return err
	}

	log.Printf("{\"severity\":\"INFO\",\"message\":\"AddUserToFutureRides completed\",\"carpool_id\":\"%s\",\"user_id\":\"%s\",\"total_rides\":%d,\"added_to_rides\":%d,\"already_in_rides\":%d,\"errors\":%d}",
		carpoolID, userID, rideCount, addedToRides, alreadyInRides, errorCount)

	return nil
}

// Add methods like:
// UpdateCarPool
// SearchCarPools

func (r *CarPoolRepository) UpdateCarPool(ctx context.Context, carpoolID uuid.UUID, req *models.UpdateCarPoolRequest) error {
	// When updating available seats, we need to ensure we don't exceed total capacity
	// The frontend sends the new total seats, we calculate available seats for others
	totalSeats := req.AvailableSeats          // This is actually total seats from frontend
	availableSeatsForOthers := totalSeats - 1 // Reserve one seat for creator
	if availableSeatsForOthers < 0 {
		availableSeatsForOthers = 0
	}

	log.Printf("{\"severity\":\"INFO\",\"message\":\"Updating carpool seats\",\"carpool_id\":\"%s\",\"total_seats\":%d,\"available_for_others\":%d}",
		carpoolID, totalSeats, availableSeatsForOthers)

	query := `
		UPDATE carpools
		SET available_seats = $1, seats = $2, total_seats = $2, updated_at = NOW()
		WHERE id = $3
	`
	_, err := r.db.ExecContext(ctx, query, availableSeatsForOthers, totalSeats, carpoolID)
	return err
}

// IsUserMemberOfCarpool checks if a user is a member of a carpool
func (r *CarPoolRepository) IsUserMemberOfCarpool(ctx context.Context, carpoolID, userID uuid.UUID) (bool, error) {
	var isMember bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM carpool_members WHERE carpool_id = $1 AND user_id = $2)`, carpoolID, userID).Scan(&isMember)
	if err != nil {
		return false, err
	}
	return isMember, nil
}

// HasAcceptedInvite checks if a user has accepted an email invite to a carpool
func (r *CarPoolRepository) HasAcceptedInvite(ctx context.Context, carpoolID, userID uuid.UUID) (bool, error) {
	var accepted bool
	err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM invites i
			JOIN users u ON u.email = i.to_user_email
			WHERE i.carpool_id = $1 AND u.id = $2 AND i.status = $3
		)`, carpoolID, userID, models.InviteStatusAccepted).Scan(&accepted)
	return accepted, err
}
