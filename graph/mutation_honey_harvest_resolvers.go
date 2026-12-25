package graph

import (
	"context"

	"github.com/Gratheon/swarm-api/graph/model"
)

// HarvestHoney is the resolver for the harvestHoney field.
func (r *mutationResolver) HarvestHoney(ctx context.Context, input model.HarvestHoneyInput) (*model.HoneyHarvest, error) {
	uid := ctx.Value("userID").(string)
	return (&model.HoneyHarvest{Db: r.Resolver.Db, UserID: uid}).Create(ctx, input)
}

// SetHoneyHarvestWeight is the resolver for the setHoneyHarvestWeight field.
func (r *mutationResolver) SetHoneyHarvestWeight(ctx context.Context, id string, honeyKg *float64) (*model.HoneyHarvest, error) {
	uid := ctx.Value("userID").(string)
	return (&model.HoneyHarvest{Db: r.Resolver.Db, UserID: uid}).SetWeight(ctx, id, honeyKg)
}

// DeleteHoneyHarvest is the resolver for the deleteHoneyHarvest field.
func (r *mutationResolver) DeleteHoneyHarvest(ctx context.Context, id string) (bool, error) {
	uid := ctx.Value("userID").(string)
	return (&model.HoneyHarvest{Db: r.Resolver.Db, UserID: uid}).Delete(ctx, id)
}
