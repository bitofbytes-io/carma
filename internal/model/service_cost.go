package model

import "github.com/google/uuid"

// ServiceCostAverage is what one vehicle's priced records of one service type
// cost on average, in whole cents. Records without a cost are left out.
type ServiceCostAverage struct {
	VehicleID, ServiceTypeID uuid.UUID
	AverageCents             int64
	Records                  int
}
