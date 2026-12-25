package graph

import (
	"context"

	"github.com/Gratheon/swarm-api/graph/model"
)

// HoneyHarvests is the resolver for the honeyHarvests field.
func (r *queryResolver) HoneyHarvests(ctx context.Context, hiveID *string) ([]*model.HoneyHarvest, error) {
	uid := ctx.Value("userID").(string)
	return (&model.HoneyHarvest{Db: r.Resolver.Db, UserID: uid}).List(ctx, hiveID)
}
